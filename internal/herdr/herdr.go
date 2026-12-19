package herdr

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/reta-ygs/rex-herdr/internal/osc"
)

const (
	ansiReset = "\x1b[0m"
	ansiBold  = "\x1b[1m"
	ansiDim   = "\x1b[2m"
)

var stateColor = map[string]string{
	"blocked": "\x1b[1;33m",
	"error":   "\x1b[1;31m",
	"working": "\x1b[1;36m",
	"done":    "\x1b[1;32m",
	"idle":    "\x1b[2m",
}

// Status represents a herdr-core terminal status (either a plain state string or a rich object).
type Status struct {
	State    string `json:"state"`
	Kind     string `json:"kind,omitempty"`
	Progress *int   `json:"progress,omitempty"`
	App      string `json:"app,omitempty"`
	Title    string `json:"title,omitempty"`
	Msg      string `json:"msg,omitempty"`
}

func (s *Status) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = Status{}
		return nil
	}
	if trimmed[0] == '"' {
		var state string
		if err := json.Unmarshal(trimmed, &state); err != nil {
			return err
		}
		*s = Status{State: state}
		return nil
	}
	type alias Status
	var obj alias
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	*s = Status(obj)
	return nil
}

type Terminal struct {
	Address string            `json:"address"`
	Name    string            `json:"name"`
	Where   string            `json:"where"`
	Agent   string            `json:"agent"`
	Cwd     string            `json:"cwd"`
	State   string            `json:"state"`
	Title   string            `json:"title"`
	Parent  string            `json:"parent,omitempty"`
	Labels  map[string]string `json:"labels"`
	Status  *Status           `json:"status"`
}

func (t Terminal) DisplayName() string {
	if t.Name != "" {
		return t.Name
	}
	if t.Labels != nil && t.Labels["where"] != "" {
		return t.Labels["where"]
	}
	if t.Where != "" {
		return t.Where
	}
	if t.Address != "" {
		return t.Address
	}
	return "terminal"
}

func (t Terminal) EffectiveStatus() *Status {
	if t.Status != nil && t.Status.State != "" {
		return t.Status
	}
	return nil
}

func StatusRank(st *Status) int {
	if st == nil {
		return 99
	}
	return osc.StatusRank(st.State)
}

type lsResponse struct {
	Terminals []Terminal `json:"terminals"`
}

func ListTerminals() ([]Terminal, error) {
	cmd := exec.Command("hc", "--json", "ls")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	var resp lsResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return nil, err
	}
	return resp.Terminals, nil
}

func LookupTerminalCwd(target string) string {
	terms, err := ListTerminals()
	if err != nil {
		return ""
	}
	for _, matchByName := range []bool{false, true} {
		for _, t := range terms {
			matched := (!matchByName && t.Address == target) || (matchByName && t.Name == target)
			if !matched || t.Cwd == "" {
				continue
			}
			info, err := os.Stat(t.Cwd)
			if err != nil || !info.IsDir() {
				continue
			}
			if resolved, err := filepath.EvalSymlinks(t.Cwd); err == nil {
				return resolved
			}
			return t.Cwd
		}
	}
	return ""
}

func InRex() bool {
	if os.Getenv("REX_SESSION") == "" && os.Getenv("REX_BLOCK") == "" {
		return false
	}
	_, err := exec.LookPath("rex")
	return err == nil
}

func selectOpenedTab(clientID, sessionID string, output []byte) {
	if clientID == "" {
		return
	}
	var opened struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	if json.Unmarshal(output, &opened) != nil {
		return
	}
	if opened.WindowID != "" && sessionID != "" {
		selectClientWindow(clientID, sessionID, opened.WindowID)
		return
	}
	if len(opened.BlockIDs) == 0 || opened.BlockIDs[0] == "" {
		return
	}
	payload, _ := json.Marshal(map[string][]string{"kinds": {"block"}, "queries": opened.BlockIDs[:1]})
	out, err := exec.Command("rex", "--autostart=false", "--timeout", "5s", "api", "call", "target.resolve", string(payload)).Output()
	var resolved struct {
		Results []struct {
			Target struct {
				SessionID string `json:"session_id"`
				WindowID  string `json:"window_id"`
			} `json:"target"`
		} `json:"results"`
	}
	if err != nil || json.Unmarshal(out, &resolved) != nil || len(resolved.Results) != 1 {
		return
	}
	target := resolved.Results[0].Target
	selectClientWindow(clientID, target.SessionID, target.WindowID)
}

func selectClientWindow(clientID, sessionID, windowID string) {
	if clientID == "" || sessionID == "" || windowID == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"client_id":  clientID,
		"action":     "session.select",
		"args":       map[string]string{"session_id": sessionID, "window_id": windowID},
		"timeout_ms": 3000,
	})
	if err := exec.Command("rex", "--autostart=false", "--timeout", "5s", "api", "call", "client.perform", string(payload)).Run(); err != nil {
		fmt.Fprintf(os.Stderr, "worktree opened but client tab selection failed: %v\n", err)
	}
}

// FocusExistingWindow focuses an already-open Rex block or window whose label ends with [addr].
func FocusExistingWindow(sessionID, clientID, addr string) bool {
	if !InRex() || addr == "" {
		return false
	}
	if sessionID == "" {
		sessionID = os.Getenv("REX_SESSION")
	}
	if sessionID == "" {
		return false
	}
	payload, _ := json.Marshal(map[string]string{"session_id": sessionID})
	out, err := exec.Command("rex", "--autostart=false", "--timeout", "5s", "api", "call", "session.view", string(payload)).Output()
	if err != nil {
		return false
	}
	var view struct {
		Windows []struct {
			WindowID string `json:"window_id"`
			Label    string `json:"label"`
			Layers   []struct {
				Blocks []struct {
					BlockID string `json:"block_id"`
					Label   string `json:"label"`
				} `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(out, &view); err != nil {
		return false
	}
	suffix := "[" + addr + "]"
	for _, w := range view.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if strings.HasSuffix(b.Label, suffix) && b.BlockID != "" {
					focusPayload, _ := json.Marshal(map[string]string{
						"session_id": sessionID,
						"block_id":   b.BlockID,
					})
					if exec.Command("rex", "--autostart=false", "--timeout", "5s", "api", "call", "session.focus_block", string(focusPayload)).Run() == nil {
						selectClientWindow(clientID, sessionID, w.WindowID)
						return true
					}
				}
			}
		}
		if strings.HasSuffix(w.Label, suffix) && w.WindowID != "" {
			focusPayload, _ := json.Marshal(map[string]string{
				"session_id": sessionID,
				"window_id":  w.WindowID,
			})
			if exec.Command("rex", "--autostart=false", "--timeout", "5s", "api", "call", "session.focus_window", string(focusPayload)).Run() == nil {
				selectClientWindow(clientID, sessionID, w.WindowID)
				return true
			}
		}
	}
	return false
}

func OpenInRexOrHere(cmd []string, label, cwd, split, anchorBlock, sessionID, clientID string, here bool) int {
	if len(cmd) == 0 {
		return 1
	}
	if here || !InRex() {
		if cwd != "" {
			_ = os.Chdir(cwd)
		}
		bin, err := exec.LookPath(cmd[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", cmd[0], err)
			return 127
		}
		if err := syscall.Exec(bin, cmd, os.Environ()); err != nil {
			fmt.Fprintf(os.Stderr, "exec %s: %v\n", cmd[0], err)
			return 1
		}
		return 0
	}
	if sessionID == "" {
		sessionID = os.Getenv("REX_SESSION")
	}
	// When opening a new window and we know the session ID, call session.new_window directly
	// so window_label and block.label are set atomically with [addr] before hc-rex-sync runs.
	if split == "" && sessionID != "" {
		options := map[string]any{"command": cmd}
		if cwd != "" {
			options["cwd"] = cwd
		}
		payload, _ := json.Marshal(map[string]any{
			"session_id":   sessionID,
			"window_label": label,
			"focus":        true,
			"layout": map[string]any{
				"block": map[string]any{
					"flavor":  "com.superlogical.terminal.shell",
					"label":   label,
					"options": options,
				},
			},
		})
		c := exec.Command("rex", "--autostart=false", "api", "call", "session.new_window", string(payload))
		c.Stdin = os.Stdin
		c.Stderr = os.Stderr
		if out, err := c.Output(); err == nil {
			selectOpenedTab(clientID, sessionID, out)
			return 0
		}
	}
	rexArgs := []string{"run", "--json", "--label", label}
	if sessionID != "" {
		rexArgs = append(rexArgs, "--session", sessionID)
	}
	if split != "" {
		rexArgs = append(rexArgs, "--split", split)
		if anchorBlock != "" {
			rexArgs = append(rexArgs, "--block", anchorBlock)
		}
	}
	if cwd != "" {
		rexArgs = append(rexArgs, "--cwd", cwd)
	}
	rexArgs = append(rexArgs, "--")
	rexArgs = append(rexArgs, cmd...)
	c := exec.Command("rex", rexArgs...)
	var stdout bytes.Buffer
	c.Stdin = os.Stdin
	c.Stdout = &stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		return exitCode(err)
	}
	selectOpenedTab(clientID, sessionID, stdout.Bytes())
	return 0
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func FzfPick(lines []string, prompt, header string) (string, bool) {
	cmd := exec.Command("fzf", "--layout=reverse", "--prompt="+prompt, "--delimiter=\t", "--header="+header)
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "", false
	}
	if idx := strings.IndexByte(s, '\t'); idx >= 0 {
		return s[:idx], true
	}
	return s, true
}

const NewBranchSentinel = "(new branch)"

func fuzzyMatchScore(candidate, query string) (int, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 0, true
	}
	c := strings.ToLower(candidate)
	if c == q {
		return 0, true
	}
	if strings.HasPrefix(c, q) {
		return 1, true
	}
	if strings.Contains(c, q) {
		return 2, true
	}
	qi := 0
	qRunes := []rune(q)
	for _, r := range c {
		if r == qRunes[qi] {
			qi++
			if qi == len(qRunes) {
				return 3, true
			}
		}
	}
	return 0, false
}

// FilterNewDefaultCandidates always places "(new branch)" at the top of the list
// followed by existing candidate lines whose first tab-delimited field fuzzy-matches query.
func FilterNewDefaultCandidates(lines []string, query string) []string {
	q := strings.TrimSpace(query)
	firstLine := NewBranchSentinel + "\tType a branch name and press Enter"
	if q != "" {
		firstLine = fmt.Sprintf("%s\tCreate new branch %q", NewBranchSentinel, q)
	}
	type scored struct {
		line  string
		score int
	}
	matched := make([]scored, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key := line
		if idx := strings.IndexByte(line, '\t'); idx >= 0 {
			key = line[:idx]
		}
		if sc, ok := fuzzyMatchScore(key, q); ok {
			matched = append(matched, scored{line: line, score: sc})
		}
	}
	if q != "" {
		sort.SliceStable(matched, func(i, j int) bool {
			return matched[i].score < matched[j].score
		})
	}
	out := make([]string, 0, len(matched)+1)
	out = append(out, firstLine)
	for _, m := range matched {
		out = append(out, m.line)
	}
	return out
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// FzfPickNewOrExisting runs fzf with "(new branch)" pinned at the top as the default
// even while the user types a branch name. Moving the cursor down selects an existing
// candidate instead.
// Returns (value, isNew, ok).
func FzfPickNewOrExisting(lines []string, prompt, header string) (string, bool, bool) {
	tmpFile, err := os.CreateTemp("", "hc-rex-wt-*")
	if err != nil {
		return "", false, false
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	_, _ = tmpFile.WriteString(strings.Join(lines, "\n") + "\n")
	_ = tmpFile.Close()

	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "hc-rex"
	}
	reloadCmd := fmt.Sprintf("change:reload:%s wt-filter %s {q}", shellSingleQuote(exe), shellSingleQuote(tmpPath))

	cmd := exec.Command(
		"fzf",
		"--disabled",
		"--layout=reverse",
		"--print-query",
		"--prompt="+prompt,
		"--delimiter=\t",
		"--header="+header,
		"--bind", reloadCmd,
	)
	initial := FilterNewDefaultCandidates(lines, "")
	cmd.Stdin = strings.NewReader(strings.Join(initial, "\n") + "\n")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return "", false, false
		}
	}
	rawLines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	query := ""
	selection := ""
	if len(rawLines) >= 1 {
		query = strings.TrimSpace(rawLines[0])
	}
	if len(rawLines) >= 2 {
		selection = strings.TrimSpace(rawLines[1])
	}
	selectedKey := selection
	if idx := strings.IndexByte(selection, '\t'); idx >= 0 {
		selectedKey = selection[:idx]
	}
	if selectedKey == "" || selectedKey == NewBranchSentinel {
		return query, true, true
	}
	return selectedKey, false, true
}

func AttachBinary() string {
	if p, err := exec.LookPath("hc-rex-attach"); err == nil {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "hc-rex"
}

func AttachCommand(addr string) []string {
	if p, err := exec.LookPath("hc-rex-attach"); err == nil {
		return []string{p, addr}
	}
	if exe, err := os.Executable(); err == nil {
		return []string{exe, "attach", addr}
	}
	return []string{"hc-rex", "attach", addr}
}

func WatchCommand(noScreen bool) []string {
	var cmd []string
	if p, err := exec.LookPath("hc-rex-watch"); err == nil {
		cmd = []string{p}
	} else if exe, err := os.Executable(); err == nil {
		cmd = []string{exe, "watch"}
	} else {
		cmd = []string{"hc-rex", "watch"}
	}
	if noScreen {
		cmd = append(cmd, "--no-screen")
	}
	return cmd
}

type eventEnvelope struct {
	Terminals []Terminal `json:"terminals"`
	Params    *struct {
		Type     string          `json:"type"`
		Terminal string          `json:"terminal"`
		Data     json.RawMessage `json:"data"`
	} `json:"params"`
}

func Attach(terminal string, observe bool, history *int) int {
	sink := osc.OpenSink(true)
	defer sink.Close()

	var (
		mu            sync.Mutex
		lastPayload   string
		lastNotifyKey string
		stopCh        = make(chan struct{})
		evCmd         *exec.Cmd
	)

	emit := func(st *Status, label string, notify bool) {
		var payload string
		var notifyPayload string
		var notifyKey string
		if st != nil && osc.IsValidState(st.State) {
			app := st.App
			if app == "" {
				app = "herdr"
			}
			title := st.Title
			if title == "" {
				title = label
			}
			payload = osc.Format7501(osc.Params{
				State:    st.State,
				Kind:     st.Kind,
				Progress: st.Progress,
				App:      app,
				Title:    title,
				Msg:      st.Msg,
			})
			if st.State == "blocked" || st.State == "error" {
				body := st.Msg
				if body == "" {
					if st.State == "blocked" && st.Kind != "" {
						body = fmt.Sprintf("Waiting for %s", st.Kind)
					} else if st.State == "blocked" {
						body = "Waiting for input"
					} else {
						body = "Error"
					}
				}
				notifyTitle := title
				if app != "" && app != "herdr" && !strings.Contains(strings.ToLower(notifyTitle), strings.ToLower(app)) {
					notifyTitle = app + ": " + notifyTitle
				}
				notifyKey = st.State + "|" + st.Kind + "|" + body
				if notify {
					notifyPayload = osc.Format777(notifyTitle, body)
				}
			}
		} else {
			payload = osc.Format7501(osc.Params{State: "clear"})
		}
		mu.Lock()
		defer mu.Unlock()
		if payload != lastPayload {
			sink.WriteString(payload)
			lastPayload = payload
		}
		if notifyKey == "" {
			lastNotifyKey = ""
		} else if notifyPayload != "" && notifyKey != lastNotifyKey {
			sink.WriteString(notifyPayload)
			lastNotifyKey = notifyKey
		} else if !notify {
			lastNotifyKey = notifyKey
		}
	}

	evCmd = exec.Command("hc", "events", "--json", "--terminal", terminal)
	stdout, err := evCmd.StdoutPipe()
	if err == nil && evCmd.Start() == nil {
		go func() {
			label := terminal
			scanner := bufio.NewScanner(stdout)
			scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for scanner.Scan() {
				select {
				case <-stopCh:
					return
				default:
				}
				line := strings.TrimSpace(scanner.Text())
				if line == "" {
					continue
				}
				var env eventEnvelope
				if err := json.Unmarshal([]byte(line), &env); err != nil {
					continue
				}
				if env.Terminals != nil {
					for _, t := range env.Terminals {
						label = t.DisplayName()
						emit(t.EffectiveStatus(), label, false)
					}
					continue
				}
				if env.Params == nil {
					continue
				}
				switch env.Params.Type {
				case "status":
					var data struct {
						Status *Status `json:"status"`
					}
					if err := json.Unmarshal(env.Params.Data, &data); err == nil {
						var st *Status
						if data.Status != nil && data.Status.State != "" {
							st = data.Status
						}
						emit(st, label, true)
					}
				case "finished", "removed":
					emit(nil, label, false)
				}
			}
		}()
	} else {
		evCmd = nil
	}

	attachArgs := []string{"attach"}
	if observe {
		attachArgs = append(attachArgs, "--observe")
	}
	if history != nil {
		attachArgs = append(attachArgs, "--history", strconv.Itoa(*history))
	}
	attachArgs = append(attachArgs, terminal)

	attachCmd := exec.Command("hc", attachArgs...)
	attachCmd.Stdin = os.Stdin
	attachCmd.Stdout = os.Stdout
	attachCmd.Stderr = os.Stderr
	runErr := attachCmd.Run()

	close(stopCh)
	if evCmd != nil && evCmd.Process != nil {
		_ = evCmd.Process.Signal(syscall.SIGTERM)
		_ = evCmd.Wait()
	}
	sink.WriteString(osc.Format7501(osc.Params{State: "clear"}))
	return exitCode(runErr)
}

func renderWatchScreen(terminals map[string]*Terminal) string {
	live := make([]*Terminal, 0, len(terminals))
	for _, t := range terminals {
		if t.State == "live" {
			live = append(live, t)
		}
	}
	sort.Slice(live, func(i, j int) bool {
		ri, rj := StatusRank(live[i].EffectiveStatus()), StatusRank(live[j].EffectiveStatus())
		if ri != rj {
			return ri < rj
		}
		return live[i].Address < live[j].Address
	})

	counts := map[string]int{"blocked": 0, "error": 0, "working": 0, "done": 0, "idle": 0}
	for _, t := range live {
		st := t.EffectiveStatus()
		state := "idle"
		if st != nil {
			state = st.State
		}
		if _, ok := counts[state]; ok {
			counts[state]++
		}
	}

	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J\n")
	fmt.Fprintf(&b, "%sherdr-core watch%s  %sblocked:%d%s  %serror:%d%s  %sworking:%d%s  %sdone:%d%s  %slive:%d%s\n",
		ansiBold, ansiReset,
		stateColor["blocked"], counts["blocked"], ansiReset,
		stateColor["error"], counts["error"], ansiReset,
		stateColor["working"], counts["working"], ansiReset,
		stateColor["done"], counts["done"], ansiReset,
		ansiDim, len(live), ansiReset,
	)
	fmt.Fprintf(&b, "%sRex keys: ctrl+g N (new here) | ctrl+g t (worktree) | ctrl+g x (remove wt)%s\n\n",
		ansiDim, ansiReset)

	for _, t := range live {
		st := t.EffectiveStatus()
		state := "idle"
		if st != nil {
			state = st.State
		}
		color := stateColor[state]
		detail := ""
		if st != nil {
			var extra []string
			if st.Kind != "" {
				extra = append(extra, st.Kind)
			}
			if st.App != "" {
				extra = append(extra, st.App)
			}
			if st.Msg != "" {
				extra = append(extra, st.Msg)
			}
			if len(extra) > 0 {
				detail = "  " + strings.Join(extra, " / ")
			}
		}
		fmt.Fprintf(&b, "  %s%-7s%s  %-6s  %s%s%s%s\n",
			color, state, ansiReset, t.Address, t.DisplayName(), ansiDim, detail, ansiReset)
	}
	if len(live) == 0 {
		fmt.Fprintf(&b, "  %s(no live herdr-core terminals)%s\n", ansiDim, ansiReset)
	}
	return b.String()
}

func Watch(noScreen bool) int {
	sink := osc.OpenSink(false)
	defer sink.Close()

	terminals := make(map[string]*Terminal)
	emitted := make(map[string]string)
	lastRoot := ""

	syncRexStatus := func() {
		live := make([]*Terminal, 0, len(terminals))
		for _, t := range terminals {
			if t.State == "live" {
				live = append(live, t)
			}
		}
		activeIDs := make(map[string]bool)
		for _, t := range live {
			if t.Address == "" {
				continue
			}
			st := t.EffectiveStatus()
			if st == nil || !osc.IsValidState(st.State) || st.State == "idle" {
				continue
			}
			activeIDs[t.Address] = true
			app := st.App
			if app == "" {
				app = "herdr"
			}
			title := st.Title
			if title == "" {
				title = t.DisplayName()
			}
			payload := osc.Format7501(osc.Params{
				RecordID: t.Address,
				State:    st.State,
				Kind:     st.Kind,
				Progress: st.Progress,
				App:      app,
				Title:    title,
				Msg:      st.Msg,
			})
			if emitted[t.Address] != payload {
				sink.WriteString(payload)
				emitted[t.Address] = payload
			}
		}

		for staleID := range emitted {
			if !activeIDs[staleID] {
				sink.WriteString(osc.Format7501(osc.Params{RecordID: staleID, State: "clear"}))
				delete(emitted, staleID)
			}
		}

		var topTerm *Terminal
		topRank := 99
		counts := map[string]int{"blocked": 0, "error": 0, "working": 0, "done": 0}
		order := []string{"blocked", "error", "working", "done"}
		for _, t := range live {
			st := t.EffectiveStatus()
			r := StatusRank(st)
			if st != nil {
				if _, ok := counts[st.State]; ok {
					counts[st.State]++
				}
			}
			if r < topRank || (r == topRank && topTerm != nil && t.Address < topTerm.Address) {
				topRank = r
				topTerm = t
			}
		}

		var rootPayload string
		if topTerm != nil && topRank <= 4 {
			st := topTerm.EffectiveStatus()
			state := "idle"
			kind := ""
			msg := fmt.Sprintf("%s %s", topTerm.Address, topTerm.DisplayName())
			if st != nil {
				state = st.State
				if state == "blocked" {
					kind = st.Kind
				}
				if st.Msg != "" {
					msg += " - " + st.Msg
				}
			}
			var summary []string
			for _, k := range order {
				if counts[k] > 0 {
					summary = append(summary, fmt.Sprintf("%s:%d", k, counts[k]))
				}
			}
			title := strings.Join(summary, " ")
			if title == "" {
				title = "herdr"
			}
			rootPayload = osc.Format7501(osc.Params{
				State: state,
				Kind:  kind,
				App:   "herdr",
				Title: title,
				Msg:   msg,
			})
		} else {
			rootPayload = osc.Format7501(osc.Params{
				State: "idle",
				App:   "herdr",
				Title: fmt.Sprintf("live:%d", len(live)),
			})
		}

		if rootPayload != lastRoot {
			sink.WriteString(rootPayload)
			lastRoot = rootPayload
		}

		if !noScreen {
			sink.WriteString(renderWatchScreen(terminals))
		}
	}

	cmd := exec.Command("hc", "events", "--json")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hc events pipe failed: %v\n", err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "hc events start failed: %v\n", err)
		return 1
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env eventEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		if env.Terminals != nil {
			clear(terminals)
			for i := range env.Terminals {
				t := env.Terminals[i]
				if t.Address != "" {
					terminals[t.Address] = &t
				}
			}
			syncRexStatus()
			continue
		}
		if env.Params == nil || env.Params.Terminal == "" {
			continue
		}
		addr := env.Params.Terminal
		switch env.Params.Type {
		case "created":
			var t Terminal
			if err := json.Unmarshal(env.Params.Data, &t); err == nil {
				if t.Address == "" {
					t.Address = addr
				}
				terminals[addr] = &t
			}
		case "status":
			var data struct {
				Status *Status `json:"status"`
			}
			if err := json.Unmarshal(env.Params.Data, &data); err == nil {
				entry := terminals[addr]
				if entry == nil {
					entry = &Terminal{Address: addr, State: "live"}
					terminals[addr] = entry
				}
				entry.Status = data.Status
			}
		case "labels":
			var labels map[string]string
			if err := json.Unmarshal(env.Params.Data, &labels); err == nil {
				entry := terminals[addr]
				if entry == nil {
					entry = &Terminal{Address: addr, State: "live"}
					terminals[addr] = entry
				}
				entry.Labels = labels
			}
		case "title":
			var data struct {
				Title string `json:"title"`
			}
			if err := json.Unmarshal(env.Params.Data, &data); err == nil {
				entry := terminals[addr]
				if entry == nil {
					entry = &Terminal{Address: addr, State: "live"}
					terminals[addr] = entry
				}
				entry.Title = data.Title
			}
		case "finished":
			if entry := terminals[addr]; entry != nil {
				entry.State = "finished"
				entry.Status = nil
			}
		case "removed":
			delete(terminals, addr)
		default:
			continue
		}
		syncRexStatus()
	}

	signal.Stop(sigCh)
	_ = cmd.Wait()
	for rid := range emitted {
		sink.WriteString(osc.Format7501(osc.Params{RecordID: rid, State: "clear"}))
	}
	sink.WriteString(osc.Format7501(osc.Params{State: "clear"}))
	return 0
}

func Pick(split, anchorBlock, sessionID string, here bool) int {
	terms, err := ListTerminals()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	if len(terms) == 0 {
		fmt.Fprintln(os.Stderr, "no live herdr-core terminals")
		return 1
	}
	sort.Slice(terms, func(i, j int) bool {
		ri, rj := StatusRank(terms[i].EffectiveStatus()), StatusRank(terms[j].EffectiveStatus())
		if ri != rj {
			return ri < rj
		}
		return terms[i].Address < terms[j].Address
	})

	byAddr := make(map[string]Terminal, len(terms))
	lines := make([]string, 0, len(terms))
	for _, t := range terms {
		byAddr[t.Address] = t
		st := "-"
		if eff := t.EffectiveStatus(); eff != nil {
			st = eff.State
		}
		lines = append(lines, fmt.Sprintf("%s\t%-8s\t%s\t%s\t%s", t.Address, st, t.DisplayName(), t.Agent, t.Cwd))
	}

	chosenAddr, ok := FzfPick(lines, "herdr> ", "ADDR    STATUS   NAME / WHERE")
	if !ok {
		return 0
	}
	chosen, ok := byAddr[chosenAddr]
	if !ok {
		return 1
	}
	return OpenInRexOrHere(AttachCommand(chosenAddr), fmt.Sprintf("%s [%s]", chosen.DisplayName(), chosenAddr), chosen.Cwd, split, anchorBlock, sessionID, "", here)
}

func TerminalRunArgs(name, cwd string, command []string) []string {
	args := []string{"--json", "run", "--bg"}
	if os.Getenv("REX_HERDR_KEEP") != "0" {
		args = append(args, "--keep")
	}
	if name != "" {
		args = append(args, "--name", name)
	}
	if cwd != "" {
		args = append(args, "--cwd", cwd)
	}
	return append(args, command...)
}

func NewTerminal(name, cwd, split, sessionID string, here bool, command []string) int {
	if len(command) == 0 {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		command = []string{shell}
	}
	cmd := exec.Command("hc", TerminalRunArgs(name, cwd, command)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "hc run failed"
		}
		fmt.Fprintln(os.Stderr, msg)
		return exitCode(err)
	}
	var created Terminal
	if err := json.Unmarshal(stdout.Bytes(), &created); err != nil || created.Address == "" {
		fmt.Fprintf(os.Stderr, "unexpected hc run output: %s\n", strings.TrimSpace(stdout.String()))
		return 1
	}
	label := name
	if label == "" {
		label = created.Address
	}
	targetCwd := cwd
	if targetCwd == "" {
		targetCwd = created.Cwd
	}
	return OpenInRexOrHere(AttachCommand(created.Address), fmt.Sprintf("%s [%s]", label, created.Address), targetCwd, split, "", sessionID, "", here)
}

func WatchLaunch(split string, here, noScreen bool) int {
	return OpenInRexOrHere(WatchCommand(noScreen), "hc:watch", "", split, "", "", "", here)
}
