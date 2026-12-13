package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	rexherdr "github.com/reta-ygs/rex-herdr"
	"github.com/reta-ygs/rex-herdr/internal/herdr"
	"github.com/reta-ygs/rex-herdr/internal/syncer"
	"github.com/reta-ygs/rex-herdr/internal/worktree"
)

var version = "dev"

type intSliceFlag []int

func (f *intSliceFlag) String() string { return fmt.Sprint([]int(*f)) }
func (f *intSliceFlag) Set(s string) error {
	v, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	*f = append(*f, v)
	return nil
}

type strSliceFlag []string

func (f *strSliceFlag) String() string { return strings.Join(*f, ",") }
func (f *strSliceFlag) Set(s string) error {
	*f = append(*f, s)
	return nil
}

func validateSplit(split string) error {
	switch split {
	case "", "right", "left", "above", "below":
		return nil
	default:
		return fmt.Errorf("invalid --split value %q (must be right, left, above, or below)", split)
	}
}

// splitAtDoubleDash splits argv into args before "--" and trailing command args after "--".
func splitAtDoubleDash(argv []string) ([]string, []string) {
	for i, a := range argv {
		if a == "--" {
			return argv[:i], argv[i+1:]
		}
	}
	return argv, nil
}

func cmdAttach(argv []string) int {
	fs := flag.NewFlagSet("hc-rex-attach", flag.ContinueOnError)
	observe := fs.Bool("observe", false, "Watch only: never type or resize")
	historyStr := fs.String("history", "", "Scrollback lines to show first")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: hc-rex-attach [--observe] [--history N] <terminal>\n")
		fs.PrintDefaults()
	}

	// Allow flags both before and after the positional terminal argument.
	var reordered, positional []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			positional = append(positional, argv[i+1:]...)
			break
		}
		if a == "--history" && i+1 < len(argv) {
			reordered = append(reordered, a, argv[i+1])
			i++
		} else if strings.HasPrefix(a, "-") {
			reordered = append(reordered, a)
		} else {
			positional = append(positional, a)
		}
	}
	if err := fs.Parse(reordered); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	positional = append(positional, fs.Args()...)
	if len(positional) != 1 {
		fs.Usage()
		return 2
	}
	var history *int
	if *historyStr != "" {
		v, err := strconv.Atoi(*historyStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid --history value: %s\n", *historyStr)
			return 2
		}
		history = &v
	}
	return herdr.Attach(positional[0], *observe, history)
}

func cmdWatch(argv []string) int {
	fs := flag.NewFlagSet("hc-rex-watch", flag.ContinueOnError)
	noScreen := fs.Bool("no-screen", false, "Emit OSC 7501 sequences only without drawing the dashboard")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	return herdr.Watch(*noScreen)
}

func cmdSync(argv []string) int {
	fs := flag.NewFlagSet("hc-rex-sync", flag.ContinueOnError)
	once := fs.Bool("once", false, "Run a single reconciliation pass and exit")
	interval := fs.Float64("interval", 60.0, "Fallback reconciliation sweep interval in seconds")
	asJSON := fs.Bool("json", false, "Print JSON summary (primarily with --once)")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	return syncer.Run(*once, *interval, *asJSON)
}

func cmdWatchLaunch(argv []string) int {
	fs := flag.NewFlagSet("hc-rex watch", flag.ContinueOnError)
	split := fs.String("split", "", "Open in a split relative to the focused Rex block (right|left|above|below)")
	here := fs.Bool("here", false, "Run in the current terminal")
	noScreen := fs.Bool("no-screen", false, "Forward --no-screen to hc-rex-watch")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if err := validateSplit(*split); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return herdr.WatchLaunch(*split, *here, *noScreen)
}

func cmdPick(argv []string) int {
	fs := flag.NewFlagSet("hc-rex pick", flag.ContinueOnError)
	split := fs.String("split", "", "Open in a split relative to the focused Rex block (right|left|above|below)")
	block := fs.String("block", "", "Anchor Rex block ID when using --split")
	session := fs.String("session", "", "Target Rex session ID")
	here := fs.Bool("here", false, "Attach in the current terminal")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if err := validateSplit(*split); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return herdr.Pick(*split, *block, *session, *here)
}

func cmdNew(argv []string) int {
	before, after := splitAtDoubleDash(argv)
	fs := flag.NewFlagSet("hc-rex new", flag.ContinueOnError)
	name := fs.String("name", "", "Terminal name in herdr-core")
	cwd := fs.String("cwd", "", "Working directory")
	split := fs.String("split", "", "Open in a split relative to the focused Rex block (right|left|above|below)")
	session := fs.String("session", "", "Target Rex session ID")
	here := fs.Bool("here", false, "Attach in the current terminal")
	if err := fs.Parse(before); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if err := validateSplit(*split); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	command := append(fs.Args(), after...)
	return herdr.NewTerminal(*name, *cwd, *split, *session, *here, command)
}

func cmdWtRepos(argv []string) int {
	fs := flag.NewFlagSet("hc-rex wt-repos", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	repos := worktree.DiscoverRepos()
	if repos == nil {
		repos = []worktree.RepoInfo{}
	}
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"repos": repos})
		return 0
	}
	for _, r := range repos {
		branch := ""
		if r.Branch != "" {
			branch = " (" + r.Branch + ")"
		}
		fmt.Printf("%s\t%s%s\n", r.Name, r.Path, branch)
	}
	return 0
}

func cmdWtResolve(argv []string) int {
	fs := flag.NewFlagSet("hc-rex wt-resolve", flag.ContinueOnError)
	var fromPIDs intSliceFlag
	var fromCwds strSliceFlag
	fs.Var(&fromPIDs, "from-pid", "Process ID in the focused tab")
	fs.Var(&fromCwds, "from-cwd", "Working directory in the focused tab")
	fetch := fs.Bool("fetch", false, "Fetch before listing base refs")
	asWorktree := fs.Bool("worktree", false, "Resolve the managed herdr worktree of the focused tab instead of the main repo")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	sourceCwd := worktree.ResolveSourceCwd(fromPIDs, fromCwds)
	if sourceCwd == "" {
		fmt.Fprintln(os.Stderr, "failed to determine current tab working directory")
		return 1
	}
	if *asWorktree {
		entry, err := worktree.ResolveWorktreeEntry(sourceCwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(entry)
			return 0
		}
		fmt.Printf("%s\t%s\n", entry.ID, entry.Worktree)
		return 0
	}
	info, err := worktree.ResolveRepoInfo(sourceCwd, *fetch)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(info)
		return 0
	}
	branch := ""
	if info.Branch != "" {
		branch = " (" + info.Branch + ")"
	}
	fmt.Printf("%s\t%s%s\n", info.Name, info.Path, branch)
	return 0
}

func cmdWtList(argv []string) int {
	fs := flag.NewFlagSet("hc-rex wt-list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	wts := worktree.ListWorktrees()
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"worktrees": wts})
		return 0
	}
	for _, wt := range wts {
		dirtyS := "clean"
		if wt.Dirty {
			dirtyS = "dirty"
		}
		addrs := make([]string, 0, len(wt.Terminals))
		for _, t := range wt.Terminals {
			addrs = append(addrs, t.Address)
		}
		termsS := strings.Join(addrs, ",")
		if termsS == "" {
			termsS = "-"
		}
		br := wt.Branch
		if br == "" {
			br = "(detached)"
		}
		fmt.Printf("%s\t%s\t%s\t%s\t%s\n", wt.ID, br, dirtyS, termsS, wt.Worktree)
	}
	return 0
}

func cmdWtNew(argv []string) int {
	before, after := splitAtDoubleDash(argv)
	fs := flag.NewFlagSet("hc-rex wt-new", flag.ContinueOnError)
	name := fs.String("name", "", "herdr-core terminal name (default: <repo>-<branch>)")
	client := fs.String("client", "", "Rex client that should select the worktree tab")
	skipFetch := fs.Bool("no-fetch", false, "Skip git fetch when refs have already been refreshed")
	base := fs.String("base", "", "Base ref when creating a new branch")
	var fromPIDs intSliceFlag
	var fromCwds strSliceFlag
	fs.Var(&fromPIDs, "from-pid", "Process ID in the focused tab")
	fs.Var(&fromCwds, "from-cwd", "Working directory in the focused tab")
	split := fs.String("split", "", "Open in a split relative to the focused Rex block (right|left|above|below)")
	session := fs.String("session", "", "Target Rex session ID")
	here := fs.Bool("here", false, "Attach in the current terminal")
	asJSON := fs.Bool("json", false, "Create only and output JSON without attaching")
	if err := fs.Parse(before); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if err := validateSplit(*split); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	pos := fs.Args()
	var repo, branch string
	var extraCmd []string
	if len(pos) >= 1 {
		repo = pos[0]
	}
	if len(pos) >= 2 {
		branch = pos[1]
	}
	if len(pos) > 2 {
		extraCmd = pos[2:]
	}
	command := append(extraCmd, after...)
	return worktree.Create(worktree.CreateOptions{
		SkipFetch: *skipFetch,
		ClientID:  *client,
		Repo:      repo,
		Branch:    branch,
		Name:      *name,
		Base:      *base,
		FromPIDs:  fromPIDs,
		FromCwds:  fromCwds,
		Split:     *split,
		SessionID: *session,
		Here:      *here,
		JSON:      *asJSON,
		Command:   command,
	})
}

func cmdWtRm(argv []string) int {
	fs := flag.NewFlagSet("hc-rex wt-rm", flag.ContinueOnError)
	var fromPIDs intSliceFlag
	var fromCwds strSliceFlag
	fs.Var(&fromPIDs, "from-pid", "Process ID in the focused tab")
	fs.Var(&fromCwds, "from-cwd", "Working directory in the focused tab")
	force := fs.Bool("force", false, "Remove even if the worktree has uncommitted changes")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	wtArg := ""
	if fs.NArg() >= 1 {
		wtArg = fs.Arg(0)
	}
	return worktree.Remove(worktree.RemoveOptions{
		Worktree: wtArg,
		FromPIDs: fromPIDs,
		FromCwds: fromCwds,
		Force:    *force,
		JSON:     *asJSON,
	})
}

func cmdWtFilter(argv []string) int {
	if len(argv) < 1 {
		return 2
	}
	data, err := os.ReadFile(argv[0])
	if err != nil {
		return 1
	}
	query := ""
	if len(argv) >= 2 {
		query = strings.Join(argv[1:], " ")
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	filtered := herdr.FilterNewDefaultCandidates(lines, query)
	fmt.Println(strings.Join(filtered, "\n"))
	return 0
}

func cmdPrintLua() int {
	fmt.Print(rexherdr.LuaModule)
	return 0
}

func cmdInstallLua(argv []string) int {
	fs := flag.NewFlagSet("hc-rex install-lua", flag.ContinueOnError)
	target := fs.String("path", "", "Destination path (default: $XDG_CONFIG_HOME/rex/rex_herdr.lua)")
	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	dest := *target
	if dest == "" {
		cfg := os.Getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				fmt.Fprintf(os.Stderr, "failed to resolve home directory: %v\n", err)
				return 1
			}
			cfg = filepath.Join(h, ".config")
		}
		dest = filepath.Join(cfg, "rex", "rex_herdr.lua")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "failed to create directory: %v\n", err)
		return 1
	}
	if err := os.WriteFile(dest, []byte(rexherdr.LuaModule), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "failed to write %s: %v\n", dest, err)
		return 1
	}
	fmt.Printf("installed %s\n", dest)
	return 0
}

func printUsage() {
	fmt.Print(`Usage: hc-rex [subcommand] [options]

Subcommands:
  pick         Pick a live herdr-core terminal with fzf and attach via Rex
  attach       Attach to a herdr-core terminal with OSC 7501 status forwarding
  watch        Open the herdr-core OSC 7501 status watch dashboard
  sync         Mirror live herdr-core terminals into Rex sessions by repo/worktree
  new          Start a new herdr-core terminal and attach via Rex
  wt-resolve   Resolve the main git repository for the focused tab
  wt-repos     List git repositories under ~/workspace
  wt-list      List herdr worktrees and their terminals
  wt-new       Create a git worktree and start a herdr-core terminal
  wt-rm        Stop terminals, remove worktree, and delete merged branch
  print-lua    Print the embedded Rex Lua module (rex_herdr.lua)
  install-lua  Install rex_herdr.lua into ~/.config/rex/rex_herdr.lua
  version      Print version
`)
}

func main() {
	prog := filepath.Base(os.Args[0])
	argv := os.Args[1:]

	switch prog {
	case "hc-rex-attach":
		os.Exit(cmdAttach(argv))
	case "hc-rex-watch":
		os.Exit(cmdWatch(argv))
	case "hc-rex-sync":
		os.Exit(cmdSync(argv))
	}

	if len(argv) == 0 || strings.HasPrefix(argv[0], "-") {
		if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help") {
			printUsage()
			os.Exit(0)
		}
		if len(argv) > 0 && (argv[0] == "-v" || argv[0] == "--version") {
			fmt.Printf("hc-rex %s\n", version)
			os.Exit(0)
		}
		os.Exit(cmdPick(argv))
	}

	sub, rest := argv[0], argv[1:]
	switch sub {
	case "pick":
		os.Exit(cmdPick(rest))
	case "attach":
		os.Exit(cmdAttach(rest))
	case "watch":
		os.Exit(cmdWatchLaunch(rest))
	case "sync":
		os.Exit(cmdSync(rest))
	case "new":
		os.Exit(cmdNew(rest))
	case "wt-repos":
		os.Exit(cmdWtRepos(rest))
	case "wt-resolve":
		os.Exit(cmdWtResolve(rest))
	case "wt-list":
		os.Exit(cmdWtList(rest))
	case "wt-new":
		os.Exit(cmdWtNew(rest))
	case "wt-rm":
		os.Exit(cmdWtRm(rest))
	case "wt-filter":
		os.Exit(cmdWtFilter(rest))
	case "print-lua":
		os.Exit(cmdPrintLua())
	case "install-lua":
		os.Exit(cmdInstallLua(rest))
	case "version":
		fmt.Printf("hc-rex %s\n", version)
		os.Exit(0)
	case "help":
		printUsage()
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", sub)
		os.Exit(2)
	}
}
