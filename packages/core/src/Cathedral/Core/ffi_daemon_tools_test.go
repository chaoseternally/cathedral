package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeAndEditAliases(t *testing.T) {
	cases := []struct {
		name string
		args map[string]string
		want string
	}{
		{
			name: "canonical old/new",
			args: map[string]string{"path": "note.txt", "old": "hello", "new": "world"},
			want: "world\n",
		},
		{
			name: "snake_case old_string/new_string",
			args: map[string]string{"file_path": "note.txt", "old_string": "hello", "new_string": "flick"},
			want: "flick\n",
		},
		{
			name: "camelCase oldString/newString",
			args: map[string]string{"filePath": "note.txt", "oldString": "hello", "newString": "go"},
			want: "go\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "note.txt")
			if err := os.WriteFile(p, []byte("hello\n"), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}

			norm, err := normalizeToolArgs("edit", tc.args)
			if err != nil {
				t.Fatalf("normalizeToolArgs: %v", err)
			}
			if _, err := editFileSnippet(p, norm["path"], norm["old"], norm["new"], parseBoolArg(norm["replace_all"])); err != nil {
				t.Fatalf("editFileSnippet: %v", err)
			}
			got, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read back: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", string(got), tc.want)
			}
		})
	}
}

func TestNormalizeEditErrors(t *testing.T) {
	if _, err := normalizeToolArgs("edit", map[string]string{"path": "a.txt", "old": "", "new": "x"}); err == nil ||
		!strings.Contains(err.Error(), `missing required parameter "old"`) ||
		!strings.Contains(err.Error(), "expected: path, old, new, optional: replace_all") {
		t.Fatalf("unexpected error for empty old: %v", err)
	}

	if _, err := normalizeToolArgs("edit", map[string]string{"path": "a.txt", "old": "a", "new": "b", "bogus": "1"}); err == nil ||
		!strings.Contains(err.Error(), `unknown parameter "bogus" for tool "edit"`) ||
		!strings.Contains(err.Error(), "expected: path, old, new, optional: replace_all") {
		t.Fatalf("unexpected error for unknown key: %v", err)
	}
}

func TestNormalizeAndGrepPatternAlias(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("needle in txt\n"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte("needle in md\n"), 0o644); err != nil {
		t.Fatalf("write b.md: %v", err)
	}

	norm, err := normalizeToolArgs("grep", map[string]string{"pattern": "needle", "glob": "*.md"})
	if err != nil {
		t.Fatalf("normalizeToolArgs: %v", err)
	}
	d := &cathedralDaemon{}
	out, err := d.grepWorkspace(context.Background(), dir, norm)
	if err != nil {
		t.Fatalf("grepWorkspace: %v", err)
	}
	if !strings.Contains(out, "b.md:1:needle in md") || strings.Contains(out, "a.txt") {
		t.Fatalf("unexpected grep output: %q", out)
	}
}

func TestNormalizeGrepErrors(t *testing.T) {
	if _, err := normalizeToolArgs("grep", map[string]string{}); err == nil ||
		!strings.Contains(err.Error(), `missing required parameter "query"`) ||
		!strings.Contains(err.Error(), "expected: query, optional: regex, ignore_case, glob, path, max_results") {
		t.Fatalf("unexpected error for missing query: %v", err)
	}

	if _, err := normalizeToolArgs("grep", map[string]string{"query": "foo", "extra": "bar"}); err == nil ||
		!strings.Contains(err.Error(), `unknown parameter "extra" for tool "grep"`) ||
		!strings.Contains(err.Error(), "expected: query, optional: regex, ignore_case, glob, path, max_results") {
		t.Fatalf("unexpected error for unknown grep key: %v", err)
	}
}

func TestNormalizeReadWriteGlob(t *testing.T) {
	normRead, err := normalizeToolArgs("read", map[string]string{"file_path": "a.txt"})
	if err != nil || normRead["path"] != "a.txt" {
		t.Fatalf("read file_path alias failed: norm=%v err=%v", normRead, err)
	}

	normWrite, err := normalizeToolArgs("write", map[string]string{"filePath": "b.txt", "content": ""})
	if err != nil || normWrite["path"] != "b.txt" {
		t.Fatalf("write filePath alias failed: norm=%v err=%v", normWrite, err)
	}

	if _, err := normalizeToolArgs("glob", map[string]string{}); err == nil ||
		!strings.Contains(err.Error(), `missing required parameter "pattern" (expected: pattern)`) {
		t.Fatalf("unexpected glob error: %v", err)
	}
}
