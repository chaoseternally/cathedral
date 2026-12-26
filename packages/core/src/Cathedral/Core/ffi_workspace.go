package main

import (
	"os"
	"strings"

	"flick.app/flickrt"
)

// ffiWorkspaceDir is the daemon's own root, the fallback for an empty project.
func ffiWorkspaceDir(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).workspaceDir
}

// ---------------------------------------------------------------------------
// Project instruction files (AGENTS.md / CLAUDE.md)
//
// The rule delegates to the pure Flick modules Cathedral.Core.Instructions /
// InstructionRuntime through DupsBridge.fl.
// ---------------------------------------------------------------------------

// projectInstructionsSection renders workspace root AGENTS.md / CLAUDE.md, or
// "" when the feature is off or no instruction file is readable.
func (d *cathedralDaemon) projectInstructionsSection(workspace string) string {
	root := strings.TrimSpace(workspace)
	if root == "" {
		return ""
	}
	setting := ""
	if d.store != nil {
		if raw, ok, _ := d.store.getSetting("project_instructions"); ok {
			setting = raw
		}
	}
	env := os.Getenv("CATHEDRAL_PROJECT_INSTRUCTIONS")
	if !callInstructionsEnabledDups(setting, env) {
		return ""
	}
	cacheKey := instructionsCacheKey(root)
	if cached, ok := instructionsFromCache(cacheKey); ok {
		return cached
	}
	section := callInstructionsSectionDups(root, setting, env)
	if section == "" {
		return ""
	}
	storeInstructionsCache(cacheKey, section)
	return section
}

// projectSystemPromptForWorkspace returns the per-project system prompt saved
// in the projects table for a workspace root, or "" when unset/unregistered.
func (d *cathedralDaemon) projectSystemPromptForWorkspace(workspace string) string {
	root := strings.TrimSpace(workspace)
	if root == "" || d.store == nil || d.store.db == nil {
		return ""
	}
	return callProjectSystemPromptDups(flickStoreHandle(d.store), root)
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
		if src := callSessionSourceWorkspaceDups(flickStoreHandle(d.store), sessionID); src != "" {
			return src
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

// validPluginID delegates to Cathedral.Core.Storage.Plugins.valid_id via GoBridge.fl.
func validPluginID(id string) bool {
	return callValidPluginIDFlick(id)
}

func validatePluginKVScope(pluginID, key string) error {
	return callValidatePluginKVScopeFlick(pluginID, key)
}

func resolvePluginAsset(root, rel string) (string, error) {
	return callPluginAssetPathDups(root, rel)
}
