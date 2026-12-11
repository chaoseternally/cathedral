package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func worktreeTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func worktreeTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	worktreeTestGit(t, dir, "-c", "init.defaultBranch=main", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, dir, "add", "-A")
	worktreeTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "base")
	return dir
}

func worktreeTestCommit(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, dir, "add", "-A")
	worktreeTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", msg)
}

func TestWorktreeBranchesAndCurrent(t *testing.T) {
	repo := worktreeTestRepo(t)
	branches, err := worktreeBranches(repo)
	if err != nil || len(branches) != 1 || branches[0] != "main" {
		t.Fatalf("branches = %v err=%v", branches, err)
	}
	if got := worktreeCurrentBranch(repo); got != "main" {
		t.Fatalf("current = %q, want main", got)
	}
	if _, err := worktreeBranches(t.TempDir()); err == nil {
		t.Fatal("branches on non-repo: want error")
	}
}

func TestWorktreeCreateStatusAutoCommitMergeDiscard(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	repo := worktreeTestRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := worktreeCreate(repo, wt, "cathedral/ses-test", "main"); err != nil {
		t.Fatalf("create: %v", err)
	}
	st := worktreeStatus(repo, wt, "cathedral/ses-test", "main")
	if !st.Enabled || st.DirtyFiles != 0 || st.AheadCommits != 0 {
		t.Fatalf("initial status = %+v", st)
	}
	if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st = worktreeStatus(repo, wt, "cathedral/ses-test", "main")
	if st.DirtyFiles != 1 || len(st.DirtyFilePaths) != 1 || st.DirtyFilePaths[0] != "feature.txt" {
		t.Fatalf("dirty status = %+v", st)
	}

	// Without auto-commit the merge refuses and leaves main untouched.
	headBefore := worktreeTestGit(t, repo, "rev-parse", "HEAD")
	merged := worktreeMerge(repo, wt, "cathedral/ses-test", "main", "merge", "", false)
	if merged.OK || !merged.Dirty {
		t.Fatalf("merge without auto-commit = %+v", merged)
	}
	if got := worktreeTestGit(t, repo, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("main moved on refused merge")
	}

	merged = worktreeMerge(repo, wt, "cathedral/ses-test", "main", "merge", "feat: hello", true)
	if !merged.OK || !merged.AutoCommitted {
		t.Fatalf("auto-commit merge = %+v, want ok+auto_committed", merged)
	}
	if got := worktreeTestGit(t, repo, "rev-parse", "HEAD"); got == headBefore {
		t.Fatal("main did not move after merge")
	}
	data, err := os.ReadFile(filepath.Join(repo, "feature.txt"))
	if err != nil || string(data) != "hello\n" {
		t.Fatalf("merged file = %q err=%v", data, err)
	}
	st = worktreeStatus(repo, wt, "cathedral/ses-test", "main")
	if st.AheadCommits != 0 || st.DirtyFiles != 0 {
		t.Fatalf("status after merge = %+v", st)
	}

	if err := worktreeRemove(repo, wt, "cathedral/ses-test"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still exists: err=%v", err)
	}
	branches, _ := worktreeBranches(repo)
	for _, b := range branches {
		if b == "cathedral/ses-test" {
			t.Fatal("feature branch not deleted")
		}
	}
}

func TestWorktreeSquashMerge(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	repo := worktreeTestRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := worktreeCreate(repo, wt, "cathedral/sq", "main"); err != nil {
		t.Fatal(err)
	}
	worktreeTestCommit(t, wt, "a.txt", "a\n", "one")
	worktreeTestCommit(t, wt, "b.txt", "b\n", "two")
	st := worktreeStatus(repo, wt, "cathedral/sq", "main")
	if st.AheadCommits != 2 {
		t.Fatalf("ahead = %+v, want 2", st)
	}
	countBefore := worktreeTestGit(t, repo, "rev-list", "--count", "HEAD")
	merged := worktreeMerge(repo, wt, "cathedral/sq", "main", "squash", "feat: squashed", false)
	if !merged.OK {
		t.Fatalf("squash = %+v", merged)
	}
	countAfter := worktreeTestGit(t, repo, "rev-list", "--count", "HEAD")
	if countBefore != "1" || countAfter != "2" {
		t.Fatalf("squash commit count %s -> %s, want exactly +1", countBefore, countAfter)
	}
}

func TestWorktreeConflictAbortsCleanly(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	repo := worktreeTestRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := worktreeCreate(repo, wt, "cathedral/conf", "main"); err != nil {
		t.Fatal(err)
	}
	worktreeTestCommit(t, wt, "app.txt", "worktree\n", "wt change")
	worktreeTestCommit(t, repo, "app.txt", "main\n", "main change")
	headBefore := worktreeTestGit(t, repo, "rev-parse", "HEAD")

	merged := worktreeMerge(repo, wt, "cathedral/conf", "main", "merge", "", false)
	if merged.OK {
		t.Fatalf("conflicting merge = %+v, want refusal", merged)
	}
	found := false
	for _, f := range merged.ConflictFiles {
		if f == "app.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("conflict files = %v, want app.txt (msg=%q hint=%q)", merged.ConflictFiles, merged.Message, merged.Hint)
	}
	if got := worktreeTestGit(t, repo, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("base branch moved after aborted conflict merge")
	}
	if got := worktreeTestGit(t, repo, "status", "--porcelain"); got != "" {
		t.Fatalf("source left dirty after abort: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatal("MERGE_HEAD left behind after abort")
	}
	data, _ := os.ReadFile(filepath.Join(repo, "app.txt"))
	if string(data) != "main\n" {
		t.Fatalf("app.txt = %q, want main version restored", data)
	}
}

func TestWorktreeMergeRefusedWhenSourceDirty(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	repo := worktreeTestRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := worktreeCreate(repo, wt, "cathedral/dirty-src", "main"); err != nil {
		t.Fatal(err)
	}
	worktreeTestCommit(t, wt, "feature.txt", "x\n", "feat")
	if err := os.WriteFile(filepath.Join(repo, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	headBefore := worktreeTestGit(t, repo, "rev-parse", "HEAD")
	merged := worktreeMerge(repo, wt, "cathedral/dirty-src", "main", "merge", "", false)
	if merged.OK || merged.SourceDirtyFiles == 0 {
		t.Fatalf("merge with dirty source = %+v", merged)
	}
	if got := worktreeTestGit(t, repo, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("main moved despite dirty source")
	}
}

func TestWorktreeRemoveMissingIsBestEffortForBranchOnly(t *testing.T) {
	repo := worktreeTestRepo(t)
	// Removing a worktree that does not exist reports the git error; the
	// branch deletion still happens in the API best-effort path.
	if err := worktreeRemove(repo, filepath.Join(t.TempDir(), "nope"), "cathedral/none"); err == nil {
		t.Fatal("remove of missing worktree: want error")
	}
}
