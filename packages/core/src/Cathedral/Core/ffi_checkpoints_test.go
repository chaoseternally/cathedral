package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func checkpointTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeCheckpointFile(t *testing.T, root, rel, content string) {
	t.Helper()
	dest := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readCheckpointFile(t *testing.T, root, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(body)
}

func newCheckpointRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	checkpointTestGit(t, root, "init", "-q")
	writeCheckpointFile(t, root, ".gitignore", "*.log\n")
	writeCheckpointFile(t, root, "a.txt", "one\n")
	writeCheckpointFile(t, root, "sub/b.txt", "bee\n")
	checkpointTestGit(t, root, "add", "-A")
	// Identity is passed per-invocation, never through `git config`.
	checkpointTestGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "init")
	return root
}

func TestCheckpointSnapshotPreviewRestore(t *testing.T) {
	root := newCheckpointRepo(t)
	writeCheckpointFile(t, root, "new.txt", "fresh\n")
	writeCheckpointFile(t, root, "ignored.log", "v1\n")

	indexBefore, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	headBefore := checkpointTestGit(t, root, "rev-parse", "HEAD")

	tree, ref, available, err := snapshotCheckpointTree(root, "ses_1", "chk_1")
	if err != nil || !available {
		t.Fatalf("snapshot: tree=%q ref=%q available=%v err=%v", tree, ref, available, err)
	}
	if ref != "refs/cathedral/checkpoints/ses_1/chk_1" {
		t.Fatalf("unexpected ref %q", ref)
	}
	if got := checkpointTestGit(t, root, "rev-parse", ref); got != tree {
		t.Fatalf("ref points at %s, want tree %s", got, tree)
	}

	// Work after the checkpoint: modify, delete, add, and touch an ignored file.
	writeCheckpointFile(t, root, "a.txt", "one\ntwo\n")
	if err := os.Remove(filepath.Join(root, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	writeCheckpointFile(t, root, "added.txt", "later\n")
	writeCheckpointFile(t, root, "ignored.log", "v2\n")

	preview, err := previewCheckpointTree(root, tree)
	if err != nil || !preview.GitAvailable {
		t.Fatalf("preview: %+v err=%v", preview, err)
	}
	byPath := map[string]checkpointFileChange{}
	for _, file := range preview.Files {
		byPath[file.Path] = file
	}
	if len(byPath) != 3 {
		t.Fatalf("preview files = %+v, want a.txt/added.txt/sub/b.txt", preview.Files)
	}
	if got := byPath["a.txt"]; got.Status != "modified" || got.Additions != 0 || got.Deletions != 1 {
		t.Fatalf("a.txt preview = %+v, want modified +0 -1 (rewind removes line two)", got)
	}
	if got := byPath["added.txt"]; got.Status != "deleted" {
		t.Fatalf("added.txt preview = %+v, want deleted by rewind", got)
	}
	if got := byPath["sub/b.txt"]; got.Status != "added" || got.Additions != 1 {
		t.Fatalf("sub/b.txt preview = %+v, want added +1", got)
	}
	if preview.Additions != 1 || preview.Deletions != 2 {
		t.Fatalf("totals = +%d -%d, want +1 -2", preview.Additions, preview.Deletions)
	}

	changed, available, err := restoreCheckpointTree(root, tree)
	if err != nil || !available {
		t.Fatalf("restore: changed=%d available=%v err=%v", changed, available, err)
	}
	if changed != 3 {
		t.Fatalf("files_changed = %d, want 3", changed)
	}
	if got := readCheckpointFile(t, root, "a.txt"); got != "one\n" {
		t.Fatalf("a.txt after rewind = %q", got)
	}
	if got := readCheckpointFile(t, root, "sub/b.txt"); got != "bee\n" {
		t.Fatalf("sub/b.txt after rewind = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "added.txt")); !os.IsNotExist(err) {
		t.Fatalf("added.txt must be gone after rewind, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Fatalf("new.txt (untracked at snapshot) must survive: %v", err)
	}
	if got := readCheckpointFile(t, root, "ignored.log"); got != "v2\n" {
		t.Fatalf("ignored file must be untouched by rewind, got %q", got)
	}

	// The user's real index, HEAD and branches are untouched.
	indexAfter, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if string(indexBefore) != string(indexAfter) {
		t.Fatal("real .git/index changed across snapshot+restore")
	}
	if got := checkpointTestGit(t, root, "rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("HEAD moved: %s -> %s", headBefore, got)
	}
	if got := checkpointTestGit(t, root, "branch", "--show-current"); got != "master" && got != "main" && got != "" {
		t.Fatalf("unexpected branch side effect: %q", got)
	}
}

func TestCheckpointSafetyRoundTrip(t *testing.T) {
	root := newCheckpointRepo(t)
	original, _, available, err := snapshotCheckpointTree(root, "ses_1", "chk_original")
	if err != nil || !available {
		t.Fatalf("original snapshot: available=%v err=%v", available, err)
	}
	writeCheckpointFile(t, root, "a.txt", "changed\n")
	writeCheckpointFile(t, root, "extra.txt", "extra\n")

	safety, _, available, err := snapshotCheckpointTree(root, "ses_1", "chk_safety")
	if err != nil || !available {
		t.Fatalf("safety snapshot: available=%v err=%v", available, err)
	}
	if _, _, err := restoreCheckpointTree(root, original); err != nil {
		t.Fatal(err)
	}
	if got := readCheckpointFile(t, root, "a.txt"); got != "one\n" {
		t.Fatalf("after rewind a.txt = %q, want original", got)
	}
	if _, _, err := restoreCheckpointTree(root, safety); err != nil {
		t.Fatal(err)
	}
	if got := readCheckpointFile(t, root, "a.txt"); got != "changed\n" {
		t.Fatalf("after undo a.txt = %q, want safety state", got)
	}
	if got := readCheckpointFile(t, root, "extra.txt"); got != "extra\n" {
		t.Fatalf("after undo extra.txt = %q", got)
	}
}

func TestCheckpointDisabledOutsideGit(t *testing.T) {
	root := t.TempDir()
	writeCheckpointFile(t, root, "a.txt", "one\n")
	if _, _, available, err := snapshotCheckpointTree(root, "ses_1", "chk_1"); err != nil || available {
		t.Fatalf("non-git snapshot: available=%v err=%v, want disabled without error", available, err)
	}
	preview, err := previewCheckpointTree(root, strings.Repeat("0", 40))
	if err != nil || preview.GitAvailable {
		t.Fatalf("non-git preview: %+v err=%v", preview, err)
	}
	if _, available, err := restoreCheckpointTree(root, strings.Repeat("0", 40)); err != nil || available {
		t.Fatalf("non-git restore: available=%v err=%v", available, err)
	}
	if _, ok := checkpointGitRoot(root); ok {
		t.Fatal("non-git dir must not resolve a git root")
	}
}

func TestCheckpointDeleteRefsCleanup(t *testing.T) {
	root := newCheckpointRepo(t)
	for _, id := range []string{"chk_1", "chk_2"} {
		if _, _, available, err := snapshotCheckpointTree(root, "ses_1", id); err != nil || !available {
			t.Fatalf("snapshot %s: available=%v err=%v", id, available, err)
		}
	}
	if _, _, _, err := snapshotCheckpointTree(root, "ses_2", "chk_other"); err != nil {
		t.Fatal(err)
	}
	listed := checkpointTestGit(t, root, "for-each-ref", "--format=%(refname)", "refs/cathedral/checkpoints/ses_1/")
	if len(strings.Fields(listed)) != 2 {
		t.Fatalf("ses_1 refs before cleanup = %q", listed)
	}
	if !deleteCheckpointRefs(root, "ses_1") {
		t.Fatal("deleteCheckpointRefs must report success")
	}
	listed = checkpointTestGit(t, root, "for-each-ref", "--format=%(refname)", "refs/cathedral/checkpoints/ses_1/")
	if listed != "" {
		t.Fatalf("ses_1 refs after cleanup = %q, want none", listed)
	}
	other := checkpointTestGit(t, root, "for-each-ref", "--format=%(refname)", "refs/cathedral/checkpoints/ses_2/")
	if !strings.Contains(other, "chk_other") {
		t.Fatalf("other session refs must survive cleanup, got %q", other)
	}
}

func TestCheckpointRejectsBadIDsAndTrees(t *testing.T) {
	root := newCheckpointRepo(t)
	if _, _, _, err := snapshotCheckpointTree(root, "../escape", "chk_1"); err == nil {
		t.Fatal("session id with path traversal must be rejected")
	}
	if _, _, _, err := snapshotCheckpointTree(root, "ses_1", "chk/1"); err == nil {
		t.Fatal("checkpoint id with a slash must be rejected")
	}
	if _, err := previewCheckpointTree(root, "--help"); err == nil {
		t.Fatal("non-sha tree must be rejected")
	}
}
