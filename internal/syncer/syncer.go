package syncer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/reta-ygs/rex-herdr/internal/herdr"
	"github.com/reta-ygs/rex-herdr/internal/worktree"
)

var syncWindowAddrRe = regexp.MustCompile(`\[([a-z0-9]+)\]$`)

type Location struct {
	SessionGroup string
	WorktreeName string
}

type Summary struct {
	OK                bool     `json:"ok"`
	CreatedSessions   int      `json:"created_sessions"`
	CreatedWindows    int      `json:"created_windows"`
	RelabeledWindows  int      `json:"relabeled_windows"`
	ClosedWindows     int      `json:"closed_windows"`
	DestroyedSessions int      `json:"destroyed_sessions"`
	Errors            []string `json:"errors"`
}

func SanitizeRexLabel(value, fallback string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= ' ' && r != 0x7f {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	if cleaned == "" {
		cleaned = fallback
	}
	if len(cleaned) > 128 {
		cleaned = cleaned[:128]
	}
	return cleaned
}

func ClassifyTerminalLocation(term herdr.Terminal, gitCache map[string]Location) Location {
	rawCwd := strings.TrimSpace(term.Cwd)
	if rawCwd == "" {
		return Location{SessionGroup: "herdr"}
	}
	if cached, ok := gitCache[rawCwd]; ok {
		return cached
	}

	resolved := rawCwd
	if abs, err := filepath.Abs(rawCwd); err == nil {
		resolved = abs
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			resolved = real
		}
	}

	wtRoot := worktree.DefaultWorktreeRoot()
	var wtRelParts []string
	if rel, err := filepath.Rel(wtRoot, resolved); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		wtRelParts = strings.Split(rel, string(filepath.Separator))
	}

	var repoLabel, wtName string
	if info, err := os.Stat(resolved); err == nil && info.IsDir() {
		mainRepo := worktree.MainRepoFromWorktree(resolved)
		var topPath string
		cmd := exec.Command("git", "-C", resolved, "rev-parse", "--show-toplevel")
		if out, err := cmd.Output(); err == nil {
			s := strings.TrimSpace(string(out))
			if s != "" {
				if real, err := filepath.EvalSymlinks(s); err == nil {
					topPath = real
				} else {
					topPath = s
				}
			}
		}

		if mainRepo != "" {
			repoLabel = filepath.Base(mainRepo)
			if topPath != "" && topPath != mainRepo {
				wtName = filepath.Base(topPath)
			}
		} else if topPath != "" {
			repoLabel = filepath.Base(topPath)
		}
	}

	if len(wtRelParts) >= 2 {
		if repoLabel == "" {
			repoLabel = wtRelParts[0]
		}
		if wtName == "" {
			wtName = wtRelParts[1]
		}
	} else if len(wtRelParts) == 1 {
		if repoLabel == "" {
			repoLabel = wtRelParts[0]
		}
	}

	if repoLabel == "" {
		base := filepath.Base(resolved)
		if base == "" || base == "." || base == string(filepath.Separator) {
			base = "herdr"
		}
		repoLabel = base
	}

	loc := Location{
		SessionGroup: SanitizeRexLabel(repoLabel, "herdr"),
	}
	if wtName != "" {
		loc.WorktreeName = SanitizeRexLabel(wtName, "")
	}
	gitCache[rawCwd] = loc
	return loc
}

func SyncWindowLabel(term herdr.Terminal, worktreeName string) string {
	addr := strings.TrimSpace(term.Address)
	base := strings.TrimSpace(term.Name)
	if base == "" {
		base = strings.TrimSpace(term.Agent)
	}
	if base == "" {
		base = term.DisplayName()
	}
	if worktreeName != "" {
		prefix := worktreeName + ": "
		if !strings.HasPrefix(base, prefix) {
			base = prefix + base
		}
	}
	suffix := ""
	if addr != "" {
		suffix = " [" + addr + "]"
	}
	maxBase := 128 - len(suffix)
	if maxBase < 1 {
		maxBase = 1
	}
	if len(base) > maxBase {
		base = base[:maxBase]
	}
	fallback := addr
	if fallback == "" {
		fallback = "herdr"
	}
	return SanitizeRexLabel(base+suffix, fallback)
}

func rexBin() string {
	if v := os.Getenv("REX_BIN"); v != "" {
		return v
	}
	if p, err := exec.LookPath("rex"); err == nil {
		return p
	}
	return "rex"
}

func rexAPICall(method string, payload any) (map[string]any, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, rexBin(), "--autostart=false", "--timeout", "5s", "api", "call", method, string(body))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s", msg)
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return map[string]any{}, nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return nil, fmt.Errorf("invalid JSON from rex api %s: %w", method, err)
	}
	if m, ok := parsed.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{"value": parsed}, nil
}

func rexKillSession(sessionID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, rexBin(), "--autostart=false", "--timeout", "5s", "kill", sessionID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func listLiveTerminals() ([]herdr.Terminal, error) {
	terms, err := herdr.ListTerminals()
	if err != nil {
		return nil, err
	}
	live := make([]herdr.Terminal, 0, len(terms))
	for _, t := range terms {
		if strings.TrimSpace(t.Address) == "" {
			continue
		}
		state := strings.ToLower(strings.TrimSpace(t.State))
		if state == "exited" || state == "dead" || state == "stopped" || state == "finished" {
			continue
		}
		live = append(live, t)
	}
	return live, nil
}

func buildAttachWindowLayout(term herdr.Terminal, label string) map[string]any {
	addr := strings.TrimSpace(term.Address)
	var command []string
	if attachBin, err := exec.LookPath("hc-rex-attach"); err == nil {
		command = []string{attachBin, addr}
	} else {
		command = []string{"hc", "attach", addr}
	}
	options := map[string]any{"command": command}
	cwd := strings.TrimSpace(term.Cwd)
	if cwd != "" {
		if info, err := os.Stat(cwd); err == nil && info.IsDir() {
			options["cwd"] = cwd
		}
	}
	return map[string]any{
		"block": map[string]any{
			"flavor":  "com.superlogical.terminal.shell",
			"label":   label,
			"options": options,
		},
	}
}

type existingWindow struct {
	SessionID string
	WindowID  string
	Label     string
}

type pendingItem struct {
	WorktreeName string
	Terminal     herdr.Terminal
	Label        string
}

type windowRef struct {
	SessionID string
	WindowID  string
}

func Reconcile(dismissed, syncedOnce map[string]bool, gitCache map[string]Location, respectDismissed bool) Summary {
	summary := Summary{Errors: []string{}}

	liveTerms, err := listLiveTerminals()
	if err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("hc: %v", err))
		return summary
	}

	sessRes, err := rexAPICall("session.list", map[string]any{})
	if err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("rex: %v", err))
		return summary
	}

	sessionsByLabel := make(map[string]string)
	sessionLabelsByID := make(map[string]string)
	existingWindows := make(map[string]existingWindow)
	sessionHCWindows := make(map[string]int)
	sessionNonHCCount := make(map[string]int)

	if rawSessions, ok := sessRes["sessions"].([]any); ok {
		for _, item := range rawSessions {
			sm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			sid, _ := sm["session_id"].(string)
			slabel, _ := sm["label"].(string)
			if sid == "" {
				continue
			}
			sessionLabelsByID[sid] = slabel
			if slabel != "" {
				if _, exists := sessionsByLabel[slabel]; !exists {
					sessionsByLabel[slabel] = sid
				}
			}
			view, verr := rexAPICall("session.view", map[string]any{"session_id": sid})
			if verr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("session.view(%s): %v", sid, verr))
				continue
			}
			hcCount := 0
			nonHC := 0
			if rawWins, ok := view["windows"].([]any); ok {
				for _, wItem := range rawWins {
					wm, ok := wItem.(map[string]any)
					if !ok {
						continue
					}
					wid, _ := wm["window_id"].(string)
					wlabel, _ := wm["label"].(string)
					addr := ""
					if m := syncWindowAddrRe.FindStringSubmatch(wlabel); len(m) == 2 {
						addr = m[1]
					} else if rawLayers, ok := wm["layers"].([]any); ok {
						for _, lItem := range rawLayers {
							lm, ok := lItem.(map[string]any)
							if !ok {
								continue
							}
							if rawBlocks, ok := lm["blocks"].([]any); ok {
								for _, bItem := range rawBlocks {
									bm, ok := bItem.(map[string]any)
									if !ok {
										continue
									}
									blabel, _ := bm["label"].(string)
									if m := syncWindowAddrRe.FindStringSubmatch(blabel); len(m) == 2 {
										addr = m[1]
										break
									}
								}
							}
							if addr != "" {
								break
							}
						}
					}
					if addr != "" && wid != "" {
						existingWindows[addr] = existingWindow{SessionID: sid, WindowID: wid, Label: wlabel}
						hcCount++
					} else {
						nonHC++
					}
				}
			}
			sessionHCWindows[sid] = hcCount
			sessionNonHCCount[sid] = nonHC
		}
	}

	liveByAddr := make(map[string]herdr.Terminal, len(liveTerms))
	addrs := make([]string, 0, len(liveTerms))
	for _, t := range liveTerms {
		addr := strings.TrimSpace(t.Address)
		liveByAddr[addr] = t
		addrs = append(addrs, addr)
	}
	sort.Strings(addrs)

	for addr := range syncedOnce {
		if _, ok := liveByAddr[addr]; !ok {
			delete(syncedOnce, addr)
			delete(dismissed, addr)
		}
	}

	if respectDismissed {
		for addr := range syncedOnce {
			if _, isLive := liveByAddr[addr]; isLive {
				if _, hasWin := existingWindows[addr]; !hasWin {
					dismissed[addr] = true
				}
			}
		}
	}

	pendingByGroup := make(map[string][]pendingItem)
	var windowsToClose []windowRef

	for _, addr := range addrs {
		term := liveByAddr[addr]
		loc := ClassifyTerminalLocation(term, gitCache)
		desiredLabel := SyncWindowLabel(term, loc.WorktreeName)
		if ex, ok := existingWindows[addr]; ok {
			syncedOnce[addr] = true
			currentGroup := sessionLabelsByID[ex.SessionID]
			if currentGroup != loc.SessionGroup {
				windowsToClose = append(windowsToClose, windowRef{SessionID: ex.SessionID, WindowID: ex.WindowID})
				pendingByGroup[loc.SessionGroup] = append(pendingByGroup[loc.SessionGroup], pendingItem{
					WorktreeName: loc.WorktreeName,
					Terminal:     term,
					Label:        desiredLabel,
				})
			} else if ex.Label != desiredLabel {
				if _, lerr := rexAPICall("session.set_window_label", map[string]any{
					"session_id": ex.SessionID,
					"window_id":  ex.WindowID,
					"label":      desiredLabel,
				}); lerr != nil {
					summary.Errors = append(summary.Errors, fmt.Sprintf("set_window_label(%s): %v", ex.WindowID, lerr))
				} else {
					summary.RelabeledWindows++
				}
			}
			continue
		}
		if respectDismissed && dismissed[addr] {
			continue
		}
		pendingByGroup[loc.SessionGroup] = append(pendingByGroup[loc.SessionGroup], pendingItem{
			WorktreeName: loc.WorktreeName,
			Terminal:     term,
			Label:        desiredLabel,
		})
	}

	groups := make([]string, 0, len(pendingByGroup))
	for g := range pendingByGroup {
		groups = append(groups, g)
	}
	sort.Strings(groups)

	for _, group := range groups {
		items := pendingByGroup[group]
		sort.Slice(items, func(i, j int) bool {
			wi, wj := items[i].WorktreeName != "", items[j].WorktreeName != ""
			if wi != wj {
				return !wi
			}
			if items[i].WorktreeName != items[j].WorktreeName {
				return items[i].WorktreeName < items[j].WorktreeName
			}
			return items[i].Label < items[j].Label
		})

		sid, hasSession := sessionsByLabel[group]
		if !hasSession {
			initialWindows := make([]map[string]any, 0, len(items))
			for _, it := range items {
				initialWindows = append(initialWindows, map[string]any{
					"window_label": it.Label,
					"layout":       buildAttachWindowLayout(it.Terminal, it.Label),
				})
			}
			created, cerr := rexAPICall("session.create", map[string]any{
				"label":           group,
				"initial_windows": initialWindows,
			})
			if cerr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("session.create(%s): %v", group, cerr))
				continue
			}
			if newSID, _ := created["session_id"].(string); newSID != "" {
				sessionsByLabel[group] = newSID
				sessionLabelsByID[newSID] = group
			}
			summary.CreatedSessions++
			summary.CreatedWindows += len(items)
			for _, it := range items {
				syncedOnce[strings.TrimSpace(it.Terminal.Address)] = true
			}
		} else {
			for _, it := range items {
				if _, werr := rexAPICall("session.new_window", map[string]any{
					"session_id":   sid,
					"window_label": it.Label,
					"focus":        false,
					"layout":       buildAttachWindowLayout(it.Terminal, it.Label),
				}); werr != nil {
					summary.Errors = append(summary.Errors, fmt.Sprintf("session.new_window(%s): %v", group, werr))
					continue
				}
				summary.CreatedWindows++
				syncedOnce[strings.TrimSpace(it.Terminal.Address)] = true
			}
		}
	}

	for addr, ex := range existingWindows {
		if _, isLive := liveByAddr[addr]; !isLive {
			windowsToClose = append(windowsToClose, windowRef{SessionID: ex.SessionID, WindowID: ex.WindowID})
		}
	}

	closedBySession := make(map[string]int)
	for _, ref := range windowsToClose {
		if _, cerr := rexAPICall("session.close_window", map[string]any{
			"session_id": ref.SessionID,
			"window_id":  ref.WindowID,
		}); cerr != nil {
			summary.Errors = append(summary.Errors, fmt.Sprintf("session.close_window(%s): %v", ref.WindowID, cerr))
			continue
		}
		summary.ClosedWindows++
		closedBySession[ref.SessionID]++
	}

	for sid, closedN := range closedBySession {
		hadHC := sessionHCWindows[sid]
		hasNonHC := sessionNonHCCount[sid] > 0
		if hadHC > 0 && closedN >= hadHC && !hasNonHC {
			if kerr := rexKillSession(sid); kerr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("rex kill(%s): %v", sid, kerr))
			} else {
				summary.DestroyedSessions++
			}
		}
	}

	summary.OK = len(summary.Errors) == 0
	return summary
}

func watchHCEvents(ctx context.Context, trigger chan<- struct{}) {
	notify := func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}

	for {
		if ctx.Err() != nil {
			return
		}
		cmd := exec.CommandContext(ctx, "hc", "events", "--json")
		stdout, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}

		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var env struct {
				Terminals json.RawMessage `json:"terminals"`
				Params    *struct {
					Type string `json:"type"`
				} `json:"params"`
			}
			if err := json.Unmarshal([]byte(line), &env); err != nil {
				continue
			}
			if len(env.Terminals) > 0 {
				notify()
				continue
			}
			if env.Params == nil {
				continue
			}
			switch env.Params.Type {
			case "created", "finished", "removed", "restarted", "lost", "labels":
				notify()
			}
		}
		_ = cmd.Wait()
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func Run(once bool, intervalSec float64, asJSON bool) int {
	dismissed := make(map[string]bool)
	syncedOnce := make(map[string]bool)
	gitCache := make(map[string]Location)

	if once {
		res := Reconcile(dismissed, syncedOnce, gitCache, false)
		if asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(res)
		} else {
			for _, e := range res.Errors {
				fmt.Fprintf(os.Stderr, "hc-rex-sync: %s\n", e)
			}
		}
		if res.OK {
			return 0
		}
		return 1
	}

	if intervalSec < 1.0 {
		intervalSec = 1.0
	}
	sweepInterval := time.Duration(intervalSec * float64(time.Second))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	trigger := make(chan struct{}, 1)
	go watchHCEvents(ctx, trigger)

	lastErrKey := ""
	doReconcile := func() {
		res := Reconcile(dismissed, syncedOnce, gitCache, true)
		errKey := strings.Join(res.Errors, "|")
		if errKey != "" && errKey != lastErrKey {
			for _, e := range res.Errors {
				fmt.Fprintf(os.Stderr, "hc-rex-sync: %s\n", e)
			}
		}
		lastErrKey = errKey
	}

	doReconcile()
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return 0
		case <-trigger:
			// Brief debounce to coalesce bursts of events (e.g. created + foreground).
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return 0
			case <-timer.C:
			}
			// Drain any queued trigger from during the debounce window.
			select {
			case <-trigger:
			default:
			}
			doReconcile()
			ticker.Reset(sweepInterval)
		case <-ticker.C:
			doReconcile()
		}
	}
}
