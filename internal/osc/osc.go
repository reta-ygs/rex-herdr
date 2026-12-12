package osc

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
)

var (
	tokenRe = regexp.MustCompile(`[^A-Za-z0-9._/@+-]+`)

	validStates = map[string]bool{
		"idle":    true,
		"working": true,
		"done":    true,
		"blocked": true,
		"error":   true,
		"clear":   true,
	}
	validKinds = map[string]bool{
		"permission": true,
		"question":   true,
		"auth":       true,
	}
	statusRanks = map[string]int{
		"blocked": 1,
		"error":   2,
		"working": 3,
		"done":    4,
		"idle":    5,
	}
)

// Params represents an OSC 7501 program status payload.
type Params struct {
	State    string
	RecordID string
	Kind     string
	Progress *int
	App      string
	Title    string
	Msg      string
}

func IsValidState(state string) bool {
	return validStates[state]
}

func StatusRank(state string) int {
	if state == "" {
		return 99
	}
	if r, ok := statusRanks[state]; ok {
		return r
	}
	return 50
}

func SanitizeToken(value string) string {
	s := strings.TrimSpace(value)
	if s == "" {
		return ""
	}
	cleaned := strings.Trim(tokenRe.ReplaceAllString(s, "-"), "-")
	return cleaned
}

func EncodeB64(value string) string {
	if value == "" {
		return ""
	}
	lines := strings.FieldsFunc(value, func(r rune) bool { return r == '\r' || r == '\n' })
	oneLine := strings.TrimSpace(strings.Join(lines, " "))
	if oneLine == "" {
		return ""
	}
	return base64.StdEncoding.EncodeToString([]byte(oneLine))
}

func Format7501(p Params) string {
	state := p.State
	if !validStates[state] {
		state = "idle"
	}
	parts := make([]string, 0, 7)
	if id := SanitizeToken(p.RecordID); id != "" {
		parts = append(parts, "id="+id)
	}
	parts = append(parts, "state="+state)
	if state != "clear" {
		if state == "blocked" && validKinds[p.Kind] {
			parts = append(parts, "kind="+p.Kind)
		}
		if (state == "working" || state == "blocked") && p.Progress != nil && *p.Progress >= 0 && *p.Progress <= 100 {
			parts = append(parts, fmt.Sprintf("progress=%d", *p.Progress))
		}
		if app := SanitizeToken(p.App); app != "" {
			parts = append(parts, "app="+app)
		}
		if title := EncodeB64(p.Title); title != "" {
			parts = append(parts, "title="+title)
		}
		if msg := EncodeB64(p.Msg); msg != "" {
			parts = append(parts, "msg="+msg)
		}
	}
	return "\x1b]7501;" + strings.Join(parts, ":") + "\x1b\\"
}

func sanitizeOSC777Text(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r == ';' || r == '\r' || r == '\n' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Format777 formats an OSC 777 desktop notification sequence recognized by Rex.
func Format777(title, body string) string {
	t := sanitizeOSC777Text(title)
	b := sanitizeOSC777Text(body)
	if t == "" {
		t = "herdr"
	}
	if b == "" {
		b = "Waiting for input"
	}
	return "\x1b]777;notify;" + t + ";" + b + "\x1b\\"
}

// Sink writes OSC sequences and optional terminal output safely from multiple goroutines.
type Sink struct {
	mu    sync.Mutex
	w     io.Writer
	close func() error
}

func OpenSink(preferTTY bool) *Sink {
	if preferTTY {
		if f, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
			return &Sink{w: f, close: f.Close}
		}
	}
	return &Sink{w: os.Stdout}
}

func (s *Sink) WriteString(payload string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = io.WriteString(s.w, payload)
}

func (s *Sink) Close() {
	if s.close != nil {
		_ = s.close()
	}
}
