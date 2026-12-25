package syncer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/reta-ygs/rex-herdr/internal/herdr"
)

func TestClassifyTerminalLocationAndLabel(t *testing.T) {
	tmp := t.TempDir()
	mainRepo := filepath.Join(tmp, "workspace", "sample-repo")
	wtRoot := filepath.Join(tmp, "worktrees")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run(mainRepo, "init", "-b", "main")
	run(mainRepo, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "init")
	wtPath := filepath.Join(wtRoot, "sample-repo", "feat-sync")
	run(mainRepo, "worktree", "add", "-b", "feat/sync", wtPath)

	t.Setenv("HERDR_WORKTREE_ROOT", wtRoot)
	cache := map[string]Location{}

	mainTerm := herdr.Terminal{Address: "t1", Name: "main-shell", Cwd: mainRepo}
	mainLoc := ClassifyTerminalLocation(mainTerm, cache)
	if mainLoc.SessionGroup != "sample-repo" || mainLoc.WorktreeName != "" {
		t.Fatalf("unexpected main location: %+v", mainLoc)
	}
	if got := SyncWindowLabel(mainTerm, mainLoc.WorktreeName); got != "main-shell [t1]" {
		t.Fatalf("got label %q, want %q", got, "main-shell [t1]")
	}

	wtTerm := herdr.Terminal{Address: "t2", Name: "agent-a", Cwd: wtPath}
	wtLoc := ClassifyTerminalLocation(wtTerm, cache)
	if wtLoc.SessionGroup != "sample-repo" || wtLoc.WorktreeName != "feat-sync" {
		t.Fatalf("unexpected worktree location: %+v", wtLoc)
	}
	if got := SyncWindowLabel(wtTerm, wtLoc.WorktreeName); got != "feat-sync: agent-a [t2]" {
		t.Fatalf("got label %q, want %q", got, "feat-sync: agent-a [t2]")
	}
}

func TestFloatingBoundsCascade(t *testing.T) {
	seen := map[[4]float64]bool{}
	for i := 0; i < 5; i++ {
		b := FloatingBounds(i)
		if b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 || b[0]+b[2] > 1.0 || b[1]+b[3] > 1.0 {
			t.Fatalf("bounds[%d] out of [0,1]: %v", i, b)
		}
		if seen[b] {
			t.Fatalf("duplicate bounds at slot %d: %v", i, b)
		}
		seen[b] = true
	}
	if FloatingBounds(5) != FloatingBounds(0) {
		t.Fatalf("expected wrap-around at slot 5")
	}
}

type mockRexBlock struct {
	id    string
	label string
}

type mockRexLayer struct {
	id     string
	kind   string
	state  string
	bounds [4]float64
	blocks []*mockRexBlock
}

type mockRexWindow struct {
	id     string
	label  string
	focus  string
	layers []*mockRexLayer
}

type mockRexSession struct {
	id      string
	label   string
	rev     int
	windows []*mockRexWindow
}

type mockRexState struct {
	seq      int
	sessions map[string]*mockRexSession
	calls    []string
	killed   []string
	layers   []string
	fail     func(method string, apply func() (map[string]any, error)) (map[string]any, error)
}

func newMockRexState() *mockRexState {
	return &mockRexState{sessions: map[string]*mockRexSession{}}
}

func (m *mockRexState) nextID(prefix string) string {
	m.seq++
	return fmt.Sprintf("%s:%d", prefix, m.seq)
}

func (m *mockRexState) collectLayoutBlocks(node map[string]any) []*mockRexBlock {
	if b, ok := node["block"].(map[string]any); ok {
		lbl, _ := b["label"].(string)
		return []*mockRexBlock{{id: m.nextID("block"), label: lbl}}
	}
	if sp, ok := node["split"].(map[string]any); ok {
		var out []*mockRexBlock
		if before, ok := sp["before"].(map[string]any); ok {
			out = append(out, m.collectLayoutBlocks(before)...)
		}
		if after, ok := sp["after"].(map[string]any); ok {
			out = append(out, m.collectLayoutBlocks(after)...)
		}
		return out
	}
	return nil
}

func (m *mockRexState) apiCall(method string, payload any) (map[string]any, error) {
	m.calls = append(m.calls, method)
	req, _ := payload.(map[string]any)
	apply := func() (map[string]any, error) { return m.perform(method, req) }
	if m.fail != nil {
		return m.fail(method, apply)
	}
	return apply()
}

func (m *mockRexState) perform(method string, req map[string]any) (map[string]any, error) {
	if method != "session.view" {
		if sid, ok := req["session_id"].(string); ok && m.sessions[sid] != nil {
			m.sessions[sid].rev++
			defer m.keepVisible(m.sessions[sid])
		}
	}

	switch method {
	case "session.list":
		out := make([]any, 0, len(m.sessions))
		for _, s := range m.sessions {
			out = append(out, map[string]any{"session_id": s.id, "label": s.label})
		}
		return map[string]any{"sessions": out}, nil

	case "session.view":
		sid, _ := req["session_id"].(string)
		s := m.sessions[sid]
		if s == nil {
			return nil, fmt.Errorf("session not found: %s", sid)
		}
		wins := make([]any, 0, len(s.windows))
		for _, w := range s.windows {
			layers := make([]any, 0, len(w.layers))
			for _, l := range w.layers {
				blocks := make([]any, 0, len(l.blocks))
				for _, b := range l.blocks {
					blocks = append(blocks, map[string]any{"block_id": b.id, "label": b.label})
				}
				layer := map[string]any{"layer_id": l.id, "kind": l.kind, "blocks": blocks, "bounds": []any{l.bounds[0], l.bounds[1], l.bounds[2], l.bounds[3]}}
				if l.state != "" {
					layer["state"] = l.state
				}
				layers = append(layers, layer)
			}
			wins = append(wins, map[string]any{
				"window_id":        w.id,
				"label":            w.label,
				"layers":           layers,
				"focused_block_id": w.focus,
			})
		}
		return map[string]any{"session_id": s.id, "label": s.label, "revision": float64(s.rev), "windows": wins}, nil

	case "session.create":
		s := &mockRexSession{
			id:    m.nextID("session"),
			label: req["label"].(string),
		}
		rawInit, _ := req["initial_windows"].([]map[string]any)
		initResp := make([]any, 0, len(rawInit))
		for _, iw := range rawInit {
			wlbl, _ := iw["window_label"].(string)
			layout, _ := iw["layout"].(map[string]any)
			blocks := m.collectLayoutBlocks(layout)
			w := &mockRexWindow{
				id:    m.nextID("window"),
				label: wlbl,
				layers: []*mockRexLayer{{
					id:     m.nextID("layer"),
					kind:   "tiled",
					blocks: blocks,
				}},
			}
			s.windows = append(s.windows, w)
			bids := make([]any, 0, len(blocks))
			for _, b := range blocks {
				bids = append(bids, b.id)
			}
			initResp = append(initResp, map[string]any{
				"window_id": w.id,
				"block_ids": bids,
			})
		}
		m.sessions[s.id] = s
		return map[string]any{"session_id": s.id, "initial_windows": initResp}, nil

	case "session.new_window":
		sid, _ := req["session_id"].(string)
		label, _ := req["window_label"].(string)
		layout, _ := req["layout"].(map[string]any)
		blocks := m.collectLayoutBlocks(layout)
		w := &mockRexWindow{id: m.nextID("window"), label: label, layers: []*mockRexLayer{{id: m.nextID("layer"), kind: "tiled", blocks: blocks}}}
		m.sessions[sid].windows = append(m.sessions[sid].windows, w)
		bids := make([]any, 0, len(blocks))
		for _, b := range blocks {
			bids = append(bids, b.id)
		}
		return map[string]any{"window_id": w.id, "block_ids": bids}, nil

	case "session.new_split":
		sid, _ := req["session_id"].(string)
		anchorID, _ := req["anchor_id"].(string)
		layout, _ := req["layout"].(map[string]any)
		s := m.sessions[sid]
		for _, w := range s.windows {
			for _, l := range w.layers {
				for _, b := range l.blocks {
					if b.id == anchorID {
						newBlocks := m.collectLayoutBlocks(layout)
						l.blocks = append(l.blocks, newBlocks...)
						bids := make([]any, 0, len(newBlocks))
						for _, nb := range newBlocks {
							bids = append(bids, nb.id)
						}
						return map[string]any{"anchor_id": anchorID, "block_ids": bids}, nil
					}
				}
			}
		}
		return nil, fmt.Errorf("anchor not found: %s", anchorID)

	case "session.new_layer":
		sid, _ := req["session_id"].(string)
		wid, _ := req["window_id"].(string)
		layout, _ := req["layout"].(map[string]any)
		bounds, _ := req["bounds"].([4]float64)
		s := m.sessions[sid]
		for _, w := range s.windows {
			if w.id == wid {
				newBlocks := m.collectLayoutBlocks(layout)
				l := &mockRexLayer{
					id:     m.nextID("layer"),
					kind:   "floating",
					bounds: bounds,
					blocks: newBlocks,
				}
				w.layers = append(w.layers, l)
				bids := make([]any, 0, len(newBlocks))
				for _, nb := range newBlocks {
					bids = append(bids, nb.id)
				}
				s.rev++
				return map[string]any{"layer_id": l.id, "block_ids": bids, "revision": float64(s.rev - 1)}, nil
			}
		}
		return nil, fmt.Errorf("window not found: %s", wid)

	case "session.set_layer_state":
		lid, _ := req["layer_id"].(string)
		state, _ := req["state"].(string)
		m.layers = append(m.layers, state)
		for _, w := range m.sessions[req["session_id"].(string)].windows {
			for _, l := range w.layers {
				if l.id == lid {
					l.state = state
					return map[string]any{}, nil
				}
			}
		}
		return nil, fmt.Errorf("layer not found")

	case "session.set_window_label":
		sid, _ := req["session_id"].(string)
		wid, _ := req["window_id"].(string)
		lbl, _ := req["label"].(string)
		for _, w := range m.sessions[sid].windows {
			if w.id == wid {
				w.label = lbl
				return map[string]any{}, nil
			}
		}
		return nil, fmt.Errorf("window not found")

	case "session.set_block_label":
		sid, _ := req["session_id"].(string)
		bid, _ := req["block_id"].(string)
		lbl, _ := req["label"].(string)
		for _, w := range m.sessions[sid].windows {
			for _, l := range w.layers {
				for _, b := range l.blocks {
					if b.id == bid {
						b.label = lbl
						return map[string]any{}, nil
					}
				}
			}
		}
		return nil, fmt.Errorf("block not found")

	case "session.close_layer":
		sid, _ := req["session_id"].(string)
		lid, _ := req["layer_id"].(string)
		for _, w := range m.sessions[sid].windows {
			for i, l := range w.layers {
				if l.id == lid {
					w.layers = append(w.layers[:i], w.layers[i+1:]...)
					return map[string]any{}, nil
				}
			}
		}
		return nil, fmt.Errorf("layer not found")

	case "block.close":
		sid, _ := req["session_id"].(string)
		bid, _ := req["block_id"].(string)
		s := m.sessions[sid]
		for _, w := range s.windows {
			for li, l := range w.layers {
				for bi, b := range l.blocks {
					if b.id == bid {
						l.blocks = append(l.blocks[:bi], l.blocks[bi+1:]...)
						if len(l.blocks) == 0 && l.kind == "floating" {
							w.layers = append(w.layers[:li], w.layers[li+1:]...)
						}
						return map[string]any{"block_id": bid}, nil
					}
				}
			}
		}
		return nil, fmt.Errorf("block not found")
	}

	return nil, fmt.Errorf("unexpected method: %s", method)
}

func (m *mockRexState) keepVisible(s *mockRexSession) {
	s.windows = slices.DeleteFunc(s.windows, func(w *mockRexWindow) bool {
		return !slices.ContainsFunc(w.layers, func(l *mockRexLayer) bool { return len(l.blocks) > 0 })
	})
	for _, w := range s.windows {
		if !slices.ContainsFunc(w.layers, func(l *mockRexLayer) bool { return len(l.blocks) > 0 && l.state == "" }) {
			for _, l := range w.layers {
				if len(l.blocks) > 0 {
					l.state = ""
					break
				}
			}
		}
	}
}

func (m *mockRexState) killSession(sid string) error {
	m.killed = append(m.killed, sid)
	delete(m.sessions, sid)
	return nil
}

func TestReconcileSameWorktreeSplitsAndChildFloatingLayers(t *testing.T) {
	tmp := t.TempDir()
	mainRepo := filepath.Join(tmp, "workspace", "sample-repo")
	wtRoot := filepath.Join(tmp, "worktrees")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit(mainRepo, "init", "-b", "main")
	runGit(mainRepo, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "init")
	wtPath := filepath.Join(wtRoot, "sample-repo", "feat-a")
	runGit(mainRepo, "worktree", "add", "-b", "feat/a", wtPath)
	t.Setenv("HERDR_WORKTREE_ROOT", wtRoot)

	mock := newMockRexState()
	var currentTerms []herdr.Terminal

	origList, origCall, origKill := listLiveTerminalsFn, rexAPICallFn, rexKillSessionFn
	t.Cleanup(func() {
		listLiveTerminalsFn = origList
		rexAPICallFn = origCall
		rexKillSessionFn = origKill
	})
	listLiveTerminalsFn = func() ([]herdr.Terminal, error) { return currentTerms, nil }
	rexAPICallFn = mock.apiCall
	rexKillSessionFn = mock.killSession

	dismissed := map[string]bool{}
	syncedOnce := map[string]bool{}
	gitCache := map[string]Location{}

	// Pass 1: 2 root terminals in feat-a + 2 children of t1.
	currentTerms = []herdr.Terminal{
		{Address: "t1", Name: "agent", Cwd: wtPath, State: "live"},
		{Address: "t2", Name: "shell", Cwd: wtPath, State: "live"},
		{Address: "t3", Name: "sub-1", Cwd: wtPath, State: "live", Parent: "t1"},
		{Address: "t4", Name: "sub-2", Cwd: wtPath, State: "live", Parent: "t1"},
	}
	res := Reconcile(dismissed, syncedOnce, gitCache, true, NewChildren(ChildrenFloat))
	if !res.OK || res.CreatedSessions != 1 || res.CreatedWindows != 1 || res.CreatedLayers != 2 {
		t.Fatalf("unexpected pass 1 summary: %+v", res)
	}
	var sess *mockRexSession
	for _, s := range mock.sessions {
		sess = s
	}
	if sess == nil || sess.label != "sample-repo" || len(sess.windows) != 1 {
		t.Fatalf("expected 1 session with 1 window, got %+v", sess)
	}
	win := sess.windows[0]
	if win.label != "feat-a (2)" {
		t.Fatalf("got window label %q, want %q", win.label, "feat-a (2)")
	}
	if len(win.layers) != 3 { // 1 tiled + 2 floating
		t.Fatalf("expected 3 layers (1 tiled + 2 floating), got %d", len(win.layers))
	}
	if len(win.layers[0].blocks) != 2 {
		t.Fatalf("expected 2 tiled blocks, got %d", len(win.layers[0].blocks))
	}
	if win.layers[1].bounds == win.layers[2].bounds {
		t.Fatalf("expected cascaded distinct bounds for child floating layers, got %v", win.layers[1].bounds)
	}

	// Pass 2: add a 3rd root terminal in feat-a and a grandchild (child of t3).
	currentTerms = append(currentTerms,
		herdr.Terminal{Address: "t5", Name: "logs", Cwd: wtPath, State: "live"},
		herdr.Terminal{Address: "t6", Name: "grandchild", Cwd: mainRepo, State: "live", Parent: "t3"},
	)
	res = Reconcile(dismissed, syncedOnce, gitCache, true, NewChildren(ChildrenFloat))
	if !res.OK || res.CreatedSplits != 1 || res.CreatedLayers != 1 || res.RelabeledWindows != 1 {
		t.Fatalf("unexpected pass 2 summary: %+v", res)
	}
	if win.label != "feat-a (3)" || len(win.layers[0].blocks) != 3 || len(win.layers) != 4 {
		t.Fatalf("unexpected window state after pass 2: label=%q tiled=%d layers=%d", win.label, len(win.layers[0].blocks), len(win.layers))
	}

	// Pass 3: t2 (tiled root) and t3 (floating child) exit; window stays open.
	currentTerms = []herdr.Terminal{
		{Address: "t1", Name: "agent", Cwd: wtPath, State: "live"},
		{Address: "t4", Name: "sub-2", Cwd: wtPath, State: "live", Parent: "t1"},
		{Address: "t5", Name: "logs", Cwd: wtPath, State: "live"},
		{Address: "t6", Name: "grandchild", Cwd: mainRepo, State: "live", Parent: "t1"},
	}
	res = Reconcile(dismissed, syncedOnce, gitCache, true, NewChildren(ChildrenFloat))
	if !res.OK || res.ClosedBlocks != 1 || res.ClosedLayers != 1 || res.DestroyedSessions != 0 {
		t.Fatalf("unexpected pass 3 summary: %+v", res)
	}
	if win.label != "feat-a (2)" || len(win.layers[0].blocks) != 2 || len(win.layers) != 3 {
		t.Fatalf("unexpected window state after pass 3: label=%q tiled=%d layers=%d", win.label, len(win.layers[0].blocks), len(win.layers))
	}

	// Pass 4: all terminals exit; session is destroyed.
	currentTerms = nil
	res = Reconcile(dismissed, syncedOnce, gitCache, true, NewChildren(ChildrenFloat))
	if !res.OK || res.DestroyedSessions != 1 || len(mock.sessions) != 0 {
		t.Fatalf("unexpected pass 4 summary: %+v (remaining sessions=%d)", res, len(mock.sessions))
	}
}
