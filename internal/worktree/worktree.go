package worktree

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/reta-ygs/rex-herdr/internal/herdr"
	"github.com/reta-ygs/rex-herdr/internal/proc"
)

var (
	hcNameRe   = regexp.MustCompile(`[^a-z0-9._-]+`)
	hcIDLikeRe = regexp.MustCompile(`^t[0-9]+$`)
)

type RepoInfo struct {
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	Branch       string   `json:"branch"`
	DefaultBase  string   `json:"default_base,omitempty"`
	Bases        []string `json:"bases,omitempty"`
	SourceCwd    string   `json:"source_cwd,omitempty"`
	FromWorktree bool     `json:"from_worktree,omitempty"`
}

type TerminalRef struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Status  string `json:"status"`
}

type Entry struct {
	ID        string        `json:"id"`
	RepoName  string        `json:"repo_name"`
	Name      string        `json:"name"`
	Worktree  string        `json:"worktree"`
	MainRepo  string        `json:"main_repo"`
	Branch    string        `json:"branch"`
	Dirty     bool          `json:"dirty"`
	Terminals []TerminalRef `json:"terminals"`
}

type CreateResult struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	Cwd      string `json:"cwd"`
	Repo     string `json:"repo"`
	RepoName string `json:"repo_name"`
	Branch   string `json:"branch"`
	Worktree string `json:"worktree"`
	Reused   bool   `json:"reused,omitempty"`
}

type RemoveResult struct {
	Worktree         string   `json:"worktree"`
	MainRepo         string   `json:"main_repo"`
	Branch           string   `json:"branch"`
	BranchDeleted    bool     `json:"branch_deleted"`
	StoppedTerminals []string `json:"stopped_terminals"`
}

func expandHome(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func resolvePath(p string) string {
	abs, err := filepath.Abs(expandHome(p))
	if err != nil {
		return p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func DefaultWorktreeRoot() string {
	if raw := os.Getenv("HERDR_WORKTREE_ROOT"); raw != "" {
		return resolvePath(raw)
	}
	h, _ := os.UserHomeDir()
	return resolvePath(filepath.Join(h, ".herdr", "worktrees"))
}

func WorkspaceRoots() []string {
	if raw := os.Getenv("REX_HERDR_WORKSPACE_ROOT"); raw != "" {
		parts := filepath.SplitList(raw)
		roots := make([]string, 0, len(parts))
		for _, p := range parts {
			if p != "" {
				roots = append(roots, resolvePath(p))
			}
		}
		if len(roots) > 0 {
			return roots
		}
	}
	h, _ := os.UserHomeDir()
	return []string{resolvePath(filepath.Join(h, "workspace"))}
}

func PathIsWithin(path, parent string) bool {
	p := resolvePath(path)
	base := resolvePath(parent)
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func runGit(repo string, args ...string) (string, string, error) {
	fullArgs := append([]string{"-C", repo}, args...)
	cmd := exec.Command("git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func MainRepoFromWorktree(wtPath string) string {
	out, _, err := runGit(wtPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	commonDir := resolvePath(strings.TrimSpace(out))
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir)
	}
	return commonDir
}

func NormalizeCwdArg(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if strings.HasPrefix(text, "file://") {
		u, err := url.Parse(text)
		if err != nil {
			return ""
		}
		unescaped, err := url.PathUnescape(u.Path)
		if err != nil {
			text = u.Path
		} else {
			text = unescaped
		}
	}
	expanded := expandHome(text)
	info, err := os.Stat(expanded)
	if err != nil || !info.IsDir() {
		return ""
	}
	return resolvePath(expanded)
}

func ResolveSourceCwd(fromPIDs []int, fromCwds []string) string {
	candidatePIDs := make([]int, 0, len(fromPIDs)*2)
	seen := make(map[int]bool)
	for _, pid := range fromPIDs {
		if pid <= 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		candidatePIDs = append(candidatePIDs, pid)
		for _, child := range proc.ReadChildPIDs(pid) {
			if child > 0 && !seen[child] {
				seen[child] = true
				candidatePIDs = append(candidatePIDs, child)
			}
		}
	}

	for _, pid := range candidatePIDs {
		target := proc.ExtractHCAttachTarget(proc.ReadCmdline(pid))
		if target != "" {
			if hcCwd := herdr.LookupTerminalCwd(target); hcCwd != "" {
				return hcCwd
			}
		}
	}

	for _, raw := range fromCwds {
		if p := NormalizeCwdArg(raw); p != "" {
			return p
		}
	}

	for _, pid := range fromPIDs {
		if p := proc.ReadCwd(pid); p != "" {
			return p
		}
	}

	if len(fromPIDs) == 0 && len(fromCwds) == 0 {
		if cwd, err := os.Getwd(); err == nil {
			return resolvePath(cwd)
		}
	}
	return ""
}

func DefaultBaseRef(repoPath string) string {
	// 1. Prefer origin/HEAD symbolic ref (remote's default branch)
	if out, _, err := runGit(repoPath, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(out); ref != "" {
			return ref
		}
	}
	// 2. Any other remote's HEAD symbolic ref
	if out, _, err := runGit(repoPath, "for-each-ref", "--format=%(symref:short)", "refs/remotes/*/HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if ref := strings.TrimSpace(line); ref != "" {
				return ref
			}
		}
	}
	// 3. Common remote default branch names
	for _, candidate := range []string{"origin/main", "origin/master"} {
		if _, _, err := runGit(repoPath, "rev-parse", "--verify", "--quiet", "refs/remotes/"+candidate); err == nil {
			return candidate
		}
	}
	// 4. Current local branch or HEAD
	if out, _, err := runGit(repoPath, "branch", "--show-current"); err == nil {
		if br := strings.TrimSpace(out); br != "" {
			return br
		}
	}
	return "HEAD"
}

func ListBaseRefs(repoPath string) (string, []string) {
	defaultBase := DefaultBaseRef(repoPath)
	refs := make([]string, 0, 16)
	seen := make(map[string]bool)
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" || strings.HasSuffix(ref, "/HEAD") || seen[ref] {
			return
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	add(defaultBase)
	if out, _, err := runGit(repoPath, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads", "refs/remotes"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			add(line)
		}
	}
	return defaultBase, refs
}

func fetchRepo(repo string) error {
	cmd := exec.Command("git", "-C", repo, "fetch", "--all", "--no-prune", "--no-prune-tags")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git fetch failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func ResolveRepoInfo(sourceDir string, fetch bool) (RepoInfo, error) {
	topOut, _, err := runGit(sourceDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return RepoInfo{}, fmt.Errorf("current tab is not in a git repository: %s", sourceDir)
	}
	toplevel := resolvePath(strings.TrimSpace(topOut))
	mainRepo := MainRepoFromWorktree(toplevel)
	if mainRepo == "" {
		mainRepo = toplevel
	}
	if fetch {
		if err := fetchRepo(mainRepo); err != nil {
			return RepoInfo{}, err
		}
	}
	branchOut, _, branchErr := runGit(mainRepo, "branch", "--show-current")
	branch := ""
	if branchErr == nil {
		branch = strings.TrimSpace(branchOut)
	}
	defaultBase, bases := ListBaseRefs(mainRepo)
	return RepoInfo{
		Name:         filepath.Base(mainRepo),
		Path:         mainRepo,
		Branch:       branch,
		DefaultBase:  defaultBase,
		Bases:        bases,
		SourceCwd:    resolvePath(sourceDir),
		FromWorktree: toplevel != mainRepo,
	}, nil
}

func ResolveRepoPath(repoArg string) (string, error) {
	candidate := expandHome(repoArg)
	if !filepath.IsAbs(candidate) {
		for _, root := range WorkspaceRoots() {
			joined := filepath.Join(root, repoArg)
			if info, err := os.Stat(joined); err == nil && info.IsDir() {
				candidate = joined
				break
			}
		}
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("repository not found: %s", repoArg)
	}
	topOut, _, err := runGit(candidate, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git repository: %s", candidate)
	}
	toplevel := resolvePath(strings.TrimSpace(topOut))
	if mainRepo := MainRepoFromWorktree(toplevel); mainRepo != "" {
		return mainRepo, nil
	}
	return toplevel, nil
}

func DiscoverRepos() []RepoInfo {
	var repos []RepoInfo
	seen := make(map[string]bool)
	for _, root := range WorkspaceRoots() {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool {
			return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
		})
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			full := filepath.Join(root, entry.Name())
			if _, err := os.Stat(filepath.Join(full, ".git")); err != nil {
				continue
			}
			topOut, _, err := runGit(full, "rev-parse", "--show-toplevel")
			if err != nil {
				continue
			}
			repoPath := resolvePath(strings.TrimSpace(topOut))
			if seen[repoPath] {
				continue
			}
			seen[repoPath] = true
			branchOut, _, branchErr := runGit(repoPath, "branch", "--show-current")
			branch := ""
			if branchErr == nil {
				branch = strings.TrimSpace(branchOut)
			}
			repos = append(repos, RepoInfo{
				Name:   filepath.Base(repoPath),
				Path:   repoPath,
				Branch: branch,
			})
		}
	}
	return repos
}

func buildWorktreeEntry(wtResolved string, terms []herdr.Terminal) (Entry, error) {
	wtRoot := DefaultWorktreeRoot()
	if wtResolved == wtRoot || !PathIsWithin(wtResolved, wtRoot) {
		return Entry{}, fmt.Errorf("current tab is not in a herdr worktree (under %s): %s", wtRoot, wtResolved)
	}
	if _, err := os.Stat(filepath.Join(wtResolved, ".git")); err != nil {
		return Entry{}, fmt.Errorf("not a git worktree: %s", wtResolved)
	}
	mainRepo := MainRepoFromWorktree(wtResolved)
	if mainRepo == "" || mainRepo == wtResolved {
		return Entry{}, fmt.Errorf("current tab is in the main repository, not a worktree: %s", wtResolved)
	}
	rel, err := filepath.Rel(wtRoot, wtResolved)
	if err != nil {
		return Entry{}, err
	}
	relSlash := filepath.ToSlash(rel)
	parts := strings.Split(relSlash, "/")
	repoName := filepath.Base(mainRepo)
	wtName := filepath.Base(wtResolved)
	if len(parts) >= 2 {
		repoName = parts[0]
		wtName = parts[len(parts)-1]
	}

	branchOut, _, branchErr := runGit(wtResolved, "branch", "--show-current")
	branch := ""
	if branchErr == nil {
		branch = strings.TrimSpace(branchOut)
	}
	statusOut, _, statusErr := runGit(wtResolved, "status", "--porcelain")
	dirty := statusErr == nil && strings.TrimSpace(statusOut) != ""

	matched := make([]TerminalRef, 0)
	for _, t := range terms {
		if t.Cwd == "" {
			continue
		}
		if PathIsWithin(t.Cwd, wtResolved) {
			st := ""
			if eff := t.EffectiveStatus(); eff != nil {
				st = eff.State
			}
			matched = append(matched, TerminalRef{
				Address: t.Address,
				Name:    t.DisplayName(),
				Status:  st,
			})
		}
	}

	return Entry{
		ID:        repoName + "/" + wtName,
		RepoName:  repoName,
		Name:      wtName,
		Worktree:  wtResolved,
		MainRepo:  mainRepo,
		Branch:    branch,
		Dirty:     dirty,
		Terminals: matched,
	}, nil
}

func ResolveWorktreeEntry(sourceDir string) (Entry, error) {
	topOut, _, err := runGit(sourceDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return Entry{}, fmt.Errorf("current tab is not in a git worktree: %s", sourceDir)
	}
	wtResolved := resolvePath(strings.TrimSpace(topOut))
	terms, _ := herdr.ListTerminals()
	return buildWorktreeEntry(wtResolved, terms)
}

func ListWorktrees() []Entry {
	wtRoot := DefaultWorktreeRoot()
	repoDirs, err := os.ReadDir(wtRoot)
	if err != nil {
		return []Entry{}
	}
	sort.Slice(repoDirs, func(i, j int) bool {
		return strings.ToLower(repoDirs[i].Name()) < strings.ToLower(repoDirs[j].Name())
	})

	terms, _ := herdr.ListTerminals()
	results := make([]Entry, 0)

	for _, repoDir := range repoDirs {
		if !repoDir.IsDir() || strings.HasPrefix(repoDir.Name(), ".") {
			continue
		}
		repoBase := filepath.Join(wtRoot, repoDir.Name())
		wtDirs, err := os.ReadDir(repoBase)
		if err != nil {
			continue
		}
		sort.Slice(wtDirs, func(i, j int) bool {
			return strings.ToLower(wtDirs[i].Name()) < strings.ToLower(wtDirs[j].Name())
		})
		for _, wtDir := range wtDirs {
			if !wtDir.IsDir() || strings.HasPrefix(wtDir.Name(), ".") {
				continue
			}
			wtResolved := resolvePath(filepath.Join(repoBase, wtDir.Name()))
			entry, err := buildWorktreeEntry(wtResolved, terms)
			if err != nil {
				continue
			}
			results = append(results, entry)
		}
	}
	return results
}

func SanitizeHCName(value string) string {
	cleaned := strings.Trim(hcNameRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(value)), "-"), "-._")
	if cleaned == "" || !isASCIIAlnum(cleaned[0]) {
		if cleaned != "" {
			cleaned = "wt-" + cleaned
		} else {
			cleaned = "wt"
		}
	}
	if hcIDLikeRe.MatchString(cleaned) {
		cleaned = "wt-" + cleaned
	}
	if len(cleaned) > 32 {
		cleaned = cleaned[:32]
	}
	cleaned = strings.TrimRight(cleaned, "-._")
	if cleaned == "" || hcIDLikeRe.MatchString(cleaned) {
		return "wt"
	}
	return cleaned
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func pickCommandInteractive() ([]string, bool) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	lines := []string{fmt.Sprintf("shell\tShell (%s)", shell)}

	if raw := strings.TrimSpace(os.Getenv("REX_HERDR_COMMANDS")); raw != "" {
		for _, item := range strings.Split(raw, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if idx := strings.IndexByte(item, ':'); idx > 0 {
				lines = append(lines, item[:idx]+"\t"+strings.TrimSpace(item[idx+1:]))
			} else {
				lines = append(lines, item+"\t"+item)
			}
		}
	} else {
		defaults := [][2]string{
			{"pi", "Pi coding agent"},
			{"codex", "Codex CLI"},
			{"claude", "Claude Code"},
			{"agy", "Antigravity CLI"},
		}
		for _, pair := range defaults {
			if _, err := exec.LookPath(pair[0]); err == nil {
				lines = append(lines, pair[0]+"\t"+pair[1])
			}
		}
	}
	lines = append(lines, "custom\tCustom command...")

	chosen, ok := herdr.FzfPick(lines, "command> ", "CMD\tDESCRIPTION")
	if !ok {
		return nil, false
	}
	if chosen == "shell" {
		return []string{shell}, true
	}
	if chosen == "custom" {
		fmt.Print("Command to run (blank for shell): ")
		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() {
			return nil, false
		}
		fields := strings.Fields(strings.TrimSpace(scanner.Text()))
		if len(fields) == 0 {
			return []string{shell}, true
		}
		return fields, true
	}
	return []string{chosen}, true
}

type CreateOptions struct {
	SkipFetch bool
	Repo      string
	Branch    string
	Name      string
	Base      string
	FromPIDs  []int
	FromCwds  []string
	Split     string
	SessionID string
	ClientID  string
	Here      bool
	JSON      bool
	Command   []string
}

func pickBaseInteractive(repoPath string) (string, bool) {
	defaultBase, refs := ListBaseRefs(repoPath)
	if len(refs) == 0 {
		return defaultBase, true
	}
	lines := make([]string, 0, len(refs))
	for _, ref := range refs {
		desc := "branch"
		if ref == defaultBase {
			desc = "default (remote)"
		} else if strings.Contains(ref, "/") {
			desc = "remote"
		}
		lines = append(lines, ref+"\t"+desc)
	}
	chosen, ok := herdr.FzfPick(lines, fmt.Sprintf("base (%s)> ", filepath.Base(repoPath)), "BASE REF\tKIND")
	if !ok {
		return "", false
	}
	return chosen, true
}

func pickWorktreeOrBranchInteractive(repoPath string) (branch string, existingWT *Entry, ok bool) {
	byID := make(map[string]Entry)
	seenBranch := make(map[string]bool)
	lines := make([]string, 0, 16)

	for _, wt := range ListWorktrees() {
		if resolvePath(wt.MainRepo) != resolvePath(repoPath) {
			continue
		}
		key := wt.Branch
		if key == "" {
			key = wt.Name
		}
		byID[key] = wt
		seenBranch[key] = true

		state := "clean"
		if wt.Dirty {
			state = "DIRTY"
		}
		addrs := make([]string, 0, len(wt.Terminals))
		for _, t := range wt.Terminals {
			addrs = append(addrs, t.Address)
		}
		termsS := strings.Join(addrs, ",")
		if termsS == "" {
			termsS = "no live term"
		}
		lines = append(lines, fmt.Sprintf("%s\t[worktree] %s (%s)", key, state, termsS))
	}

	if out, _, err := runGit(repoPath, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			br := strings.TrimSpace(line)
			if br == "" || seenBranch[br] {
				continue
			}
			seenBranch[br] = true
			lines = append(lines, fmt.Sprintf("%s\t[branch]", br))
		}
	}

	chosen, isNew, picked := herdr.FzfPickNewOrExisting(
		lines,
		fmt.Sprintf("worktree (%s)> ", filepath.Base(repoPath)),
		"Type name + Enter: new branch | Down + Enter: open existing | Esc: cancel",
	)
	if !picked {
		return "", nil, false
	}
	if isNew {
		if chosen == "" {
			fmt.Printf("New branch name (%s): ", filepath.Base(repoPath))
			scanner := bufio.NewScanner(os.Stdin)
			if !scanner.Scan() {
				return "", nil, false
			}
			chosen = strings.TrimSpace(scanner.Text())
			if chosen == "" {
				return "", nil, false
			}
		}
		return chosen, nil, true
	}
	if wt, exists := byID[chosen]; exists {
		return chosen, &wt, true
	}
	return chosen, nil, true
}

func Create(opts CreateOptions) int {
	interactive := opts.Branch == ""
	var repoPath string
	if opts.Repo == "" {
		sourceCwd := ResolveSourceCwd(opts.FromPIDs, opts.FromCwds)
		if sourceCwd == "" {
			fmt.Fprintln(os.Stderr, "failed to determine current tab working directory")
			return 1
		}
		info, err := ResolveRepoInfo(sourceCwd, false)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		repoPath = info.Path
	} else {
		var err error
		repoPath, err = ResolveRepoPath(opts.Repo)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}

	if !opts.SkipFetch {
		if err := fetchRepo(repoPath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	branch := strings.TrimSpace(opts.Branch)
	var pickedExisting *Entry
	if opts.Branch == "" {
		b, existing, ok := pickWorktreeOrBranchInteractive(repoPath)
		if !ok {
			return 0
		}
		branch = strings.TrimSpace(b)
		pickedExisting = existing
	}
	if branch == "" {
		if interactive {
			return 0
		}
		fmt.Fprintln(os.Stderr, "branch name is required")
		return 1
	}

	wtDirName := strings.ReplaceAll(branch, "/", "-")
	wtRoot := DefaultWorktreeRoot()
	wtPath := resolvePath(filepath.Join(wtRoot, filepath.Base(repoPath), wtDirName))
	if pickedExisting != nil {
		wtPath = resolvePath(pickedExisting.Worktree)
		wtDirName = pickedExisting.Name
	}
	if !PathIsWithin(wtPath, wtRoot) {
		fmt.Fprintf(os.Stderr, "refusing to create worktree outside %s: %s\n", wtRoot, wtPath)
		return 1
	}

	if pickedExisting == nil {
		if _, _, err := runGit(repoPath, "check-ref-format", "--branch", branch); err != nil {
			fmt.Fprintf(os.Stderr, "invalid branch name: %s\n", branch)
			return 1
		}
	}

	termName := opts.Name
	if termName == "" {
		termName = SanitizeHCName(filepath.Base(repoPath) + "-" + wtDirName)
	}

	reusedWorktree := false
	if info, err := os.Stat(wtPath); err == nil {
		if !info.IsDir() {
			fmt.Fprintf(os.Stderr, "worktree path already exists and is not a directory: %s\n", wtPath)
			return 1
		}
		if _, gitErr := os.Stat(filepath.Join(wtPath, ".git")); gitErr != nil {
			fmt.Fprintf(os.Stderr, "path already exists and is not a git worktree: %s\n", wtPath)
			return 1
		}
		reusedWorktree = true
		// If a live herdr-core terminal is already running inside this worktree, open/focus it directly.
		if terms, err := herdr.ListTerminals(); err == nil {
			for _, t := range terms {
				if t.Cwd == "" || t.Address == "" {
					continue
				}
				state := strings.ToLower(strings.TrimSpace(t.State))
				if state == "exited" || state == "dead" || state == "stopped" || state == "finished" {
					continue
				}
				if PathIsWithin(t.Cwd, wtPath) {
					name := t.DisplayName()
					res := CreateResult{
						Address:  t.Address,
						Name:     name,
						Cwd:      wtPath,
						Repo:     repoPath,
						RepoName: filepath.Base(repoPath),
						Branch:   branch,
						Worktree: wtPath,
						Reused:   true,
					}
					if opts.JSON {
						_ = json.NewEncoder(os.Stdout).Encode(res)
						return 0
					}
					winLabel := fmt.Sprintf("%s: %s [%s]", wtDirName, name, t.Address)
					if herdr.FocusExistingWindow(opts.SessionID, opts.ClientID, t.Address) {
						return 0
					}
					return herdr.OpenInRexOrHere(herdr.AttachCommand(t.Address), winLabel, wtPath, opts.Split, "", opts.SessionID, opts.ClientID, opts.Here)
				}
			}
		}
	}

	_, _, refErr := runGit(repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	branchExists := refErr == nil

	baseRef := strings.TrimSpace(opts.Base)
	if !reusedWorktree && !branchExists {
		if baseRef == "" && interactive && !opts.JSON {
			pickedBase, ok := pickBaseInteractive(repoPath)
			if !ok {
				return 0
			}
			baseRef = pickedBase
		}
		if baseRef == "" {
			baseRef = DefaultBaseRef(repoPath)
		}
	}

	command := opts.Command
	if len(command) == 0 && interactive && !opts.JSON {
		picked, ok := pickCommandInteractive()
		if !ok {
			return 0
		}
		command = picked
	}
	if len(command) == 0 {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		command = []string{shell}
	}

	if !reusedWorktree {
		if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "failed to create parent directory: %v\n", err)
			return 1
		}

		var addArgs []string
		if branchExists {
			addArgs = []string{"worktree", "add", wtPath, branch}
		} else {
			addArgs = []string{"worktree", "add", "--no-track", "-b", branch, wtPath}
			if baseRef != "" {
				addArgs = append(addArgs, baseRef)
			}
		}
		if _, stderr, err := runGit(repoPath, addArgs...); err != nil {
			msg := strings.TrimSpace(stderr)
			if msg == "" {
				msg = "git worktree add failed"
			}
			fmt.Fprintln(os.Stderr, msg)
			return 1
		}
	}

	hcArgs := append([]string{"--json", "run", "--bg", "--name", termName, "--cwd", wtPath}, command...)
	cmd := exec.Command("hc", hcArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if !reusedWorktree {
			_, _, _ = runGit(repoPath, "worktree", "remove", "--force", wtPath)
			if !branchExists {
				_, _, _ = runGit(repoPath, "branch", "-d", branch)
			}
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "hc run failed"
		}
		fmt.Fprintln(os.Stderr, msg)
		return 1
	}

	var created herdr.Terminal
	if err := json.Unmarshal(stdout.Bytes(), &created); err != nil || created.Address == "" {
		fmt.Fprintf(os.Stderr, "unexpected hc run output: %s\n", strings.TrimSpace(stdout.String()))
		return 1
	}
	name := created.Name
	if name == "" {
		name = termName
	}
	res := CreateResult{
		Address:  created.Address,
		Name:     name,
		Cwd:      wtPath,
		Repo:     repoPath,
		RepoName: filepath.Base(repoPath),
		Branch:   branch,
		Worktree: wtPath,
		Reused:   reusedWorktree,
	}
	if opts.JSON {
		enc := json.NewEncoder(os.Stdout)
		_ = enc.Encode(res)
		return 0
	}
	winLabel := fmt.Sprintf("%s: %s [%s]", wtDirName, termName, created.Address)
	return herdr.OpenInRexOrHere(herdr.AttachCommand(created.Address), winLabel, wtPath, opts.Split, "", opts.SessionID, opts.ClientID, opts.Here)
}

type RemoveOptions struct {
	Worktree string
	FromPIDs []int
	FromCwds []string
	Force    bool
	JSON     bool
}

func Remove(opts RemoveOptions) int {
	wtArg := opts.Worktree
	force := opts.Force
	if wtArg == "" {
		sourceCwd := ResolveSourceCwd(opts.FromPIDs, opts.FromCwds)
		if sourceCwd == "" {
			fmt.Fprintln(os.Stderr, "failed to determine current tab working directory")
			return 1
		}
		chosenWT, err := ResolveWorktreeEntry(sourceCwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		wtArg = chosenWT.Worktree
		if !opts.JSON {
			if chosenWT.Dirty && !force {
				confirm, ok := herdr.FzfPick([]string{
					"cancel\tKeep worktree (has uncommitted changes)",
					fmt.Sprintf("force\tDISCARD uncommitted changes, stop session(s) & remove %s", chosenWT.ID),
				}, fmt.Sprintf("confirm %s> ", chosenWT.ID), "ACTION\tDESCRIPTION")
				if !ok || confirm != "force" {
					return 0
				}
				force = true
			} else {
				confirm, ok := herdr.FzfPick([]string{
					fmt.Sprintf("remove\tStop session(s), remove %s & delete merged branch", chosenWT.ID),
					"cancel\tDo nothing",
				}, fmt.Sprintf("confirm %s> ", chosenWT.ID), "ACTION\tDESCRIPTION")
				if !ok || confirm != "remove" {
					return 0
				}
			}
		}
	}

	wtRoot := DefaultWorktreeRoot()
	candidate := expandHome(wtArg)
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(wtRoot, wtArg)
	}
	wtPath := resolvePath(candidate)

	if wtPath == wtRoot || !PathIsWithin(wtPath, wtRoot) {
		fmt.Fprintf(os.Stderr, "refusing to remove path outside %s: %s\n", wtRoot, wtPath)
		return 1
	}
	if info, err := os.Stat(wtPath); err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "not a git worktree: %s\n", wtPath)
		return 1
	}
	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err != nil {
		fmt.Fprintf(os.Stderr, "not a git worktree: %s\n", wtPath)
		return 1
	}

	mainRepo := MainRepoFromWorktree(wtPath)
	if mainRepo == "" {
		fmt.Fprintf(os.Stderr, "failed to resolve main repository for: %s\n", wtPath)
		return 1
	}

	statusOut, statusErr, err := runGit(wtPath, "status", "--porcelain")
	if err != nil {
		msg := strings.TrimSpace(statusErr)
		if msg == "" {
			msg = "git status failed"
		}
		fmt.Fprintln(os.Stderr, msg)
		return 1
	}
	if strings.TrimSpace(statusOut) != "" && !force {
		fmt.Fprintf(os.Stderr, "worktree has uncommitted changes (re-run with --force to discard): %s\n", wtPath)
		return 1
	}

	branchOut, _, branchErr := runGit(wtPath, "branch", "--show-current")
	branch := ""
	if branchErr == nil {
		branch = strings.TrimSpace(branchOut)
	}

	stopped := make([]string, 0)
	terms, _ := herdr.ListTerminals()
	for _, t := range terms {
		if t.Cwd == "" || t.Address == "" {
			continue
		}
		if PathIsWithin(t.Cwd, wtPath) {
			_ = exec.Command("hc", "kill", t.Address).Run()
			_ = exec.Command("hc", "rm", t.Address).Run()
			stopped = append(stopped, t.Address)
		}
	}

	rmArgs := []string{"worktree", "remove"}
	if force {
		rmArgs = append(rmArgs, "--force")
	}
	rmArgs = append(rmArgs, wtPath)
	if _, rmErr, err := runGit(mainRepo, rmArgs...); err != nil {
		msg := strings.TrimSpace(rmErr)
		if msg == "" {
			msg = "git worktree remove failed"
		}
		fmt.Fprintln(os.Stderr, msg)
		return 1
	}

	parentDir := filepath.Dir(wtPath)
	if parentDir != wtRoot {
		if entries, err := os.ReadDir(parentDir); err == nil && len(entries) == 0 {
			_ = os.Remove(parentDir)
		}
	}

	branchDeleted := false
	if branch != "" {
		_, _, delErr := runGit(mainRepo, "branch", "-d", branch)
		branchDeleted = delErr == nil
	}

	res := RemoveResult{
		Worktree:         wtPath,
		MainRepo:         mainRepo,
		Branch:           branch,
		BranchDeleted:    branchDeleted,
		StoppedTerminals: stopped,
	}
	if opts.JSON {
		enc := json.NewEncoder(os.Stdout)
		_ = enc.Encode(res)
		return 0
	}
	brMsg := "detached"
	if branchDeleted {
		brMsg = "deleted"
	} else if branch != "" {
		brMsg = "kept (unmerged)"
	}
	stoppedStr := strings.Join(stopped, ", ")
	if stoppedStr == "" {
		stoppedStr = "none"
	}
	brName := branch
	if brName == "" {
		brName = "-"
	}
	fmt.Printf("removed %s (stopped: %s, branch: %s [%s])\n", wtPath, stoppedStr, brName, brMsg)
	return 0
}

var ErrUnknown = errors.New("unknown error")
