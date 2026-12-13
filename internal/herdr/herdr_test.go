package herdr

import (
	"strings"
	"testing"
)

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
