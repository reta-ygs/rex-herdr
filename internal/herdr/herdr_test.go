package herdr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTerminalRunArgs(t *testing.T) {
	t.Setenv("REX_HERDR_KEEP", "")
	command := []string{"editor", "two words"}
	got := TerminalRunArgs("work", "/project", command)
	want := []string{"--json", "run", "--bg", "--keep", "--name", "work", "--cwd", "/project", "editor", "two words"}
	if !slices.Equal(got, want) {
		t.Fatalf("default args = %q, want %q", got, want)
	}

	t.Setenv("REX_HERDR_KEEP", "0")
	got = TerminalRunArgs("", "", command)
	want = []string{"--json", "run", "--bg", "editor", "two words"}
	if !slices.Equal(got, want) {
		t.Fatalf("opt-out args = %q, want %q", got, want)
	}
}

func TestFilterNewDefaultCandidates(t *testing.T) {
	candidates := []string{
		"herdr-rex\t[worktree] clean (t2g4)",
		"fix-typo\t[branch]",
		"feat/fix-login\t[branch]",
		"main\t[branch]",
	}

	// Empty query: (new branch) first, all candidates follow in original order.
	got := FilterNewDefaultCandidates(candidates, "")
	if len(got) != 5 {
		t.Fatalf("len(got) = %d, want 5: %v", len(got), got)
	}
	if !strings.HasPrefix(got[0], NewBranchSentinel+"\t") {
		t.Fatalf("first item = %q, want prefix %q", got[0], NewBranchSentinel)
	}
	if got[1] != candidates[0] {
		t.Fatalf("second item = %q, want %q", got[1], candidates[0])
	}

	// Typing "fix": (new branch) stays at index 0, followed by prefix then substring matches.
	got = FilterNewDefaultCandidates(candidates, "fix")
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3: %v", len(got), got)
	}
	if got[0] != `(new branch)	Create new branch "fix"` {
		t.Fatalf("first item = %q", got[0])
	}
	if got[1] != "fix-typo\t[branch]" {
		t.Fatalf("second item = %q, want prefix match fix-typo", got[1])
	}
	if got[2] != "feat/fix-login\t[branch]" {
		t.Fatalf("third item = %q, want substring match feat/fix-login", got[2])
	}

	// Non-matching query: only (new branch) remains at index 0.
	got = FilterNewDefaultCandidates(candidates, "brand-new")
	if len(got) != 1 || got[0] != `(new branch)	Create new branch "brand-new"` {
		t.Fatalf("unexpected non-matching output: %v", got)
	}
}

func TestWorktreeTabSelection(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  *"run --json"*) echo '{"block_ids":["split-pane"]}' ;;
  *target.resolve*split-pane*) echo '{"results":[{"target":{"session_id":"session","window_id":"split-tab"}}]}' ;;
  *session.new_window*) echo '{"window_id":"new"}' ;;
  *session.view*) echo '{"windows":[{"window_id":"existing","layers":[{"blocks":[{"block_id":"pane","label":"task [addr]"}]}]}]}' ;;
  *session.focus_block*) exit 0 ;;
  *client.perform*) printf '%s' "$7" > "$REX_TEST_LOG" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "request")
	t.Setenv("REX_TEST_LOG", log)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BLOCK", "source")
	check := func(window string) {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		var request struct {
			ClientID string            `json:"client_id"`
			Action   string            `json:"action"`
			Args     map[string]string `json:"args"`
		}
		if err := json.Unmarshal(data, &request); err != nil {
			t.Fatal(err)
		}
		if request.ClientID != "caller" || request.Action != "session.select" || request.Args["session_id"] != "session" || request.Args["window_id"] != window {
			t.Fatalf("wrong tab selection: %s", data)
		}
	}
	if OpenInRexOrHere([]string{"sh"}, "task", "", "", "", "session", "caller", false) != 0 {
		t.Fatal("open failed")
	}
	check("new")
	if OpenInRexOrHere([]string{"sh"}, "task", "", "right", "", "session", "caller", false) != 0 {
		t.Fatal("split failed")
	}
	check("split-tab")
	if !FocusExistingWindow("session", "caller", "addr") {
		t.Fatal("reuse failed")
	}
	check("existing")
}
