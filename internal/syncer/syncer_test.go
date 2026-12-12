package syncer

import (
	"os"
	"os/exec"
	"path/filepath"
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
