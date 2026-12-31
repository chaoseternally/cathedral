package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"
)

// Shared by stdio and WASM. A callback never waits for a model or calls
// back into the plugin while the plugin transport is locked.
type pluginAgentOwner struct{ project, plugin string }
type pluginAgentScope struct {
	pluginAgentOwner
	key string
}
type pluginAgentRegistry struct {
	lifecycle agentLifecycleCall
	workers   sync.WaitGroup
	mu        sync.Mutex
	runs      map[string]*pluginAgentRun
	sessions  map[pluginAgentScope]*pluginAgentSession
	closed    bool
}
type pluginAgentSession struct {
	id, provider, model string
	native              bool
	revision            int
	busy                bool
	expires             time.Time
	scopeID             string
	grantsVersion       int
	hostTools           []string
	mcpServers          []string
	pluginTools         []mcpToolSchema
	// Native persistent session state (only touched by active worker while busy).
	system  string
	history []messageRecord
	// Only the active worker touches the transport until it releases busy.
	bridge *pluginAgentBridge
	acp    *agyACPSession
	dir    string
}
type pluginAgentRun struct {
	dispatch        agentDispatch
	mcpLoop         mcpLoopGuard
	owner           pluginAgentOwner
	id, ref, status string
	cancel          context.CancelFunc
	mu              sync.Mutex
	events          []map[string]any
	failCode        string
	timedOut        bool
	sessionDrained  bool
	idleTimeout     time.Duration
	idleTimer       *time.Timer
	pending         string
	result          chan string
}
type pluginAgentRequest struct {
	AgentID      string `json:"agent_id"`
	Provider     string
	Model        string
	Thinking     string
	ContextRef   string   `json:"context_ref"`
	ScopeID      string   `json:"scope_id"`
	HostTools    []string `json:"host_tools"`
	MCPServers   []string `json:"mcp_servers"`
	ApprovalMode string   `json:"approval_mode"`
	Session      struct {
		Mode                  string
		Scope                 string `json:"scope_key"`
		Expected              string `json:"expected_session_id"`
		Revision              *int   `json:"expected_revision"`
		ExpectedGrantsVersion *int   `json:"expected_grants_version"`
		Rotate                bool
		TTL                   int `json:"idle_ttl_ms"`
	}
	Input struct {
		Mode     string
		System   string `json:"system_prompt"`
		Base     string `json:"base_prompt"`
		Messages []pluginLLMMessage
		Context  []struct{ Kind, Text string } `json:"context_blocks"`
	}
	Tools []struct {
		Name, Description string
		Schema            map[string]any `json:"input_schema"`
	}
	Isolation struct {
		Strict      *bool
		AgentTools  string `json:"agent_tools"`
		Persistence string `json:"provider_persistence"`
	}
	Limits struct {
		Timeout     int `json:"timeout_ms"`
		IdleTimeout int `json:"idle_timeout_ms"`
		Steps       int `json:"max_steps"`
		ToolTimeout int `json:"tool_timeout_ms"`
	}
	Stream  struct{ Mode string }
	RunID   string `json:"run_id"`
	Scope   string `json:"scope_key"`
	After   int    `json:"after_seq"`
	Wait    int    `json:"wait_ms"`
	Reason  string
	CallID  string `json:"call_id"`
	OK      bool
	Content string
	IsError bool `json:"is_error"`
}

func agentError(msg string) *pluginRPCError { return &pluginRPCError{Code: -32000, Message: msg} }

func (d *cathedralDaemon) resolvePluginACPDialect(provider string) acpDialect {
	if dialect := d.acpDialectFor(provider); dialect != nil {
		return dialect
	}
	if d == nil || len(d.allACPProviderIDs()) == 0 {
		if dialect := acpDialectFor(provider); dialect != (acpPlainDialect{}) {
			return dialect
		}
	}
	return nil
}

func (p *pluginProcess) handlePluginAgent(method string, raw json.RawMessage) (any, *pluginRPCError) {
	if !hasCapability(p.cfg.Capabilities, "agent_run") {
		return nil, &pluginRPCError{Code: -32001, Message: "agent_run capability required"}
	}
	if method == "agents/steer" && p.daemon != nil && p.cfg.PluginID != "" {
		return p.pluginSteer(raw)
	}
	var in pluginAgentRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if p.daemon == nil || !json.Valid(raw) || dec.Decode(&in) != nil {
		return nil, &pluginRPCError{Code: -32602, Message: "invalid agent parameters"}
	}
	owner := pluginAgentOwner{p.cfg.ProjectID, p.cfg.PluginID}
	// The default workspace has an empty project ID. It remains part of the owner key.
	if owner.plugin == "" {
		return nil, agentError("missing plugin scope")
	}
	reg := &p.daemon.pluginAgents
	acp := isACPProvider(in.Provider)
	backend := "native"
	modes := []string{"ephemeral", "persistent"}
	if acp {
		backend = "acp"
		if p.daemon.resolvePluginACPDialect(in.Provider) == nil || p.daemon.fakeLLM {
			return nil, agentError("MODEL_UNAVAILABLE")
		}
	}
	if method == "agents/capabilities" || method == "agents/run" {
		if in.Model == "" || in.Provider == "" || strings.TrimSpace(in.Model) != in.Model || strings.TrimSpace(in.Provider) != in.Provider {
			return nil, agentError("MODEL_UNAVAILABLE")
		}
		if method == "agents/capabilities" {
			return map[string]any{
				"backend":              backend,
				"session_modes":        modes,
				"plugin_tools":         !acp || p.daemon.mcpPluginEnabled(),
				"strict_isolation":     !acp,
				"stream_modes":         []string{"pull"},
				"agent_lifecycle":      true,
				"scoped_host_tools":    true,
				"strict_shell_sandbox": bwrapAvailable(),
				"approvals":            true,
			}, nil
		}
		if err := in.validate(acp); err != nil {
			return nil, agentError(err.Error())
		}
	}
	var scopeRT pluginScopeRuntime
	if method == "agents/run" {
		if p.lifecycleDepth.Load() > 0 {
			return nil, agentError("LIFECYCLE_RECURSION")
		}
		if len(in.AgentID) > 128 || strings.ContainsAny(in.AgentID, "\r\n\x00") {
			return nil, pluginRPCBadParams("invalid agent_id")
		}
		var scopeErr error
		scopeRT, scopeErr = in.resolveScopeRuntime(p.daemon, owner.plugin, p.cfg.Capabilities)
		if scopeErr != nil {
			return nil, agentError(scopeErr.Error())
		}
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if reg.closed {
		return nil, agentError("HOST_STOPPED")
	}
	if reg.runs == nil {
		reg.runs = make(map[string]*pluginAgentRun)
		reg.sessions = make(map[pluginAgentScope]*pluginAgentSession)
	}
	if method == "agents/run" {
		active := 0
		for _, run := range reg.runs {
			if run.status == "running" {
				active++
			}
		}
		if active >= 16 || len(reg.runs) >= 256 {
			return nil, agentError("RUN_LIMIT")
		}
		scope := pluginAgentScope{owner, in.Session.Scope}
		var s *pluginAgentSession
		persistent := in.Session.Mode == "persistent"
		reuse := in.Input.Mode == "delta"
		if persistent {
			s = reg.sessions[scope]
			if s == nil && p.daemon.store != nil {
				if loaded, err := p.daemon.store.loadPluginAgentSession(scope); err == nil && loaded != nil {
					s = loaded
					reg.sessions[scope] = s
				}
			}
			if s != nil && s.busy {
				return nil, agentError("SESSION_BUSY")
			}
			if reuse {
				if s == nil || s.id != in.Session.Expected || !s.isAlive() || time.Now().After(s.expires) {
					return nil, agentError("SESSION_EXPIRED")
				}
				if !s.sameTools(in) || s.provider != in.Provider || s.model != in.Model || in.Session.Revision == nil || *in.Session.Revision != s.revision {
					return nil, agentError("SESSION_STALE")
				}
				if in.Session.ExpectedGrantsVersion != nil && *in.Session.ExpectedGrantsVersion != scopeRT.GrantsVersion {
					return nil, agentError("SESSION_STALE")
				}
				if scopeRT.ScopeID != "" && s.grantsVersion != scopeRT.GrantsVersion {
					return nil, agentError("SESSION_STALE")
				}
			} else {
				if s != nil && !in.Session.Rotate {
					return nil, agentError("SESSION_EXISTS")
				}
				if s == nil && len(reg.sessions) >= 16 {
					return nil, agentError("SESSION_LIMIT")
				}
				if s != nil {
					if s.native && p.daemon.store != nil {
						_ = p.daemon.store.deletePluginAgentSession(scope)
					}
					reg.retire(s)
				}
				s = &pluginAgentSession{
					id:            newID("ags"),
					provider:      in.Provider,
					model:         in.Model,
					native:        !acp,
					scopeID:       scopeRT.ScopeID,
					grantsVersion: scopeRT.GrantsVersion,
					hostTools:     append([]string(nil), in.HostTools...),
					mcpServers:    append([]string(nil), in.MCPServers...),
					pluginTools:   in.schemas(),
				}
				reg.sessions[scope] = s
			}
			s.busy = true
		} else if acp {
			s = &pluginAgentSession{
				model:         in.Model,
				scopeID:       scopeRT.ScopeID,
				grantsVersion: scopeRT.GrantsVersion,
				hostTools:     append([]string(nil), in.HostTools...),
				mcpServers:    append([]string(nil), in.MCPServers...),
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		r := &pluginAgentRun{id: newID("run"), owner: owner, ref: in.ContextRef, status: "running", cancel: cancel, events: []map[string]any{}}
		r.dispatch = agentDispatch{call: reg.lifecycle, agent: in.AgentID, backend: backend, provider: in.Provider, model: in.Model, store: &p.daemon.steerQueues}
		r.startIdle(pluginAgentIdleTimeout(in.Limits.Timeout, in.Limits.IdleTimeout))
		scopeRT.RunID = r.id
		reg.runs[r.id] = r
		ret := map[string]any{"run_id": r.id, "status": "running", "session_reused": reuse, "provider": in.Provider, "model": in.Model, "backend": backend}
		if persistent {
			ret["agent_session_id"] = s.id
		}
		reg.workers.Add(1)
		go func() { defer reg.workers.Done(); r.execute(ctx, p.daemon, in, scope, s, scopeRT) }()
		return ret, nil
	}
	if strings.HasPrefix(method, "agents/session/") {
		scope := pluginAgentScope{owner, in.Scope}
		s := reg.sessions[scope]
		if method == "agents/session/status" {
			if s == nil && p.daemon.store != nil {
				if loaded, err := p.daemon.store.loadPluginAgentSession(scope); err == nil && loaded != nil {
					return map[string]any{"alive": true, "agent_session_id": loaded.id, "revision": loaded.revision, "busy": false, "model": loaded.model}, nil
				}
			}
			if s == nil {
				return map[string]any{"alive": false}, nil
			}
			alive := s.busy || (s.isAlive() && !time.Now().After(s.expires))
			return map[string]any{"alive": alive, "agent_session_id": s.id, "revision": s.revision, "busy": s.busy, "model": s.model}, nil
		}
		if s != nil {
			if s.busy {
				return nil, agentError("SESSION_BUSY")
			}
			delete(reg.sessions, scope)
			reg.retire(s)
		}
		if p.daemon.store != nil {
			_ = p.daemon.store.deletePluginAgentSession(scope)
		}
		return map[string]any{"ok": true}, nil
	}
	r := reg.runs[in.RunID]
	if r == nil || r.owner != owner {
		return nil, agentError("RUN_NOT_FOUND")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch method {
	case "agents/poll":
		if in.After < 0 || in.After > len(r.events) || in.Wait != 0 {
			return nil, agentError("INVALID_CURSOR_OR_WAIT")
		}
		end := min(len(r.events), in.After+128)
		page := make([]map[string]any, end-in.After)
		copy(page, r.events[in.After:end])
		return map[string]any{"run_id": r.id, "status": r.status, "events": page, "last_seq": end, "has_more": end < len(r.events)}, nil
	case "agents/cancel":
		if r.status == "running" {
			r.cancel()
		}
	case "agents/tool_result":
		if in.CallID == "" || r.pending != in.CallID || r.result == nil || r.status != "running" || len(in.Content) > 1<<20 {
			return nil, agentError("TOOL_CALL_INVALID")
		}
		ch := r.result
		r.pending = ""
		r.result = nil
		if in.IsError || !in.OK {
			in.Content = "Tool error: " + in.Content
		}
		ch <- in.Content
	default:
		return nil, agentError("UNKNOWN_METHOD")
	}
	return map[string]any{"ok": true}, nil
}

func (in *pluginAgentRequest) validate(acp bool) error {
	bad := errors.New("INVALID_AGENT_REQUEST")
	if in.Stream.Mode != "" && in.Stream.Mode != "pull" || in.Input.Base != "" && in.Input.Base != "none" || in.Isolation.AgentTools != "" && in.Isolation.AgentTools != "deny" {
		return bad
	}
	if in.Session.Mode == "" {
		in.Session.Mode = "ephemeral"
	}
	if in.Session.Mode == "persistent" {
		if strings.TrimSpace(in.Session.Scope) == "" {
			return bad
		}
	} else if in.Session.Mode != "ephemeral" || in.Input.Mode == "delta" || in.Session.Rotate {
		return bad
	}
	if in.Input.Mode == "delta" {
		if in.Session.Rotate || in.Input.System != "" || in.Session.Expected == "" || in.Session.Revision == nil {
			return bad
		}
	} else if in.Input.Mode != "snapshot" {
		return bad
	}
	if acp && (in.Isolation.Strict == nil || *in.Isolation.Strict || in.Isolation.Persistence != "allow") {
		return errors.New("ACP_ISOLATION_UNAVAILABLE")
	}
	if !acp && in.Isolation.Persistence != "" && in.Isolation.Persistence != "allow" {
		return bad
	}
	if len(in.Input.Messages) == 0 || in.Input.Messages[len(in.Input.Messages)-1].Role != "user" {
		return bad
	}
	for _, m := range in.Input.Messages {
		if (m.Role != "user" && m.Role != "assistant") || (strings.TrimSpace(m.Content) == "" && len(m.Images) == 0) {
			return bad
		}
		if len(m.Images) > 8 {
			return bad
		}
		if len(m.Images) > 0 && strings.TrimSpace(in.ScopeID) == "" {
			return bad
		}
		for _, img := range m.Images {
			if strings.TrimSpace(img.Path) == "" {
				return bad
			}
		}
	}
	if in.Limits.Steps == 0 {
		in.Limits.Steps = 8
	}
	if in.Limits.Steps < 0 {
		in.Limits.Steps = -1
	}
	if len(in.Tools) > 64 {
		return bad
	}
	if in.ApprovalMode != "" && in.ApprovalMode != "deny_ask" && in.ApprovalMode != "ask" {
		return bad
	}
	seen := map[string]bool{}
	for _, t := range in.Tools {
		if t.Name == "" || seen[t.Name] || t.Schema == nil {
			return bad
		}
		seen[t.Name] = true
	}
	seenHost := map[string]bool{}
	for _, name := range in.HostTools {
		name = strings.TrimSpace(name)
		if name == "" || seenHost[name] {
			return bad
		}
		if seen[name] {
			return errors.New("TOOL_NAME_CONFLICT")
		}
		seenHost[name] = true
	}
	return nil
}

func (in *pluginAgentRequest) resolveScopeRuntime(d *cathedralDaemon, pluginID string, manifestCaps []string) (pluginScopeRuntime, error) {
	mode := in.ApprovalMode
	if mode == "" {
		mode = "deny_ask"
	}
	if len(in.HostTools) == 0 && len(in.MCPServers) == 0 && strings.TrimSpace(in.ScopeID) == "" {
		return pluginScopeRuntime{PluginID: pluginID, ManifestCaps: manifestCaps, ApprovalMode: mode}, nil
	}
	if len(in.MCPServers) > 0 {
		// Scoped external MCP server forwarding is not wired yet; fail closed
		// instead of silently ignoring requested servers.
		return pluginScopeRuntime{}, errors.New("INVALID_AGENT_REQUEST")
	}
	if strings.TrimSpace(in.ScopeID) == "" {
		return pluginScopeRuntime{}, errors.New("SCOPE_NOT_FOUND")
	}
	if d == nil || d.store == nil {
		return pluginScopeRuntime{}, errors.New("SCOPE_NOT_FOUND")
	}
	rec, err := d.store.getPluginScope(strings.TrimSpace(in.ScopeID))
	if err != nil || rec == nil || rec.OwnerPluginID != pluginID {
		return pluginScopeRuntime{}, errors.New("SCOPE_NOT_FOUND")
	}
	if rec.RevokedAt != "" {
		return pluginScopeRuntime{}, errors.New("SCOPE_REVOKED")
	}
	rt := pluginScopeRuntime{
		PluginID:      pluginID,
		ScopeID:       rec.ID,
		ScopeLabel:    rec.Label,
		ManifestCaps:  append([]string(nil), manifestCaps...),
		ApprovalMode:  mode,
		GrantsVersion: rec.GrantsVersion,
	}
	catalog := scopedHostToolCatalog()
	for _, name := range in.HostTools {
		if _, ok := catalog[name]; !ok {
			return pluginScopeRuntime{}, errors.New("INVALID_AGENT_REQUEST")
		}
		if code, allowErr := d.hostToolAllowed(rt, rec, name); allowErr != nil {
			return pluginScopeRuntime{}, errors.New(code)
		}
	}
	return rt, nil
}

func pluginAgentIdleTimeout(timeoutMS, idleTimeoutMS int) time.Duration {
	ms := idleTimeoutMS
	if ms == 0 {
		ms = timeoutMS
	}
	if ms < 0 {
		return 0
	}
	if ms == 0 {
		return 5 * time.Minute
	}
	return time.Duration(ms) * time.Millisecond
}

func (r *pluginAgentRun) startIdle(d time.Duration) {
	if d <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.idleTimeout = d
	r.idleTimer = time.AfterFunc(d, func() {
		r.mu.Lock()
		if r.status != "running" {
			r.mu.Unlock()
			return
		}
		r.timedOut = true
		r.mu.Unlock()
		r.cancel()
	})
}

func (r *pluginAgentRun) stopIdle() {
	r.mu.Lock()
	if r.idleTimer != nil {
		r.idleTimer.Stop()
		r.idleTimer = nil
	}
	r.mu.Unlock()
}

func (r *pluginAgentRun) appendLocked(kind string, data map[string]any) {
	data["type"] = kind
	data["seq"] = len(r.events) + 1
	data["run_id"] = r.id
	data["context_ref"] = r.ref
	r.events = append(r.events, data)
	if r.status == "running" && r.idleTimer != nil && r.idleTimeout > 0 {
		r.idleTimer.Reset(r.idleTimeout)
	}
}
func (r *pluginAgentRun) fail(code string) {
	r.mu.Lock()
	if r.failCode == "" {
		r.failCode = code
	}
	r.mu.Unlock()
	r.cancel()
}
func (r *pluginAgentRun) emit(kind string, data map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != "running" {
		return
	}
	if len(r.events) >= 16384 {
		if r.failCode == "" {
			r.failCode = "EVENT_LIMIT"
		}
		r.cancel()
		return
	}
	r.appendLocked(kind, data)
}
func (r *pluginAgentRun) delta(text string) { r.emit("text_delta", map[string]any{"text": text}) }

func (r *pluginAgentRun) execute(ctx context.Context, d *cathedralDaemon, in pluginAgentRequest, scope pluginAgentScope, s *pluginAgentSession, scopeRT pluginScopeRuntime) {
	defer r.stopIdle()
	defer r.cancel()
	var content string
	var err error
	for _, hook := range []string{"before_agent_start", "context"} {
		v, steer := r.lifecycle(ctx, "turn/before", hook, "", nil)
		if v.Blocked {
			err = errors.New("LIFECYCLE_BLOCKED")
			break
		}
		in.Input.System += steer
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && s != nil && !s.native {
		content, err = r.runACP(ctx, d, in, s, scopeRT)
	} else if err == nil {
		content, err = r.runNative(ctx, d, in, s, scopeRT)
	}
	reg := &d.pluginAgents
	reg.mu.Lock()
	r.mu.Lock()
	event := map[string]any{}
	switch {
	case r.failCode != "":
		r.status = "failed"
		event["code"] = r.failCode
	case r.timedOut:
		r.status = "failed"
		event["code"] = "TIMEOUT"
	case ctx.Err() == context.Canceled:
		r.status = "cancelled"
	case ctx.Err() != nil:
		r.status = "failed"
		event["code"] = "TIMEOUT"
	case err != nil:
		r.status = "failed"
		event["code"] = err.Error()
	default:
		r.status = "completed"
		event["content"] = content
	}
	if s != nil {
		keepAlive := reg.sessions[scope] == s &&
			(r.status == "completed" || (r.status == "cancelled" && r.sessionDrained && s.isAlive()))
		var ttl time.Duration
		var persistSnap *pluginAgentSession
		persistNative := s.native && d.store != nil && in.Session.Mode == "persistent"
		if keepAlive {
			s.revision++
			event["agent_session_id"] = s.id
			event["revision"] = s.revision
			if r.status == "cancelled" {
				event["session_alive"] = true
			}
			ttl = 30 * time.Minute
			if in.Session.TTL > 0 {
				ttl = time.Duration(min(in.Session.TTL, 3600000)) * time.Millisecond
			}
			s.expires = time.Now().Add(ttl)
			if persistNative {
				persistSnap = s.cloneForStore()
			}
		}
		if persistNative {
			// Persist/delete before releasing s.busy or emitting the final event so
			// an immediate plugin/daemon restart always sees the committed state,
			// without holding reg.mu during SQLite I/O.
			r.mu.Unlock()
			reg.mu.Unlock()
			if keepAlive && persistSnap != nil {
				_ = d.store.savePluginAgentSession(scope, persistSnap)
			} else {
				_ = d.store.deletePluginAgentSession(scope)
			}
			reg.mu.Lock()
			r.mu.Lock()
		}
		s.busy = false
		if keepAlive && reg.sessions[scope] == s {
			time.AfterFunc(ttl, func() {
				var expiredNative bool
				reg.mu.Lock()
				if reg.sessions[scope] == s && !s.busy && !time.Now().Before(s.expires) {
					delete(reg.sessions, scope)
					expiredNative = s.native
					reg.retire(s)
				}
				reg.mu.Unlock()
				if expiredNative && d.store != nil {
					_ = d.store.deletePluginAgentSession(scope)
				}
			})
		} else {
			if reg.sessions[scope] == s {
				delete(reg.sessions, scope)
			}
			reg.retire(s)
		}
	}
	r.appendLocked("run_"+r.status, event)
	r.mu.Unlock()
	reg.mu.Unlock()
	r.lifecycle(context.Background(), "turn/after", "turn_end", "", map[string]any{"status": r.status, "cancelled": r.status == "cancelled"})
	time.AfterFunc(5*time.Minute, func() { reg.mu.Lock(); delete(reg.runs, r.id); reg.mu.Unlock() })
}

// Called with the registry locked after removing the session.
func (reg *pluginAgentRegistry) retire(s *pluginAgentSession) {
	reg.workers.Add(1)
	go func() { defer reg.workers.Done(); s.close() }()
}

func (reg *pluginAgentRegistry) stop(plugin string) {
	reg.mu.Lock()
	if plugin == "" {
		reg.closed = true
	}
	for id, r := range reg.runs {
		if plugin == "" || r.owner.plugin == plugin {
			r.cancel()
			delete(reg.runs, id)
		}
	}
	for scope, s := range reg.sessions {
		if plugin == "" || scope.plugin == plugin {
			delete(reg.sessions, scope)
			if !s.busy {
				reg.retire(s)
			}
		}
	}
	reg.mu.Unlock()
	if plugin == "" {
		reg.workers.Wait()
	}
}

func (r *pluginAgentRun) runNative(ctx context.Context, d *cathedralDaemon, in pluginAgentRequest, s *pluginAgentSession, scopeRT pluginScopeRuntime) (string, error) {
	if err := d.validateSessionModel(ctx, in.Provider, in.Model); err != nil {
		return "", errors.New("MODEL_UNAVAILABLE")
	}
	var system string
	if s != nil && in.Input.Mode == "delta" {
		system = s.system
		if in.Input.System != "" {
			system += in.Input.System
		}
	} else {
		system = in.Input.System
		for _, b := range in.Input.Context {
			system += "\n" + b.Kind + "\n" + b.Text
		}
	}
	ctx = withCodexTurn(ctx)
	var routeID string
	if in.Provider == "openai-codex" {
		if s != nil && s.id != "" {
			routeID = codexRoutingID("plugin-session", s.id)
		} else {
			routeID = codexRoutingID("plugin-run", r.id)
		}
		ctx = context.WithValue(ctx, codexScopeKey{}, firstNonEmpty(scopeRT.ScopeID, routeID))
	} else if s != nil && s.id != "" {
		routeID = s.id
	}
	var history []messageRecord
	if s != nil && in.Input.Mode == "delta" {
		history = append(history, s.history...)
	}
	for _, m := range in.Input.Messages {
		rec := messageRecord{Author: m.Role, Content: m.Content}
		if len(m.Images) > 0 {
			if scopeRT.ScopeID == "" {
				return "", errors.New("SCOPE_REQUIRED")
			}
			for _, img := range m.Images {
				p, data, mime, nameOnly, lErr := d.loadScopedImage(scopeRT.ScopeID, img.Path, img.Mime)
				if lErr != nil {
					return "", lErr
				}
				rec.Attachments = append(rec.Attachments, attachmentRecord{
					ID:         newID("pimg"),
					Name:       nameOnly,
					Mime:       mime,
					Size:       int64(len(data)),
					Kind:       "image",
					inlinePath: p,
				})
			}
		}
		history = append(history, rec)
	}
	var tools []map[string]any
	pluginAllowed := map[string]bool{}
	for _, t := range in.Tools {
		pluginAllowed[t.Name] = true
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema}})
	}
	hostAllowed := map[string]bool{}
	hostCatalog := scopedHostToolCatalog()
	for _, name := range in.HostTools {
		if spec, ok := hostCatalog[name]; ok {
			hostAllowed[name] = true
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": spec.Name, "description": spec.Description, "parameters": spec.InputSchema}})
		}
	}
	noop := func(string) {}
	seen := map[string]bool{}
	for step := 0; in.Limits.Steps < 0 || step < in.Limits.Steps; step++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var thought, content string
		var calls []openAIToolCall
		var err error
		var usage providerUsage
		guard := detectNativeLoop(history)
		stepTools := tools
		if guard.final {
			stepTools = nil
		}
		stepSystem := system
		if guard.period > 0 || guard.final {
			stepSystem += r.loopEvent(ctx, guard)
		}
		if d.fakeLLM || in.Provider == "fake" {
			thought, content, err = d.streamFake(ctx, in.Model, in.Thinking, history, noop, r.delta)
		} else {
			thought, content, calls, err = d.nativeStep(ctx, routeID, in.Provider, in.Model, in.Thinking, d.steerQueues.correct(r.steerKey(), guard, stepSystem), history, stepTools, len(stepTools) > 0, func(u providerUsage) { usage = u }, noop, r.delta, noop)
		}
		if err != nil {
			return "", errors.New("PROVIDER_ERROR")
		}
		if usage != (providerUsage{}) {
			r.emit("usage", agentUsage(usage))
		}
		if guard.final && strings.TrimSpace(content) == "" {
			return "", errors.New("TOOL_LOOP_DETECTED")
		}
		if guard.final || len(calls) == 0 {
			if s != nil {
				if in.Input.Mode == "snapshot" {
					s.system = system
				}
				history = append(history, messageRecord{ID: newID("msg"), Author: "assistant", Content: content})
				s.history = history
			}
			return content, nil
		}
		row := messageRecord{ID: newID("step"), Author: "assistant", Thinking: thought, Content: content}
		var pendingImageMsgs []messageRecord
		for _, call := range calls {
			f := call.Function
			if strings.TrimSpace(f.Arguments) == "" {
				f.Arguments = "{}"
				call.Function.Arguments = "{}"
			}
			if call.ID == "" || seen[call.ID] || !json.Valid([]byte(f.Arguments)) {
				return "", errors.New("TOOL_CALL_INVALID")
			}
			if !pluginAllowed[f.Name] && !hostAllowed[f.Name] {
				return "", errors.New("TOOL_NOT_ALLOWED")
			}
			seen[call.ID] = true
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if guard.denies(f.Name, f.Arguments) {
				row.ToolCalls = append(row.ToolCalls, toolCallLog{CallID: call.ID, Tool: f.Name, Arguments: f.Arguments, Status: "loop_blocked", Output: "Tool error: repeated call temporarily blocked. Use a different approach or answer using existing results."})
				continue
			}
			blocked, steer := r.beforeTool(ctx, f.Name, call.ID)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			var result string
			if blocked {
				result = steer
				steer = ""
			} else if pluginAllowed[f.Name] {
				result, err = r.tool(ctx, call, in.Limits.ToolTimeout)
				if err != nil {
					r.afterTool(ctx, f.Name, call.ID, false, false)
					return "", err
				}
			} else {
				var rawArgs map[string]any
				_ = json.Unmarshal([]byte(f.Arguments), &rawArgs)
				r.emit("tool_call_started", map[string]any{"call_id": call.ID, "name": f.Name, "arguments": json.RawMessage(f.Arguments)})
				out, hErr := d.executeScopedHostTool(ctx, scopeRT, f.Name, rawArgs)
				r.emit("tool_call_finished", map[string]any{"call_id": call.ID})
				if hErr != nil {
					result = "Tool error: " + hErr.Error()
				} else {
					result = out
					if f.Name == "read_image" {
						if imgPath, _ := rawArgs["path"].(string); strings.TrimSpace(imgPath) != "" {
							if p, data, mime, nameOnly, lErr := d.loadScopedImage(scopeRT.ScopeID, imgPath, ""); lErr == nil {
								pendingImageMsgs = append(pendingImageMsgs, messageRecord{
									Author:  "user",
									Content: fmt.Sprintf("[Image loaded via read_image: %s (%s, %d bytes)]", imgPath, mime, len(data)),
									Attachments: []attachmentRecord{{
										ID:         newID("pimg"),
										Name:       nameOnly,
										Mime:       mime,
										Size:       int64(len(data)),
										Kind:       "image",
										inlinePath: p,
									}},
								})
							}
						}
					}
				}
			}
			result += steer + r.afterTool(ctx, f.Name, call.ID, !strings.HasPrefix(result, "Tool error:"), blocked)
			row.ToolCalls = append(row.ToolCalls, toolCallLog{CallID: call.ID, Tool: f.Name, Arguments: f.Arguments, Output: result})
		}
		history = append(history, row)
		history = append(history, pendingImageMsgs...)
	}
	return "", errors.New("STEP_LIMIT")
}

func agentUsage(u providerUsage) map[string]any {
	return map[string]any{"input_tokens": u.InputTokens, "output_tokens": u.OutputTokens, "cache_read_tokens": u.CacheReadTokens}
}

func (r *pluginAgentRun) tool(ctx context.Context, call openAIToolCall, timeout int) (string, error) {
	if timeout <= 0 {
		timeout = 15000
	}
	timer := time.NewTimer(time.Duration(min(timeout, 120000)) * time.Millisecond)
	defer timer.Stop()
	ch := make(chan string, 1)
	r.mu.Lock()
	if r.status != "running" || ctx.Err() != nil {
		r.mu.Unlock()
		return "", errors.New("RUN_STOPPED")
	}
	r.pending = call.ID
	r.result = ch
	r.appendLocked("tool_call_started", map[string]any{"call_id": call.ID, "name": call.Function.Name, "arguments": json.RawMessage(call.Function.Arguments)})
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.pending == call.ID {
			r.pending = ""
			r.result = nil
		}
		r.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		return "", errors.New("TOOL_TIMEOUT")
	case out := <-ch:
		r.emit("tool_call_finished", map[string]any{"call_id": call.ID})
		return out, nil
	}
}

// Wraps any registered ACP dialect (built-in or plugin-provided) for plugin
// agent runs in a dedicated temp working directory. Applies extra OpenCode
// deny-all config when the underlying provider is opencode-acp.
type pluginACPDialect struct {
	acpDialect
	tools bool
}

func (d pluginACPDialect) launch(provider, dir string) (acpLaunchSpec, error) {
	spec, err := d.acpDialect.launch(provider, dir)
	if err != nil {
		return spec, err
	}
	if strings.EqualFold(strings.TrimSpace(provider), "opencode-acp") {
		if len(spec.env) == 0 {
			spec.env = append([]string{}, os.Environ()...)
		}
		spec.env = append(spec.env,
			"XDG_CONFIG_HOME="+dir,
			"OPENCODE_DISABLE_PROJECT_CONFIG=true",
			"OPENCODE_DISABLE_DEFAULT_PLUGINS=true",
			"OPENCODE_DISABLE_EXTERNAL_SKILLS=true",
			"OPENCODE_DISABLE_MODELS_FETCH=true",
		)
		if d.tools {
			spec.env = append(spec.env, `OPENCODE_CONFIG_CONTENT={"permission":{"*":"deny","cathedral_*":"allow"},"mcp":{},"autoupdate":false}`)
		} else {
			spec.env = append(spec.env, `OPENCODE_CONFIG_CONTENT={"permission":{"*":"deny"},"mcp":{},"autoupdate":false}`)
		}
	}
	return spec, nil
}
func (s *pluginAgentSession) isAlive() bool {
	if s == nil {
		return false
	}
	if s.native {
		return true
	}
	return s.acp.isAlive()
}

func (s *pluginAgentSession) close() {
	if s.acp != nil {
		s.acp.close()
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
	s.history = nil
}

func pluginACPPrompt(ctx context.Context, s *agyACPSession, bridge *pluginAgentBridge, params map[string]any, update func(map[string]any), onDenied func()) (map[string]any, bool, error) {
	id := s.allocID()
	params["sessionId"] = s.acpSessionID
	if err := s.writeRPC(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/prompt", "params": params}); err != nil {
		return nil, false, err
	}
	resp, err := s.waitForResponse(ctx, id, update, func(_ context.Context, msg agyRPCMessage) {
		if msg.Method != "session/request_permission" {
			s.replyUnsupportedAgentRequest(msg)
			return
		}
		allowed := bridge != nil && bridge.permitsPermissionRequest(msg.Params)
		if !allowed && onDenied != nil {
			onDenied()
		}
		options, _ := msg.Params["options"].([]any)
		var outcome map[string]any
		if optID := pickACPPermissionOption(options, allowed); optID != "" {
			outcome = map[string]any{"outcome": "selected", "optionId": optID}
		} else {
			outcome = map[string]any{"outcome": "cancelled"}
		}
		_ = s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result":  map[string]any{"outcome": outcome},
		})
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			// Notify the ACP agent to stop the active turn and drain the prompt
			// response so the session can remain reusable after a user Stop.
			_ = s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/cancel",
				"params":  map[string]any{"sessionId": s.acpSessionID},
			})
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
			cancelReq := func(_ context.Context, msg agyRPCMessage) {
				if msg.Method == "session/request_permission" {
					_ = s.writeRPC(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
					})
					return
				}
				s.replyUnsupportedAgentRequest(msg)
			}
			_, drainErr := s.waitForResponse(drainCtx, id, nil, cancelReq)
			drainCancel()
			return nil, drainErr == nil && errors.Is(err, context.Canceled), err
		}
		return nil, false, err
	}
	return resp, false, nil
}

func pluginACPRequest(ctx context.Context, s *agyACPSession, bridge *pluginAgentBridge, method string, params map[string]any, update func(map[string]any), onDenied func()) (map[string]any, error) {
	id := s.allocID()
	params["sessionId"] = s.acpSessionID
	if err := s.writeRPC(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	return s.waitForResponse(ctx, id, update, func(_ context.Context, msg agyRPCMessage) {
		if msg.Method != "session/request_permission" {
			s.replyUnsupportedAgentRequest(msg)
			return
		}
		allowed := bridge != nil && bridge.permitsPermissionRequest(msg.Params)
		if !allowed && onDenied != nil {
			onDenied()
		}
		options, _ := msg.Params["options"].([]any)
		var outcome map[string]any
		if optID := pickACPPermissionOption(options, allowed); optID != "" {
			outcome = map[string]any{"outcome": "selected", "optionId": optID}
		} else {
			outcome = map[string]any{"outcome": "cancelled"}
		}
		_ = s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result":  map[string]any{"outcome": outcome},
		})
	})
}

func (b *pluginAgentBridge) permitsPermissionRequest(params map[string]any) bool {
	if b == nil || len(b.tools) == 0 {
		return false
	}
	tc, _ := params["toolCall"].(map[string]any)
	if tc == nil {
		return false
	}
	candidates := []string{}
	for _, key := range []string{"title", "name", "toolName", "tool", "kind"} {
		if v, ok := tc[key].(string); ok && strings.TrimSpace(v) != "" {
			candidates = append(candidates, strings.TrimSpace(v))
		}
	}
	if rawIn, ok := tc["rawInput"].(map[string]any); ok {
		for _, key := range []string{"ToolName", "tool_name", "name"} {
			if v, ok := rawIn[key].(string); ok && strings.TrimSpace(v) != "" {
				candidates = append(candidates, strings.TrimSpace(v))
			}
		}
	}
	for _, cand := range candidates {
		lower := strings.ToLower(cand)
		for _, t := range b.tools {
			tn := strings.ToLower(t.Name)
			// Exact match against bare name or our issued MCP server prefixes only.
			// Never substring-match so a built-in like "read_secrets" cannot spoof "read".
			if lower == tn ||
				lower == "cathedral_"+tn ||
				lower == "cathedral:"+tn ||
				lower == "cathedral/"+tn ||
				lower == "cathedral-mcp:"+tn ||
				lower == "cathedral-mcp/"+tn {
				return true
			}
		}
	}
	return false
}

func (r *pluginAgentRun) runACP(ctx context.Context, d *cathedralDaemon, in pluginAgentRequest, session *pluginAgentSession, scopeRT pluginScopeRuntime) (string, error) {
	if in.Input.Mode == "snapshot" {
		dir, err := os.MkdirTemp("", "cathedral-plugin-acp-*")
		if err != nil {
			return "", errors.New("ACP_START_FAILED")
		}
		session.dir = dir
		var endpoint, token string
		var revoke func()
		if len(in.Tools) > 0 || len(in.HostTools) > 0 {
			if !d.mcpPluginEnabled() {
				return "", errors.New("MCP_DISABLED")
			}
			srv, err := d.ensureACPMcpServer()
			if err != nil {
				return "", errors.New("MCP_UNAVAILABLE")
			}
			pluginNames := map[string]bool{}
			for _, t := range in.Tools {
				pluginNames[t.Name] = true
			}
			hostNames := map[string]bool{}
			for _, n := range in.HostTools {
				hostNames[n] = true
			}
			session.bridge = &pluginAgentBridge{
				daemon:      d,
				scopeRT:     scopeRT,
				tools:       in.schemas(),
				pluginNames: pluginNames,
				hostNames:   hostNames,
			}
			endpoint, token, revoke, err = srv.issueScopedSession("", dir, session.bridge)
			if err != nil {
				return "", errors.New("MCP_UNAVAILABLE")
			}
		}
		baseDialect := d.resolvePluginACPDialect(in.Provider)
		if baseDialect == nil {
			if revoke != nil {
				revoke()
			}
			return "", errors.New("MODEL_UNAVAILABLE")
		}
		s, err := startACPSessionWithDialect(ctx, pluginACPDialect{acpDialect: baseDialect, tools: session.bridge != nil}, in.Provider, dir, "", endpoint, token, revoke, nil)
		if err != nil && revoke != nil {
			revoke()
		}
		if err != nil {
			return "", errors.New("ACP_START_FAILED")
		}
		session.acp = s
		if in.Model != "" && s.currentModel != in.Model {
			if s.modelConfigID != "" {
				if _, err := pluginACPRequest(ctx, s, session.bridge, "session/set_config_option", map[string]any{"configId": s.modelConfigID, "value": in.Model}, nil, nil); err != nil {
					return "", errors.New("MODEL_UNAVAILABLE")
				}
			} else {
				if _, err := pluginACPRequest(ctx, s, session.bridge, "session/set_model", map[string]any{"modelId": in.Model}, nil, nil); err != nil {
					return "", errors.New("MODEL_UNAVAILABLE")
				}
			}
			s.currentModel = in.Model
		}
	}
	s := session.acp
	if !s.isAlive() {
		return "", errors.New("SESSION_EXPIRED")
	}
	if in.Thinking != "" && s.thoughtConfigID != "" && s.currentThought != in.Thinking {
		if _, err := pluginACPRequest(ctx, s, session.bridge, "session/set_config_option", map[string]any{"configId": s.thoughtConfigID, "value": in.Thinking}, nil, nil); err == nil {
			s.currentThought = in.Thinking
		}
	}
	if b := session.bridge; b != nil {
		b.mu.Lock()
		b.run = r
		b.ctx = ctx
		b.scopeRT = scopeRT
		b.timeout = in.Limits.ToolTimeout
		b.left = in.Limits.Steps
		b.maxCalls = in.Limits.Steps
		b.mu.Unlock()
		defer func() { b.mu.Lock(); b.run = nil; b.ctx = nil; b.mu.Unlock() }()
	}
	var prompt strings.Builder
	if in.Input.System != "" {
		prompt.WriteString(in.Input.System + "\n\n")
	}
	for _, b := range in.Input.Context {
		prompt.WriteString(b.Kind + "\n" + b.Text + "\n\n")
	}
	for _, m := range in.Input.Messages {
		prompt.WriteString(m.Role + ": " + m.Content + "\n")
	}
	var mu sync.Mutex
	var text strings.Builder
	update := func(params map[string]any) {
		if sid, _ := params["sessionId"].(string); sid != "" && sid != s.acpSessionID {
			return
		}
		u, _ := params["update"].(map[string]any)
		updType, _ := u["sessionUpdate"].(string)
		switch updType {
		case "agent_message_chunk", "":
			if acpChunkThinking(u["content"]) {
				return
			}
			part := acpContentText(u["content"])
			if part == "" {
				return
			}
			mu.Lock()
			text.WriteString(part)
			mu.Unlock()
			r.delta(part)
		case "usage_update":
			used, size := acpUsageNumbers(u)
			r.emit("context", map[string]any{"context_used": used, "context_limit": size})
		case "tool_call":
			if session.bridge == nil {
				r.fail("TOOL_NOT_ALLOWED")
			}
		}
	}
	deniedTool := false
	markDenied := func() {
		mu.Lock()
		deniedTool = true
		mu.Unlock()
	}
	promptBlocks := []map[string]any{{"type": "text", "text": prompt.String()}}
	for _, m := range in.Input.Messages {
		for _, img := range m.Images {
			if scopeRT.ScopeID == "" {
				return "", errors.New("SCOPE_REQUIRED")
			}
			_, data, mime, _, lErr := d.loadScopedImage(scopeRT.ScopeID, img.Path, img.Mime)
			if lErr != nil {
				return "", lErr
			}
			promptBlocks = append(promptBlocks, map[string]any{
				"type":     "image",
				"mimeType": mime,
				"data":     base64.StdEncoding.EncodeToString(data),
			})
		}
	}
	resp, drained, err := pluginACPPrompt(ctx, s, session.bridge, map[string]any{"prompt": promptBlocks}, update, markDenied)
	if err != nil {
		if drained {
			r.mu.Lock()
			r.sessionDrained = true
			r.mu.Unlock()
		}
		return "", errors.New("ACP_PROMPT_FAILED")
	}
	if _, bad := acpStopReasonError(resp); bad {
		return "", errors.New("ACP_PROMPT_FAILED")
	}
	if u, _, ok := extractACPUsage(resp); ok {
		r.emit("usage", agentUsage(u))
	}
	mu.Lock()
	emptyAfterDeny := text.Len() == 0 && deniedTool
	mu.Unlock()
	if emptyAfterDeny {
		// Some ACP agents (e.g. agy-acp) end the turn immediately with no text
		// when a built-in tool permission is denied. Prompt once to let the
		// model answer in plain text without built-in tools.
		resp2, drained2, err2 := pluginACPPrompt(ctx, s, session.bridge, map[string]any{
			"prompt": []map[string]string{{
				"type": "text",
				"text": "Built-in agent tools are disabled in this session. Reply directly to the user in plain text without calling built-in tools.",
			}},
		}, update, nil)
		if drained2 {
			r.mu.Lock()
			r.sessionDrained = true
			r.mu.Unlock()
		}
		if err2 == nil {
			if _, bad := acpStopReasonError(resp2); !bad {
				if u, _, ok := extractACPUsage(resp2); ok {
					r.emit("usage", agentUsage(u))
				}
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if text.Len() == 0 {
		return "", errors.New("ACP_EMPTY_RESPONSE")
	}
	return text.String(), nil
}

// A bridge is private to one ACP process. Plugin-defined tools route solely to
// the plugin callback; explicitly requested host_tools route solely to
// executeScopedHostTool. Unlisted names are always denied.
type pluginAgentBridge struct {
	daemon        *cathedralDaemon
	tools         []mcpToolSchema
	pluginNames   map[string]bool
	hostNames     map[string]bool
	callMu        sync.Mutex
	mu            sync.Mutex
	run           *pluginAgentRun
	ctx           context.Context
	scopeRT       pluginScopeRuntime
	left, timeout int
	maxCalls      int
}

func (in pluginAgentRequest) schemas() []mcpToolSchema {
	var tools []mcpToolSchema
	for _, t := range in.Tools {
		tools = append(tools, mcpToolSchema{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	catalog := scopedHostToolCatalog()
	for _, name := range in.HostTools {
		if spec, ok := catalog[name]; ok {
			tools = append(tools, spec)
		}
	}
	return tools
}
func sameToolSchemas(a, b []mcpToolSchema) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(aj, bj)
}

func (s *pluginAgentSession) cloneForStore() *pluginAgentSession {
	if s == nil {
		return nil
	}
	cp := *s
	cp.hostTools = append([]string(nil), s.hostTools...)
	cp.mcpServers = append([]string(nil), s.mcpServers...)
	cp.pluginTools = append([]mcpToolSchema(nil), s.pluginTools...)
	cp.history = append([]messageRecord(nil), s.history...)
	return &cp
}

type persistedPluginAgentHistory struct {
	Messages    []messageRecord   `json:"messages"`
	InlinePaths map[string]string `json:"inline_paths,omitempty"`
}

func (s *sqliteStore) ensurePluginAgentSessionsSchema() error {
	if s == nil || s.db == nil {
		return nil
	}
	if _, err := s.db.Exec(pluginAgentSessionsDDL); err != nil {
		return err
	}
	_, err := s.db.Exec(pluginAgentSessionsIndexDDL)
	return err
}

func (s *sqliteStore) savePluginAgentSession(scope pluginAgentScope, sess *pluginAgentSession) error {
	if s == nil || s.db == nil || sess == nil || !sess.native {
		return nil
	}
	hostJSON, err := json.Marshal(sess.hostTools)
	if err != nil {
		return err
	}
	mcpJSON, err := json.Marshal(sess.mcpServers)
	if err != nil {
		return err
	}
	toolsJSON, err := json.Marshal(sess.pluginTools)
	if err != nil {
		return err
	}
	var inlinePaths map[string]string
	for _, m := range sess.history {
		for _, att := range m.Attachments {
			if att.ID != "" && att.inlinePath != "" {
				if inlinePaths == nil {
					inlinePaths = make(map[string]string)
				}
				inlinePaths[att.ID] = att.inlinePath
			}
		}
	}
	histJSON, err := json.Marshal(persistedPluginAgentHistory{
		Messages:    sess.history,
		InlinePaths: inlinePaths,
	})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = s.db.Exec(
		`INSERT INTO plugin_agent_sessions(
			project_id, plugin_id, scope_key, session_id, provider, model,
			revision, scope_id, grants_version,
			host_tools_json, mcp_servers_json, plugin_tools_json,
			system_prompt, history_json, expires_at_ms, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_id, plugin_id, scope_key) DO UPDATE SET
			session_id = excluded.session_id,
			provider = excluded.provider,
			model = excluded.model,
			revision = excluded.revision,
			scope_id = excluded.scope_id,
			grants_version = excluded.grants_version,
			host_tools_json = excluded.host_tools_json,
			mcp_servers_json = excluded.mcp_servers_json,
			plugin_tools_json = excluded.plugin_tools_json,
			system_prompt = excluded.system_prompt,
			history_json = excluded.history_json,
			expires_at_ms = excluded.expires_at_ms,
			updated_at = excluded.updated_at`,
		scope.project, scope.plugin, scope.key,
		sess.id, sess.provider, sess.model,
		sess.revision, sess.scopeID, sess.grantsVersion,
		string(hostJSON), string(mcpJSON), string(toolsJSON),
		sess.system, string(histJSON), sess.expires.UnixMilli(), now.Format(time.RFC3339Nano),
	)
	if err == nil {
		_, _ = s.db.Exec("DELETE FROM plugin_agent_sessions WHERE expires_at_ms <= ?", now.UnixMilli())
	}
	return err
}

func (s *sqliteStore) loadPluginAgentSession(scope pluginAgentScope) (*pluginAgentSession, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var (
		sess                         pluginAgentSession
		hostJSON, mcpJSON, toolsJSON string
		histJSON                     string
		expiresAtMs                  int64
	)
	err := s.db.QueryRow(
		`SELECT session_id, provider, model, revision, scope_id, grants_version,
			host_tools_json, mcp_servers_json, plugin_tools_json,
			system_prompt, history_json, expires_at_ms
		FROM plugin_agent_sessions
		WHERE project_id = ? AND plugin_id = ? AND scope_key = ?`,
		scope.project, scope.plugin, scope.key,
	).Scan(
		&sess.id, &sess.provider, &sess.model, &sess.revision, &sess.scopeID, &sess.grantsVersion,
		&hostJSON, &mcpJSON, &toolsJSON,
		&sess.system, &histJSON, &expiresAtMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	expires := time.UnixMilli(expiresAtMs)
	if !expires.After(time.Now()) {
		_ = s.deletePluginAgentSession(scope)
		return nil, nil
	}
	sess.native = true
	sess.expires = expires
	if hostJSON != "" {
		_ = json.Unmarshal([]byte(hostJSON), &sess.hostTools)
	}
	if mcpJSON != "" {
		_ = json.Unmarshal([]byte(mcpJSON), &sess.mcpServers)
	}
	if toolsJSON != "" {
		_ = json.Unmarshal([]byte(toolsJSON), &sess.pluginTools)
	}
	if histJSON != "" {
		var h persistedPluginAgentHistory
		if err := json.Unmarshal([]byte(histJSON), &h); err != nil {
			return nil, err
		}
		if len(h.InlinePaths) > 0 {
			for i := range h.Messages {
				for j := range h.Messages[i].Attachments {
					if p, ok := h.InlinePaths[h.Messages[i].Attachments[j].ID]; ok {
						h.Messages[i].Attachments[j].inlinePath = p
					}
				}
			}
		}
		sess.history = h.Messages
	}
	return &sess, nil
}

func (s *sqliteStore) deletePluginAgentSession(scope pluginAgentScope) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.Exec(
		"DELETE FROM plugin_agent_sessions WHERE project_id = ? AND plugin_id = ? AND scope_key = ?",
		scope.project, scope.plugin, scope.key,
	)
	return err
}

func (s *pluginAgentSession) sameTools(in pluginAgentRequest) bool {
	if s.scopeID != strings.TrimSpace(in.ScopeID) {
		return false
	}
	if !sameStringSlice(s.hostTools, in.HostTools) || !sameStringSlice(s.mcpServers, in.MCPServers) {
		return false
	}
	if s.native {
		return sameToolSchemas(s.pluginTools, in.schemas())
	}
	if s.bridge == nil {
		return len(in.Tools) == 0 && len(in.HostTools) == 0
	}
	return reflect.DeepEqual(s.bridge.tools, in.schemas())
}
func (b *pluginAgentBridge) call(name string, args map[string]any) (any, map[string]any) {
	deny := map[string]any{"code": -32001, "message": "plugin tool unavailable"}
	isPlugin := false
	isHost := false
	if len(b.pluginNames) == 0 && len(b.hostNames) == 0 {
		for _, t := range b.tools {
			if t.Name == name {
				isPlugin = true
				break
			}
		}
	} else {
		isPlugin = b.pluginNames[name]
		isHost = b.hostNames[name]
	}
	if !isPlugin && !isHost {
		return nil, deny
	}
	b.callMu.Lock()
	defer b.callMu.Unlock()
	b.mu.Lock()
	if b.run == nil || b.ctx.Err() != nil {
		b.mu.Unlock()
		return nil, map[string]any{"code": -32001, "message": "plugin tool bridge closed (run ended)"}
	}
	if b.maxCalls > 0 {
		if b.left <= 0 {
			maxCalls := b.maxCalls
			b.mu.Unlock()
			return nil, map[string]any{"code": -32001, "message": fmt.Sprintf("tool call limit reached (%d calls max per turn)", maxCalls)}
		}
		b.left--
	}
	r, ctx, timeout, rt := b.run, b.ctx, b.timeout, b.scopeRT
	b.mu.Unlock()
	if args == nil {
		args = map[string]any{}
	}
	data, err := json.Marshal(args)
	if err != nil {
		return nil, deny
	}
	if g, blocked := r.mcpLoop.before(name, string(data)); blocked {
		if g.final {
			r.fail("TOOL_LOOP_DETECTED")
		}
		return nil, map[string]any{"code": -32001, "message": "Repeated call blocked. " + g.steer("")}
	}
	var out string
	var imgBlock map[string]any
	callID := newID("tc")
	blocked, steer := r.beforeTool(ctx, name, callID)
	if ctx.Err() != nil {
		return nil, deny
	}
	if blocked {
		out = steer
		steer = ""
	} else if isHost {
		if b.daemon == nil {
			return nil, deny
		}
		r.emit("tool_call_started", map[string]any{"call_id": callID, "name": name, "arguments": json.RawMessage(data)})
		hOut, hErr := b.daemon.executeScopedHostTool(ctx, rt, name, args)
		r.emit("tool_call_finished", map[string]any{"call_id": callID})
		if hErr != nil {
			out = "Tool error: " + hErr.Error()
		} else {
			out = hOut
			if name == "read_image" {
				if imgPath, _ := args["path"].(string); strings.TrimSpace(imgPath) != "" {
					if _, imgData, mime, _, lErr := b.daemon.loadScopedImage(rt.ScopeID, imgPath, ""); lErr == nil {
						imgBlock = map[string]any{
							"type":     "image",
							"mimeType": mime,
							"data":     base64.StdEncoding.EncodeToString(imgData),
						}
					}
				}
			}
		}
	} else {
		out, err = r.tool(ctx, openAIToolCall{ID: callID, Function: openAIToolCallFn{Name: name, Arguments: string(data)}}, timeout)
		if err != nil {
			r.afterTool(ctx, name, callID, false, false)
			return nil, deny
		}
	}
	if ctx.Err() == nil {
		steer += r.afterTool(ctx, name, callID, !strings.HasPrefix(out, "Tool error:"), blocked)
		g := r.mcpLoop.after(name, string(data), out, imgBlock)
		if g.period > 0 {
			steer += r.loopEvent(ctx, g)
			if b.daemon != nil {
				out = b.daemon.steerQueues.correct(r.steerKey(), g, out)
			} else {
				out = g.steer(out)
			}
		}
	}
	out += steer
	content := []map[string]any{{"type": "text", "text": out}}
	if imgBlock != nil {
		content = append(content, imgBlock)
	}
	return map[string]any{"content": content, "isError": strings.HasPrefix(out, "Tool error: ")}, nil
}

func ffiStopPluginProcess(_ *flickrt.Fiber, daemonVal, pluginVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.pluginAgents.stop(flickrt.AsString(pluginVal))
	if d.plugins != nil {
		d.plugins.stopPlugin(flickrt.AsString(pluginVal))
	}
	if pool := d.wasmPool(); pool != nil {
		pool.stopPlugin(flickrt.AsString(pluginVal))
	}
	return flickrt.Unit
}

func ffiPluginWasmStop(_ *flickrt.Fiber, daemonVal, pluginVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.pluginAgents.stop(flickrt.AsString(pluginVal))
	if pool := d.wasmPool(); pool != nil {
		pool.stopPlugin(flickrt.AsString(pluginVal))
	}
	return flickrt.Unit
}

// The plugin owns message formatting and turn launch. Force claims one
// item exactly once, or returns a direct delivery without queue insertion.
func (r *pluginAgentRun) steerKey() steerKey {
	return steerKey{r.owner.project, r.owner.plugin, r.id, "system"}
}

// Force operations return the claimed payload to the owning plugin. Only
// the owner can construct its next prompt, attachments and permission scope.
func (p *pluginProcess) pluginSteer(raw json.RawMessage) (any, *pluginRPCError) {
	var in struct {
		Session                     string `json:"session_id"`
		Source, Action, ID, Content string
		Position                    int
		CreatedAt                   string `json:"created_at"`
	}
	if json.Unmarshal(raw, &in) != nil || in.Session == "" || (in.Source != "user" && in.Source != "system") {
		return nil, pluginRPCBadParams("invalid steer session or source")
	}
	switch in.Action {
	case "enqueue", "forceSend":
		if strings.TrimSpace(in.Content) == "" {
			return nil, pluginRPCBadParams("content required")
		}
	case "restore":
		if in.ID == "" || in.Position < 1 || in.CreatedAt == "" || in.Content == "" {
			return nil, pluginRPCBadParams("missing claimed item")
		}
	case "force", "remove", "take", "list", "clear":
	default:
		return nil, pluginRPCBadParams("invalid steer action")
	}
	key := steerKey{p.cfg.ProjectID, p.cfg.PluginID, in.Session, in.Source}
	item, items, ok := p.daemon.steerQueues.apply(key, in.Action, in.ID, sessionQueueRecord{ID: in.ID, Position: in.Position, CreatedAt: in.CreatedAt, Content: in.Content})
	out := map[string]any{"ok": ok}
	if in.Action == "list" {
		out["items"] = items
	} else if ok && item.ID != "" {
		out["item"] = item
	}
	return out, nil
}

// The callback belongs to the server scope. Each event runs on its own
// supervised fiber with the server's services and cancellation context.
type agentLifecycleCall func(context.Context, string, string) string

func ffiRegisterAgentLifecycle(fb *flickrt.Fiber, daemon, callback flickrt.Value) flickrt.Value {
	d := takeDaemon(daemon)
	owner := flickrt.ReadOwnerEvidence(fb)
	parent := *fb
	d.pluginAgents.mu.Lock()
	defer d.pluginAgents.mu.Unlock()
	d.pluginAgents.lifecycle = func(ctx context.Context, project, raw string) (answer string) {
		defer func() {
			if recover() != nil {
				answer = ""
			}
		}()
		done := make(chan string, 1)
		task := flickrt.Eff(func(child *flickrt.Fiber) flickrt.Value {
			v := flickrt.Run(child, flickrt.Apply2(child, callback, project, raw))
			done <- flickrt.AsString(v)
			return flickrt.Unit
		})
		supervisor := flickrt.Fn(func(_ *flickrt.Fiber, _ flickrt.Value) flickrt.Value {
			select {
			case done <- "":
			default:
			}
			return flickrt.Unit
		})
		child := flickrt.FiberSpawn(&parent, owner, supervisor, task)
		select {
		case answer = <-done:
		case <-ctx.Done():
			flickrt.FiberInterrupt(flickBridgeFiber(), child)
		}
		return answer
	}
	return flickrt.Unit
}

type agentVerdict struct {
	Blocked         bool
	Reason, Payload string
}

type agentDispatch struct {
	call                            agentLifecycleCall
	agent, backend, provider, model string
	store                           *steerStore
}

// Only host-built metadata crosses the plugin boundary. Never forward the
// request, prompt, tool arguments, tool output or session cursor.
func (r *pluginAgentRun) lifecycle(ctx context.Context, event, hook, tool string, fields map[string]any) (agentVerdict, string) {
	var verdict agentVerdict
	l := r.dispatch
	if l.call == nil || ctx.Err() != nil {
		return verdict, ""
	}
	if fields == nil {
		fields = map[string]any{}
	}
	sid := "plugin-run:" + r.id
	fields["source"] = "plugin_agent"
	fields["plugin_id"] = r.owner.plugin
	fields["project_id"] = r.owner.project
	fields["agent_id"] = l.agent
	fields["run_id"] = r.id
	fields["session_id"] = sid
	fields["provider"] = l.provider
	fields["model"] = l.model
	fields["backend"] = l.backend
	fields["event"] = event
	fields["tool"] = tool
	payload, _ := json.Marshal(fields)
	req, _ := json.Marshal(map[string]string{"event": event, "hook_event": hook, "tool": tool, "session_id": sid, "payload": string(payload)})
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw := l.call(wait, r.owner.project, string(req))
	if json.Unmarshal([]byte(raw), &verdict) != nil {
		return agentVerdict{}, ""
	}
	var patch struct {
		Steer  string
		System string `json:"system_prompt"`
	}
	if json.Unmarshal([]byte(verdict.Payload), &patch) != nil {
		return verdict, ""
	}
	if event == "turn/before" && patch.System != "" {
		patch.Steer = patch.System + "\n" + patch.Steer
	}
	if len(patch.Steer) > 8192 || strings.TrimSpace(patch.Steer) == "" || event == "turn/after" {
		return verdict, ""
	}
	msg, _, _ := l.store.apply(r.steerKey(), "forceSend", "", sessionQueueRecord{Content: patch.Steer})
	return verdict, "\n[System instruction]\n" + msg.Content + "\n"
}

func (r *pluginAgentRun) beforeTool(ctx context.Context, name, id string) (bool, string) {
	v, steer := r.lifecycle(ctx, "tool/before", "tool_call", name, map[string]any{"call_id": id})
	if v.Blocked {
		if len(v.Reason) > 1024 {
			v.Reason = ""
		}
		return true, "Tool error: blocked by lifecycle policy. " + v.Reason + steer
	}
	return false, steer
}

func (r *pluginAgentRun) afterTool(ctx context.Context, name, id string, ok, blocked bool) string {
	_, s := r.lifecycle(ctx, "tool/after", "tool_result", name, map[string]any{"call_id": id, "ok": ok, "blocked": blocked})
	return s
}

func (r *pluginAgentRun) loopEvent(ctx context.Context, g nativeLoop) string {
	data := map[string]any{"period": g.period, "rounds": g.rounds, "final": g.final}
	r.emit("tool_loop_detected", data)
	_, s := r.lifecycle(ctx, "tool_loop_detected", "", "", map[string]any{"period": g.period, "rounds": g.rounds, "final": g.final})
	return s
}
