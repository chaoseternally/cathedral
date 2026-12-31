package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ============================================================================
// Cathedral Local MCP Server & Stdio Proxy Bridge for ACP Agents
// ============================================================================
//
// Exposes Cathedral's session-scoped tools (subagent_*, enabled plugin tools,
// and optionally builtins) to ACP agents via a single loopback Streamable HTTP
// endpoint (`/mcp`) authenticated by per-session Bearer tokens.
//
// Transport negotiation follows t3code's tiered strategy:
//   1. Direct HTTP (`type: "http"`) when the agent advertises
//      `agentCapabilities.mcpCapabilities.http`.
//   2. Lightweight stdio proxy (`<self> mcp-bridge`) as the universal fallback
//      that works with every ACP agent. The fast-path `init()` check exits
//      before Flick's runtime starts, keeping bridge startup < 5ms.

func init() {
	if len(os.Args) >= 2 && os.Args[1] == "mcp-bridge" {
		if err := runACPMcpStdioBridge(os.Stdin, os.Stdout, os.Getenv("CATHEDRAL_MCP_ENDPOINT"), os.Getenv("CATHEDRAL_MCP_TOKEN")); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "cathedral mcp-bridge:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

type acpMcpSession struct {
	pluginAgent   *pluginAgentBridge
	sessionID     string
	projectID     string
	workspaceDir  string
	tokenHash     [32]byte
	mu            sync.RWMutex
	pluginToolMap map[string]string // toolName -> pluginID
	deferredTools []mcpToolSchema
	unlockedTools map[string]bool
}

type acpMcpServer struct {
	daemon   *cathedralDaemon
	listener net.Listener
	server   *http.Server
	endpoint string

	mu       sync.RWMutex
	sessions map[[32]byte]*acpMcpSession
}

type mcpToolSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (d *cathedralDaemon) ensureACPMcpServer() (*acpMcpServer, error) {
	if d == nil {
		return nil, errors.New("daemon is nil")
	}
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if d.mcpServer != nil {
		return d.mcpServer, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cathedral mcp listen failed: %w", err)
	}
	srv := &acpMcpServer{
		daemon:   d,
		listener: ln,
		endpoint: "http://" + ln.Addr().String() + "/mcp",
		sessions: map[[32]byte]*acpMcpSession{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", srv.handleHTTP)
	srv.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.server.Serve(ln)
	}()
	d.mcpServer = srv
	return srv, nil
}

func (d *cathedralDaemon) closeACPMcpServer() {
	if d == nil {
		return
	}
	d.mcpMu.Lock()
	srv := d.mcpServer
	d.mcpServer = nil
	d.mcpMu.Unlock()
	if srv != nil && srv.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.server.Shutdown(ctx)
	}
}

func (s *acpMcpServer) issueSession(sessionID, workspaceDir string) (endpoint, token string, revoke func(), err error) {
	return s.issueScopedSession(sessionID, workspaceDir, nil)
}

func (s *acpMcpServer) issueScopedSession(sessionID, workspaceDir string, bridge *pluginAgentBridge) (endpoint, token string, revoke func(), err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))

	projectID := ""
	if s.daemon != nil && s.daemon.store != nil && sessionID != "" {
		if sessRec, err := s.daemon.store.getSession(sessionID); err == nil && sessRec != nil {
			projectID = sessRec.Workspace
		}
	}

	s.mu.Lock()
	s.sessions[hash] = &acpMcpSession{
		pluginAgent:   bridge,
		sessionID:     sessionID,
		projectID:     projectID,
		workspaceDir:  workspaceDir,
		tokenHash:     hash,
		pluginToolMap: map[string]string{},
	}
	s.mu.Unlock()

	var once sync.Once
	revoke = func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.sessions, hash)
			s.mu.Unlock()
		})
	}
	return s.endpoint, token, revoke, nil
}

func (s *acpMcpServer) authenticate(r *http.Request) (*acpMcpSession, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return nil, false
	}
	token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	if token == "" {
		return nil, false
	}
	hash := sha256.Sum256([]byte(token))
	s.mu.RLock()
	sess, ok := s.sessions[hash]
	s.mu.RUnlock()
	if !ok || sess == nil {
		return nil, false
	}
	if subtle.ConstantTimeCompare(hash[:], sess.tokenHash[:]) != 1 {
		return nil, false
	}
	return sess, true
}

func (s *acpMcpServer) handleHTTP(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authenticate(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodDelete {
		s.mu.Lock()
		delete(s.sessions, sess.tokenHash)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      any            `json:"id,omitempty"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeMCPJSON(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "parse error"},
		})
		return
	}

	// JSON-RPC notification (no id): acknowledge with 202 Accepted.
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	result, rpcErr := s.dispatch(r.Context(), sess, req.Method, req.Params)
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      req.ID,
	}
	if rpcErr != nil {
		resp["error"] = rpcErr
	} else {
		resp["result"] = result
	}
	w.Header().Set("Mcp-Session-Id", sess.sessionID)
	writeMCPJSON(w, resp)
}

func writeMCPJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *acpMcpServer) dispatch(ctx context.Context, sess *acpMcpSession, method string, params map[string]any) (any, map[string]any) {
	switch method {
	case "initialize":
		protoVersion := "2025-03-26"
		if v, ok := params["protocolVersion"].(string); ok && strings.TrimSpace(v) != "" {
			protoVersion = strings.TrimSpace(v)
		}
		return map[string]any{
			"protocolVersion": protoVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "cathedral",
				"version": "0.2.0",
			},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		if sess.pluginAgent != nil {
			return map[string]any{"tools": sess.pluginAgent.tools}, nil
		}
		return map[string]any{
			"tools": s.listTools(sess),
		}, nil
	case "tools/call":
		name, _ := params["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, map[string]any{"code": -32602, "message": "tool name is required"}
		}
		rawArgs, _ := params["arguments"].(map[string]any)
		if sess.pluginAgent != nil {
			if s.daemon != nil && !s.daemon.mcpPluginEnabled() {
				return nil, map[string]any{"code": -32001, "message": "MCP disabled"}
			}
			return sess.pluginAgent.call(name, rawArgs)
		}
		if s.daemon == nil || sess == nil {
			return s.callTool(ctx, sess, name, rawArgs), nil
		}
		turn := s.daemon.activeTurnForSession(sess.sessionID)
		if turn == nil {
			return s.callTool(ctx, sess, name, rawArgs), nil
		}
		args, _ := json.Marshal(rawArgs)
		if guard, blocked := turn.mcpLoop.before(name, string(args)); blocked {
			if guard.final {
				turn.cancel()
			}
			return map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": "Repeated call blocked. " + guard.steer("")}}}, nil
		}
		result := s.callTool(ctx, sess, name, rawArgs)
		if guard := turn.mcpLoop.after(name, string(args), "", result); guard.period > 0 {
			extra := map[string]any{"type": "text", "text": s.daemon.steerQueues.correct(chatQueue(sess.sessionID), guard, "")}
			switch content := result["content"].(type) {
			case []map[string]any:
				result["content"] = append(content, extra)
			case []any:
				result["content"] = append(content, extra)
			}
		}
		return result, nil
	default:
		return nil, map[string]any{"code": -32601, "message": "method not found: " + method}
	}
}

// acpMcpBuiltinsDisabled reports the opt-out for exposing Cathedral's
// builtin tools (the six Flick file/net tools plus shell) to ACP agents
// over MCP. Builtins are on by default: an ACP agent that cannot call
// read/write/edit/grep/glob/web_fetch/shell is nearly useless in the
// workspace, which is exactly the gap this server exists to close.
func acpMcpBuiltinsDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CATHEDRAL_ACP_MCP_NO_BUILTINS"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// mcpMaxResultChars caps a single MCP tool result the way projector's IDE
// bridge does (60k chars with an explicit marker), so one huge file or
// shell dump cannot blow up the agent's context or the NDJSON stream.
const mcpMaxResultChars = 60000

func truncateMCPResult(text string) string {
	if len(text) <= mcpMaxResultChars {
		return text
	}
	cut := text[:mcpMaxResultChars]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + fmt.Sprintf("\n[truncated at %d chars]", mcpMaxResultChars)
}

// acpMcpBuiltinSchemas returns the MCP tool catalog for Cathedral's builtin
// tools from CoreToolsPlugin.tools_list_json and SkillsPlugin.tools_list_json.
func acpMcpBuiltinSchemas() []mcpToolSchema {
	tools := callToolSchemasFlick("core")
	tools = append(tools, callToolSchemasFlick("skills")...)
	return tools
}

// acpMcpSubagentSchemas returns the subagent MCP tool catalog from
// SubagentsPlugin.tools_list_json.
func acpMcpSubagentSchemas() []mcpToolSchema {
	return callToolSchemasFlick("subagent")
}

func (s *acpMcpServer) listTools(sess *acpMcpSession) []mcpToolSchema {
	// The `cathedral-mcp` built-in owns this bridge: while disabled it
	// lists no tools over MCP either (sessions issued before the toggle
	// stay valid tokens but discover and call nothing).
	if s.daemon != nil && !s.daemon.mcpPluginEnabled() {
		return []mcpToolSchema{}
	}
	tools := acpMcpSubagentSchemas()

	if !acpMcpBuiltinsDisabled() {
		tools = append(tools, acpMcpBuiltinSchemas()...)
	}
	// `use_skill` belongs to the `cathedral-skills` built-in plugin: a
	// disabled plugin offers no skill tool over MCP either.
	if s.daemon != nil && !s.daemon.skillsPluginEnabled() {
		filtered := tools[:0]
		for _, tool := range tools {
			if tool.Name != "use_skill" {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}
	// The seven file/shell/web tools belong to the `cathedral-core-tools`
	// built-in plugin: a disabled plugin offers none of them over MCP.
	if s.daemon != nil && !s.daemon.coreToolsPluginEnabled() {
		filtered := make([]mcpToolSchema, 0, len(tools))
		for _, tool := range tools {
			if !isCoreTool(tool.Name) {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}
	// The four `subagent_*` tools belong to the `cathedral-subagents`
	// built-in plugin: a disabled plugin offers none of them over MCP.
	if s.daemon != nil && !s.daemon.subagentsPluginEnabled() {
		filtered := make([]mcpToolSchema, 0, len(tools))
		for _, tool := range tools {
			if !isSubagentTool(tool.Name) {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}

	// Discover enabled project plugin tools from the daemon's plugin pool.
	// By default external plugin tools are deferred behind `tool_search` and
	// `tool_call` so large plugin catalogs do not bloat every turn's schema
	// budget; set CATHEDRAL_DEFERRED_MCP_TOOLS=0 to list all eagerly.
	if s.daemon != nil && s.daemon.plugins != nil && sess != nil && sess.projectID != "" {
		pluginTools, pluginMap := s.listPluginTools(sess.projectID)
		sess.mu.Lock()
		sess.pluginToolMap = pluginMap
		sess.deferredTools = pluginTools
		if sess.unlockedTools == nil {
			sess.unlockedTools = map[string]bool{}
		}
		unlockedCopy := make(map[string]bool, len(sess.unlockedTools))
		for k, v := range sess.unlockedTools {
			unlockedCopy[k] = v
		}
		sess.mu.Unlock()
		deferMode := strings.ToLower(strings.TrimSpace(os.Getenv("CATHEDRAL_DEFERRED_MCP_TOOLS")))
		deferActive := false
		if len(pluginTools) > 0 {
			switch deferMode {
			case "0", "false", "off", "no":
				deferActive = false
			case "1", "true", "on", "yes":
				deferActive = true
			default:
				deferActive = len(pluginTools) > 8
			}
		}
		if deferActive {
			tools = append(tools,
				mcpToolSchema{
					Name:        "tool_search",
					Description: "Search deferred external plugin and MCP tools by name or purpose. Returns matching tool schemas and unlocks them for this session; call matched tools via `tool_call` (or directly by name).",
					InputSchema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{"type": "string", "description": "Keywords or tool name to search for (empty lists available deferred tools)."},
						},
						"required": []string{"query"},
					},
				},
				mcpToolSchema{
					Name:        "tool_call",
					Description: "Invoke a deferred external plugin/MCP tool discovered via `tool_search` by name and JSON arguments object.",
					InputSchema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":      map[string]any{"type": "string", "description": "Exact tool name returned by `tool_search`."},
							"arguments": map[string]any{"type": "object", "description": "Arguments object matching the tool's inputSchema."},
						},
						"required": []string{"name"},
					},
				},
			)
			for _, pt := range pluginTools {
				if unlockedCopy[pt.Name] {
					tools = append(tools, pt)
				}
			}
		} else {
			tools = append(tools, pluginTools...)
		}
	}

	return tools
}

func (s *acpMcpServer) listPluginTools(projectID string) ([]mcpToolSchema, map[string]string) {
	pool := s.daemon.plugins
	pool.mu.Lock()
	pluginIDs := []string{}
	for _, cfg := range pool.configs {
		if cfg.ProjectID == projectID {
			pluginIDs = append(pluginIDs, cfg.PluginID)
		}
	}
	pool.mu.Unlock()

	var out []mcpToolSchema
	toolMap := map[string]string{}
	for _, pluginID := range pluginIDs {
		proc, err := pool.admit(projectID, pluginID)
		if err != nil || proc == nil {
			continue
		}
		raw, err := proc.call("tools/list", "{}", true)
		if err != nil || strings.TrimSpace(raw) == "" {
			continue
		}
		var parsed struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				Parameters  map[string]any `json:"parameters"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		}
		if json.Unmarshal([]byte(raw), &parsed) != nil {
			continue
		}
		for _, t := range parsed.Tools {
			name := strings.TrimSpace(t.Name)
			if name == "" || toolMap[name] != "" {
				continue
			}
			schema := t.InputSchema
			if schema == nil {
				schema = t.Parameters
			}
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			toolMap[name] = pluginID
			out = append(out, mcpToolSchema{
				Name:        name,
				Description: t.Description,
				InputSchema: schema,
			})
		}
	}
	return out, toolMap
}

func flattenMCPArgs(raw map[string]any) map[string]string {
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		switch tv := v.(type) {
		case string:
			out[k] = tv
		case nil:
			out[k] = ""
		default:
			if b, err := json.Marshal(tv); err == nil {
				out[k] = string(b)
			}
		}
	}
	return out
}

func (s *acpMcpServer) handleToolSearch(sess *acpMcpSession, rawArgs map[string]any) map[string]any {
	query, _ := rawArgs["query"].(string)

	sess.mu.RLock()
	candidates := append([]mcpToolSchema(nil), sess.deferredTools...)
	sess.mu.RUnlock()

	byName := make(map[string]mcpToolSchema, len(candidates))
	for _, t := range candidates {
		byName[t.Name] = t
	}
	matchedNames := callToolSearchNamesFlick(query, candidates)
	matched := make([]mcpToolSchema, 0, len(matchedNames))
	for _, name := range matchedNames {
		if t, ok := byName[name]; ok {
			matched = append(matched, t)
		}
	}

	const maxBytes = 8000
	used := 0
	outTools := make([]map[string]any, 0, len(matched))
	sess.mu.Lock()
	if sess.unlockedTools == nil {
		sess.unlockedTools = map[string]bool{}
	}
	for _, tool := range matched {
		sess.unlockedTools[tool.Name] = true
		entry := map[string]any{
			"name":        tool.Name,
			"description": tool.Description,
			"inputSchema": tool.InputSchema,
		}
		b, _ := json.Marshal(entry)
		if used+len(b) > maxBytes {
			compact := map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
			}
			cb, _ := json.Marshal(compact)
			if used+len(cb) > maxBytes {
				break
			}
			outTools = append(outTools, compact)
			used += len(cb)
			continue
		}
		outTools = append(outTools, entry)
		used += len(b)
	}
	sess.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{
		"tools":          outTools,
		"total_deferred": len(candidates),
	})
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(payload)}},
		"isError": false,
	}
}

func (s *acpMcpServer) callTool(ctx context.Context, sess *acpMcpSession, name string, rawArgs map[string]any) map[string]any {
	if s.daemon != nil && !s.daemon.mcpPluginEnabled() {
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": "cathedral-mcp is disabled"}},
			"isError": true,
		}
	}
	if name == "tool_search" && sess != nil {
		return s.handleToolSearch(sess, rawArgs)
	}
	if name == "tool_call" && sess != nil {
		targetName, _ := rawArgs["name"].(string)
		targetName = strings.TrimSpace(targetName)
		if targetName == "" {
			return map[string]any{
				"content": []map[string]any{{"type": "text", "text": "tool_call requires a non-empty `name`"}},
				"isError": true,
			}
		}
		var targetArgs map[string]any
		if m, ok := rawArgs["arguments"].(map[string]any); ok {
			targetArgs = m
		} else if rawStr, ok := rawArgs["arguments"].(string); ok && strings.TrimSpace(rawStr) != "" {
			_ = json.Unmarshal([]byte(rawStr), &targetArgs)
		}
		if targetArgs == nil {
			targetArgs = map[string]any{}
		}
		name = targetName
		rawArgs = targetArgs
	}
	if sess != nil && s.daemon != nil && s.daemon.plugins != nil {
		sess.mu.RLock()
		pluginID := sess.pluginToolMap[name]
		sess.mu.RUnlock()
		if pluginID != "" {
			proc, err := s.daemon.plugins.admit(sess.projectID, pluginID)
			if err != nil {
				return map[string]any{
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
					"isError": true,
				}
			}
			if rawArgs == nil {
				rawArgs = map[string]any{}
			}
			paramsBytes, _ := json.Marshal(map[string]any{
				"name":       name,
				"arguments":  rawArgs,
				"session_id": sess.sessionID,
			})
			res, err := proc.call("tools/call", string(paramsBytes), false)
			if err != nil {
				return map[string]any{
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
					"isError": true,
				}
			}
			return map[string]any{
				"content": []map[string]any{{"type": "text", "text": truncateMCPResult(res)}},
				"isError": false,
			}
		}
	}
	flat := flattenMCPArgs(rawArgs)
	callID := newID("mcp")
	out, err := s.daemon.executeToolWithCallID(ctx, sess.sessionID, callID, name, flat)
	if err != nil {
		text := strings.TrimSpace(out)
		if text == "" {
			text = err.Error()
		}
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": truncateMCPResult(text)}},
			"isError": true,
		}
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": truncateMCPResult(out)}},
		"isError": false,
	}
}

// acpMcpServerEntries builds the ACP `mcpServers` payload for a session,
// preferring Direct Streamable HTTP when advertised by the agent and falling
// back to the fast-path stdio bridge (`<self> mcp-bridge`).
func acpMcpServerEntries(s *agyACPSession, endpoint, token string) []any {
	if endpoint == "" || token == "" {
		return []any{}
	}
	if s != nil && s.mcpHTTP {
		return []any{
			map[string]any{
				"type": "http",
				"name": "cathedral",
				"url":  endpoint,
				"headers": []map[string]any{
					{"name": "Authorization", "value": "Bearer " + token},
				},
			},
		}
	}
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return []any{}
	}
	return []any{
		map[string]any{
			"name":    "cathedral",
			"command": exePath,
			"args":    []string{"mcp-bridge"},
			"env": []map[string]any{
				{"name": "CATHEDRAL_MCP_ENDPOINT", "value": endpoint},
				{"name": "CATHEDRAL_MCP_TOKEN", "value": token},
			},
		},
	}
}

// runACPMcpStdioBridge proxies newline-delimited JSON-RPC from stdin to the
// daemon's loopback Streamable HTTP `/mcp` endpoint and writes responses back
// to stdout. `initialize` and `notifications/initialized` run sequentially
// behind a handshake barrier; all subsequent calls execute concurrently.
func runACPMcpStdioBridge(in io.Reader, out io.Writer, endpoint, token string) error {
	endpoint = strings.TrimSpace(endpoint)
	token = strings.TrimSpace(token)
	if endpoint == "" || token == "" {
		return errors.New("CATHEDRAL_MCP_ENDPOINT and CATHEDRAL_MCP_TOKEN are required")
	}
	client := &http.Client{Timeout: 0}
	var (
		outMu      sync.Mutex
		sessionMu  sync.RWMutex
		mcpSessID  string
		wg         sync.WaitGroup
		initDoneCh = make(chan struct{})
		initClosed bool
		initOnce   sync.Once
		finishInit = func() { initOnce.Do(func() { initClosed = true; close(initDoneCh) }) }
	)

	writeLine := func(data []byte) {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			return
		}
		outMu.Lock()
		defer outMu.Unlock()
		_, _ = out.Write(append(trimmed, '\n'))
	}

	// failResponse answers a request whose forward failed with a JSON-RPC
	// error instead of dropping it silently — a dropped response hangs the
	// agent forever. Notifications (no id) get no reply, per JSON-RPC.
	failResponse := func(line []byte, message string) {
		var probe struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(line, &probe) != nil || len(probe.ID) == 0 || string(probe.ID) == "null" {
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(probe.ID),
			"error":   map[string]any{"code": -32603, "message": message},
		})
		writeLine(payload)
	}

	forward := func(line []byte) {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
			failResponse(line, "cathedral mcp-bridge: "+err.Error())
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		sessionMu.RLock()
		sid := mcpSessID
		sessionMu.RUnlock()
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := client.Do(req)
		if err != nil {
			failResponse(line, "cathedral mcp-bridge: daemon unreachable: "+err.Error())
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusNoContent {
			snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			failResponse(line, fmt.Sprintf("cathedral mcp-bridge: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet))))
			return
		}
		if gotSID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); gotSID != "" {
			sessionMu.Lock()
			mcpSessID = gotSID
			sessionMu.Unlock()
		}
		if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
			return
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(ct, "text/event-stream") {
			reader := bufio.NewReader(resp.Body)
			for {
				raw, readErr := reader.ReadBytes('\n')
				if bytes.HasPrefix(raw, []byte("data:")) {
					writeLine(bytes.TrimPrefix(raw, []byte("data:")))
				}
				if readErr != nil {
					break
				}
			}
			return
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return
		}
		writeLine(body)
	}

	reader := bufio.NewReaderSize(in, 64*1024)
	for {
		raw, readErr := reader.ReadBytes('\n')
		line := bytes.TrimSpace(raw)
		if len(line) > 0 {
			var peek struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(line, &peek)
			if peek.Method == "initialize" || peek.Method == "notifications/initialized" {
				forward(line)
				if peek.Method == "initialize" {
					finishInit()
				}
			} else {
				if !initClosed {
					finishInit()
				}
				msgCopy := append([]byte(nil), line...)
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-initDoneCh
					forward(msgCopy)
				}()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			wg.Wait()
			return readErr
		}
	}
	wg.Wait()
	return nil
}

// ffiCloseACPMcp shuts down the loopback MCP server during daemon teardown.
func ffiCloseACPMcp(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).closeACPMcpServer()
	return flickrt.Unit
}

// ============================================================================
// Go-side builtin tool adapters for the MCP execution path.
//
// The tool rules live in Flick (`BuiltinTools.fl`, `ContextResolver.fl`,
// `Skills.fl`); the Go dispatcher only resolves the workspace, applies plugin
// gates/policy and delegates execution through DupsBridge.fl. ACP agents reach
// Cathedral tools over MCP, whose dispatch, loopback HTTP server, token auth,
// stdio bridge and plugin-pool RPC stay in Go.
// ============================================================================

func isBinaryBytes(b []byte) bool {
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if len(sample) == 0 {
		return false
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if !utf8.Valid(sample) {
		nonPrintable := 0
		for _, c := range sample {
			if c < 0x09 || (c > 0x0d && c < 0x20) {
				nonPrintable++
			}
		}
		return nonPrintable*10 > len(sample)
	}
	return false
}

func parsePositiveInt(raw string, fallback, maxVal int) int {
	return callParsePositiveIntFlick(raw, fallback, maxVal)
}

func parseBoolArg(raw string) bool {
	return callParseBoolArgFlick(raw)
}

func readFileWindow(absPath string, offset, limit int) (string, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("path is a directory; use glob to list files")
	}
	b, err := os.ReadFile(absPath)
	if err != nil {
		return "", err
	}
	if isBinaryBytes(b) {
		return "", fmt.Errorf("binary file (%d bytes), cannot read as text", len(b))
	}
	return callReadWindowTextDups(string(b), offset, limit), nil
}

func editFileSnippet(absPath, relPath, oldText, newText string, replaceAll bool) (string, error) {
	if oldText == "" {
		return "", errors.New("old text must not be empty")
	}
	if oldText == newText {
		return "", errors.New("old and new text are identical")
	}
	b, err := os.ReadFile(absPath)
	if err != nil {
		return "", err
	}
	if isBinaryBytes(b) {
		return "", fmt.Errorf("binary file (%d bytes), cannot edit as text", len(b))
	}
	outcome, err := callEditTextDups(string(b), oldText, newText, replaceAll)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(absPath, []byte(outcome.Updated), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("edited %s (%s)\n%s", relPath, outcome.Label, outcome.Snippet), nil
}

func editFileWithArgs(absPath, relPath string, args map[string]string) (string, error) {
	b, err := os.ReadFile(absPath)
	if err != nil {
		return "", err
	}
	if isBinaryBytes(b) {
		return "", fmt.Errorf("binary file (%d bytes), cannot edit as text", len(b))
	}
	outcome, err := callEditArgsDups(string(b), args)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(absPath, []byte(outcome.Updated), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("edited %s (%s)\n%s", relPath, outcome.Label, outcome.Snippet), nil
}

func normalizeToolArgs(tool string, raw map[string]string) (map[string]string, error) {
	return callNormalizeToolArgsFlick(tool, raw)
}

func (d *cathedralDaemon) grepWorkspace(_ context.Context, wsRoot string, args map[string]string) (string, error) {
	return callWorkspaceToolDups(wsRoot, "grep", args)
}

// runBuiltinToolGo executes one of the builtin tools against wsRoot via the
// Flick `BuiltinTools` rules. Returns handled=false for any other tool name so
// the caller keeps its existing dispatch (shell, subagent_*).
func (d *cathedralDaemon) runBuiltinToolGo(ctx context.Context, wsRoot, name string, args map[string]string) (out string, err error, handled bool) {
	return d.runBuiltinToolGoForSession(ctx, "", wsRoot, name, args)
}

func (d *cathedralDaemon) runBuiltinToolGoForSession(ctx context.Context, sessionID, wsRoot, name string, args map[string]string) (out string, err error, handled bool) {
	if isCoreTool(name) && !d.coreToolsPluginEnabled() {
		return "", fmt.Errorf("unknown tool: %s (cathedral-core-tools is disabled)", name), true
	}
	if isSubagentTool(name) && !d.subagentsPluginEnabled() {
		return "", fmt.Errorf("unknown tool: %s (cathedral-subagents is disabled)", name), true
	}
	// web_fetch was never arg-normalized (matching BuiltinTools.run_tool).
	if name != "web_fetch" {
		normArgs, normErr := normalizeToolArgs(name, args)
		if normErr != nil {
			if callIsBuiltinToolFlick(name) {
				return "", normErr, true
			}
			return "", nil, false
		}
		args = normArgs
	}

	switch name {
	case "use_skill":
		if !d.skillsPluginEnabled() {
			return "", fmt.Errorf("unknown tool: use_skill (cathedral-skills is disabled)"), true
		}
		out, err = loadSkillContent(wsRoot, args["name"])
		return out, err, true

	case "read", "write", "edit", "glob", "grep":
		out, err = callWorkspaceToolDupsIn(wsRoot, d.sessionSandboxDir(sessionID), name, args)
		return out, err, true

	case "web_fetch":
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, args["url"], nil)
		if rErr != nil {
			return "", rErr, true
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			return "", dErr, true
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 32768))
		return string(b), nil, true

	case "read_session":
		out, err = d.readSessionToolGo(args)
		return out, err, true
	}

	return "", nil, false
}

func (d *cathedralDaemon) accessibleWorkspaceGo(workspace string) bool {
	target := strings.TrimSpace(workspace)
	if target == "" {
		return true
	}
	cleanTarget := filepath.Clean(target)
	if d.workspaceDir != "" && filepath.Clean(strings.TrimSpace(d.workspaceDir)) == cleanTarget {
		return true
	}
	if d.store == nil || d.store.db == nil {
		return false
	}
	rows, err := d.store.reader().Query("SELECT root_path FROM projects")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err == nil && filepath.Clean(strings.TrimSpace(root)) == cleanTarget {
			if info, statErr := os.Stat(root); statErr == nil && info.IsDir() {
				return true
			}
		}
	}
	return false
}

type sessionPageEntry struct {
	Author  string `json:"author"`
	Content string `json:"content"`
}

func (d *cathedralDaemon) readSessionToolGo(args map[string]string) (string, error) {
	target := strings.TrimSpace(args["session_id"])
	if target == "" {
		return "", fmt.Errorf("session_id is required")
	}
	if d.store == nil || d.store.db == nil {
		return "", fmt.Errorf("session not found: %s", target)
	}
	sess, err := d.store.getSession(target)
	if err != nil || sess == nil || !d.accessibleWorkspaceGo(sess.Workspace) {
		return "", fmt.Errorf("session not found: %s", target)
	}
	branch := d.activeBranchMessages(target, sess.ActiveHeadID)
	entries := make([]sessionPageEntry, 0, len(branch))
	for _, m := range branch {
		if m.Author == "user" || m.Author == "assistant" {
			entries = append(entries, sessionPageEntry{Author: m.Author, Content: m.Content})
		}
	}
	compactions, _ := d.store.listCompactions(target)
	summary := ""
	if len(compactions) > 0 {
		summary = strings.TrimSpace(compactions[len(compactions)-1].Summary)
	}
	return callFormatSessionPageDups(
		sess.Title,
		target,
		sess.Workspace,
		summary,
		entries,
		args,
	), nil
}
