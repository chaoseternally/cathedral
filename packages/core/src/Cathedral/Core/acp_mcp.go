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
	"strings"
	"sync"
	"time"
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
	sessionID     string
	projectID     string
	workspaceDir  string
	tokenHash     [32]byte
	mu            sync.RWMutex
	pluginToolMap map[string]string // toolName -> pluginID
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
		return s.callTool(ctx, sess, name, rawArgs), nil
	default:
		return nil, map[string]any{"code": -32601, "message": "method not found: " + method}
	}
}

func acpMcpIncludeBuiltins() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CATHEDRAL_ACP_MCP_INCLUDE_BUILTINS"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *acpMcpServer) listTools(sess *acpMcpSession) []mcpToolSchema {
	tools := []mcpToolSchema{
		{
			Name:        "subagent_spawn",
			Description: "Start a background Cathedral subagent with an existing role. Returns immediately; use subagent_wait to collect its result.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"role":   map[string]any{"type": "string", "description": "Existing Cathedral role id or name."},
					"prompt": map[string]any{"type": "string", "description": "Self-contained assignment and facts for the subagent."},
				},
				"required": []string{"role", "prompt"},
			},
		},
		{
			Name:        "subagent_wait",
			Description: "Wait for Cathedral subagent tasks in this chat and return their status and last message.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_ids": map[string]any{"type": "string", "description": "Comma-separated task ids; empty waits for all."},
				},
			},
		},
		{
			Name:        "subagent_cancel",
			Description: "Cancel a running Cathedral subagent task.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task id to stop."},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "subagent_status",
			Description: "List recent Cathedral subagent tasks of this chat with status and results.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_ids": map[string]any{"type": "string", "description": "Comma-separated task ids; empty lists all."},
				},
			},
		},
	}

	if acpMcpIncludeBuiltins() {
		tools = append(tools, mcpToolSchema{
			Name:        "shell",
			Description: "Run a shell command in the workspace (guarded by Cathedral policy/approval and bwrap sandbox).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{"type": "string", "description": "Bash command to execute."},
					"timeout": map[string]any{"type": "integer", "description": "Seconds before the command is killed (default 300; 0 disables)."},
				},
				"required": []string{"command"},
			},
		})
	}

	// Discover enabled project plugin tools from the daemon's plugin pool.
	if s.daemon != nil && s.daemon.plugins != nil && sess != nil && sess.projectID != "" {
		pluginTools, pluginMap := s.listPluginTools(sess.projectID)
		sess.mu.Lock()
		sess.pluginToolMap = pluginMap
		sess.mu.Unlock()
		tools = append(tools, pluginTools...)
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

func (s *acpMcpServer) callTool(ctx context.Context, sess *acpMcpSession, name string, rawArgs map[string]any) map[string]any {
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
				"content": []map[string]any{{"type": "text", "text": res}},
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
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": true,
		}
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": out}},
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
		outMu       sync.Mutex
		sessionMu   sync.RWMutex
		mcpSessID   string
		wg          sync.WaitGroup
		initDoneCh  = make(chan struct{})
		initClosed  bool
		initOnce    sync.Once
		finishInit  = func() { initOnce.Do(func() { initClosed = true; close(initDoneCh) }) }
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

	forward := func(line []byte) {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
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
			return
		}
		defer resp.Body.Close()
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
