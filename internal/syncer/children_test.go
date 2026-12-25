package syncer

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reta-ygs/rex-herdr/internal/herdr"
)

type fixture struct {
	rex        *mockRexState
	terms      []herdr.Terminal
	labels     map[string]map[string]string
	ended      []herdr.Record
	labelsErr  error
	children   *Children
	dismissed  map[string]bool
	syncedOnce map[string]bool
	repo       string
	other      string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HERDR_WORKTREE_ROOT", filepath.Join(tmp, "worktrees"))
	f := &fixture{
		rex:        newMockRexState(),
		dismissed:  map[string]bool{},
		syncedOnce: map[string]bool{},
		children:   NewChildren(ChildrenMinimized),
		repo:       filepath.Join(tmp, "repo"),
		other:      filepath.Join(tmp, "other"),
	}
	origList, origRecords, origCall, origKill := listLiveTerminalsFn, terminalRecordsFn, rexAPICallFn, rexKillSessionFn
	t.Cleanup(func() {
		listLiveTerminalsFn, terminalRecordsFn, rexAPICallFn, rexKillSessionFn = origList, origRecords, origCall, origKill
	})
	listLiveTerminalsFn = func() ([]herdr.Terminal, error) { return f.terms, nil }
	terminalRecordsFn = f.records
	rexAPICallFn = f.rex.apiCall
	rexKillSessionFn = f.rex.killSession
	return f
}

func (f *fixture) records() (map[string]herdr.Record, error) {
	records := map[string]herdr.Record{}
	for _, record := range f.ended {
		records[record.Address] = record
	}
	for _, term := range f.terms {
		records[term.Address] = herdr.Record{Address: term.Address, Parent: term.Parent, Labels: f.labels[term.Address]}
	}
	return records, f.labelsErr
}

func (f *fixture) pass() Summary {
	return Reconcile(f.dismissed, f.syncedOnce, map[string]Location{}, true, f.children)
}

func (f *fixture) restart(mode ChildMode) {
	f.dismissed, f.syncedOnce, f.children = map[string]bool{}, map[string]bool{}, NewChildren(mode)
}

func (f *fixture) layer(t *testing.T, block string) *mockRexLayer {
	t.Helper()
	for _, s := range f.rex.sessions {
		for _, w := range s.windows {
			for _, l := range w.layers {
				if slices.ContainsFunc(l.blocks, func(b *mockRexBlock) bool { return b.label == block }) {
					return l
				}
			}
		}
	}
	t.Fatalf("no layer shows %q", block)
	return nil
}

func (f *fixture) closeLayer(t *testing.T, block string) {
	t.Helper()
	l := f.layer(t, block)
	for _, s := range f.rex.sessions {
		for _, w := range s.windows {
			w.layers = slices.DeleteFunc(w.layers, func(other *mockRexLayer) bool { return other == l })
		}
		f.rex.keepVisible(s)
	}
}

func (f *fixture) reconcile(t *testing.T) Summary {
	t.Helper()
	res := f.pass()
	if !res.OK {
		t.Fatalf("reconcile failed: %v", res.Errors)
	}
	return res
}

func (f *fixture) open(session, window, block, kind string) *mockRexWindow {
	s := f.session(session)
	if s == nil {
		s = &mockRexSession{id: f.rex.nextID("session"), label: session}
		f.rex.sessions[s.id] = s
	}
	w := &mockRexWindow{id: f.rex.nextID("window"), label: window, layers: []*mockRexLayer{{
		id: f.rex.nextID("layer"), kind: kind, blocks: []*mockRexBlock{{id: f.rex.nextID("block"), label: block}},
	}}}
	s.windows = append(s.windows, w)
	return w
}

func (f *fixture) session(label string) *mockRexSession {
	for _, s := range f.rex.sessions {
		if s.label == label {
			return s
		}
	}
	return nil
}

func (f *fixture) shown() []string {
	found := []string{}
	for _, s := range f.rex.sessions {
		for _, w := range s.windows {
			for _, l := range w.layers {
				for _, b := range l.blocks {
					found = append(found, s.label+"|"+w.label+"|"+strings.TrimSpace(l.state+" "+l.kind)+"|"+b.label)
				}
			}
		}
	}
	slices.Sort(found)
	return found
}

func (f *fixture) expect(t *testing.T, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := f.shown(); !slices.Equal(got, want) {
		t.Fatalf("unexpected blocks\n got: %q\nwant: %q", got, want)
	}
}

func TestParseChildMode(t *testing.T) {
	for value, want := range map[string]ChildMode{"": ChildrenFloat, "float": ChildrenFloat, "minimized": ChildrenMinimized} {
		if got, err := ParseChildMode(value); err != nil || got != want {
			t.Fatalf("ParseChildMode(%q) = %q, %v", value, got, err)
		}
	}
	t.Setenv("REX_HERDR_CHILDREN", "Minimized")
	if code := Run(true, 60, false); code != 2 {
		t.Fatalf("expected exit code 2 for an unknown value, got %d", code)
	}
}

func family(f *fixture) []herdr.Terminal {
	return []herdr.Terminal{
		{Address: "t1", Name: "lead", Cwd: f.repo},
		{Address: "t2", Name: "child", Cwd: f.repo, Parent: "t1"},
	}
}

func TestChildrenStartMinimizedAndBelongToTheUserAfterwards(t *testing.T) {
	f := newFixture(t)
	f.labels = map[string]map[string]string{"t1": {"tree.slug": "lead"}, "t4": {"tree.parent": "lead"}, "t5": {"tree.parent": "-"}}
	f.terms = append(family(f),
		herdr.Terminal{Address: "t3", Name: "grandchild", Cwd: f.other, Parent: "t2"},
		herdr.Terminal{Address: "t4", Name: "labelled", Cwd: f.other, Parent: "t1"},
		herdr.Terminal{Address: "t5", Name: "detached", Cwd: f.other},
	)
	res := f.reconcile(t)
	want := []string{
		"repo|lead [t1]|tiled|lead [t1]", "repo|lead [t1]|minimized floating|child [t2]",
		"repo|lead [t1]|minimized floating|grandchild [t3]", "repo|lead [t1]|minimized floating|labelled [t4]",
		"other|detached [t5]|tiled|detached [t5]",
	}
	f.expect(t, want...)
	if res.CreatedLayers != 3 || res.MinimizedLayers != 3 || slices.Contains(f.rex.calls, "session.focus_block") {
		t.Fatalf("unexpected summary: %+v", res)
	}

	f.layer(t, "child [t2]").state = ""
	f.terms[1].Name = "renamed"
	f.reconcile(t)
	f.restart(ChildrenMinimized)
	f.reconcile(t)
	want[1] = "repo|lead [t1]|floating|renamed [t2]"
	f.expect(t, want...)
	if len(f.rex.layers) != 3 {
		t.Fatalf("expected no state changes after creation, got %v", f.rex.layers)
	}

	f.closeLayer(t, "labelled [t4]")
	f.reconcile(t)
	f.reconcile(t)
	want = slices.Delete(want, 3, 4)
	f.expect(t, want...)
}

func TestFloatModeIsUnchangedAndReadsNoLabels(t *testing.T) {
	f := newFixture(t)
	f.restart(ChildrenFloat)
	f.labelsErr = errors.New("must not be read")
	f.terms = family(f)
	f.reconcile(t)
	f.expect(t, "repo|lead [t1]|tiled|lead [t1]", "repo|lead [t1]|floating|child [t2]")

	f.terms = f.terms[1:]
	f.reconcile(t)
	f.expect(t, "repo|child [t2]|tiled|child [t2]")
	if len(f.rex.layers) != 0 {
		t.Fatalf("expected no layer states to be set, got %v", f.rex.layers)
	}
}

func TestSwitchingKeepsExistingFloatsAsTheyAre(t *testing.T) {
	f := newFixture(t)
	f.restart(ChildrenFloat)
	f.terms = family(f)
	f.reconcile(t)
	f.restart(ChildrenMinimized)
	f.terms = append(f.terms, herdr.Terminal{Address: "t3", Name: "later", Cwd: f.repo, Parent: "t1"})
	f.reconcile(t)
	f.expect(t, "repo|lead [t1]|tiled|lead [t1]", "repo|lead [t1]|floating|child [t2]", "repo|lead [t1]|minimized floating|later [t3]")
}

func TestChildrenKeepTheirLayerWhenTheParentEnds(t *testing.T) {
	f := newFixture(t)
	f.terms = append(family(f),
		herdr.Terminal{Address: "t3", Name: "second", Cwd: f.repo, Parent: "t1"},
		herdr.Terminal{Address: "t4", Name: "logs", Cwd: f.repo},
	)
	f.reconcile(t)
	f.terms = f.terms[1:]
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "repo|logs [t4]|tiled|logs [t4]", "repo|logs [t4]|minimized floating|child [t2]", "repo|logs [t4]|minimized floating|second [t3]")

	f.terms = f.terms[:2]
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "repo|repo (2)|floating|child [t2]", "repo|repo (2)|minimized floating|second [t3]")

	f.terms = append(f.terms, herdr.Terminal{Address: "t9", Name: "lead", Cwd: f.repo})
	f.reconcile(t)
	f.expect(t, "repo|repo (2)|floating|child [t2]", "repo|repo (2)|minimized floating|second [t3]", "repo|lead [t9]|tiled|lead [t9]")

	f.terms = nil
	f.reconcile(t)
	if len(f.rex.sessions) != 0 {
		t.Fatalf("expected empty sessions to be destroyed, got %v", f.shown())
	}
}

func TestChildrenMoveOnlyWhenTheirWindowIsGone(t *testing.T) {
	f := newFixture(t)
	f.terms = append(family(f), herdr.Terminal{Address: "t3", Name: "tool", Cwd: f.other})
	f.reconcile(t)
	f.session("repo").windows = nil
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "other|tool [t3]|tiled|tool [t3]")

	f.terms = append(f.terms, herdr.Terminal{Address: "t4", Name: "logs", Cwd: f.repo})
	f.reconcile(t)
	f.expect(t, "other|tool [t3]|tiled|tool [t3]", "repo|logs [t4]|tiled|logs [t4]", "repo|logs [t4]|minimized floating|child [t2]")

	f.labels = map[string]map[string]string{"t2": {"tree.parent": "lead"}, "t5": {"tree.slug": "lead"}}
	f.terms = append(f.terms[1:], herdr.Terminal{Address: "t5", Name: "lead", Cwd: f.other})
	f.reconcile(t)
	f.session("repo").windows = nil
	f.reconcile(t)
	f.expect(t, "other|other (2)|tiled|tool [t3]", "other|other (2)|tiled|lead [t5]", "other|other (2)|minimized floating|child [t2]")
}

func TestOrphansWithoutAWindowAreNotShown(t *testing.T) {
	f := newFixture(t)
	f.terms = family(f)[1:]
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t)
	if len(f.rex.sessions) != 0 {
		t.Fatal("expected no session")
	}
}

func TestANewLayerWaitsForAWindowThatIsClosing(t *testing.T) {
	f := newFixture(t)
	f.terms = family(f)[:1]
	f.reconcile(t)
	f.terms = family(f)[1:]
	f.reconcile(t)
	f.expect(t)
	if !f.children.recheck {
		t.Fatal("expected another pass soon")
	}
	f.reconcile(t)
	f.expect(t)
	if f.children.recheck {
		t.Fatal("expected no further early pass")
	}
}

func TestClosingTheLastViewOfAWindowDismissesTheChild(t *testing.T) {
	f := newFixture(t)
	f.terms = append(family(f), herdr.Terminal{Address: "t3", Name: "logs", Cwd: f.repo})
	f.open("repo", "mine", "child [t2]", "tiled")
	f.reconcile(t)
	f.session("repo").windows = f.session("repo").windows[1:]
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "repo|repo (2)|tiled|lead [t1]", "repo|repo (2)|tiled|logs [t3]")
}

func TestBlocksOpenedByHandStay(t *testing.T) {
	f := newFixture(t)
	f.terms = append(family(f), herdr.Terminal{Address: "t3", Name: "elsewhere", Cwd: f.repo, Parent: "t1"})
	f.open("repo", "old [t2]", "old [t2]", "tiled")
	f.open("mine", "notes", "elsewhere [t3]", "tiled")
	want := []string{"repo|child [t2]|tiled|child [t2]", "mine|notes|tiled|elsewhere [t3]"}
	f.reconcile(t)
	f.expect(t, append([]string{"repo|lead [t1]|tiled|lead [t1]"}, want...)...)

	f.terms = f.terms[1:]
	f.reconcile(t)
	f.expect(t, want...)

	f.terms = nil
	f.reconcile(t)
	if len(f.rex.sessions) != 0 {
		t.Fatal("expected the sessions without blocks to be destroyed")
	}
}

func failOnce(message string, applied bool) func(string, func() (map[string]any, error)) (map[string]any, error) {
	failed := false
	return func(method string, apply func() (map[string]any, error)) (map[string]any, error) {
		if method != "session.set_layer_state" || failed {
			return apply()
		}
		failed = true
		if applied {
			_, _ = apply()
		}
		return nil, errors.New(message)
	}
}

func TestARefusedMinimizeIsRetriedOnlyWhileTheLayerIsUntouched(t *testing.T) {
	for name, c := range map[string]struct {
		between func(w *mockRexWindow, l *mockRexLayer)
		want    string
	}{
		"untouched":         {func(*mockRexWindow, *mockRexLayer) {}, "minimized"},
		"used by the user":  {func(w *mockRexWindow, l *mockRexLayer) { w.focus = l.blocks[0].id }, ""},
		"moved by the user": {func(_ *mockRexWindow, l *mockRexLayer) { l.bounds[0] = 0 }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.terms = family(f)
			f.rex.fail = failOnce("failed (status=409 code=conflict)", false)
			if res := f.pass(); res.OK || !f.children.recheck {
				t.Fatalf("expected a recorded error and another pass soon, got %+v", res)
			}
			l := f.layer(t, "child [t2]")
			c.between(f.session("repo").windows[0], l)
			f.reconcile(t)
			if l.state != c.want {
				t.Fatalf("got state %q, want %q", l.state, c.want)
			}
			l.state = ""
			f.reconcile(t)
			if l.state != "" {
				t.Fatal("a restored layer was minimized again")
			}
		})
	}
}

func TestAMinimizeOfUnknownOutcomeIsNeverRetried(t *testing.T) {
	for _, message := range []string{"signal: killed", "failed (status=503 code=unavailable)"} {
		for _, applied := range []bool{false, true} {
			f := newFixture(t)
			f.terms = family(f)
			f.rex.fail = failOnce(message, applied)
			if res := f.pass(); len(res.Errors) != 1 || f.children.recheck {
				t.Fatalf("expected one recorded error and no early pass, got %+v", res)
			}
			l := f.layer(t, "child [t2]")
			if (l.state == "minimized") != applied {
				t.Fatalf("applied %v: got state %q", applied, l.state)
			}
			l.state = ""
			f.reconcile(t)
			f.reconcile(t)
			if l.state != "" {
				t.Fatal("the layer was minimized again")
			}
		}
	}
}

func (f *fixture) openManualPane(window *mockRexWindow) *mockRexBlock {
	pane := &mockRexBlock{id: f.rex.nextID("block"), label: "shell"}
	window.layers[0].blocks = append(window.layers[0].blocks, pane)
	return pane
}

func TestAManualPaneOutlivesTheTerminalsOfItsWindow(t *testing.T) {
	for _, mode := range []ChildMode{ChildrenMinimized, ChildrenFloat} {
		for name, lives := range map[string][][]int{
			"roots end, then the child": {{0, 1, 2}, {2}, {}, {}},
			"child ends with the roots": {{0, 1, 2}, {}, {}},
			"one root is left":          {{0, 1}, {0}, {}, {}},
		} {
			t.Run(string(mode)+" "+name, func(t *testing.T) {
				f := newFixture(t)
				f.restart(mode)
				all := []herdr.Terminal{
					{Address: "t1", Name: "lead", Cwd: f.repo},
					{Address: "t2", Name: "logs", Cwd: f.repo},
					{Address: "t3", Name: "child", Cwd: f.repo, Parent: "t1"},
				}
				var pane *mockRexBlock
				var window *mockRexWindow
				for i, live := range lives {
					f.terms = nil
					for _, index := range live {
						f.terms = append(f.terms, all[index])
					}
					f.reconcile(t)
					if i == 0 {
						window = f.session("repo").windows[0]
						pane = f.openManualPane(window)
						continue
					}
					if mode == ChildrenMinimized && syncWindowAddrRe.MatchString(window.label) {
						t.Errorf("the window with a manual pane is named %q", window.label)
					}
				}
				s := f.session("repo")
				if s == nil || !slices.Contains(s.windows, window) || !slices.Equal(window.layers[0].blocks, []*mockRexBlock{pane}) || pane.label != "shell" {
					t.Fatalf("the manual pane is gone or changed: %q", f.shown())
				}
			})
		}
	}
}

func TestAWindowNameAloneIsNoEvidence(t *testing.T) {
	for _, mode := range []ChildMode{ChildrenMinimized, ChildrenFloat} {
		f := newFixture(t)
		f.restart(mode)
		f.terms = family(f)[:1]
		f.reconcile(t)
		f.reconcile(t)
		window := f.session("repo").windows[0]
		window.layers[0].blocks[0].label = "renamed"
		f.reconcile(t)
		f.expect(t, "repo|lead [t1]|tiled|lead [t1]")

		pane := f.openManualPane(window)
		window.layers[0].blocks = []*mockRexBlock{pane}
		f.open("notes", "notes", "notes [todo]", "tiled")
		f.reconcile(t)
		f.terms = nil
		f.reconcile(t)
		f.reconcile(t)
		f.expect(t, "repo|lead [t1]|tiled|shell", "notes|notes|tiled|notes [todo]")

		f.rex.fail = dropLayers
		f.reconcile(t)
		f.expect(t, "repo|lead [t1]|tiled|shell", "notes|notes|tiled|notes [todo]")
	}
}

func dropLayers(method string, apply func() (map[string]any, error)) (map[string]any, error) {
	res, err := apply()
	if windows, ok := res["windows"].([]any); ok && method == "session.view" {
		for _, window := range windows {
			delete(window.(map[string]any), "layers")
		}
	}
	return res, err
}

func TestAWindowWithoutListedBlocksIsNeverClosed(t *testing.T) {
	for _, mode := range []ChildMode{ChildrenMinimized, ChildrenFloat} {
		f := newFixture(t)
		f.restart(mode)
		f.terms = family(f)
		f.open("mine", "lead [t1]", "shell", "tiled")
		f.open("mine", "child [t2]", "shell", "tiled")
		f.rex.fail = dropLayers
		for range 2 {
			f.reconcile(t)
			f.expect(t, "mine|lead [t1]|tiled|shell", "mine|child [t2]|tiled|shell")
		}
		f.terms = nil
		f.reconcile(t)
		f.expect(t, "mine|lead [t1]|tiled|shell", "mine|child [t2]|tiled|shell")
	}
}

func TestAFailedViewKeepsTheKnownBlocks(t *testing.T) {
	for _, mode := range []ChildMode{ChildrenMinimized, ChildrenFloat} {
		f := newFixture(t)
		f.restart(mode)
		f.terms = family(f)[:1]
		f.reconcile(t)
		f.reconcile(t)
		f.layer(t, "lead [t1]").blocks[0].label = "renamed"
		f.rex.fail = func(method string, apply func() (map[string]any, error)) (map[string]any, error) {
			if method == "session.view" {
				return nil, errors.New("timeout")
			}
			return apply()
		}
		if res := f.pass(); res.OK {
			t.Fatal("expected an error")
		}
		f.rex.fail = nil
		f.reconcile(t)
		f.expect(t, "repo|lead [t1]|tiled|lead [t1]")
		f.terms = nil
		f.reconcile(t)
		f.expect(t)
	}
}

func TestPanesOpenedDuringAPassStay(t *testing.T) {
	for _, mode := range []ChildMode{ChildrenMinimized, ChildrenFloat} {
		for name, c := range map[string]struct {
			left int
			open func(f *fixture, s *mockRexSession)
			want []string
		}{
			"in the window": {0, func(f *fixture, s *mockRexSession) { f.openManualPane(s.windows[0]) }, []string{"tiled|shell"}},
			"in the layer": {1, func(f *fixture, s *mockRexSession) {
				l := s.windows[0].layers[1]
				l.blocks = append(l.blocks, &mockRexBlock{id: f.rex.nextID("block"), label: "shell"})
			}, []string{"tiled|lead [t1]", "floating|shell"}},
			"detached": {0, func(_ *fixture, s *mockRexSession) { s.detached = []string{"block:detached"} }, nil},
		} {
			t.Run(string(mode)+" "+name, func(t *testing.T) {
				f := newFixture(t)
				f.restart(mode)
				f.terms = family(f)
				f.reconcile(t)
				f.layer(t, "child [t2]").state = ""
				f.terms = f.terms[:c.left]
				s := f.session("repo")
				isOpened := false
				f.rex.fail = func(method string, apply func() (map[string]any, error)) (map[string]any, error) {
					if strings.Contains(method, "close") && !isOpened {
						isOpened = true
						c.open(f, s)
					}
					return apply()
				}
				f.reconcile(t)
				if !isOpened || f.session("repo") != s {
					t.Fatal("the session is gone")
				}
				for i := range c.want {
					c.want[i] = "repo|lead [t1]|" + c.want[i]
				}
				f.expect(t, c.want...)
			})
		}
	}
}

func TestAChildThatGainsCompanyMovesWhenTheWindowCloses(t *testing.T) {
	f := newFixture(t)
	f.open("mine", "mine", "child [t2]", "tiled")
	f.terms = family(f)[1:]
	f.reconcile(t)
	f.terms = append(f.terms, herdr.Terminal{Address: "t3", Name: "grandchild", Cwd: f.repo, Parent: "t2"})
	f.reconcile(t)
	f.expect(t, "mine|mine|tiled|child [t2]", "mine|mine|minimized floating|grandchild [t3]")

	f.session("mine").windows = nil
	f.terms = append(f.terms, herdr.Terminal{Address: "t4", Name: "logs", Cwd: f.repo})
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "repo|logs [t4]|tiled|logs [t4]", "repo|logs [t4]|minimized floating|child [t2]", "repo|logs [t4]|minimized floating|grandchild [t3]")
}

func TestNewParentsOpenBeforeTheirChildren(t *testing.T) {
	f := newFixture(t)
	f.terms = []herdr.Terminal{
		{Address: "t1", Name: "lead", Cwd: f.repo},
		{Address: "t10", Name: "grandchild", Cwd: f.other, Parent: "t9"},
		{Address: "t3", Name: "tool", Cwd: f.other},
		{Address: "t9", Name: "child", Cwd: f.repo, Parent: "t2"},
	}
	f.ended = []herdr.Record{{Address: "t2"}}
	f.reconcile(t)
	f.expect(t, "repo|lead [t1]|tiled|lead [t1]", "repo|lead [t1]|minimized floating|child [t9]",
		"repo|lead [t1]|minimized floating|grandchild [t10]", "other|tool [t3]|tiled|tool [t3]")
}

func TestEndedParentsLeadToTheNearestLiveAncestor(t *testing.T) {
	middle := herdr.Terminal{Address: "t2", Name: "mid", Parent: "t1"}
	labels := map[string]map[string]string{"t1": {"tree.slug": "lead"}, "t2": {"tree.slug": "mid", "tree.parent": "lead"}, "t3": {"tree.parent": "mid"}}
	for name, c := range map[string]struct {
		parent    string
		labels    map[string]map[string]string
		isRemoved bool
	}{
		"by address": {"t2", nil, false},
		"by label":   {"t9", labels, false},
		"remembered": {"t2", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.labels = c.labels
			lead := herdr.Terminal{Address: "t1", Name: "lead", Cwd: f.repo}
			grand := herdr.Terminal{Address: "t3", Name: "grand", Cwd: f.other, Parent: c.parent}
			middle.Cwd = f.repo
			want := []string{"repo|lead [t1]|tiled|lead [t1]", "repo|lead [t1]|minimized floating|grand [t3]"}
			if c.isRemoved {
				f.terms = []herdr.Terminal{lead, middle, grand}
				f.reconcile(t)
				f.session("repo").windows = nil
				f.dismissed, f.syncedOnce = map[string]bool{}, map[string]bool{}
			} else {
				f.ended = []herdr.Record{
					{Address: "t0", CreatedMS: 1, Labels: map[string]string{"tree.slug": "mid"}},
					{Address: "t2", CreatedMS: 2, Parent: "t1", Labels: c.labels["t2"]},
				}
			}
			f.terms = []herdr.Terminal{lead, grand}
			f.reconcile(t)
			f.expect(t, want...)
			if len(f.children.records) > 4 {
				t.Fatalf("unexpected records kept: %v", f.children.records)
			}
			f.terms, f.ended = []herdr.Terminal{lead}, nil
			f.reconcile(t)
			if len(f.children.records) != 1 {
				t.Fatalf("records of ended terminals without live descendants were kept: %v", f.children.records)
			}
		})
	}
}

func TestALabelAloneDoesNotMakeAChild(t *testing.T) {
	f := newFixture(t)
	f.labels = map[string]map[string]string{
		"t1": {"tree.slug": "top"},
		"t2": {"tree.slug": "lead", "tree.parent": "top"},
		"t3": {"tree.slug": "worker", "tree.parent": "lead"},
	}
	top := herdr.Terminal{Address: "t1", Name: "top", Cwd: f.other}
	lead := herdr.Terminal{Address: "t2", Name: "lead", Cwd: f.repo}
	worker := herdr.Terminal{Address: "t3", Name: "worker", Cwd: f.other, Parent: "t2"}
	f.open("repo", "notes", "notes", "tiled")
	f.terms = []herdr.Terminal{top}
	f.reconcile(t)

	call := rexAPICallFn
	rexAPICallFn = func(method string, payload any) (map[string]any, error) {
		if request, _ := payload.(map[string]any); strings.HasPrefix(method, "session.new_") && request["focus"] != false {
			t.Errorf("%s may take the focus: %v", method, request)
		}
		return call(method, payload)
	}
	f.terms = []herdr.Terminal{top, lead, worker}
	f.reconcile(t)
	want := []string{"other|top [t1]|tiled|top [t1]", "repo|notes|tiled|notes", "repo|lead [t2]|tiled|lead [t2]", "repo|lead [t2]|minimized floating|worker [t3]"}
	f.expect(t, want...)

	f.closeLayer(t, "lead [t2]")
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "other|top [t1]|tiled|top [t1]", "repo|notes|tiled|notes", "repo|lead [t2]|floating|worker [t3]")
}

func TestTheClimbEndsAtATerminalWithoutAParent(t *testing.T) {
	top := map[string]string{"tree.slug": "top"}
	lead := map[string]string{"tree.slug": "lead", "tree.parent": "top"}
	for name, c := range map[string]struct {
		ended  []herdr.Record
		lead   *herdr.Terminal
		parent string
		want   bool
	}{
		"live lead without a window":   {nil, &herdr.Terminal{Address: "t2", Name: "lead"}, "t2", false},
		"ended lead":                   {[]herdr.Record{{Address: "t2", CreatedMS: 2, Labels: lead}}, nil, "t2", false},
		"ended lead found by label":    {[]herdr.Record{{Address: "t2", CreatedMS: 2, Labels: lead}}, nil, "t9", false},
		"lead that lost its parent":    {[]herdr.Record{{Address: "t2", CreatedMS: 2, Labels: lead}, {Address: "t8", CreatedMS: 1, Parent: "t1", Labels: lead}}, nil, "t8", false},
		"lead that was given a parent": {[]herdr.Record{{Address: "t2", CreatedMS: 2, Parent: "t1", Labels: lead}, {Address: "t8", CreatedMS: 1, Labels: lead}}, nil, "t8", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.ended = c.ended
			f.labels = map[string]map[string]string{"t1": top, "t2": lead, "t3": {"tree.parent": "lead"}}
			f.terms = []herdr.Terminal{
				{Address: "t1", Name: "top", Cwd: f.other},
				{Address: "t3", Name: "worker", Cwd: f.repo, Parent: c.parent},
			}
			if c.lead != nil {
				c.lead.Cwd = f.repo
				f.terms = append(f.terms, *c.lead)
				f.dismissed["t2"], f.syncedOnce["t2"] = true, true
			}
			want := []string{"other|top [t1]|tiled|top [t1]"}
			if c.want {
				want = append(want, "other|top [t1]|minimized floating|worker [t3]")
			}
			f.reconcile(t)
			f.expect(t, want...)
			f.ended = slices.DeleteFunc(f.ended, func(record herdr.Record) bool { return record.Address != "t8" })
			f.reconcile(t)
			f.expect(t, want...)
		})
	}
}

func TestTheRepositoryFallbackSkipsTheTerminalNamedByALead(t *testing.T) {
	lead := map[string]string{"tree.slug": "lead", "tree.parent": "top"}
	for name, c := range map[string]struct {
		isLeadLive bool
		worktree   string
		want       []string
	}{
		"dismissed lead": {true, "", []string{"repo|top [t1]|tiled|top [t1]"}},
		"ended lead":     {false, "", []string{"repo|top [t1]|tiled|top [t1]"}},
		"another window": {false, "worktrees/repo/feature", []string{
			"repo|feature: else [t4]|minimized floating|worker [t3]", "repo|feature: else [t4]|tiled|feature: else [t4]", "repo|top [t1]|tiled|top [t1]",
		}},
		"shared window": {false, "repo", []string{
			"repo|repo (2)|minimized floating|worker [t3]", "repo|repo (2)|tiled|else [t4]", "repo|repo (2)|tiled|top [t1]",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.labels = map[string]map[string]string{"t1": {"tree.slug": "top"}, "t2": lead, "t3": {"tree.parent": "lead"}}
			f.terms = []herdr.Terminal{
				{Address: "t1", Name: "top", Cwd: f.repo},
				{Address: "t3", Name: "worker", Cwd: f.repo, Parent: "t2"},
			}
			if c.isLeadLive {
				f.terms = append(f.terms, herdr.Terminal{Address: "t2", Name: "lead", Cwd: f.repo})
				f.dismissed["t2"], f.syncedOnce["t2"] = true, true
			} else {
				f.ended = []herdr.Record{{Address: "t2", CreatedMS: 2, Labels: lead}}
			}
			if c.worktree != "" {
				f.terms = append(f.terms, herdr.Terminal{Address: "t4", Name: "else", Cwd: filepath.Join(filepath.Dir(f.repo), c.worktree)})
			}
			f.reconcile(t)
			f.expect(t, c.want...)
			f.ended = nil
			f.reconcile(t)
			f.expect(t, c.want...)
		})
	}
}

func TestOldRexFallsBackToFloat(t *testing.T) {
	f := newFixture(t)
	f.terms = append(family(f), herdr.Terminal{Address: "t3", Name: "second", Cwd: f.repo, Parent: "t1"})
	f.rex.fail = func(method string, apply func() (map[string]any, error)) (map[string]any, error) {
		if method == "session.set_layer_state" {
			return nil, errors.New("no handler for method (status=404 code=method_not_found)")
		}
		return apply()
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = writer
	f.reconcile(t)
	f.reconcile(t)
	os.Stderr = original
	writer.Close()
	said, _ := io.ReadAll(reader)
	f.expect(t, "repo|lead [t1]|tiled|lead [t1]", "repo|lead [t1]|floating|child [t2]", "repo|lead [t1]|floating|second [t3]")
	tried := 0
	for _, method := range f.rex.calls {
		if method == "session.set_layer_state" {
			tried++
		}
	}
	if tried != 1 || strings.Count(string(said), "cannot minimize layers") != 1 {
		t.Fatalf("tried %d times and said %q", tried, said)
	}
}

func TestAnIncompleteViewOpensAndDismissesNoChild(t *testing.T) {
	f := newFixture(t)
	f.terms = append(family(f), herdr.Terminal{Address: "t3", Name: "tool", Cwd: f.other})
	f.reconcile(t)
	want := f.shown()
	f.terms = append(f.terms, herdr.Terminal{Address: "t4", Name: "new", Cwd: f.other, Parent: "t3"})
	broken := true
	f.rex.fail = func(method string, apply func() (map[string]any, error)) (map[string]any, error) {
		if method == "session.view" && broken {
			return nil, errors.New("timeout")
		}
		return apply()
	}
	if res := f.pass(); res.OK {
		t.Fatal("expected an error")
	}
	broken = false
	f.expect(t, want...)
	if f.dismissed["t2"] || f.dismissed["t4"] {
		t.Fatalf("unexpected dismissals: %v", f.dismissed)
	}
}

func TestWindowLabelsFollowWhatIsLeft(t *testing.T) {
	f := newFixture(t)
	f.terms = []herdr.Terminal{
		{Address: "t2", Name: "kid", Cwd: f.repo, Parent: "t1"},
		{Address: "t3", Name: "other-kid", Cwd: f.repo, Parent: "t1"},
	}
	f.open("repo", "lead [t1]", "kid [t2]", "tiled")
	f.open("repo", "repo (3)", "other-kid [t3]", "tiled")
	f.reconcile(t)
	f.expect(t, "repo|kid [t2]|tiled|kid [t2]", "repo|other-kid [t3]|tiled|other-kid [t3]")

	windows := f.session("repo").windows
	windows[0].label, windows[1].label = "my notes [todo]", "my notes (3)"
	f.reconcile(t)
	f.expect(t, "repo|my notes [todo]|tiled|kid [t2]", "repo|my notes (3)|tiled|other-kid [t3]")
}

func TestRootsAreDismissedAndMovedInMinimizedMode(t *testing.T) {
	f := newFixture(t)
	f.terms = []herdr.Terminal{
		{Address: "t1", Name: "lead", Cwd: f.repo},
		{Address: "t2", Name: "tool", Cwd: f.other},
	}
	f.open("elsewhere", "lead [t1]", "lead [t1]", "tiled")
	f.reconcile(t)
	f.expect(t, "repo|lead [t1]|tiled|lead [t1]", "other|tool [t2]|tiled|tool [t2]")

	f.session("other").windows = nil
	f.reconcile(t)
	f.reconcile(t)
	f.expect(t, "repo|lead [t1]|tiled|lead [t1]")
}

func TestNothingChangesWhenLabelsAreUnknown(t *testing.T) {
	f := newFixture(t)
	f.labelsErr = errors.New("unreachable")
	f.terms = []herdr.Terminal{{Address: "t1", Name: "maybe-child", Cwd: f.repo}}
	if res := f.pass(); res.OK || len(f.rex.calls) != 0 {
		t.Fatalf("expected no Rex calls and an error, got %+v (calls %v)", res, f.rex.calls)
	}
}
