package syncer

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/reta-ygs/rex-herdr/internal/herdr"
)

type ChildMode string

const (
	ChildrenFloat     ChildMode = "float"
	ChildrenMinimized ChildMode = "minimized"

	childrenEnv      = "REX_HERDR_CHILDREN"
	slugLabel        = "tree.slug"
	parentLabel      = "tree.parent"
	parentLabelUnset = "-"

	boundsTolerance = 0.001
)

func ParseChildMode(value string) (ChildMode, error) {
	switch mode := ChildMode(value); mode {
	case "":
		return ChildrenFloat, nil
	case ChildrenFloat, ChildrenMinimized:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid %s value %q (must be float or minimized)", childrenEnv, value)
	}
}

type childPlace struct {
	window windowKey
	alone  bool
}

type unminimizedLayer struct {
	sessionID    string
	layerID      string
	bounds       []float64
	revision     float64
	isUnanswered bool
}

type Children struct {
	Mode        ChildMode
	unsupported bool
	places      map[string]childPlace
	unminimized map[string]unminimizedLayer
	records     map[string]herdr.Record
	recheck     bool
}

func NewChildren(mode ChildMode) *Children {
	return &Children{Mode: mode, places: map[string]childPlace{}, unminimized: map[string]unminimizedLayer{}, records: map[string]herdr.Record{}}
}

func (c *Children) minimized() bool {
	return c.Mode == ChildrenMinimized
}

func (c *Children) forget(addr string) {
	delete(c.places, addr)
	delete(c.unminimized, addr)
}

func (c *Children) lostWindow(addr string, windows map[windowKey]*windowInfo) bool {
	place, ok := c.places[addr]
	return ok && !place.alone && windows[place.window] == nil
}

func (c *Children) learn(live map[string]herdr.Terminal, records map[string]herdr.Record) {
	for addr, record := range records {
		c.records[addr] = record
	}
	needed := make(map[string]herdr.Record)
	for addr, term := range live {
		record := records[addr]
		record.Address, record.Parent = addr, term.Parent
		c.records[addr] = record
		needed[addr] = record
	}
	for addr := range live {
		c.walkAncestors(addr, live, func(ancestor string) { needed[ancestor] = c.records[ancestor] })
	}
	c.records = needed
}

func (c *Children) recordedParent(addr string) string {
	return strings.TrimSpace(c.records[addr].Parent)
}

func (c *Children) startedByAnother(addr string) bool {
	return c.recordedParent(addr) != ""
}

func (c *Children) named(slug string) []string {
	if slug == "" || slug == parentLabelUnset {
		return nil
	}
	var found []string
	for addr, record := range c.records {
		if strings.TrimSpace(record.Labels[slugLabel]) == slug {
			found = append(found, addr)
		}
	}
	slices.SortFunc(found, func(a, b string) int {
		return cmp.Or(cmp.Compare(c.records[b].CreatedMS, c.records[a].CreatedMS), cmp.Compare(a, b))
	})
	return found
}

func (c *Children) parentsOf(addr string, live map[string]herdr.Terminal) []string {
	address := c.recordedParent(addr)
	if address == "" {
		return nil
	}
	if _, ok := live[address]; ok {
		return []string{address}
	}
	slug := strings.TrimSpace(c.records[addr].Labels[parentLabel])
	named := c.named(slug)
	for _, other := range named {
		if _, ok := live[other]; ok && other != addr {
			return []string{other}
		}
	}
	isNamed := slices.Contains(named, address)
	if last := slices.IndexFunc(named, func(other string) bool { return !c.startedByAnother(other) }); last >= 0 {
		named = named[:last+1]
	}
	if _, ok := c.records[address]; ok && !isNamed {
		return append([]string{address}, named...)
	}
	return named
}

func (c *Children) walkAncestors(addr string, live map[string]herdr.Terminal, visit func(ancestor string)) {
	seen := map[string]bool{addr: true}
	for queue := []string{addr}; len(queue) > 0; queue = queue[1:] {
		for _, parent := range c.parentsOf(queue[0], live) {
			if !seen[parent] {
				seen[parent] = true
				visit(parent)
				queue = append(queue, parent)
			}
		}
	}
}

func (c *Children) liveAncestors(addr string, live map[string]herdr.Terminal) []string {
	var found []string
	c.walkAncestors(addr, live, func(ancestor string) {
		if _, ok := live[ancestor]; ok {
			found = append(found, ancestor)
		}
	})
	return found
}

func (c *Children) namedBeyond(addr string, live map[string]herdr.Terminal) map[string]bool {
	found := map[string]bool{}
	c.walkAncestors(addr, live, func(ancestor string) {
		if c.startedByAnother(ancestor) {
			return
		}
		for _, other := range c.named(strings.TrimSpace(c.records[ancestor].Labels[parentLabel])) {
			found[other] = true
		}
	})
	return found
}

func (c *Children) minimize(addr string, layer unminimizedLayer, summary *Summary) {
	if c.unsupported {
		return
	}
	if layer.layerID == "" {
		summary.Errors = append(summary.Errors, fmt.Sprintf("session.new_layer(%s): no layer ID in the response", addr))
		return
	}
	_, err := rexAPICallFn("session.set_layer_state", map[string]any{
		"session_id": layer.sessionID,
		"layer_id":   layer.layerID,
		"state":      "minimized",
	})
	if err == nil {
		delete(c.unminimized, addr)
		summary.MinimizedLayers++
		return
	}
	if strings.Contains(err.Error(), "method_not_found") {
		c.unsupported = true
		c.unminimized = map[string]unminimizedLayer{}
		fmt.Fprintf(os.Stderr, "hc-rex-sync: this Rex server cannot minimize layers (no session.set_layer_state); %s=%s opens children as normal floating layers until hc-rex-sync restarts\n", childrenEnv, ChildrenMinimized)
		return
	}
	summary.Errors = append(summary.Errors, fmt.Sprintf("session.set_layer_state(%s): %v", layer.layerID, err))
	layer.isUnanswered = !strings.Contains(err.Error(), "status=")
	c.unminimized[addr] = layer
	c.recheck = true
}

func (l unminimizedLayer) isUntouched(state layerState) bool {
	if state.LayerID != l.layerID || state.LayerState == "minimized" || state.LayerBlockCount != 1 || state.IsFocused {
		return false
	}
	return len(state.Bounds) != len(l.bounds) || slices.EqualFunc(state.Bounds, l.bounds, func(a, b float64) bool { return math.Abs(a-b) < boundsTolerance })
}

func (c *Children) retryMinimize(addr string, ex existingBlock, summary *Summary) {
	pending, ok := c.unminimized[addr]
	if !ok {
		return
	}
	mayHaveBeenRestored := pending.isUnanswered && ex.Revision > pending.revision+1
	if mayHaveBeenRestored || !pending.isUntouched(ex.layerState) {
		delete(c.unminimized, addr)
		return
	}
	pending.revision = ex.Revision
	c.minimize(addr, pending, summary)
}

func (c *Children) settleUnanswered() {
	for addr, pending := range c.unminimized {
		if !pending.isUnanswered {
			continue
		}
		view, err := rexAPICallFn("session.view", map[string]any{"session_id": pending.sessionID})
		if err != nil {
			continue
		}
		if !pending.isUntouched(findLayer(view, pending.layerID)) {
			delete(c.unminimized, addr)
			continue
		}
		pending.isUnanswered = false
		c.unminimized[addr] = pending
	}
}

type childPass struct {
	children       *Children
	addrs          []string
	live           map[string]herdr.Terminal
	locations      map[string]Location
	existing       map[string]existingBlock
	windows        map[windowKey]*windowInfo
	windowOrder    []windowKey
	sessionLabels  map[string]string
	shownIn        map[string]*windowInfo
	windowByLoc    map[locKey]*windowInfo
	rootsInWindow  map[windowKey][]herdr.Terminal
	closing        []existingBlock
	syncedOnce     map[string]bool
	created        map[string]int
	isDismissed    func(addr string) bool
	isViewComplete bool
}

func (p *childPass) remaining(win *windowInfo) int {
	count := win.HCBlockCount + win.NonHCBlockCount
	for _, ex := range p.closing {
		if ex.SessionID == win.SessionID && ex.WindowID == win.WindowID {
			count--
		}
	}
	return count
}

func (p *childPass) staysOpen(win *windowInfo) bool {
	for _, id := range append(slices.Clone(win.TiledBlockIDs), win.FloatingBlockIDs...) {
		if !slices.ContainsFunc(p.closing, func(ex existingBlock) bool { return ex.BlockID == id }) {
			return true
		}
	}
	return false
}

func (p *childPass) showsOnly(win *windowInfo, addrs map[string]bool) bool {
	roots := p.rootsInWindow[windowKey{SessionID: win.SessionID, WindowID: win.WindowID}]
	return len(roots) > 0 && !slices.ContainsFunc(roots, func(root herdr.Terminal) bool { return !addrs[root.Address] })
}

func (p *childPass) target(addr string) (win *windowInfo, isLater bool) {
	usable := func(candidate *windowInfo) bool {
		if candidate == nil {
			return false
		}
		if p.staysOpen(candidate) {
			return true
		}
		isLater = true
		return false
	}
	for _, ancestor := range p.children.liveAncestors(addr, p.live) {
		if candidate := p.shownIn[ancestor]; usable(candidate) {
			return candidate, false
		}
	}
	loc := p.locations[addr]
	beyond := p.children.namedBeyond(addr, p.live)
	isFree := func(candidate *windowInfo) bool {
		return candidate != nil && !p.showsOnly(candidate, beyond) && usable(candidate)
	}
	if candidate := p.windowByLoc[locKey{SessionGroup: loc.SessionGroup, WorktreeName: loc.WorktreeName}]; isFree(candidate) {
		return candidate, false
	}
	for _, key := range p.windowOrder {
		candidate := p.windows[key]
		if candidate != nil && p.sessionLabels[key.SessionID] == loc.SessionGroup && candidate.HCBlockCount > 0 && isFree(candidate) {
			return candidate, false
		}
	}
	return nil, isLater
}

func (p *childPass) run(summary *Summary) {
	inWindow := make(map[windowKey][]herdr.Terminal)
	for _, addr := range p.addrs {
		ex, ok := p.existing[addr]
		if !ok {
			continue
		}
		p.syncedOnce[addr] = true
		relabelBlock(ex, SyncWindowLabel(p.live[addr], p.locations[addr].WorktreeName), summary)
		key := windowKey{SessionID: ex.SessionID, WindowID: ex.WindowID}
		inWindow[key] = append(inWindow[key], p.live[addr])
		win := p.windows[key]
		p.shownIn[addr] = win
		p.children.places[addr] = childPlace{window: key, alone: p.remaining(win) == 1}
		p.children.retryMinimize(addr, ex, summary)
	}
	for _, addr := range p.addrs {
		if _, ok := p.existing[addr]; ok || p.isDismissed(addr) || !p.isViewComplete {
			continue
		}
		win, isLater := p.target(addr)
		if win == nil {
			p.children.recheck = p.children.recheck || isLater
			continue
		}
		p.open(addr, win, summary)
	}
	p.children.settleUnanswered()
	for key, terms := range inWindow {
		win := p.windows[key]
		if len(p.rootsInWindow[key]) > 0 {
			continue
		}
		loc := p.locations[terms[0].Address]
		if isSyncedWindowLabel(win.Label, loc, terms, p.live) {
			relabelWindow(win, SyncWorktreeWindowLabel(loc.WorktreeName, loc.SessionGroup, terms), summary)
		}
	}
}

func (p *childPass) open(addr string, win *windowInfo, summary *Summary) {
	bounds := FloatingBounds(win.FloatingCount)
	res, err := rexAPICallFn("session.new_layer", map[string]any{
		"session_id": win.SessionID,
		"window_id":  win.WindowID,
		"bounds":     bounds,
		"focus":      false,
		"layout":     buildAttachWindowLayout(p.live[addr], SyncWindowLabel(p.live[addr], p.locations[addr].WorktreeName)),
	})
	if err != nil {
		summary.Errors = append(summary.Errors, fmt.Sprintf("session.new_layer(%s): %v", win.WindowID, err))
		return
	}
	win.FloatingCount++
	win.HCBlockCount++
	summary.CreatedLayers++
	p.created[win.SessionID]++
	p.syncedOnce[addr] = true
	p.shownIn[addr] = win
	p.children.places[addr] = childPlace{window: windowKey{SessionID: win.SessionID, WindowID: win.WindowID}}
	layerID, _ := res["layer_id"].(string)
	revision, _ := res["revision"].(float64)
	p.children.minimize(addr, unminimizedLayer{sessionID: win.SessionID, layerID: layerID, bounds: bounds[:], revision: revision}, summary)
}
