package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func initTestRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "init")
	return resolvePath(dir)
}

func TestResolveRepoInfoMainAndWorktree(t *testing.T) {
	tmp := t.TempDir()
	mainRepo := initTestRepo(t, filepath.Join(tmp, "sample-repo"))
	subDir := filepath.Join(mainRepo, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	info, err := ResolveRepoInfo(subDir, false)
	if err != nil {
		t.Fatalf("ResolveRepoInfo(subDir) failed: %v", err)
	}
	if info.Name != "sample-repo" || info.Path != mainRepo || info.Branch != "main" || info.FromWorktree {
		t.Fatalf("unexpected main repo info: %+v", info)
	}

	wtPath := filepath.Join(tmp, "worktrees", "sample-repo", "feat-demo")
	cmd := exec.Command("git", "-C", mainRepo, "worktree", "add", "-b", "feat/demo", wtPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add failed: %v\n%s", err, out)
	}
	wtSub := filepath.Join(wtPath, "sub")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatal(err)
	}

	wtInfo, err := ResolveRepoInfo(wtSub, false)
	if err != nil {
		t.Fatalf("ResolveRepoInfo(wtSub) failed: %v", err)
	}
	if wtInfo.Name != "sample-repo" || wtInfo.Path != mainRepo || !wtInfo.FromWorktree {
		t.Fatalf("unexpected worktree repo info: %+v", wtInfo)
	}

	uriCwd := NormalizeCwdArg("file://localhost" + wtPath)
	if uriCwd != resolvePath(wtPath) {
		t.Fatalf("NormalizeCwdArg(file://) = %q, want %q", uriCwd, resolvePath(wtPath))
	}

	nonGit := filepath.Join(tmp, "non-git")
	if err := os.MkdirAll(nonGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRepoInfo(nonGit, false); err == nil {
		t.Fatal("expected ResolveRepoInfo to fail for non-git directory")
	}

	t.Setenv("HERDR_WORKTREE_ROOT", filepath.Join(tmp, "worktrees"))
	entry, err := ResolveWorktreeEntry(wtSub)
	if err != nil {
		t.Fatalf("ResolveWorktreeEntry(wtSub) failed: %v", err)
	}
	if entry.ID != "sample-repo/feat-demo" || entry.MainRepo != mainRepo || entry.Branch != "feat/demo" || entry.Dirty {
		t.Fatalf("unexpected worktree entry: %+v", entry)
	}
	if _, err := ResolveWorktreeEntry(mainRepo); err == nil {
		t.Fatal("expected ResolveWorktreeEntry to reject main repo")
	}
	if _, err := ResolveWorktreeEntry(nonGit); err == nil {
		t.Fatal("expected ResolveWorktreeEntry to reject non-git dir")
	}
}

func TestSanitizeHCName(t *testing.T) {
	cases := map[string]string{
		"dotfiles-feat/demo": "dotfiles-feat-demo",
		"t12":                "wt-t12",
		"///":                "wt",
		"A_B.C":              "a_b.c",
	}
	for in, want := range cases {
		if got := SanitizeHCName(in); got != want {
			t.Fatalf("SanitizeHCName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDefaultBaseRefPrefersOriginHead(t *testing.T) {
	tmp := t.TempDir()
	remote := filepath.Join(tmp, "remote.git")
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	run(remote, "init", "--bare", "-b", "develop")

	local := initTestRepo(t, filepath.Join(tmp, "local"))
	run(local, "checkout", "-b", "develop")
	run(local, "remote", "add", "origin", remote)
	run(local, "push", "-u", "origin", "develop")
	run(local, "remote", "set-head", "origin", "develop")
	run(local, "checkout", "-b", "feature/x")

	gotDefault, refs := ListBaseRefs(local)
	if gotDefault != "origin/develop" {
		t.Fatalf("DefaultBaseRef = %q, want %q", gotDefault, "origin/develop")
	}
	if len(refs) == 0 || refs[0] != "origin/develop" {
		t.Fatalf("expected origin/develop first in ListBaseRefs, got %v", refs)
	}
}

func TestFetchBeforeListingBases(t *testing.T) {
	dir := t.TempDir()
	remote := initTestRepo(t, filepath.Join(dir, "remote"))
	local := initTestRepo(t, filepath.Join(dir, "local"))
	upstream := initTestRepo(t, filepath.Join(dir, "upstream"))
	if _, msg, err := runGit(local, "remote", "add", "upstream", upstream); err != nil {
		t.Fatal(msg)
	}
	if _, msg, err := runGit(local, "remote", "add", "origin", remote); err != nil {
		t.Fatal(msg)
	}
	for _, args := range [][]string{
		{"config", "remote.upstream.prune", "true"},
		{"config", "remote.upstream.pruneTags", "true"},
		{"config", "--add", "remote.upstream.fetch", "+refs/tags/*:refs/tags/*"},
		{"-c", "tag.gpgSign=false", "tag", "local-only"},
	} {
		if _, msg, err := runGit(local, args...); err != nil {
			t.Fatal(msg)
		}
	}
	for _, fetch := range []bool{false, true} {
		info, err := ResolveRepoInfo(local, fetch)
		if err != nil || slices.Contains(info.Bases, "origin/main") != fetch || slices.Contains(info.Bases, "upstream/main") != fetch {
			t.Fatalf("fetch=%t: %+v, %v", fetch, info, err)
		}
	}
	if _, _, err := runGit(local, "show-ref", "--verify", "refs/tags/local-only"); err != nil {
		t.Fatal("fetch deleted a local tag")
	}
	if _, msg, err := runGit(local, "remote", "set-url", "origin", filepath.Join(dir, "missing")); err != nil {
		t.Fatal(msg)
	}
	if _, err := ResolveRepoInfo(local, true); err == nil {
		t.Fatal("expected fetch failure")
	}
}
