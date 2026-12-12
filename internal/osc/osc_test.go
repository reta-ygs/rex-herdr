package osc

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestFormat7501(t *testing.T) {
	prog := 42
	got := Format7501(Params{
		RecordID: "t1",
		State:    "blocked",
		Kind:     "permission",
		Progress: &prog,
		App:      "my app!",
		Title:    "line1\nline2",
		Msg:      "Approve 1",
	})
	wantTitle := base64.StdEncoding.EncodeToString([]byte("line1 line2"))
	wantMsg := base64.StdEncoding.EncodeToString([]byte("Approve 1"))
	want := "\x1b]7501;id=t1:state=blocked:kind=permission:progress=42:app=my-app:title=" + wantTitle + ":msg=" + wantMsg + "\x1b\\"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFormat7501ClearAndInvalid(t *testing.T) {
	got := Format7501(Params{RecordID: "t1", State: "clear", App: "ignored", Msg: "ignored"})
	if got != "\x1b]7501;id=t1:state=clear\x1b\\" {
		t.Fatalf("unexpected clear payload: %q", got)
	}

	fallback := Format7501(Params{State: "bogus"})
	if !strings.Contains(fallback, "state=idle") {
		t.Fatalf("expected bogus state to fall back to idle, got %q", fallback)
	}
}

func TestFormat777(t *testing.T) {
	got := Format777("antigravity; tab\n1", "Approve:\x1b[31m git push\x07")
	want := "\x1b]777;notify;antigravity tab 1;Approve:[31m git push\x1b\\"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
