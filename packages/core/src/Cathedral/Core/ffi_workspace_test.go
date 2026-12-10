package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitWalkFilesRespectsGitignoreAndIgnores(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\nbuild/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"src/main.ts",
		"src/untracked.ts",
		"debug.log",
		"build/out.js",
		"dist/bundle.js",
	} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", ".gitignore", "src/main.ts", "dist/bundle.js")

	ignores := map[string]bool{"dist": true, ".git": true}
	vals, ok := gitWalkFiles(root, ignores, 100)
	if !ok {
		t.Fatal("expected gitWalkFiles to succeed inside a git repo")
	}
	got := map[string]bool{}
	for _, v := range vals {
		if s, isStr := v.(string); isStr {
			got[s] = true
		}
	}
	if !got["src/main.ts"] || !got["src/untracked.ts"] {
		t.Fatalf("expected tracked and untracked source files, got %v", got)
	}
	for _, excluded := range []string{"debug.log", "build/out.js", "dist/bundle.js"} {
		if got[excluded] {
			t.Fatalf("expected %s to be excluded, got %v", excluded, got)
		}
	}
}
