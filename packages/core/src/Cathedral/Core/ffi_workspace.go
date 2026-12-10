package main

import (
	"bytes"
	"errors"
	"flick.app/flickrt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ffiCanonicalProjectDir is the one path rule of the project picker; the
// registry row itself is stored by `Storage.Projects`.
func ffiCanonicalProjectDir(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	root, err := canonicalProjectDir(flickrt.AsString(pathVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(root)
}

// ffiWorkspaceDir is the daemon's own root, the fallback for an empty project.
func ffiWorkspaceDir(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).workspaceDir
}

func ffiFSDirs(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	raw := strings.TrimSpace(flickrt.AsString(pathVal))
	home, _ := os.UserHomeDir()
	if raw == "" {
		raw = home
	}
	if raw == "" {
		return flickrt.Err("path is required")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return flickrt.Err("invalid path")
	}
	clean := filepath.Clean(abs)
	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return flickrt.Err("directory not found: " + clean)
		}
		return flickrt.Err("cannot access " + clean)
	}
	if !info.IsDir() {
		return flickrt.Err("not a directory: " + clean)
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	dirs := []flickrt.Value{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(clean, entry.Name())
		dirs = append(dirs, flatRecord(
			[]string{"name", "path", "is_git"},
			[]flickrt.Value{entry.Name(), full, isGitRepo(full)},
		))
	}
	parent := filepath.Dir(clean)
	if parent == clean {
		parent = ""
	}
	data := flatRecord(
		[]string{"path", "parent", "home", "dirs"},
		[]flickrt.Value{clean, parent, home, dirs},
	)
	return flickrt.Ok(data)
}

func ffiReadDir(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	path := flickrt.AsString(pathVal)
	entries, err := os.ReadDir(path)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(entries))
	for _, entry := range entries {
		kind := "file"
		hasChildren := false
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			kind = "symlink"
		case entry.IsDir():
			kind = "dir"
			if sub, err := os.ReadDir(filepath.Join(path, entry.Name())); err == nil && len(sub) > 0 {
				hasChildren = true
			}
		}
		out = append(out, flatRecord(
			[]string{"name", "entry_kind", "has_children"},
			[]flickrt.Value{entry.Name(), kind, hasChildren},
		))
	}
	return flickrt.Ok(out)
}

func ffiGitIgnored(_ *flickrt.Fiber, rootVal, relsVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	rels := stringsFromList(relsVal)
	ignored := gitIgnored(root, rels)
	out := make([]flickrt.Value, 0, len(ignored))
	keys := make([]string, 0, len(ignored))
	for key := range ignored {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key)
	}
	return flickrt.Ok(out)
}

func ffiWalkFiles(_ *flickrt.Fiber, rootVal, ignoresVal, limitVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	ignores := map[string]bool{}
	for _, name := range stringsFromList(ignoresVal) {
		ignores[name] = true
	}
	limit := int(flickrt.AsInt(limitVal))
	if files, ok := gitWalkFiles(root, ignores, limit); ok {
		return flickrt.Ok(files)
	}
	files := []flickrt.Value{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() && ignores[name] {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(rel))
			if limit > 0 && len(files) >= limit {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return flickrt.Ok(files)
}

func gitWalkFiles(root string, ignores map[string]bool, limit int) ([]flickrt.Value, bool) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	files := []flickrt.Value{}
	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		rel := filepath.ToSlash(string(raw))
		if hasIgnoredSegment(rel, ignores) {
			continue
		}
		files = append(files, rel)
		if limit > 0 && len(files) >= limit {
			break
		}
	}
	return files, true
}

func hasIgnoredSegment(rel string, ignores map[string]bool) bool {
	if len(ignores) == 0 {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if ignores[part] {
			return true
		}
	}
	return false
}

// ffiResolveWorkspacePath is the one path rule of every workspace read: the
// relative path must stay inside the root lexically *and* after symlinks are
// resolved, so a link planted in the workspace can never expose a host file.
func ffiResolveWorkspacePath(_ *flickrt.Fiber, rootVal, relVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	abs, err := resolveSafePathIn(root, flickrt.AsString(relVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if err := evalSymlinksWithin(root, abs); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(abs)
}

// evalSymlinksWithin resolves every symlink on the way to abs and verifies that
// the real target is still inside root. Components that do not exist yet are
// appended lexically, so a workspace path whose leaf is missing (a deleted file
// being unstaged, a file about to be created) is judged by its deepest existing
// ancestor instead of being rejected outright.
func evalSymlinksWithin(root, abs string) error {
	cleanedRoot := filepath.Clean(root)
	realRoot, err := filepath.EvalSymlinks(cleanedRoot)
	if err != nil {
		realRoot = cleanedRoot
	}
	current := filepath.Clean(abs)
	missing := ""
	for {
		resolved, resolveErr := filepath.EvalSymlinks(current)
		if resolveErr == nil {
			target := resolved
			if missing != "" {
				target = filepath.Join(resolved, missing)
			}
			if target != realRoot && !strings.HasPrefix(target, realRoot+string(os.PathSeparator)) {
				return errors.New("path escapes workspace")
			}
			return nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return errors.New("path escapes workspace")
		}
		missing = filepath.Join(filepath.Base(current), missing)
		current = parent
	}
}

// gitIgnored asks git which of the given workspace-relative paths are excluded
// by .gitignore. Outside a git repository nothing is ignored.
func gitIgnored(root string, rels []string) map[string]bool {
	out := map[string]bool{}
	if len(rels) == 0 {
		return out
	}
	stdout := &bytes.Buffer{}
	cmd := exec.Command("git", "-C", root, "check-ignore", "--stdin")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return out
	}
	cmd.Stdout = stdout
	if err := cmd.Start(); err != nil {
		return out
	}
	_, _ = io.WriteString(stdin, strings.Join(rels, "\n"))
	_ = stdin.Close()
	_ = cmd.Wait()
	for _, line := range strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n") {
		if line != "" {
			out[line] = true
		}
	}
	return out
}

func ffiPathIsDir(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	info, err := os.Stat(flickrt.AsString(pathVal))
	return err == nil && info.IsDir()
}

func ffiReadTextFile(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	b, err := os.ReadFile(flickrt.AsString(pathVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(string(b))
}

func ffiIsGitRepo(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	return isGitRepo(flickrt.AsString(pathVal))
}

func ffiGitPorcelain(_ *flickrt.Fiber, rootVal flickrt.Value) flickrt.Value {
	out, _ := exec.Command("git", "-C", flickrt.AsString(rootVal), "status", "--porcelain").Output()
	return flickrt.Ok(string(out))
}

func ffiGitDiff(_ *flickrt.Fiber, rootVal, relVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	rel := strings.TrimSpace(flickrt.AsString(relVal))
	args := []string{"-C", root, "diff"}
	if rel != "" {
		args = append(args, "--", filepath.Clean(rel))
	}
	out, _ := exec.Command("git", args...).Output()
	return flickrt.Ok(string(out))
}

// ---------------------------------------------------------------------------
// Project instruction files (AGENTS.md / CLAUDE.md)
//
// The rule mirrors the pure Flick module Cathedral.Core.Instructions (like
// shouldAutoCompact mirrors Cathedral.Core.Context): AGENTS.md first, then the
// Claude Code compatibility alias. It lives in this file because the build only
// bundles Go files that a `foreign effect` declaration points at.
// ---------------------------------------------------------------------------

var projectInstructionFiles = []string{"AGENTS.md", "CLAUDE.md"}

const (
	projectInstructionsSetting = "project_instructions"
	projectInstructionsEnvVar  = "CATHEDRAL_PROJECT_INSTRUCTIONS"
	projectInstructionsMaxLen  = 32000
)

func parseInstructionsFlag(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true, true
	case "0", "false", "off", "no":
		return false, true
	}
	return false, false
}

// projectInstructionsEnabled is on unless the setting or the env override says
// otherwise; the env override wins so a sandbox run can disable it globally.
func (d *cathedralDaemon) projectInstructionsEnabled() bool {
	if value, ok := parseInstructionsFlag(os.Getenv(projectInstructionsEnvVar)); ok {
		return value
	}
	if raw, ok, _ := d.store.getSetting(projectInstructionsSetting); ok {
		if value, parsed := parseInstructionsFlag(raw); parsed {
			return value
		}
	}
	return true
}

func truncateInstructions(body string) string {
	runes := []rune(body)
	if len(runes) <= projectInstructionsMaxLen {
		return body
	}
	return string(runes[:projectInstructionsMaxLen]) + "\n\n[инструкции обрезаны: превышен лимит " +
		strconv.Itoa(projectInstructionsMaxLen) + " символов]"
}

// projectInstructionsSection renders the block for a workspace root, or "" when
// the feature is off or no instruction file is readable.
func (d *cathedralDaemon) projectInstructionsSection(workspace string) string {
	root := strings.TrimSpace(workspace)
	if root == "" || !d.projectInstructionsEnabled() {
		return ""
	}
	var body, names []string
	for _, name := range projectInstructionFiles {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		content := strings.TrimSpace(string(raw))
		if content == "" {
			continue
		}
		body = append(body, "\n\n===== "+name+" =====\n"+content)
		names = append(names, name)
	}
	if len(body) == 0 {
		return ""
	}
	return "\n\nИнструкции проекта (автозагружены из репозитория: " + strings.Join(names, ", ") +
		"). Считай их правилами проекта; при конфликте приоритет у прямых указаний пользователя." +
		truncateInstructions(strings.Join(body, ""))
}
