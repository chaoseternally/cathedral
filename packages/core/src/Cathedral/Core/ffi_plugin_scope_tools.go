package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"flick.app/flickrt"
	"github.com/bmatcuk/doublestar/v4"
)

// Anchored in the Flick build by `resolve_plugin_grant_request` in Ffi.fl.

// ============================================================================
// Phase 2: Scoped Policy, Strict Scoped Shell, SSRF-Safe web_fetch & Host Tools
// ============================================================================

type pluginScopeRuntime struct {
	PluginID      string
	ScopeID       string
	ScopeLabel    string
	RunID         string
	ManifestCaps  []string
	ApprovalMode  string // "deny_ask" (default) | "ask"
	GrantsVersion int
}

// scopedHostToolCatalog returns the built-in tool schemas eligible for
// scoped host_tools in agents/run, keyed by tool name. Reuses
// acpMcpBuiltinSchemas() and acpMcpSubagentSchemas() directly.
func scopedHostToolCatalog() map[string]mcpToolSchema {
	out := make(map[string]mcpToolSchema)
	for _, t := range acpMcpBuiltinSchemas() {
		switch t.Name {
		case "read", "write", "edit", "glob", "grep", "shell", "web_fetch", "use_skill", "read_session":
			out[t.Name] = t
		}
	}
	for _, t := range acpMcpSubagentSchemas() {
		out[t.Name] = t
	}
	out["read_image"] = mcpToolSchema{
		Name:        "read_image",
		Description: "Load an image file (png, jpeg, webp, gif, up to 4 MiB) from private:/ or a granted project:<id>:/ path so you can inspect it visually.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Image path (e.g. private:/uploads/photo.png or project:<id>:/docs/ui.png)."},
			},
			"required": []string{"path"},
		},
	}
	out["list_sessions"] = mcpToolSchema{
		Name:        "list_sessions",
		Description: "List Cathedral sessions accessible to the current scope (returns exact session IDs in ses_<uuid> format, titles, workspaces, and message counts). Use this before read_session.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Optional substring filter matched against session title or workspace."},
				"limit": map[string]any{"type": "integer", "description": "Maximum number of sessions to return (default 20, max 50)."},
			},
		},
	}
	return out
}

func activeGrantOf(scope *pluginScopeRecord, kind, target string) (*pluginScopeGrantRecord, bool) {
	if scope == nil {
		return nil, false
	}
	for i := range scope.Grants {
		g := scope.Grants[i]
		if g.RevokedAt != "" || g.Mode == "deny" {
			continue
		}
		if g.Kind == kind && g.Target == target {
			gg := g
			return &gg, true
		}
	}
	return nil, false
}

func hasActiveProjectGrant(scope *pluginScopeRecord, needMode string) bool {
	if scope == nil {
		return false
	}
	for _, g := range scope.Grants {
		if g.RevokedAt != "" || g.Kind != "project_fs" {
			continue
		}
		if grantCoversMode(g.Mode, needMode) {
			return true
		}
	}
	return false
}

func hasActivePrivateGrant(scope *pluginScopeRecord, needMode string) bool {
	g, ok := activeGrantOf(scope, "private_fs", "")
	return ok && grantCoversMode(g.Mode, needMode)
}

func hasActiveSkillGrant(scope *pluginScopeRecord, skillName string) bool {
	if _, ok := activeGrantOf(scope, "skills", "*"); ok {
		return true
	}
	if skillName == "" {
		for _, g := range scope.Grants {
			if g.RevokedAt == "" && g.Kind == "skills" && g.Mode == "allow" {
				return true
			}
		}
		return false
	}
	_, ok := activeGrantOf(scope, "skills", skillName)
	return ok
}

func hasActiveSessionGrant(scope *pluginScopeRecord, op string) bool {
	if scope == nil {
		return false
	}
	for _, g := range scope.Grants {
		if g.RevokedAt != "" || g.Kind != "sessions" || g.Mode != "allow" {
			continue
		}
		if boolConfig(g.Config, op) {
			return true
		}
	}
	return false
}

func hasActiveSubagentGrant(scope *pluginScopeRecord, roleKey string) bool {
	if scope == nil {
		return false
	}
	if _, ok := activeGrantOf(scope, "subagent", "*"); ok {
		return true
	}
	if roleKey == "" {
		for _, g := range scope.Grants {
			if g.RevokedAt == "" && g.Kind == "subagent" && g.Mode == "allow" {
				return true
			}
		}
		return false
	}
	roleKey = strings.TrimSpace(roleKey)
	for _, g := range scope.Grants {
		if g.RevokedAt != "" || g.Kind != "subagent" || g.Mode != "allow" {
			continue
		}
		if g.Target == roleKey || strings.EqualFold(g.Target, roleKey) {
			return true
		}
	}
	return false
}

func (d *cathedralDaemon) sessionOwnerOf(sessionID string) (pluginID, scopeID string) {
	if d == nil || d.store == nil || d.store.db == nil || strings.TrimSpace(sessionID) == "" {
		return "", ""
	}
	_ = d.store.reader().QueryRow(
		"SELECT COALESCE(owner_plugin_id, ''), COALESCE(owner_scope_id, '') FROM sessions WHERE id = ?",
		sessionID,
	).Scan(&pluginID, &scopeID)
	return pluginID, scopeID
}

func (d *cathedralDaemon) projectIDForWorkspace(ws string) string {
	if d == nil || d.store == nil || d.store.db == nil || strings.TrimSpace(ws) == "" {
		return ""
	}
	clean := filepath.Clean(strings.TrimSpace(ws))
	var id string
	if err := d.store.reader().QueryRow("SELECT id FROM projects WHERE root_path = ?", clean).Scan(&id); err == nil {
		return id
	}
	return ""
}

// scopeCanAccessSession enforces session isolation:
// - Own private sessions (owner_scope_id == scope.ID) are always accessible to their scope.
// - Another plugin's or scope's private session is NEVER accessible, even under target "*".
// - Ordinary project sessions require an active sessions grant matching that project id or "*".
func (d *cathedralDaemon) scopeCanAccessSession(scope *pluginScopeRecord, sess *sessionRecord, op string) (bool, string) {
	if scope == nil || sess == nil {
		return false, "SCOPE_NOT_FOUND"
	}
	ownerPlugin, ownerScope := d.sessionOwnerOf(sess.ID)
	if ownerScope != "" {
		if ownerPlugin == scope.OwnerPluginID && ownerScope == scope.ID {
			return true, ""
		}
		return false, "GRANT_DENIED"
	}
	projID := d.projectIDForWorkspace(sess.Workspace)
	for _, g := range scope.Grants {
		if g.RevokedAt != "" || g.Kind != "sessions" || g.Mode != "allow" {
			continue
		}
		if !boolConfig(g.Config, op) {
			continue
		}
		if g.Target == "*" || (projID != "" && g.Target == projID) || filepath.Clean(g.Target) == filepath.Clean(sess.Workspace) {
			return true, ""
		}
	}
	return false, "GRANT_DENIED"
}

// hostToolAllowed checks whether toolName is permitted at the request
// validation boundary (intersection of enabled built-in, manifest ceiling,
// and active scope grants). Per-path / per-host checks run again at execution.
func (d *cathedralDaemon) hostToolAllowed(rt pluginScopeRuntime, scope *pluginScopeRecord, toolName string) (string, error) {
	if scope == nil {
		return "SCOPE_NOT_FOUND", errors.New("scope not found")
	}
	if scope.RevokedAt != "" {
		return "SCOPE_REVOKED", errors.New("scope is revoked")
	}
	switch toolName {
	case "read", "read_image", "glob", "grep":
		if d != nil && !d.coreToolsPluginEnabled() {
			return "GRANT_DENIED", errors.New("cathedral-core-tools is disabled")
		}
		if !hasCapability(rt.ManifestCaps, "fs_read") && !hasCapability(rt.ManifestCaps, "fs_write") {
			return "GRANT_DENIED", errors.New("fs_read capability required")
		}
		if !hasActivePrivateGrant(scope, "ro") && !hasActiveProjectGrant(scope, "ro") {
			return "GRANT_DENIED", errors.New("no active fs_read scope grant")
		}
	case "write", "edit":
		if d != nil && !d.coreToolsPluginEnabled() {
			return "GRANT_DENIED", errors.New("cathedral-core-tools is disabled")
		}
		if !hasCapability(rt.ManifestCaps, "fs_write") {
			return "GRANT_DENIED", errors.New("fs_write capability required")
		}
		if !hasActivePrivateGrant(scope, "rw") && !hasActiveProjectGrant(scope, "rw") {
			return "GRANT_DENIED", errors.New("no active fs_write scope grant")
		}
	case "shell":
		if d != nil && !d.coreToolsPluginEnabled() {
			return "GRANT_DENIED", errors.New("cathedral-core-tools is disabled")
		}
		if !hasCapability(rt.ManifestCaps, "shell") {
			return "GRANT_DENIED", errors.New("shell capability required")
		}
		g, ok := activeGrantOf(scope, "shell", "")
		if !ok || (g.Mode != "private_only" && g.Mode != "scoped") {
			return "GRANT_DENIED", errors.New("no active shell scope grant")
		}
	case "web_fetch":
		if d != nil && !d.coreToolsPluginEnabled() {
			return "GRANT_DENIED", errors.New("cathedral-core-tools is disabled")
		}
		if !hasCapability(rt.ManifestCaps, "net") {
			return "GRANT_DENIED", errors.New("net capability required")
		}
		g, ok := activeGrantOf(scope, "net", "")
		if !ok || g.Mode != "allow" {
			return "GRANT_DENIED", errors.New("no active net scope grant")
		}
	case "use_skill":
		if d != nil && !d.skillsPluginEnabled() {
			return "GRANT_DENIED", errors.New("cathedral-skills is disabled")
		}
		if !hasCapability(rt.ManifestCaps, "fs_read") {
			return "GRANT_DENIED", errors.New("fs_read capability required")
		}
		if !hasActiveSkillGrant(scope, "") {
			return "GRANT_DENIED", errors.New("no active skills scope grant")
		}
	case "read_session", "list_sessions":
		if !hasCapability(rt.ManifestCaps, "sessions_read") && !hasCapability(rt.ManifestCaps, "sessions_write") {
			return "GRANT_DENIED", errors.New("sessions_read capability required")
		}
		if !hasActiveSessionGrant(scope, "read") {
			return "GRANT_DENIED", errors.New("no active sessions(read) scope grant")
		}
	case "subagent_spawn", "subagent_wait", "subagent_status", "subagent_cancel":
		if d != nil && !d.subagentsPluginEnabled() {
			return "GRANT_DENIED", errors.New("cathedral-subagents is disabled")
		}
		if !hasCapability(rt.ManifestCaps, "subagent") {
			return "GRANT_DENIED", errors.New("subagent capability required")
		}
		if !hasActiveSubagentGrant(scope, "") {
			return "GRANT_DENIED", errors.New("no active subagent scope grant")
		}
	default:
		return "INVALID_AGENT_REQUEST", errors.New("unsupported scoped host tool: " + toolName)
	}
	return "", nil
}

func (d *cathedralDaemon) logScopedTool(rt pluginScopeRuntime, tool, effect, detail, output, status string) {
	if d == nil || d.store == nil || d.store.db == nil {
		return
	}
	sid := "scope:" + rt.ScopeID
	if rt.RunID != "" {
		sid = "plugin:" + rt.PluginID + ":" + rt.ScopeID + ":" + rt.RunID
	}
	d.store.logTool(sid, tool, effect, detail, output, status)
}

// enforceScopedPolicy evaluates the 5-layer intersection for one scoped host
// tool call (live scope/version, built-in enablement, manifest ceiling, scope
// grant, and global policy profile + approval_mode).
func (d *cathedralDaemon) enforceScopedPolicy(ctx context.Context, rt pluginScopeRuntime, tool, effect, detail string) (*pluginScopeRecord, error) {
	if d == nil || d.store == nil {
		return nil, &scopedPathError{Code: "SCOPE_NOT_FOUND", Message: "store unavailable"}
	}
	scope, err := d.store.getPluginScope(rt.ScopeID)
	if err != nil {
		return nil, &scopedPathError{Code: "SCOPE_NOT_FOUND", Message: err.Error()}
	}
	if scope == nil || scope.OwnerPluginID != rt.PluginID {
		return nil, &scopedPathError{Code: "SCOPE_NOT_FOUND", Message: "scope not found"}
	}
	if scope.RevokedAt != "" {
		d.logScopedTool(rt, tool, effect, detail, "SCOPE_REVOKED", "denied")
		return nil, &scopedPathError{Code: "SCOPE_REVOKED", Message: "scope is revoked"}
	}
	if rt.GrantsVersion > 0 && scope.GrantsVersion != rt.GrantsVersion {
		d.logScopedTool(rt, tool, effect, detail, "GRANT_REVOKED", "denied")
		return nil, &scopedPathError{Code: "GRANT_REVOKED", Message: "scope grants changed during run"}
	}
	if code, allowErr := d.hostToolAllowed(rt, scope, tool); allowErr != nil {
		d.logScopedTool(rt, tool, effect, detail, code+": "+allowErr.Error(), "denied")
		return nil, &scopedPathError{Code: code, Message: allowErr.Error()}
	}

	pol := d.activePolicyProfile()
	rule := "deny"
	switch effect {
	case "fs_read":
		rule = pol.FsRead
	case "fs_write":
		rule = pol.FsWrite
	case "shell":
		rule = pol.Shell
	case "net":
		rule = pol.Net
	case "mcp":
		rule = pol.Mcp
	case "subagent":
		rule = pol.Subagent
	}
	if rule == "allow" {
		return scope, nil
	}
	if rule != "ask" {
		d.logScopedTool(rt, tool, effect, detail, "denied by policy", "denied")
		return nil, &scopedPathError{Code: "GRANT_DENIED", Message: fmt.Sprintf("denied by policy (%s): %s", effect, detail)}
	}
	if rt.ApprovalMode != "ask" || subagentRuntimeOf(ctx) != nil || cronRuntimeOf(ctx) != nil {
		d.logScopedTool(rt, tool, effect, detail, "APPROVAL_REQUIRED", "denied")
		return nil, &scopedPathError{Code: "APPROVAL_REQUIRED", Message: fmt.Sprintf("approval required (%s): %s", effect, detail)}
	}
	ap := &pendingApproval{
		ID:         newID("apr"),
		SessionID:  "scope:" + rt.ScopeID,
		Tool:       tool,
		Effect:     effect,
		Detail:     detail,
		PluginID:   rt.PluginID,
		ScopeID:    rt.ScopeID,
		ScopeLabel: scope.Label,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
		ch:         make(chan bool, 1),
	}
	allowed, aErr := d.awaitApproval(ctx, ap)
	if aErr != nil {
		return nil, aErr
	}
	if !allowed {
		d.logScopedTool(rt, tool, effect, detail, "rejected by user", "denied")
		return nil, &scopedPathError{Code: "GRANT_DENIED", Message: "rejected by user: " + detail}
	}
	d.logScopedTool(rt, tool, effect, detail, "approved by user", "approved")
	return scope, nil
}

const scopedImageMaxBytes = 4 << 20

var allowedScopedImageMimes = map[string]string{
	"image/png":  "image/png",
	"image/jpeg": "image/jpeg",
	"image/jpg":  "image/jpeg",
	"image/webp": "image/webp",
	"image/gif":  "image/gif",
}

func scopedImageMimeFor(declared, path string, data []byte) (string, error) {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if i := strings.IndexByte(s, ';'); i >= 0 {
			s = strings.TrimSpace(s[:i])
		}
		return allowedScopedImageMimes[s]
	}
	if len(data) > 0 {
		if m := norm(http.DetectContentType(data)); m != "" {
			return m, nil
		}
	}
	if m := norm(declared); m != "" {
		return m, nil
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", nil
	case ".jpg", ".jpeg":
		return "image/jpeg", nil
	case ".webp":
		return "image/webp", nil
	case ".gif":
		return "image/gif", nil
	}
	return "", &scopedPathError{Code: "UNSUPPORTED_MEDIA", Message: "unsupported image format (allowed: png, jpeg, webp, gif)"}
}

func (d *cathedralDaemon) loadScopedImage(scopeID, rawPath, declaredMime string) (string, []byte, string, string, error) {
	p, _, pErr := d.resolveScopedPath(scopeID, rawPath, "ro")
	if pErr != nil {
		return "", nil, "", "", pErr
	}
	info, statErr := os.Stat(p)
	if statErr != nil {
		return "", nil, "", "", statErr
	}
	if !info.Mode().IsRegular() {
		return "", nil, "", "", errors.New("path is not a regular file")
	}
	if info.Size() <= 0 {
		return "", nil, "", "", errors.New("image file is empty")
	}
	if info.Size() > scopedImageMaxBytes {
		return "", nil, "", "", fmt.Errorf("image exceeds max size (%d bytes)", scopedImageMaxBytes)
	}
	data, rErr := os.ReadFile(p)
	if rErr != nil {
		return "", nil, "", "", rErr
	}
	mime, mErr := scopedImageMimeFor(declaredMime, p, data)
	if mErr != nil {
		return "", nil, "", "", mErr
	}
	return p, data, mime, filepath.Base(p), nil
}

// --- scoped host tool dispatcher (reuses cathedral-core-tools helpers) ------

func (d *cathedralDaemon) executeScopedHostTool(ctx context.Context, rt pluginScopeRuntime, name string, rawArgs map[string]any) (string, error) {
	args := make(map[string]string, len(rawArgs))
	for k, v := range rawArgs {
		switch x := v.(type) {
		case string:
			args[k] = x
		case nil:
			args[k] = ""
		default:
			b, _ := json.Marshal(x)
			args[k] = string(b)
		}
	}
	if name != "web_fetch" && name != "list_sessions" && name != "read_image" {
		normArgs, normErr := normalizeToolArgs(name, args)
		if normErr != nil {
			return "", normErr
		}
		args = normArgs
	}
	effect, detail := toolEffectAndDetail(name, args)
	if name == "list_sessions" {
		effect = "fs_read"
		detail = strings.TrimSpace(args["query"])
	} else if name == "read_image" {
		effect = "fs_read"
		detail = strings.TrimSpace(args["path"])
	}
	if effect == "" {
		return "", &scopedPathError{Code: "TOOL_NOT_ALLOWED", Message: "unknown tool: " + name}
	}
	scope, err := d.enforceScopedPolicy(ctx, rt, name, effect, detail)
	if err != nil {
		return "", err
	}

	switch name {
	case "read_image":
		rawPath := strings.TrimSpace(args["path"])
		if rawPath == "" {
			return "", errors.New("path is required")
		}
		_, data, mime, nameOnly, lErr := d.loadScopedImage(scope.ID, rawPath, "")
		if lErr != nil {
			d.logScopedTool(rt, name, effect, detail, lErr.Error(), "error")
			return "", lErr
		}
		meta, _ := json.Marshal(map[string]any{
			"ok":    true,
			"path":  rawPath,
			"name":  nameOnly,
			"mime":  mime,
			"bytes": len(data),
		})
		d.logScopedTool(rt, name, effect, detail, fmt.Sprintf("%s (%d bytes)", mime, len(data)), "ok")
		return string(meta), nil

	case "read":
		p, _, pErr := d.resolveScopedPath(scope.ID, args["path"], "ro")
		if pErr != nil {
			return "", pErr
		}
		offset := parsePositiveInt(args["offset"], 1, 0)
		limit := parsePositiveInt(args["limit"], 400, 2000)
		out, rErr := readFileWindow(p, offset, limit)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(rErr), statusLabel(rErr))
		return out, rErr

	case "write":
		p, _, pErr := d.resolveScopedPath(scope.ID, args["path"], "rw")
		if pErr != nil {
			return "", pErr
		}
		_, statErr := os.Stat(p)
		existed := statErr == nil
		if mkErr := os.MkdirAll(filepath.Dir(p), 0o755); mkErr != nil {
			return "", mkErr
		}
		content := args["content"]
		if wErr := os.WriteFile(p, []byte(content), 0o644); wErr != nil {
			return "", wErr
		}
		verb := "created"
		if existed {
			verb = "overwrote"
		}
		lineCount := 0
		if len(content) > 0 {
			lineCount = strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1
		}
		d.logScopedTool(rt, name, effect, detail, verb, "ok")
		return fmt.Sprintf("%s %s (%d lines, %d bytes)", verb, args["path"], lineCount, len(content)), nil

	case "edit":
		p, _, pErr := d.resolveScopedPath(scope.ID, args["path"], "rw")
		if pErr != nil {
			return "", pErr
		}
		out, eErr := editFileSnippet(p, args["path"], args["old"], args["new"], parseBoolArg(args["replace_all"]))
		d.logScopedTool(rt, name, effect, detail, statusOrErr(eErr), statusLabel(eErr))
		return out, eErr

	case "glob":
		baseTarget := strings.TrimSpace(args["path"])
		if baseTarget == "" {
			baseTarget = "."
		}
		root, _, pErr := d.resolveScopedPath(scope.ID, baseTarget, "ro")
		if pErr != nil {
			return "", pErr
		}
		pat := args["pattern"]
		matches := []string{}
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, wErr error) error {
			if wErr != nil {
				return nil
			}
			// Never follow or list symlinks in scoped glob.
			if entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			n := entry.Name()
			if entry.IsDir() && (n == ".git" || n == "node_modules" || n == ".flick" || n == "dist") {
				return filepath.SkipDir
			}
			if !entry.IsDir() {
				rel, _ := filepath.Rel(root, path)
				if ok, _ := doublestar.PathMatch(pat, filepath.ToSlash(rel)); ok {
					matches = append(matches, rel)
					if len(matches) >= 200 {
						return filepath.SkipAll
					}
				}
			}
			return nil
		})
		d.logScopedTool(rt, name, effect, detail, fmt.Sprintf("%d matches", len(matches)), "ok")
		return strings.Join(matches, "\n"), nil

	case "grep":
		baseTarget := strings.TrimSpace(args["path"])
		if baseTarget == "" {
			baseTarget = "."
		}
		root, _, pErr := d.resolveScopedPath(scope.ID, baseTarget, "ro")
		if pErr != nil {
			return "", pErr
		}
		grepArgs := map[string]string{}
		for k, v := range args {
			grepArgs[k] = v
		}
		grepArgs["path"] = ""
		out, gErr := d.grepWorkspace(ctx, root, grepArgs)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(gErr), statusLabel(gErr))
		return out, gErr

	case "web_fetch":
		ng, _ := activeGrantOf(scope, "net", "")
		out, fErr := scopedFetchURL(ctx, args["url"], ng)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(fErr), statusLabel(fErr))
		return out, fErr

	case "use_skill":
		skillName := strings.TrimSpace(args["name"])
		if !hasActiveSkillGrant(scope, skillName) {
			d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
			return "", &scopedPathError{Code: "GRANT_DENIED", Message: "skill not granted: " + skillName}
		}
		out, sErr := loadSkillContent(d.workspaceDir, skillName)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(sErr), statusLabel(sErr))
		return out, sErr

	case "shell":
		out, sErr := d.execScopedShell(ctx, rt, scope, args["command"], args["cwd"], shellTimeoutSeconds(args["timeout"]))
		d.logScopedTool(rt, name, effect, detail, statusOrErr(sErr), statusLabel(sErr))
		return out, sErr

	case "list_sessions":
		limit := 20
		if rawLim := strings.TrimSpace(args["limit"]); rawLim != "" {
			if n, convErr := strconv.Atoi(rawLim); convErr == nil && n > 0 {
				limit = n
			}
		}
		if limit > 50 {
			limit = 50
		}
		query := strings.ToLower(strings.TrimSpace(args["query"]))
		rows, qErr := d.store.reader().Query(
			`SELECT s.id, s.title, s.workspace, s.created_at,
			        (SELECT COUNT(*) FROM messages m WHERE m.session_id = s.id) AS msg_count,
			        COALESCE(s.owner_plugin_id, ''), COALESCE(s.owner_scope_id, '')
			 FROM sessions s
			 ORDER BY s.created_at DESC
			 LIMIT 200`,
		)
		if qErr != nil {
			d.logScopedTool(rt, name, effect, detail, qErr.Error(), "error")
			return "", qErr
		}
		type rawListedSess struct {
			rec         sessionRecord
			msgCount    int
			ownerPlugin string
			ownerScope  string
		}
		var candidates []rawListedSess
		for rows.Next() {
			var item rawListedSess
			if sErr := rows.Scan(&item.rec.ID, &item.rec.Title, &item.rec.Workspace, &item.rec.CreatedAt, &item.msgCount, &item.ownerPlugin, &item.ownerScope); sErr != nil {
				continue
			}
			candidates = append(candidates, item)
		}
		rows.Close()
		type listedSess struct {
			ID           string `json:"session_id"`
			Title        string `json:"title"`
			Workspace    string `json:"workspace"`
			ProjectID    string `json:"project_id,omitempty"`
			CreatedAt    string `json:"created_at"`
			MessageCount int    `json:"message_count"`
			Private      bool   `json:"private,omitempty"`
		}
		outList := make([]listedSess, 0, min(limit, 20))
		for _, item := range candidates {
			if len(outList) >= limit {
				break
			}
			if ok, _ := d.scopeCanAccessSession(scope, &item.rec, "read"); !ok {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(item.rec.Title), query) && !strings.Contains(strings.ToLower(item.rec.Workspace), query) {
				continue
			}
			outList = append(outList, listedSess{
				ID:           item.rec.ID,
				Title:        item.rec.Title,
				Workspace:    item.rec.Workspace,
				ProjectID:    d.projectIDForWorkspace(item.rec.Workspace),
				CreatedAt:    item.rec.CreatedAt,
				MessageCount: item.msgCount,
				Private:      item.ownerScope != "",
			})
		}
		raw, _ := json.Marshal(map[string]any{"sessions": outList})
		d.logScopedTool(rt, name, effect, detail, fmt.Sprintf("%d sessions", len(outList)), "ok")
		return string(raw), nil

	case "read_session":
		target := strings.TrimSpace(args["session_id"])
		if target == "" {
			return "", errors.New("session_id is required")
		}
		sess, gErr := d.store.getSession(target)
		if gErr != nil || sess == nil {
			d.logScopedTool(rt, name, effect, detail, "not found", "denied")
			return "", &scopedPathError{Code: "GRANT_DENIED", Message: "session not found: " + target}
		}
		if ok, code := d.scopeCanAccessSession(scope, sess, "read"); !ok {
			d.logScopedTool(rt, name, effect, detail, code, "denied")
			return "", &scopedPathError{Code: code, Message: "session access denied: " + target}
		}
		out, rErr := d.readSessionToolGo(args)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(rErr), statusLabel(rErr))
		return out, rErr

	case "subagent_spawn":
		if subagentRuntimeOf(ctx) != nil {
			d.logScopedTool(rt, name, effect, detail, "SUBAGENT_DEPTH_EXCEEDED", "denied")
			return "", &scopedPathError{Code: "SUBAGENT_DEPTH_EXCEEDED", Message: "subagents cannot spawn other subagents"}
		}
		roleKey := strings.TrimSpace(args["role"])
		if !hasActiveSubagentGrant(scope, roleKey) {
			d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
			return "", &scopedPathError{Code: "GRANT_DENIED", Message: "subagent role not granted: " + roleKey}
		}
		// Resolve role id as well if granted by id while called by name.
		if role, rErr := d.findRoleByIDOrName(roleKey); rErr == nil && role != nil {
			if !hasActiveSubagentGrant(scope, role.ID) && !hasActiveSubagentGrant(scope, role.Name) {
				d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
				return "", &scopedPathError{Code: "GRANT_DENIED", Message: "subagent role not granted: " + role.Name}
			}
		}
		ownerSessID := "scope:" + scope.ID
		childRT := rt
		childRT.ApprovalMode = "deny_ask"
		task, sErr := d.spawnSubagentFromToolWithScope(ctx, ownerSessID, roleKey, args["prompt"], &childRT)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(sErr), statusLabel(sErr))
		if sErr != nil {
			return "", sErr
		}
		raw, _ := json.Marshal(task)
		return string(raw), nil

	case "subagent_wait":
		ownerSessID := "scope:" + scope.ID
		ids := splitCSV(args["task_ids"])
		for _, id := range ids {
			task, tErr := d.store.getSubagentTask(id)
			if tErr != nil || task == nil || task.SessionID != ownerSessID {
				d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
				return "", &scopedPathError{Code: "GRANT_DENIED", Message: "subagent task not accessible: " + id}
			}
		}
		out, wErr := d.waitSubagentTasks(ctx, ownerSessID, ids, 30*time.Second)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(wErr), statusLabel(wErr))
		return out, wErr

	case "subagent_status":
		ownerSessID := "scope:" + scope.ID
		ids := splitCSV(args["task_ids"])
		tasks, tErr := d.store.listSubagentTasks(ownerSessID)
		if tErr != nil {
			return "", tErr
		}
		if len(ids) > 0 {
			want := map[string]bool{}
			for _, id := range ids {
				want[id] = true
			}
			filtered := make([]subagentTaskRecord, 0, len(tasks))
			for _, task := range tasks {
				if want[task.ID] {
					filtered = append(filtered, task)
				}
			}
			tasks = filtered
		}
		raw, _ := json.Marshal(tasks)
		d.logScopedTool(rt, name, effect, detail, fmt.Sprintf("%d tasks", len(tasks)), "ok")
		return string(raw), nil

	case "subagent_cancel":
		ownerSessID := "scope:" + scope.ID
		taskID := strings.TrimSpace(args["task_id"])
		task, tErr := d.store.getSubagentTask(taskID)
		if tErr != nil || task == nil || task.SessionID != ownerSessID {
			d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
			return "", &scopedPathError{Code: "GRANT_DENIED", Message: "subagent task not accessible: " + taskID}
		}
		out, cErr := d.cancelSubagentByID(ctx, ownerSessID, taskID)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(cErr), statusLabel(cErr))
		return out, cErr

	default:
		return "", &scopedPathError{Code: "TOOL_NOT_ALLOWED", Message: "unsupported scoped host tool: " + name}
	}
}

func statusOrErr(err error) string {
	if err != nil {
		return err.Error()
	}
	return "ok"
}

func statusLabel(err error) string {
	if err != nil {
		return "error"
	}
	return "ok"
}

// --- Flick FFI anchor (resolve_plugin_grant_request) ------------------------

func ffiResolvePluginGrantRequest(_ *flickrt.Fiber, daemonVal, reqIDVal, bodyVal flickrt.Value) (flickrt.Value, error) {
	d := takeDaemon(daemonVal)
	reqID := strings.TrimSpace(flickrt.AsString(reqIDVal))
	body := strings.TrimSpace(flickrt.AsString(bodyVal))
	if reqID == "" {
		return nil, errors.New("req_id is required")
	}
	var in struct {
		Approved  *bool `json:"approved"`
		Cancelled bool  `json:"cancelled"`
		Deny      bool  `json:"deny"`
	}
	if body != "" {
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, errors.New("invalid grant resolution payload")
		}
	}
	approved := false
	if in.Approved != nil {
		approved = *in.Approved
	}
	if in.Cancelled || in.Deny {
		approved = false
	}
	res, scope, found, err := d.resolvePluginGrantRequest(reqID, approved)
	if !found {
		return nil, errors.New("grant request not found or expired: " + reqID)
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(map[string]any{
		"answered":  res.Answered,
		"approved":  res.Approved,
		"cancelled": res.Cancelled,
		"reason":    res.Reason,
		"scope":     scope,
	})
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}
