package main

import (
	"errors"
	"flick.app/flickrt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ffiWorkspaceDir is the daemon's own root, the fallback for an empty project.
func ffiWorkspaceDir(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).workspaceDir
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
	globalInstructionFile      = "AGENTS.md"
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

func globalInstructionsSection() (string, string) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", ""
	}
	path := filepath.Join(strings.TrimSpace(home), ".cathedral", globalInstructionFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	content := strings.TrimSpace(string(raw))
	if content == "" {
		return "", ""
	}
	label := "~/.cathedral/" + globalInstructionFile
	block := "\n\nГлобальные инструкции (автозагружены из " + label +
		"). Считай их общими правилами пользователя; при конфликте приоритет у прямых указаний пользователя." +
		truncateInstructions("\n\n===== "+label+" =====\n"+content)
	return block, filepath.Clean(path)
}

// projectInstructionsSection renders the global ~/.cathedral/AGENTS.md block
// followed by workspace root AGENTS.md / CLAUDE.md, or "" when the feature is
// off or no instruction file is readable.
func (d *cathedralDaemon) projectInstructionsSection(workspace string) string {
	if !d.projectInstructionsEnabled() {
		return ""
	}
	globalBlock, globalPath := globalInstructionsSection()
	root := strings.TrimSpace(workspace)
	projectBlock := ""
	if root != "" {
		var body, names []string
		for _, name := range projectInstructionFiles {
			candidate := filepath.Join(root, name)
			if globalPath != "" && filepath.Clean(candidate) == globalPath {
				continue
			}
			raw, err := os.ReadFile(candidate)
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
		if len(body) > 0 {
			projectBlock = "\n\nИнструкции проекта (автозагружены из репозитория: " + strings.Join(names, ", ") +
				"). Считай их правилами проекта; при конфликте приоритет у прямых указаний пользователя." +
				truncateInstructions(strings.Join(body, ""))
		}
	}
	return globalBlock + projectBlock
}

// projectSystemPromptForWorkspace returns the per-project system prompt saved
// in the projects table for a workspace root, or "" when unset/unregistered.
func (d *cathedralDaemon) projectSystemPromptForWorkspace(workspace string) string {
	root := strings.TrimSpace(workspace)
	if root == "" || d.store == nil || d.store.db == nil {
		return ""
	}
	var prompt string
	if err := d.store.db.QueryRow("SELECT system_prompt FROM projects WHERE root_path = ?", root).Scan(&prompt); err != nil {
		return ""
	}
	return strings.TrimSpace(prompt)
}

// configuredSystemPrompt combines the global system_prompt setting with any
// per-project system prompt for the given workspace root.
func (d *cathedralDaemon) configuredSystemPrompt(settings map[string]string, workspace string) string {
	globalPrompt := firstNonEmpty(settings["system_prompt"], settings["default_system_prompt"])
	projectPrompt := d.projectSystemPromptForWorkspace(workspace)
	return joinPromptLayers(globalPrompt, projectPrompt)
}

// projectRootForSession returns the project's canonical root (source_workspace
// for worktree sessions, otherwise workspaceForSession).
func (d *cathedralDaemon) projectRootForSession(sessionID string) string {
	if d.store != nil && d.store.db != nil && strings.TrimSpace(sessionID) != "" {
		var src string
		if err := d.store.db.QueryRow("SELECT source_workspace FROM sessions WHERE id = ?", sessionID).Scan(&src); err == nil {
			if trimmed := strings.TrimSpace(src); trimmed != "" {
				return trimmed
			}
		}
	}
	return d.workspaceForSession(sessionID)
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
