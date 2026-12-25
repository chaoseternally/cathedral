package main

import (
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// ============================================================================
// Host services for stdio-jsonrpc plugins: `sessions/*` and `subagents/*`
// (dispatched from pluginProcess.handleCallback in ffi_plugin_rpc.go, which
// enforces the capability gates). Every method here re-checks workspace
// ownership: a plugin may only touch sessions (and subagent tasks attached
// to them) that belong to its own project/workspace.
// ============================================================================

func pluginRPCDenied(message string) *pluginRPCError {
	return &pluginRPCError{Code: -32001, Message: message}
}

func pluginRPCBadParams(message string) *pluginRPCError {
	return &pluginRPCError{Code: -32602, Message: message}
}

func pluginRPCInternal(err error) *pluginRPCError {
	return &pluginRPCError{Code: -32603, Message: err.Error()}
}

// ffiPluginSubagentsEnabled reports whether the `cathedral-subagents`
// built-in plugin is effectively enabled (explicit plugin_states row
// wins, built-in default is enabled). It backs Ffi.subagents_plugin_enabled
// — the used foreign decl that keeps this file in the Flick build — and
// the subagents/* callback gate below reads the same state.
func ffiPluginSubagentsEnabled(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).subagentsPluginEnabled()
}

// pluginSessionParams is the shared params shape of the sessions/* and
// subagents/* plugin callbacks. Aliases (id, message, text, ...) are
// accepted so simple plugin clients are not forced into one spelling.
type pluginSessionParams struct {
	SessionID     string   `json:"session_id"`
	ScopeID       string   `json:"scope_id"`
	ID            string   `json:"id"`
	TaskID        string   `json:"task_id"`
	TaskIDs       []string `json:"task_ids"`
	Content       string   `json:"content"`
	Message       string   `json:"message"`
	Text          string   `json:"text"`
	Prompt        string   `json:"prompt"`
	Title         string   `json:"title"`
	Workspace     string   `json:"workspace"`
	Provider      string   `json:"provider"`
	Model         string   `json:"model"`
	Role          string   `json:"role"`
	RoleID        string   `json:"role_id"`
	Agent         string   `json:"agent"`
	AttachmentIDs []string `json:"attachment_ids"`
	Skills        []string `json:"skills"`
	References    []struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	} `json:"references"`
	Limit     int `json:"limit"`
	TimeoutMS int `json:"timeout_ms"`
}

func (in pluginSessionParams) sessionID() string {
	return firstNonEmpty(strings.TrimSpace(in.SessionID), strings.TrimSpace(in.ID))
}

func (in pluginSessionParams) contentText() string {
	return firstNonEmpty(in.Content, in.Message, in.Text, in.Prompt)
}

func (in pluginSessionParams) promptText() string {
	return firstNonEmpty(in.Prompt, in.Content, in.Message, in.Text)
}

func (in pluginSessionParams) roleKey() string {
	return firstNonEmpty(strings.TrimSpace(in.Role), strings.TrimSpace(in.RoleID), strings.TrimSpace(in.Agent))
}

func (in pluginSessionParams) taskID() string {
	if id := strings.TrimSpace(in.TaskID); id != "" {
		return id
	}
	return strings.TrimSpace(in.ID)
}

func (in pluginSessionParams) taskIDs() []string {
	if len(in.TaskIDs) > 0 {
		return in.TaskIDs
	}
	if id := in.taskID(); id != "" {
		return []string{id}
	}
	return nil
}

func parsePluginSessionParams(params json.RawMessage) (pluginSessionParams, *pluginRPCError) {
	var in pluginSessionParams
	if len(params) == 0 {
		return in, nil
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return in, pluginRPCBadParams("invalid params")
	}
	return in, nil
}

// pluginScope resolves the workspace this plugin is confined to: the
// project root for its ProjectID, or the daemon workspace when the plugin
// was launched without one. name is the legacy hint stored on older
// session rows (the project id, or the workspace directory's basename),
// mirroring Api.Sessions.sessions_for.
func (p *pluginProcess) pluginScope() (root string, name string, err error) {
	if p.daemon == nil {
		return "", "", errors.New("plugin daemon is unavailable")
	}
	root, err = p.daemon.pluginWorkingDir(p.cfg.ProjectID)
	if err != nil {
		return "", "", err
	}
	name = strings.TrimSpace(p.cfg.ProjectID)
	if name == "" {
		name = filepath.Base(root)
	}
	return root, name, nil
}

// workspaceHintMatches mirrors Api.Sessions.session_in_workspace: a stored
// workspace hint belongs to the scope when it equals the scope name or
// cleans to the scope root.
func workspaceHintMatches(hint string, root string, name string) bool {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return false
	}
	if hint == name {
		return true
	}
	return filepath.Clean(hint) == filepath.Clean(root)
}

// sessionSourceWorkspace reads the worktree source root of a session. The
// column is absent from minimal test schemas, so any failure reads as "".
func (p *pluginProcess) sessionSourceWorkspace(sessionID string) string {
	if p.daemon == nil || p.daemon.store == nil || p.daemon.store.db == nil {
		return ""
	}
	var source string
	if err := p.daemon.store.reader().QueryRow(
		"SELECT source_workspace FROM sessions WHERE id = ?", sessionID,
	).Scan(&source); err != nil {
		return ""
	}
	return source
}

func (p *pluginProcess) sessionInPluginScope(sess *sessionRecord, root string, name string) bool {
	if sess == nil {
		return false
	}
	if workspaceHintMatches(sess.Workspace, root, name) {
		return true
	}
	// Worktree-isolated sessions keep listing under their project: the
	// workspace is the worktree directory, source_workspace the root.
	return workspaceHintMatches(p.sessionSourceWorkspace(sess.ID), root, name)
}

// scopedPluginSession loads one session and enforces plugin ownership: a
// missing row is a params error, a row from another workspace is a
// permission denial (never leaked to the caller as readable data).
func (p *pluginProcess) scopedPluginSession(sessionID string) (*sessionRecord, string, string, *pluginRPCError) {
	if p.daemon == nil || p.daemon.store == nil {
		return nil, "", "", pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	root, name, err := p.pluginScope()
	if err != nil {
		return nil, "", "", pluginRPCInternal(err)
	}
	sess, err := p.daemon.store.getSession(sessionID)
	if err != nil {
		return nil, root, name, pluginRPCInternal(err)
	}
	if sess == nil {
		return nil, root, name, pluginRPCBadParams("session not found: " + sessionID)
	}
	// Never expose private scope-owned sessions through unscoped workspace calls.
	if _, ownerScope := p.daemon.sessionOwnerOf(sess.ID); ownerScope != "" {
		return nil, root, name, pluginRPCDenied("session belongs to a private scope: " + sessionID)
	}
	if !p.sessionInPluginScope(sess, root, name) {
		return nil, root, name, pluginRPCDenied("session belongs to another workspace: " + sessionID)
	}
	return sess, root, name, nil
}

func (p *pluginProcess) resolvePluginSessionWithScope(in pluginSessionParams, op string) (*sessionRecord, *pluginScopeRecord, *pluginRPCError) {
	sessionID := in.sessionID()
	if sessionID == "" {
		return nil, nil, pluginRPCBadParams("session_id is required")
	}
	if strings.TrimSpace(in.ScopeID) == "" {
		sess, _, _, rpcErr := p.scopedPluginSession(sessionID)
		return sess, nil, rpcErr
	}
	scope, rpcErr := p.ownedPluginScope(in.ScopeID)
	if rpcErr != nil {
		return nil, nil, rpcErr
	}
	if scope.RevokedAt != "" {
		return nil, nil, pluginRPCDenied("SCOPE_REVOKED")
	}
	sess, err := p.daemon.store.getSession(sessionID)
	if err != nil {
		return nil, scope, pluginRPCInternal(err)
	}
	if sess == nil {
		return nil, scope, pluginRPCBadParams("session not found: " + sessionID)
	}
	if ok, code := p.daemon.scopeCanAccessSession(scope, sess, op); !ok {
		return nil, scope, pluginRPCDenied(code + ": session access denied: " + sessionID)
	}
	return sess, scope, nil
}

func (p *pluginProcess) handlePluginSessions(method string, params json.RawMessage) (any, *pluginRPCError) {
	in, rpcErr := parsePluginSessionParams(params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch method {
	case "sessions/list":
		return p.pluginSessionsList(in)
	case "sessions/create":
		return p.pluginSessionsCreate(in)
	case "sessions/get":
		return p.pluginSessionsGet(in)
	case "sessions/messages":
		return p.pluginSessionsMessages(in)
	case "sessions/send":
		return p.pluginSessionsSend(in)
	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

func (p *pluginProcess) pluginSessionsList(in pluginSessionParams) (any, *pluginRPCError) {
	if p.daemon == nil || p.daemon.store == nil || p.daemon.store.db == nil {
		return nil, pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	root, name, err := p.pluginScope()
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	if ws := strings.TrimSpace(in.Workspace); ws != "" && !workspaceHintMatches(ws, root, name) {
		return nil, pluginRPCDenied("workspace does not belong to this plugin: " + ws)
	}
	rows, err := p.daemon.store.reader().Query(
		"SELECT id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at, acp_session_id, acp_synced_head_id FROM sessions ORDER BY created_at DESC",
	)
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	all := []sessionRecord{}
	for rows.Next() {
		var rec sessionRecord
		var thinkingJSON string
		if err := rows.Scan(&rec.ID, &rec.Workspace, &rec.Title, &rec.Provider, &rec.Model, &thinkingJSON, &rec.ActiveHeadID, &rec.CreatedAt, &rec.ACPSessionID, &rec.ACPSyncedHead); err != nil {
			rows.Close()
			return nil, pluginRPCInternal(err)
		}
		rec.ThinkingByModel = thinkingChoices(decodeThinkingMap(thinkingJSON))
		all = append(all, rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, pluginRPCInternal(err)
	}
	rows.Close()
	// Filter only after the rows are drained: the store pins a single
	// connection, and the per-session source lookup would deadlock
	// against the open query.
	sessions := []sessionRecord{}
	if strings.TrimSpace(in.ScopeID) != "" {
		scope, rpcErr := p.ownedPluginScope(in.ScopeID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if scope.RevokedAt != "" {
			return nil, pluginRPCDenied("SCOPE_REVOKED")
		}
		for i := range all {
			if ok, _ := p.daemon.scopeCanAccessSession(scope, &all[i], "read"); ok {
				sessions = append(sessions, all[i])
			}
		}
	} else {
		for i := range all {
			if _, ownerScope := p.daemon.sessionOwnerOf(all[i].ID); ownerScope != "" {
				continue
			}
			if p.sessionInPluginScope(&all[i], root, name) {
				sessions = append(sessions, all[i])
			}
		}
	}
	if in.Limit > 0 && len(sessions) > in.Limit {
		sessions = sessions[:in.Limit]
	}
	return map[string]any{"sessions": sessions}, nil
}

func (p *pluginProcess) pluginSessionsCreate(in pluginSessionParams) (any, *pluginRPCError) {
	if p.daemon == nil || p.daemon.store == nil || p.daemon.store.db == nil {
		return nil, pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	root, name, err := p.pluginScope()
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	if ws := strings.TrimSpace(in.Workspace); ws != "" && !workspaceHintMatches(ws, root, name) {
		return nil, pluginRPCDenied("workspace does not belong to this plugin: " + ws)
	}
	// Mirror Api.Sessions.create_from_body: settings defaults, an empty
	// model pairs with an empty provider, and the workspace is forced to
	// the plugin's own root (a plugin can never mint a foreign session).
	settings, _ := p.daemon.store.getSettings()
	provider := firstNonEmpty(strings.TrimSpace(in.Provider), settings["default_chat_provider"], settings["default_provider"])
	model := firstNonEmpty(strings.TrimSpace(in.Model), settings["default_chat_model"], settings["default_model"])
	if model == "" {
		provider = ""
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Новая сессия"
	}
	workspaceRoot := filepath.Clean(root)
	ownerPlugin := ""
	ownerScope := ""
	if strings.TrimSpace(in.ScopeID) != "" {
		scope, rpcErr := p.ownedPluginScope(in.ScopeID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if scope.RevokedAt != "" {
			return nil, pluginRPCDenied("SCOPE_REVOKED")
		}
		workspaceRoot = filepath.Clean(scope.PrivateRoot)
		ownerPlugin = p.cfg.PluginID
		ownerScope = scope.ID
	}
	rec := sessionRecord{
		ID:              newID("ses"),
		Workspace:       workspaceRoot,
		Title:           title,
		Provider:        provider,
		Model:           model,
		ThinkingByModel: []thinkingChoice{},
		ActiveHeadID:    "",
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	p.daemon.store.ensurePluginScopeSchema()
	if _, err := p.daemon.store.db.Exec(
		"INSERT INTO sessions(id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at, owner_plugin_id, owner_scope_id) VALUES(?,?,?,?,?,?,?,?,?,?)",
		rec.ID, rec.Workspace, rec.Title, rec.Provider, rec.Model, "{}", rec.ActiveHeadID, rec.CreatedAt, ownerPlugin, ownerScope,
	); err != nil {
		return nil, pluginRPCInternal(err)
	}
	created, err := p.daemon.store.getSession(rec.ID)
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	if created == nil {
		created = &rec
	}
	return map[string]any{"session": created}, nil
}

func (p *pluginProcess) pluginSessionsGet(in pluginSessionParams) (any, *pluginRPCError) {
	sess, _, rpcErr := p.resolvePluginSessionWithScope(in, "read")
	if rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"session": sess}, nil
}

func (p *pluginProcess) pluginSessionsMessages(in pluginSessionParams) (any, *pluginRPCError) {
	sess, _, rpcErr := p.resolvePluginSessionWithScope(in, "read")
	if rpcErr != nil {
		return nil, rpcErr
	}
	sessionID := sess.ID
	messages, err := p.daemon.store.listMessages(sessionID)
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	if messages == nil {
		messages = []messageRecord{}
	}
	if in.Limit > 0 && len(messages) > in.Limit {
		messages = messages[len(messages)-in.Limit:]
	}
	return map[string]any{"messages": messages}, nil
}

// pluginSessionsSend queues one user turn through the persistent session
// queue (Storage.SessionQueue). The queued item is launched by Flick's
// SessionTurn drain through the normal turn shell — model validation,
// the before_agent_start hook, compaction, policy-gated tools — exactly
// like the HTTP queue endpoint, so a plugin send can never bypass hooks
// or policy. Model validation also runs here so an unusable session model
// is reported to the plugin instead of queueing a doomed turn.
func (p *pluginProcess) pluginSessionsSend(in pluginSessionParams) (any, *pluginRPCError) {
	sess, _, rpcErr := p.resolvePluginSessionWithScope(in, "send")
	if rpcErr != nil {
		return nil, rpcErr
	}
	sessionID := sess.ID
	content := in.contentText()
	if strings.TrimSpace(content) == "" && len(in.AttachmentIDs) == 0 {
		return nil, pluginRPCBadParams("content is required")
	}
	if err := p.daemon.validateSessionModel(context.Background(), sess.Provider, sess.Model); err != nil {
		return nil, pluginRPCBadParams(fmt.Sprintf("model validation failed: %v", err))
	}
	refs := make([]struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}, 0, len(in.References))
	for _, ref := range in.References {
		refs = append(refs, struct {
			Kind   string `json:"kind"`
			Target string `json:"target"`
		}{Kind: ref.Kind, Target: ref.Target})
	}
	item, err := p.daemon.store.enqueueSessionQueueItem(sessionQueueRecord{
		SessionID:     sessionID,
		Content:       content,
		AttachmentIDs: in.AttachmentIDs,
		Skills:        in.Skills,
		References:    refs,
	})
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	p.broadcastPluginQueueUpdated(sessionID)
	return map[string]any{
		"ok":         true,
		"session_id": sessionID,
		"queue_id":   item.ID,
		"status":     "queued",
	}, nil
}

func (p *pluginProcess) broadcastPluginQueueUpdated(sessionID string) {
	if p.daemon == nil || p.daemon.hub == nil || p.daemon.store == nil {
		return
	}
	items, err := p.daemon.store.listSessionQueueItems(sessionID)
	if err != nil {
		return
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return
	}
	var decoded []any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		decoded = []any{}
	}
	p.daemon.hub.broadcast(map[string]any{
		"type":       "queue_updated",
		"session_id": sessionID,
		"items":      decoded,
	})
}

// --- subagents/* ------------------------------------------------------------

func (p *pluginProcess) handlePluginSubagents(method string, params json.RawMessage) (any, *pluginRPCError) {
	in, rpcErr := parsePluginSessionParams(params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch method {
	case "subagents/spawn":
		return p.pluginSubagentsSpawn(in)
	case "subagents/cancel":
		return p.pluginSubagentsCancel(in)
	case "subagents/wait":
		return p.pluginSubagentsWait(in)
	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

func (p *pluginProcess) pluginSubagentsSpawn(in pluginSessionParams) (any, *pluginRPCError) {
	if p.daemon == nil || p.daemon.store == nil {
		return nil, pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	sessionID := in.sessionID()
	_, scope, rpcErr := p.resolvePluginSessionWithScope(in, "read")
	if rpcErr != nil {
		return nil, rpcErr
	}
	roleKey := in.roleKey()
	if roleKey == "" {
		return nil, pluginRPCBadParams("role is required")
	}
	prompt := strings.TrimSpace(in.promptText())
	if prompt == "" {
		return nil, pluginRPCBadParams("prompt is required")
	}
	ctx := context.Background()
	// Depth is capped at 1: a spawn issued from inside a subagent run is
	// denied. Plugin callbacks never carry a subagent runtime (the run
	// context is minted only by launchSubagent for the child itself, and
	// enforcePolicy denies the subagent effect there), so this check is
	// structural — plugin spawns are always depth 1.
	if subagentRuntimeOf(ctx) != nil {
		return nil, pluginRPCDenied("subagents cannot spawn or control other subagents")
	}
	var childScope *pluginScopeRuntime
	if scope != nil {
		if !hasActiveSubagentGrant(scope, roleKey) {
			return nil, pluginRPCDenied("GRANT_DENIED: subagent role not granted: " + roleKey)
		}
		rt := pluginScopeRuntime{
			PluginID:      p.cfg.PluginID,
			ScopeID:       scope.ID,
			ScopeLabel:    scope.Label,
			ManifestCaps:  append([]string(nil), p.cfg.Capabilities...),
			ApprovalMode:  "deny_ask",
			GrantsVersion: scope.GrantsVersion,
		}
		childScope = &rt
	} else {
		// Policy gate: allow/ask/deny for the subagent effect, exactly like
		// the subagent_spawn tool. `ask` parks on the approval gate.
		if err := p.daemon.enforcePolicy(ctx, sessionID, "subagent_spawn", "subagent", roleKey); err != nil {
			return nil, pluginRPCDenied(err.Error())
		}
	}
	task, err := p.daemon.spawnSubagentFromToolWithScope(ctx, sessionID, roleKey, prompt, childScope)
	if err != nil {
		return nil, pluginSpawnError(err)
	}
	return map[string]any{
		"ok":      true,
		"task":    task,
		"id":      task.ID,
		"task_id": task.ID,
		"status":  task.Status,
		"depth":   1,
	}, nil
}

// pluginSpawnError maps spawn validation failures (unknown role, invalid
// model, missing prompt) to params errors and everything else internal.
func pluginSpawnError(err error) *pluginRPCError {
	text := err.Error()
	for _, hint := range []string{"not found", "is required", "not available", "not selected", "invalid model", "no known context window"} {
		if strings.Contains(text, hint) {
			return pluginRPCBadParams(text)
		}
	}
	return pluginRPCInternal(err)
}

func (p *pluginProcess) pluginSubagentsCancel(in pluginSessionParams) (any, *pluginRPCError) {
	if p.daemon == nil || p.daemon.store == nil {
		return nil, pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	taskID := in.taskID()
	if taskID == "" {
		return nil, pluginRPCBadParams("task_id is required")
	}
	task, err := p.daemon.store.getSubagentTask(taskID)
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	if task == nil {
		return nil, pluginRPCBadParams("subagent task not found: " + taskID)
	}
	if sessionID := in.sessionID(); sessionID != "" && sessionID != task.SessionID {
		return nil, pluginRPCDenied("subagent task belongs to another session: " + taskID)
	}
	if strings.TrimSpace(in.ScopeID) != "" && task.SessionID == "scope:"+strings.TrimSpace(in.ScopeID) {
		if _, rpcErr := p.ownedPluginScope(in.ScopeID); rpcErr != nil {
			return nil, rpcErr
		}
	} else {
		in.SessionID = task.SessionID
		if _, _, rpcErr := p.resolvePluginSessionWithScope(in, "read"); rpcErr != nil {
			return nil, rpcErr
		}
	}
	message, err := p.daemon.cancelSubagentByID(context.Background(), task.SessionID, taskID)
	if err != nil {
		return nil, pluginSpawnError(err)
	}
	return map[string]any{"ok": true, "task_id": taskID, "message": message}, nil
}

func (p *pluginProcess) pluginSubagentsWait(in pluginSessionParams) (any, *pluginRPCError) {
	if p.daemon == nil || p.daemon.store == nil {
		return nil, pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	ids := in.taskIDs()
	sessionID := in.sessionID()
	if sessionID == "" && len(ids) == 1 {
		// Derive the owning session from the single requested task; the
		// scope check below still applies to it.
		task, err := p.daemon.store.getSubagentTask(ids[0])
		if err != nil {
			return nil, pluginRPCInternal(err)
		}
		if task == nil {
			return nil, pluginRPCBadParams("subagent task not found: " + ids[0])
		}
		sessionID = task.SessionID
	}
	if sessionID == "" {
		return nil, pluginRPCBadParams("session_id is required")
	}
	if strings.TrimSpace(in.ScopeID) != "" && sessionID == "scope:"+strings.TrimSpace(in.ScopeID) {
		if _, rpcErr := p.ownedPluginScope(in.ScopeID); rpcErr != nil {
			return nil, rpcErr
		}
	} else {
		in.SessionID = sessionID
		if _, _, rpcErr := p.resolvePluginSessionWithScope(in, "read"); rpcErr != nil {
			return nil, rpcErr
		}
	}
	for _, id := range ids {
		task, err := p.daemon.store.getSubagentTask(id)
		if err != nil {
			return nil, pluginRPCInternal(err)
		}
		if task == nil {
			return nil, pluginRPCBadParams("subagent task not found: " + id)
		}
		if task.SessionID != sessionID {
			return nil, pluginRPCDenied("subagent task belongs to another session: " + id)
		}
	}
	timeout := time.Duration(in.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 120*time.Second {
		timeout = 120 * time.Second
	}
	text, err := p.daemon.waitSubagentTasks(context.Background(), sessionID, ids, timeout)
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	tasks := []subagentTaskRecord{}
	for _, id := range ids {
		if task, err := p.daemon.store.getSubagentTask(id); err == nil && task != nil {
			tasks = append(tasks, *task)
		}
	}
	if len(ids) == 0 {
		if listed, err := p.daemon.store.listSubagentTasks(sessionID); err == nil && listed != nil {
			tasks = listed
		}
	}
	return map[string]any{"ok": true, "result": text, "tasks": tasks}, nil
}
