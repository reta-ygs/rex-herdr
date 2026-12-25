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
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/reta-ygs/rex-herdr/internal/herdr"
	"github.com/reta-ygs/rex-herdr/internal/worktree"
)

var (
	syncWindowAddrRe = regexp.MustCompile(`\[([a-z0-9]+)\]$`)
	terminalLabelRe  = regexp.MustCompile(`\[(t[0-9][a-z0-9]*)\]$`)
	countSuffixRe    = regexp.MustCompile(`^[0-9]+\)$`)
)

var (
	listLiveTerminalsFn = listLiveTerminals
	terminalRecordsFn   = herdr.TerminalRecords
	rexAPICallFn        = rexAPICall
	rexKillSessionFn    = rexKillSession
)

const recheckInterval = 5 * time.Second

type Location struct {
	SessionGroup string
	WorktreeName string
}

type Summary struct {
	OK                bool     `json:"ok"`
	CreatedSessions   int      `json:"created_sessions"`
	CreatedWindows    int      `json:"created_windows"`
	CreatedSplits     int      `json:"created_splits,omitempty"`
	CreatedLayers     int      `json:"created_layers,omitempty"`
	MinimizedLayers   int      `json:"minimized_layers,omitempty"`
	RelabeledWindows  int      `json:"relabeled_windows"`
	ClosedWindows     int      `json:"closed_windows"`
	ClosedBlocks      int      `json:"closed_blocks,omitempty"`
	ClosedLayers      int      `json:"closed_layers,omitempty"`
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

// SyncWorktreeWindowLabel returns the Rex window label for a worktree/location window.
// When a single root terminal occupies the window, it matches SyncWindowLabel for
// backwards compatibility; when multiple root terminals share the window via splits,
// it shows the worktree (or repo) name with the pane count.
func SyncWorktreeWindowLabel(worktreeName, sessionGroup string, roots []herdr.Terminal) string {
	if len(roots) == 1 {
		return SyncWindowLabel(roots[0], worktreeName)
	}
	base := worktreeName
	if base == "" {
		base = sessionGroup
	}
	if base == "" {
		base = "herdr"
	}
	return SanitizeRexLabel(fmt.Sprintf("%s (%d)", base, len(roots)), base)
}

// FloatingBounds returns cascaded [x, y, w, h] window fractions for child floating layers.
func FloatingBounds(index int) [4]float64 {
	if index < 0 {
		index = 0
	}
	slot := index % 5
	x := 0.42 - 0.04*float64(slot)
	y := 0.08 + 0.08*float64(slot)
	return [4]float64{x, y, 0.54, 0.56}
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

func buildVerticalStackLayout(items []pendingItem) map[string]any {
	if len(items) == 1 {
		return buildAttachWindowLayout(items[0].Terminal, items[0].Label)
	}
	return map[string]any{
		"split": map[string]any{
			"direction": "vertical",
			"ratio":     1.0 / float64(len(items)),
			"before":    buildAttachWindowLayout(items[0].Terminal, items[0].Label),
			"after":     buildVerticalStackLayout(items[1:]),
		},
	}
}

// buildTiledLayout builds a master-stack Rex layout for one or more root terminals
// sharing a worktree window.
func buildTiledLayout(items []pendingItem) map[string]any {
	if len(items) == 0 {
		return nil
	}
	if len(items) == 1 {
		return buildAttachWindowLayout(items[0].Terminal, items[0].Label)
	}
	return map[string]any{
		"split": map[string]any{
			"direction": "horizontal",
			"ratio":     0.5,
			"before":    buildAttachWindowLayout(items[0].Terminal, items[0].Label),
			"after":     buildVerticalStackLayout(items[1:]),
		},
	}
}

type layerState struct {
	LayerID         string
	LayerState      string
	LayerBlockCount int
	IsFocused       bool
	Bounds          []float64
}

type existingBlock struct {
	layerState
	SessionID   string
	WindowID    string
	LayerKind   string
	Revision    float64
	BlockID     string
	BlockLabel  string
	WindowLabel string
}

type windowKey struct {
	SessionID string
	WindowID  string
}

type windowInfo struct {
	SessionID        string
	WindowID         string
	Label            string
	TiledBlockIDs    []string
	FloatingBlockIDs []string
	FloatingCount    int
	HCBlockCount     int
	NonHCBlockCount  int
}

type locKey struct {
	SessionGroup string
	WorktreeName string
}

type pendingItem struct {
	WorktreeName string
	Terminal     herdr.Terminal
	Label        string
}

func extractStringSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, elem := range raw {
		if s, ok := elem.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func readLayerState(window, layer map[string]any) layerState {
	focusedID, _ := window["focused_block_id"].(string)
	blocks, _ := layer["blocks"].([]any)
	state := layerState{LayerBlockCount: len(blocks)}
	state.LayerID, _ = layer["layer_id"].(string)
	state.LayerState, _ = layer["state"].(string)
	for _, item := range blocks {
		block, _ := item.(map[string]any)
		if id, _ := block["block_id"].(string); id != "" && id == focusedID {
			state.IsFocused = true
		}
	}
	bounds, _ := layer["bounds"].([]any)
	for _, item := range bounds {
		if value, ok := item.(float64); ok {
			state.Bounds = append(state.Bounds, value)
		}
	}
	return state
}

func findLayer(view map[string]any, layerID string) layerState {
	windows, _ := view["windows"].([]any)
	for _, item := range windows {
		window, _ := item.(map[string]any)
		layers, _ := window["layers"].([]any)
		for _, item := range layers {
			layer, _ := item.(map[string]any)
			if state := readLayerState(window, layer); state.LayerID == layerID {
				return state
			}
		}
	}
	return layerState{}
}

func isSyncedWindowLabel(label string, loc Location, terms []herdr.Terminal, live map[string]herdr.Terminal) bool {
	if m := terminalLabelRe.FindStringSubmatch(label); m != nil {
		_, isLive := live[m[1]]
		return !isLive || slices.ContainsFunc(terms, func(t herdr.Terminal) bool { return t.Address == m[1] })
	}
	base := loc.WorktreeName
	if base == "" {
		base = loc.SessionGroup
	}
	count, ok := strings.CutPrefix(label, base+" (")
	return ok && countSuffixRe.MatchString(count)
}

func relabelBlock(ex existingBlock, label string, summary *Summary) {
	if ex.BlockID == "" || ex.BlockLabel == label {
		return
	}
	if _, err := rexAPICallFn("session.set_block_label", map[string]any{
		"session_id": ex.SessionID,
		"block_id":   ex.BlockID,
		"label":      label,
	}); err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("set_block_label(%s): %v", ex.BlockID, err))
	}
}

func relabelWindow(win *windowInfo, label string, summary *Summary) {
	if win.Label == label {
		return
	}
	if _, err := rexAPICallFn("session.set_window_label", map[string]any{
		"session_id": win.SessionID,
		"window_id":  win.WindowID,
		"label":      label,
	}); err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("set_window_label(%s): %v", win.WindowID, err))
		return
	}
	win.Label = label
	summary.RelabeledWindows++
}

func Reconcile(dismissed, syncedOnce map[string]bool, gitCache map[string]Location, respectDismissed bool, children *Children) Summary {
	summary := Summary{Errors: []string{}}
	children.recheck = false

	liveTerms, err := listLiveTerminalsFn()
	if err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("hc: %v", err))
		return summary
	}

	var records map[string]herdr.Record
	if children.minimized() {
		records, err = terminalRecordsFn()
		if err != nil {
			summary.Errors = append(summary.Errors, fmt.Sprintf("hc: %v", err))
			return summary
		}
	}

	sessRes, err := rexAPICallFn("session.list", map[string]any{})
	if err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("rex: %v", err))
		return summary
	}

	sessionsByLabel := make(map[string]string)
	sessionLabelsByID := make(map[string]string)
	existingBlocks := make(map[string]existingBlock)
	windowsByID := make(map[windowKey]*windowInfo)
	var windowOrder []windowKey
	isViewComplete := true
	sessionHCBlocks := make(map[string]int)
	sessionNonHCBlocks := make(map[string]int)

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
			view, verr := rexAPICallFn("session.view", map[string]any{"session_id": sid})
			if verr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("session.view(%s): %v", sid, verr))
				isViewComplete = false
				continue
			}
			revision, _ := view["revision"].(float64)
			if rawWins, ok := view["windows"].([]any); ok {
				for _, wItem := range rawWins {
					wm, ok := wItem.(map[string]any)
					if !ok {
						continue
					}
					wid, _ := wm["window_id"].(string)
					wlabel, _ := wm["label"].(string)
					if wid == "" {
						continue
					}
					win := &windowInfo{
						SessionID: sid,
						WindowID:  wid,
						Label:     wlabel,
					}
					windowsByID[windowKey{SessionID: sid, WindowID: wid}] = win
					windowOrder = append(windowOrder, windowKey{SessionID: sid, WindowID: wid})

					rawLayers, _ := wm["layers"].([]any)
					foundAnyBlock := false
					for _, lItem := range rawLayers {
						lm, ok := lItem.(map[string]any)
						if !ok {
							continue
						}
						state := readLayerState(wm, lm)
						lkind, _ := lm["kind"].(string)
						if lkind == "" {
							lkind = "tiled"
						}
						if lkind == "floating" {
							win.FloatingCount++
						}
						rawBlocks, _ := lm["blocks"].([]any)
						for _, bItem := range rawBlocks {
							bm, ok := bItem.(map[string]any)
							if !ok {
								continue
							}
							foundAnyBlock = true
							bid, _ := bm["block_id"].(string)
							blabel, _ := bm["label"].(string)
							if lkind != "floating" && bid != "" {
								win.TiledBlockIDs = append(win.TiledBlockIDs, bid)
							} else if state.LayerState != "minimized" && bid != "" {
								win.FloatingBlockIDs = append(win.FloatingBlockIDs, bid)
							}
							addr := ""
							if m := syncWindowAddrRe.FindStringSubmatch(blabel); len(m) == 2 {
								addr = m[1]
							} else if lkind != "floating" && len(rawLayers) == 1 && state.LayerBlockCount == 1 {
								if m := syncWindowAddrRe.FindStringSubmatch(wlabel); len(m) == 2 {
									addr = m[1]
								}
							}
							if addr != "" {
								existingBlocks[addr] = existingBlock{
									layerState:  state,
									SessionID:   sid,
									WindowID:    wid,
									LayerKind:   lkind,
									Revision:    revision,
									BlockID:     bid,
									BlockLabel:  blabel,
									WindowLabel: wlabel,
								}
								win.HCBlockCount++
								sessionHCBlocks[sid]++
							} else {
								win.NonHCBlockCount++
								sessionNonHCBlocks[sid]++
							}
						}
					}
					// Legacy fallback when session.view omits layers/blocks.
					if !foundAnyBlock {
						if m := syncWindowAddrRe.FindStringSubmatch(wlabel); len(m) == 2 {
							addr := m[1]
							existingBlocks[addr] = existingBlock{
								SessionID:   sid,
								WindowID:    wid,
								LayerKind:   "tiled",
								WindowLabel: wlabel,
							}
							win.HCBlockCount++
							sessionHCBlocks[sid]++
						} else {
							win.NonHCBlockCount++
							sessionNonHCBlocks[sid]++
						}
					}
				}
			}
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
	if children.minimized() {
		children.learn(liveByAddr, records)
	}

	for addr := range syncedOnce {
		if _, ok := liveByAddr[addr]; !ok {
			delete(syncedOnce, addr)
			delete(dismissed, addr)
			children.forget(addr)
		}
	}

	if respectDismissed {
		for addr := range syncedOnce {
			if _, isLive := liveByAddr[addr]; isLive {
				if _, hasBlock := existingBlocks[addr]; !hasBlock {
					if children.minimized() && children.startedByAnother(addr) &&
						(!isViewComplete || children.lostWindow(addr, windowsByID)) {
						continue
					}
					dismissed[addr] = true
				}
			}
		}
	}

	locByAddr := make(map[string]Location, len(liveTerms))
	for _, addr := range addrs {
		locByAddr[addr] = ClassifyTerminalLocation(liveByAddr[addr], gitCache)
	}

	// Partition live terminals into root terminals and child terminals (whose ancestor is live).
	resolveRootAncestor := func(addr string) (string, bool) {
		visited := map[string]bool{addr: true}
		curr := strings.TrimSpace(liveByAddr[addr].Parent)
		lastLive := ""
		for curr != "" && !visited[curr] {
			visited[curr] = true
			parentTerm, ok := liveByAddr[curr]
			if !ok {
				break
			}
			lastLive = curr
			curr = strings.TrimSpace(parentTerm.Parent)
		}
		if lastLive != "" {
			return lastLive, true
		}
		return addr, false
	}

	var rootAddrs, childAddrs, minimizedAddrs []string
	childRootAncestor := make(map[string]string)
	for _, addr := range addrs {
		if children.minimized() && children.startedByAnother(addr) {
			minimizedAddrs = append(minimizedAddrs, addr)
			continue
		}
		rootAddr, isChild := resolveRootAncestor(addr)
		if isChild {
			childAddrs = append(childAddrs, addr)
			childRootAncestor[addr] = rootAddr
		} else {
			rootAddrs = append(rootAddrs, addr)
		}
	}

	windowByLoc := make(map[locKey]*windowInfo)
	addrToWindow := make(map[string]*windowInfo)
	rootsInWindow := make(map[windowKey][]herdr.Terminal)
	pendingRootsByGroup := make(map[string][]pendingItem)
	var blocksToClose []existingBlock
	createdInSession := make(map[string]int)

	// Pass 1: reconcile root terminals.
	for _, addr := range rootAddrs {
		term := liveByAddr[addr]
		loc := locByAddr[addr]
		desiredLabel := SyncWindowLabel(term, loc.WorktreeName)

		if ex, ok := existingBlocks[addr]; ok {
			syncedOnce[addr] = true
			currentGroup := sessionLabelsByID[ex.SessionID]
			if currentGroup != loc.SessionGroup || ex.LayerKind == "floating" {
				blocksToClose = append(blocksToClose, ex)
				pendingRootsByGroup[loc.SessionGroup] = append(pendingRootsByGroup[loc.SessionGroup], pendingItem{
					WorktreeName: loc.WorktreeName,
					Terminal:     term,
					Label:        desiredLabel,
				})
				continue
			}
			relabelBlock(ex, desiredLabel, &summary)
			wk := windowKey{SessionID: ex.SessionID, WindowID: ex.WindowID}
			if win := windowsByID[wk]; win != nil {
				addrToWindow[addr] = win
				lk := locKey{SessionGroup: loc.SessionGroup, WorktreeName: loc.WorktreeName}
				if windowByLoc[lk] == nil {
					windowByLoc[lk] = win
				}
				rootsInWindow[wk] = append(rootsInWindow[wk], term)
			}
			continue
		}
		if respectDismissed && dismissed[addr] {
			continue
		}
		pendingRootsByGroup[loc.SessionGroup] = append(pendingRootsByGroup[loc.SessionGroup], pendingItem{
			WorktreeName: loc.WorktreeName,
			Terminal:     term,
			Label:        desiredLabel,
		})
	}

	// Pass 2: create sessions / windows / tiled splits for pending root terminals.
	groups := make([]string, 0, len(pendingRootsByGroup))
	for g := range pendingRootsByGroup {
		groups = append(groups, g)
	}
	sort.Strings(groups)

	for _, group := range groups {
		items := pendingRootsByGroup[group]
		byWT := make(map[string][]pendingItem)
		for _, it := range items {
			byWT[it.WorktreeName] = append(byWT[it.WorktreeName], it)
		}
		wtNames := make([]string, 0, len(byWT))
		for wt := range byWT {
			wtNames = append(wtNames, wt)
		}
		sort.Slice(wtNames, func(i, j int) bool {
			if (wtNames[i] == "") != (wtNames[j] == "") {
				return wtNames[i] == ""
			}
			return wtNames[i] < wtNames[j]
		})
		for _, wt := range wtNames {
			bucket := byWT[wt]
			sort.Slice(bucket, func(i, j int) bool {
				return bucket[i].Label < bucket[j].Label
			})
			byWT[wt] = bucket
		}

		sid, hasSession := sessionsByLabel[group]
		if !hasSession {
			initialWindows := make([]map[string]any, 0, len(wtNames))
			windowLabels := make([]string, 0, len(wtNames))
			for _, wt := range wtNames {
				bucket := byWT[wt]
				terms := make([]herdr.Terminal, 0, len(bucket))
				for _, it := range bucket {
					terms = append(terms, it.Terminal)
				}
				wlabel := SyncWorktreeWindowLabel(wt, group, terms)
				windowLabels = append(windowLabels, wlabel)
				initialWindows = append(initialWindows, map[string]any{
					"window_label": wlabel,
					"layout":       buildTiledLayout(bucket),
				})
			}
			created, cerr := rexAPICallFn("session.create", map[string]any{
				"label":           group,
				"initial_windows": initialWindows,
			})
			if cerr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("session.create(%s): %v", group, cerr))
				continue
			}
			newSID, _ := created["session_id"].(string)
			if newSID != "" {
				sessionsByLabel[group] = newSID
				sessionLabelsByID[newSID] = group
			}
			summary.CreatedSessions++
			summary.CreatedWindows += len(wtNames)

			rawInitWins, _ := created["initial_windows"].([]any)
			for i, wt := range wtNames {
				bucket := byWT[wt]
				var wid string
				var blockIDs []string
				if i < len(rawInitWins) {
					if wm, ok := rawInitWins[i].(map[string]any); ok {
						wid, _ = wm["window_id"].(string)
						blockIDs = extractStringSlice(wm["block_ids"])
					}
				}
				var win *windowInfo
				if newSID != "" && wid != "" {
					wk := windowKey{SessionID: newSID, WindowID: wid}
					win = &windowInfo{
						SessionID:     newSID,
						WindowID:      wid,
						Label:         windowLabels[i],
						TiledBlockIDs: blockIDs,
						HCBlockCount:  len(bucket),
					}
					windowsByID[wk] = win
					windowOrder = append(windowOrder, wk)
					windowByLoc[locKey{SessionGroup: group, WorktreeName: wt}] = win
				}
				for _, it := range bucket {
					addr := strings.TrimSpace(it.Terminal.Address)
					syncedOnce[addr] = true
					createdInSession[newSID]++
					if win != nil {
						addrToWindow[addr] = win
						wk := windowKey{SessionID: newSID, WindowID: wid}
						rootsInWindow[wk] = append(rootsInWindow[wk], it.Terminal)
					}
				}
			}
			continue
		}

		for _, wt := range wtNames {
			bucket := byWT[wt]
			lk := locKey{SessionGroup: group, WorktreeName: wt}
			targetWin := windowByLoc[lk]

			if targetWin != nil && len(targetWin.TiledBlockIDs) > 0 {
				for _, it := range bucket {
					direction := "horizontal"
					if len(targetWin.TiledBlockIDs) >= 2 {
						direction = "vertical"
					}
					anchorID := targetWin.TiledBlockIDs[len(targetWin.TiledBlockIDs)-1]
					res, serr := rexAPICallFn("session.new_split", map[string]any{
						"session_id": sid,
						"anchor_id":  anchorID,
						"direction":  direction,
						"side":       "after",
						"focus":      false,
						"layout":     buildAttachWindowLayout(it.Terminal, it.Label),
					})
					if serr != nil {
						summary.Errors = append(summary.Errors, fmt.Sprintf("session.new_split(%s): %v", group, serr))
						continue
					}
					newBlockIDs := extractStringSlice(res["block_ids"])
					targetWin.TiledBlockIDs = append(targetWin.TiledBlockIDs, newBlockIDs...)
					targetWin.HCBlockCount++
					summary.CreatedSplits++
					createdInSession[sid]++
					addr := strings.TrimSpace(it.Terminal.Address)
					syncedOnce[addr] = true
					addrToWindow[addr] = targetWin
					wk := windowKey{SessionID: targetWin.SessionID, WindowID: targetWin.WindowID}
					rootsInWindow[wk] = append(rootsInWindow[wk], it.Terminal)
				}
				continue
			}

			terms := make([]herdr.Terminal, 0, len(bucket))
			for _, it := range bucket {
				terms = append(terms, it.Terminal)
			}
			wlabel := SyncWorktreeWindowLabel(wt, group, terms)
			res, werr := rexAPICallFn("session.new_window", map[string]any{
				"session_id":   sid,
				"window_label": wlabel,
				"focus":        false,
				"layout":       buildTiledLayout(bucket),
			})
			if werr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("session.new_window(%s): %v", group, werr))
				continue
			}
			summary.CreatedWindows++
			wid, _ := res["window_id"].(string)
			blockIDs := extractStringSlice(res["block_ids"])
			var win *windowInfo
			if wid != "" {
				wk := windowKey{SessionID: sid, WindowID: wid}
				win = &windowInfo{
					SessionID:     sid,
					WindowID:      wid,
					Label:         wlabel,
					TiledBlockIDs: blockIDs,
					HCBlockCount:  len(bucket),
				}
				windowsByID[wk] = win
				windowOrder = append(windowOrder, wk)
				windowByLoc[lk] = win
			}
			for _, it := range bucket {
				addr := strings.TrimSpace(it.Terminal.Address)
				syncedOnce[addr] = true
				createdInSession[sid]++
				if win != nil {
					addrToWindow[addr] = win
					wk := windowKey{SessionID: sid, WindowID: wid}
					rootsInWindow[wk] = append(rootsInWindow[wk], it.Terminal)
				}
			}
		}
	}

	// Pass 3: reconcile child terminals as individual cascaded floating layers on their ancestor's window.
	for _, addr := range childAddrs {
		term := liveByAddr[addr]
		loc := locByAddr[addr]
		desiredLabel := SyncWindowLabel(term, loc.WorktreeName)
		rootAddr := childRootAncestor[addr]
		targetWin := addrToWindow[rootAddr]

		if ex, ok := existingBlocks[addr]; ok {
			syncedOnce[addr] = true
			needRelocate := targetWin != nil && (ex.SessionID != targetWin.SessionID || ex.WindowID != targetWin.WindowID || ex.LayerKind != "floating")
			if !needRelocate {
				relabelBlock(ex, desiredLabel, &summary)
				if win := windowsByID[windowKey{SessionID: ex.SessionID, WindowID: ex.WindowID}]; win != nil {
					addrToWindow[addr] = win
				}
				continue
			}
			blocksToClose = append(blocksToClose, ex)
		} else if respectDismissed && dismissed[addr] {
			continue
		}

		if targetWin == nil {
			continue
		}
		bounds := FloatingBounds(targetWin.FloatingCount)
		if _, lerr := rexAPICallFn("session.new_layer", map[string]any{
			"session_id": targetWin.SessionID,
			"window_id":  targetWin.WindowID,
			"bounds":     bounds,
			"focus":      false,
			"layout":     buildAttachWindowLayout(term, desiredLabel),
		}); lerr != nil {
			summary.Errors = append(summary.Errors, fmt.Sprintf("session.new_layer(%s): %v", targetWin.WindowID, lerr))
			continue
		}
		targetWin.FloatingCount++
		targetWin.HCBlockCount++
		summary.CreatedLayers++
		createdInSession[targetWin.SessionID]++
		syncedOnce[addr] = true
		addrToWindow[addr] = targetWin
	}

	for addr, ex := range existingBlocks {
		if _, isLive := liveByAddr[addr]; !isLive {
			blocksToClose = append(blocksToClose, ex)
		}
	}

	if len(minimizedAddrs) > 0 {
		(&childPass{
			children:       children,
			addrs:          minimizedAddrs,
			live:           liveByAddr,
			locations:      locByAddr,
			existing:       existingBlocks,
			windows:        windowsByID,
			windowOrder:    windowOrder,
			sessionLabels:  sessionLabelsByID,
			shownIn:        addrToWindow,
			windowByLoc:    windowByLoc,
			rootsInWindow:  rootsInWindow,
			closing:        blocksToClose,
			syncedOnce:     syncedOnce,
			created:        createdInSession,
			isDismissed:    func(addr string) bool { return respectDismissed && dismissed[addr] },
			isViewComplete: isViewComplete,
		}).run(&summary)
	}

	// Pass 4: update window labels where root count or terminal name changed.
	for wk, roots := range rootsInWindow {
		if len(roots) == 0 {
			continue
		}
		win := windowsByID[wk]
		if win == nil {
			continue
		}
		sort.Slice(roots, func(i, j int) bool {
			return roots[i].Address < roots[j].Address
		})
		loc := locByAddr[roots[0].Address]
		desiredWinLabel := SyncWorktreeWindowLabel(loc.WorktreeName, loc.SessionGroup, roots)
		relabelWindow(win, desiredWinLabel, &summary)
	}

	// Pass 5: close blocks/layers for exited terminals and destroy empty sessions.
	closedBySession := make(map[string]int)
	for _, ex := range blocksToClose {
		if ex.LayerKind == "floating" && ex.LayerID != "" && ex.LayerBlockCount <= 1 {
			if _, cerr := rexAPICallFn("session.close_layer", map[string]any{
				"session_id": ex.SessionID,
				"layer_id":   ex.LayerID,
			}); cerr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("session.close_layer(%s): %v", ex.LayerID, cerr))
				continue
			}
			summary.ClosedLayers++
			closedBySession[ex.SessionID]++
			continue
		}
		if ex.BlockID != "" {
			if _, cerr := rexAPICallFn("block.close", map[string]any{
				"session_id": ex.SessionID,
				"block_id":   ex.BlockID,
			}); cerr != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("block.close(%s): %v", ex.BlockID, cerr))
				continue
			}
			summary.ClosedBlocks++
			if win := windowsByID[windowKey{SessionID: ex.SessionID, WindowID: ex.WindowID}]; win != nil {
				win.HCBlockCount--
				if win.HCBlockCount <= 0 && win.NonHCBlockCount == 0 {
					summary.ClosedWindows++
				}
			}
			closedBySession[ex.SessionID]++
			continue
		}
		if _, cerr := rexAPICallFn("session.close_window", map[string]any{
			"session_id": ex.SessionID,
			"window_id":  ex.WindowID,
		}); cerr != nil {
			summary.Errors = append(summary.Errors, fmt.Sprintf("session.close_window(%s): %v", ex.WindowID, cerr))
			continue
		}
		summary.ClosedWindows++
		closedBySession[ex.SessionID]++
	}

	for sid, closedN := range closedBySession {
		hadHC := sessionHCBlocks[sid]
		hasNonHC := sessionNonHCBlocks[sid] > 0
		if hadHC > 0 && closedN >= hadHC && !hasNonHC && createdInSession[sid] == 0 {
			if kerr := rexKillSessionFn(sid); kerr != nil {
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
	mode, err := ParseChildMode(os.Getenv(childrenEnv))
	if err != nil {
		fmt.Fprintf(os.Stderr, "hc-rex-sync: %v\n", err)
		return 2
	}
	children := NewChildren(mode)
	dismissed := make(map[string]bool)
	syncedOnce := make(map[string]bool)
	gitCache := make(map[string]Location)

	if once {
		res := Reconcile(dismissed, syncedOnce, gitCache, false, children)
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
		res := Reconcile(dismissed, syncedOnce, gitCache, true, children)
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
	schedule := func() {
		if children.recheck {
			ticker.Reset(min(sweepInterval, recheckInterval))
		} else {
			ticker.Reset(sweepInterval)
		}
	}
	schedule()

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
			schedule()
		case <-ticker.C:
			doReconcile()
			schedule()
		}
	}
}
