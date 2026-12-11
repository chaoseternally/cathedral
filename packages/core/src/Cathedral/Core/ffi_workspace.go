package main

import (
	"bytes"
	"errors"
	"flick.app/flickrt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ffiWorkspaceDir is the daemon's own root, the fallback for an empty project.
func ffiWorkspaceDir(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).workspaceDir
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

// ffiGitWalkFiles is only the git branch of the workspace file walk
// (`git ls-files`, which respects .gitignore). Outside a git repository it
// fails, and `Storage.Fs.walk_files` falls back to its recursive std walk.
func ffiGitWalkFiles(_ *flickrt.Fiber, rootVal, ignoresVal, limitVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	ignores := map[string]bool{}
	for _, name := range stringsFromList(ignoresVal) {
		ignores[name] = true
	}
	limit := int(flickrt.AsInt(limitVal))
	files, ok := gitWalkFiles(root, ignores, limit)
	if !ok {
		return flickrt.Err("not a git repository")
	}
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

// ---------------------------------------------------------------------------
// Plugin scope validation and asset containment
//
// These helpers have no Flick binding of their own -- the HTTP asset path is
// `Storage.Fs.plugin_asset_path` -- but the plugin RPC callbacks
// (ffi_plugin_rpc.go) call them, and the build only bundles Go files a
// `foreign effect` declaration points at. They live here, verbatim, for the
// same reason the project-instructions section below does.
// ---------------------------------------------------------------------------

const pluginKVMaxKeyBytes = 512

// validPluginID mirrors the manifest rule: lower-case ASCII letters, digits,
// `_` and `-`, at most 80 bytes. A callback never chooses this id; it comes
// from the configured process.
func validPluginID(id string) bool {
	if id == "" || len(id) > 80 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validatePluginKVScope(pluginID, key string) error {
	if !validPluginID(pluginID) {
		return errors.New("invalid plugin id")
	}
	if key == "" {
		return errors.New("plugin kv key is required")
	}
	if len(key) > pluginKVMaxKeyBytes {
		return errors.New("plugin kv key is too long")
	}
	if strings.ContainsRune(key, 0) {
		return errors.New("plugin kv key contains a NUL byte")
	}
	return nil
}

func resolvePluginAsset(root, rel string) (string, error) {
	if root == "" {
		return "", errors.New("plugin directory is missing")
	}
	if rel == "" || strings.ContainsRune(rel, 0) {
		return "", errors.New("asset path is empty")
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("asset path escapes the plugin directory")
	}
	rootAbs, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(rootAbs, clean)
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(rootAbs, resolved)
	if err != nil {
		return "", err
	}
	if relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", errors.New("asset path escapes the plugin directory")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("asset path is a directory")
	}
	return resolved, nil
}
