package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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

func scopedHostToolCatalog() map[string]mcpToolSchema {
	raw := F_Cathedral_Core_PluginScopePolicy__catalog_json(flickBridgeFiber(), scopedImageMaxBytes>>20)
	var tools []mcpToolSchema
	if json.Unmarshal([]byte(raw), &tools) != nil {
		return nil
	}
	out := make(map[string]mcpToolSchema, len(tools))
	for _, tool := range tools {
		out[tool.Name] = tool
	}
	return out
}

// Execution adapters need the original grant and its host-specific config.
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
			return &g, true
		}
	}
	return nil, false
}

// Project only policy inputs. Keep platform path cleaning and Unicode
// EqualFold semantics consistent with the host's workspace and role lookups.
func scopeSnapshot(scope *pluginScopeRecord, op string, roles ...string) map[string]any {
	grants := make([]map[string]any, 0, len(scope.Grants))
	for _, g := range scope.Grants {
		enabled, _ := g.Config[op].(bool)
		matches := []string{}
		for _, key := range roles {
			if strings.EqualFold(g.Target, strings.TrimSpace(key)) {
				matches = append(matches, key)
			}
		}
		grants = append(grants, map[string]any{
			"gkind": g.Kind, "mode": g.Mode, "target": g.Target, "revoked": g.RevokedAt != "",
			"workspace": filepath.Clean(g.Target), "operation": enabled, "role_keys": matches,
		})
	}
	return map[string]any{"plugin": scope.OwnerPluginID, "id": scope.ID, "revoked": scope.RevokedAt != "", "grants": grants}
}

func scopedTargetError(scope *pluginScopeRecord, tool, key string, role *roleRecord) string {
	var id, name string
	if role != nil {
		id, name = role.ID, role.Name
	}
	target, _ := json.Marshal(map[string]any{
		"snapshot": scopeSnapshot(scope, "", key, id, name),
		"tool":     tool, "key": key, "role_id": id, "role_name": name,
	})
	return F_Cathedral_Core_PluginScopePolicy__target_error(flickBridgeFiber(), string(target))
}

func hasActiveSubagentGrant(scope *pluginScopeRecord, roleKey string) bool {
	return scope != nil && scopedTargetError(scope, "subagent_spawn", roleKey, nil) == ""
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

type scopedSession struct {
	ID           string `json:"session_id"`
	Title        string `json:"title"`
	Workspace    string `json:"workspace"`
	Clean        string `json:"clean"`
	ProjectID    string `json:"project_id"`
	CreatedAt    string `json:"created_at"`
	MessageCount int    `json:"message_count"`
	Owner        string `json:"owner"`
	OwnerScope   string `json:"owner_scope"`
}

func (d *cathedralDaemon) visibleSessions(scope *pluginScopeRecord, op string, sessions []scopedSession, query, limit string) ([]json.RawMessage, error) {
	for i := range sessions {
		sessions[i].Clean = filepath.Clean(sessions[i].Workspace)
		sessions[i].ProjectID = d.projectIDForWorkspace(sessions[i].Workspace)
	}
	snapshot, _ := json.Marshal(scopeSnapshot(scope, op))
	rows, _ := json.Marshal(sessions)
	raw := F_Cathedral_Core_PluginScopePolicy__sessions_json(flickBridgeFiber(), string(snapshot), string(rows), query, limit)
	var out []json.RawMessage
	err := json.Unmarshal([]byte(raw), &out)
	return out, err
}

func (d *cathedralDaemon) scopeCanAccessSession(scope *pluginScopeRecord, sess *sessionRecord, op string) (bool, string) {
	if scope == nil || sess == nil {
		return false, "SCOPE_NOT_FOUND"
	}
	owner, ownerScope := d.sessionOwnerOf(sess.ID)
	visible, err := d.visibleSessions(scope, op, []scopedSession{{ID: sess.ID, Workspace: sess.Workspace, Owner: owner, OwnerScope: ownerScope}}, "", "1")
	if err != nil || len(visible) != 1 {
		return false, "GRANT_DENIED"
	}
	return true, ""
}

type scopedDecision struct{ Action, Code, Message, Audit string }

func (d *cathedralDaemon) scopedDecision(ctx context.Context, rt pluginScopeRuntime, scope *pluginScopeRecord, tool, effect, detail string, execute bool) scopedDecision {
	var profile policyProfile
	if execute {
		profile = d.activePolicyProfile()
	}
	raw, _ := json.Marshal(map[string]any{
		"snapshot": scopeSnapshot(scope, "read"), "caps": append([]string{}, rt.ManifestCaps...),
		"core": d.coreToolsPluginEnabled(), "skills": d.skillsPluginEnabled(), "subagents": d.subagentsPluginEnabled(),
		"tool": tool, "execute": execute, "effect": effect, "detail": detail, "profile": profile,
		"approval": rt.ApprovalMode, "nested": subagentRuntimeOf(ctx) != nil, "cron": cronRuntimeOf(ctx) != nil,
	})
	result := F_Cathedral_Core_PluginScopePolicy__authorize_json(flickBridgeFiber(), string(raw))
	var decision scopedDecision
	if json.Unmarshal([]byte(result), &decision) != nil || (decision.Action != "allow" && decision.Action != "ask" && decision.Action != "deny") {
		return scopedDecision{"deny", "GRANT_DENIED", "invalid scope decision", "GRANT_DENIED"}
	}
	return decision
}

func (d *cathedralDaemon) hostToolAllowed(rt pluginScopeRuntime, scope *pluginScopeRecord, toolName string) (string, error) {
	if scope == nil {
		return "SCOPE_NOT_FOUND", errors.New("scope not found")
	}
	decision := d.scopedDecision(nil, rt, scope, toolName, "", "", false)
	if decision.Action != "allow" {
		return decision.Code, errors.New(decision.Message)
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
	decision := d.scopedDecision(ctx, rt, scope, tool, effect, detail, true)
	switch decision.Action {
	case "allow":
		return scope, nil
	case "deny":
		d.logScopedTool(rt, tool, effect, detail, decision.Audit, "denied")
		return nil, &scopedPathError{Code: decision.Code, Message: decision.Message}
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

func scopedImageMimeFor(declared, path string, data []byte) (string, error) {
	var sniffed string
	if len(data) > 0 {
		sniffed = http.DetectContentType(data)
	}
	mime := F_Cathedral_Core_PluginScopePolicy__image_mime(flickBridgeFiber(), sniffed, declared, filepath.Ext(path))
	if mime != "" {
		return mime, nil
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
		if msg := scopedTargetError(scope, name, skillName, nil); msg != "" {
			d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
			return "", &scopedPathError{Code: "GRANT_DENIED", Message: msg}
		}
		out, sErr := loadSkillContent(d.workspaceDir, skillName)
		d.logScopedTool(rt, name, effect, detail, statusOrErr(sErr), statusLabel(sErr))
		return out, sErr

	case "shell":
		out, sErr := d.execScopedShell(ctx, rt, scope, args["command"], args["cwd"], shellTimeoutSeconds(args["timeout"]))
		d.logScopedTool(rt, name, effect, detail, statusOrErr(sErr), statusLabel(sErr))
		return out, sErr

	case "list_sessions":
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
		candidates := []scopedSession{}
		for rows.Next() {
			var item scopedSession
			if err := rows.Scan(&item.ID, &item.Title, &item.Workspace, &item.CreatedAt, &item.MessageCount, &item.Owner, &item.OwnerScope); err == nil {
				candidates = append(candidates, item)
			}
		}
		rows.Close()
		outList, err := d.visibleSessions(scope, "read", candidates, args["query"], args["limit"])
		if err != nil {
			return "", err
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
		role, roleErr := d.findRoleByIDOrName(roleKey)
		if roleErr != nil {
			role = nil
		}
		if msg := scopedTargetError(scope, name, roleKey, role); msg != "" {
			d.logScopedTool(rt, name, effect, detail, "GRANT_DENIED", "denied")
			return "", &scopedPathError{Code: "GRANT_DENIED", Message: msg}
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
			available := make([]string, len(tasks))
			for i := range tasks {
				available[i] = tasks[i].ID
			}
			all, _ := json.Marshal(available)
			wanted, _ := json.Marshal(ids)
			raw := F_Cathedral_Core_PluginScopePolicy__task_indices_json(flickBridgeFiber(), string(all), string(wanted))
			var indices []int
			if err := json.Unmarshal([]byte(raw), &indices); err != nil {
				return "", err
			}
			filtered := make([]subagentTaskRecord, 0, len(indices))
			for _, i := range indices {
				if i < 0 || i >= len(tasks) {
					return "", errors.New("invalid task index")
				}
				filtered = append(filtered, tasks[i])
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
