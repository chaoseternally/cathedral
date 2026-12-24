package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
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
	workers  sync.WaitGroup
	mu       sync.Mutex
	runs     map[string]*pluginAgentRun
	sessions map[pluginAgentScope]*pluginAgentSession
	closed   bool
}
type pluginAgentSession struct {
	id, model string
	revision  int
	busy      bool
	expires   time.Time
	// Only the active worker touches the transport until it releases busy.
	bridge *pluginAgentBridge
	acp    *agyACPSession
	dir    string
}
type pluginAgentRun struct {
	owner           pluginAgentOwner
	id, ref, status string
	cancel          context.CancelFunc
	mu              sync.Mutex
	events          []map[string]any
	failCode        string
	pending         string
	result          chan string
}
type pluginAgentRequest struct {
	Provider   string
	Model      string
	Thinking   string
	ContextRef string `json:"context_ref"`
	Session    struct {
		Mode     string
		Scope    string `json:"scope_key"`
		Expected string `json:"expected_session_id"`
		Revision *int   `json:"expected_revision"`
		Rotate   bool
		TTL      int `json:"idle_ttl_ms"`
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
	modes := []string{"ephemeral"}
	if acp {
		backend = "acp"
		if p.daemon.resolvePluginACPDialect(in.Provider) == nil || p.daemon.fakeLLM {
			return nil, agentError("MODEL_UNAVAILABLE")
		}
		modes = append(modes, "persistent")
	}
	if method == "agents/capabilities" || method == "agents/run" {
		if in.Model == "" || in.Provider == "" || strings.TrimSpace(in.Model) != in.Model || strings.TrimSpace(in.Provider) != in.Provider {
			return nil, agentError("MODEL_UNAVAILABLE")
		}
		if method == "agents/capabilities" {
			return map[string]any{"backend": backend, "session_modes": modes, "plugin_tools": !acp || p.daemon.mcpPluginEnabled(), "strict_isolation": !acp, "stream_modes": []string{"pull"}}, nil
		}
		if err := in.validate(acp); err != nil {
			return nil, agentError(err.Error())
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
			if s != nil && s.busy {
				return nil, agentError("SESSION_BUSY")
			}
			if reuse {
				if s == nil || s.id != in.Session.Expected || !s.acp.isAlive() || time.Now().After(s.expires) {
					return nil, agentError("SESSION_EXPIRED")
				}
				if !s.sameTools(in) || s.model != in.Model || in.Session.Revision == nil || *in.Session.Revision != s.revision {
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
					reg.retire(s)
				}
				s = &pluginAgentSession{id: newID("ags"), model: in.Model}
				reg.sessions[scope] = s
			}
			s.busy = true
		} else if acp {
			s = &pluginAgentSession{model: in.Model}
		}
		ctx, cancel := context.WithTimeout(context.Background(), pluginLLMTimeout(in.Limits.Timeout))
		r := &pluginAgentRun{id: newID("run"), owner: owner, ref: in.ContextRef, status: "running", cancel: cancel, events: []map[string]any{}}
		reg.runs[r.id] = r
		ret := map[string]any{"run_id": r.id, "status": "running", "session_reused": reuse, "provider": in.Provider, "model": in.Model, "backend": backend}
		if persistent {
			ret["agent_session_id"] = s.id
		}
		reg.workers.Add(1)
		go func() { defer reg.workers.Done(); r.execute(ctx, p.daemon, in, scope, s) }()
		return ret, nil
	}
	if strings.HasPrefix(method, "agents/session/") {
		scope := pluginAgentScope{owner, in.Scope}
		s := reg.sessions[scope]
		if method == "agents/session/status" {
			if s == nil {
				return map[string]any{"alive": false}, nil
			}
			alive := s.busy || (s.acp.isAlive() && !time.Now().After(s.expires))
			return map[string]any{"alive": alive, "agent_session_id": s.id, "revision": s.revision, "busy": s.busy, "model": s.model}, nil
		}
		if s != nil {
			if s.busy {
				return nil, agentError("SESSION_BUSY")
			}
			delete(reg.sessions, scope)
			reg.retire(s)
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
		if !acp || strings.TrimSpace(in.Session.Scope) == "" {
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
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Content) == "" {
			return bad
		}
	}
	if in.Limits.Steps == 0 {
		in.Limits.Steps = 8
	}
	if in.Limits.Steps < 1 || in.Limits.Steps > 32 || len(in.Tools) > 64 {
		return bad
	}
	seen := map[string]bool{}
	for _, t := range in.Tools {
		if t.Name == "" || seen[t.Name] || t.Schema == nil {
			return bad
		}
		seen[t.Name] = true
	}
	return nil
}

func (r *pluginAgentRun) appendLocked(kind string, data map[string]any) {
	data["type"] = kind
	data["seq"] = len(r.events) + 1
	data["run_id"] = r.id
	data["context_ref"] = r.ref
	r.events = append(r.events, data)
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

func (r *pluginAgentRun) execute(ctx context.Context, d *cathedralDaemon, in pluginAgentRequest, scope pluginAgentScope, s *pluginAgentSession) {
	defer r.cancel()
	var content string
	var err error
	if s != nil {
		content, err = r.runACP(ctx, d, in, s)
	} else {
		content, err = r.runNative(ctx, d, in)
	}
	reg := &d.pluginAgents
	reg.mu.Lock()
	r.mu.Lock()
	event := map[string]any{}
	switch {
	case r.failCode != "":
		r.status = "failed"
		event["code"] = r.failCode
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
		s.busy = false
		if reg.sessions[scope] == s && r.status == "completed" {
			s.revision++
			event["agent_session_id"] = s.id
			event["revision"] = s.revision
			ttl := 30 * time.Minute
			if in.Session.TTL > 0 {
				ttl = time.Duration(min(in.Session.TTL, 3600000)) * time.Millisecond
			}
			s.expires = time.Now().Add(ttl)
			time.AfterFunc(ttl, func() {
				reg.mu.Lock()
				defer reg.mu.Unlock()
				if reg.sessions[scope] == s && !s.busy && !time.Now().Before(s.expires) {
					delete(reg.sessions, scope)
					reg.retire(s)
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

func (r *pluginAgentRun) runNative(ctx context.Context, d *cathedralDaemon, in pluginAgentRequest) (string, error) {
	if err := d.validateSessionModel(ctx, in.Provider, in.Model); err != nil {
		return "", errors.New("MODEL_UNAVAILABLE")
	}
	system := in.Input.System
	for _, b := range in.Input.Context {
		system += "\n" + b.Kind + "\n" + b.Text
	}
	var history []messageRecord
	for _, m := range in.Input.Messages {
		history = append(history, messageRecord{Author: m.Role, Content: m.Content})
	}
	var tools []map[string]any
	allowed := map[string]bool{}
	for _, t := range in.Tools {
		allowed[t.Name] = true
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema}})
	}
	noop := func(string) {}
	seen := map[string]bool{}
	for step := 0; step < in.Limits.Steps; step++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var thought, content string
		var calls []openAIToolCall
		var err error
		var usage providerUsage
		if d.fakeLLM || in.Provider == "fake" {
			thought, content, err = d.streamFake(ctx, in.Model, in.Thinking, history, noop, r.delta)
		} else {
			thought, content, calls, err = d.nativeStep(ctx, "", in.Provider, in.Model, in.Thinking, system, history, tools, len(tools) > 0, func(u providerUsage) { usage = u }, noop, r.delta, noop)
		}
		if err != nil {
			return "", errors.New("PROVIDER_ERROR")
		}
		if usage != (providerUsage{}) {
			r.emit("usage", agentUsage(usage))
		}
		if len(calls) == 0 {
			return content, nil
		}
		row := messageRecord{ID: newID("step"), Author: "assistant", Thinking: thought, Content: content}
		for _, call := range calls {
			f := call.Function
			if !allowed[f.Name] || call.ID == "" || seen[call.ID] || !json.Valid([]byte(f.Arguments)) {
				return "", errors.New("TOOL_CALL_INVALID")
			}
			seen[call.ID] = true
			result, err := r.tool(ctx, call, in.Limits.ToolTimeout)
			if err != nil {
				return "", err
			}
			row.ToolCalls = append(row.ToolCalls, toolCallLog{CallID: call.ID, Tool: f.Name, Arguments: f.Arguments, Output: result})
		}
		history = append(history, row)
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
func (s *pluginAgentSession) close() {
	if s.acp != nil {
		s.acp.close()
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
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
			if lower == tn || lower == "cathedral_"+tn || strings.Contains(lower, "cathedral:"+tn) || strings.HasSuffix(lower, ":"+tn) || strings.HasSuffix(lower, "/"+tn) || strings.Contains(lower, "cathedral") && strings.Contains(lower, tn) {
				return true
			}
		}
	}
	return false
}

func (r *pluginAgentRun) runACP(ctx context.Context, d *cathedralDaemon, in pluginAgentRequest, session *pluginAgentSession) (string, error) {
	if in.Input.Mode == "snapshot" {
		dir, err := os.MkdirTemp("", "cathedral-plugin-acp-*")
		if err != nil {
			return "", errors.New("ACP_START_FAILED")
		}
		session.dir = dir
		var endpoint, token string
		var revoke func()
		if len(in.Tools) > 0 {
			if !d.mcpPluginEnabled() {
				return "", errors.New("MCP_DISABLED")
			}
			srv, err := d.ensureACPMcpServer()
			if err != nil {
				return "", errors.New("MCP_UNAVAILABLE")
			}
			session.bridge = &pluginAgentBridge{tools: in.schemas()}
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
		b.timeout = in.Limits.ToolTimeout
		b.left = in.Limits.Steps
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
	resp, err := pluginACPRequest(ctx, s, session.bridge, "session/prompt", map[string]any{"prompt": []map[string]string{{"type": "text", "text": prompt.String()}}}, update, markDenied)
	if err != nil {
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
		resp2, err2 := pluginACPRequest(ctx, s, session.bridge, "session/prompt", map[string]any{
			"prompt": []map[string]string{{
				"type": "text",
				"text": "Built-in agent tools are disabled in this session. Reply directly to the user in plain text without calling built-in tools.",
			}},
		}, update, nil)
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

// A bridge is private to one ACP process. Never fall through to the
// workspace tool catalogue, even if a plugin tool has a built-in name.
type pluginAgentBridge struct {
	tools         []mcpToolSchema
	callMu        sync.Mutex
	mu            sync.Mutex
	run           *pluginAgentRun
	ctx           context.Context
	left, timeout int
}

func (in pluginAgentRequest) schemas() []mcpToolSchema {
	var tools []mcpToolSchema
	for _, t := range in.Tools {
		tools = append(tools, mcpToolSchema{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	return tools
}
func (s *pluginAgentSession) sameTools(in pluginAgentRequest) bool {
	if s.bridge == nil {
		return len(in.Tools) == 0
	}
	return reflect.DeepEqual(s.bridge.tools, in.schemas())
}
func (b *pluginAgentBridge) call(name string, args map[string]any) (any, map[string]any) {
	deny := map[string]any{"code": -32001, "message": "plugin tool unavailable"}
	allowed := false
	for _, t := range b.tools {
		if t.Name == name {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, deny
	}
	b.callMu.Lock()
	defer b.callMu.Unlock()
	b.mu.Lock()
	if b.run == nil || b.ctx.Err() != nil || b.left <= 0 {
		b.mu.Unlock()
		return nil, deny
	}
	b.left--
	r, ctx, timeout := b.run, b.ctx, b.timeout
	b.mu.Unlock()
	if args == nil {
		args = map[string]any{}
	}
	data, err := json.Marshal(args)
	if err != nil {
		return nil, deny
	}
	out, err := r.tool(ctx, openAIToolCall{ID: newID("tc"), Function: openAIToolCallFn{Name: name, Arguments: string(data)}}, timeout)
	if err != nil {
		return nil, deny
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": out}}, "isError": strings.HasPrefix(out, "Tool error: ")}, nil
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
