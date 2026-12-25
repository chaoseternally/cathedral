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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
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
		return s.callTool(ctx, sess, name, rawArgs), nil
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

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

// acpMcpBuiltinSchemas is the MCP tool catalog for Cathedral's builtin
// tools: the six Flick file/net tools plus shell. Names and parameters
// mirror BuiltinTools.fl specs (aliases accepted server-side too).
func acpMcpBuiltinSchemas() []mcpToolSchema {
	obj := func(props map[string]any, required ...string) map[string]any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	return []mcpToolSchema{
		{
			Name:        "read",
			Description: "Read a workspace text file with line numbers. Large files are windowed (32 KiB); pass offset to continue.",
			InputSchema: obj(map[string]any{
				"path":   strProp("File path, relative to the workspace or absolute inside it."),
				"offset": intProp("First line to show, 1-based (default 1)."),
				"limit":  intProp("Maximum lines to return (default 400, max 2000)."),
			}, "path"),
		},
		{
			Name:        "write",
			Description: "Create or overwrite a workspace text file (parent directories are created).",
			InputSchema: obj(map[string]any{
				"path":    strProp("File path, relative to the workspace or absolute inside it."),
				"content": strProp("Full file content."),
			}, "path", "content"),
		},
		{
			Name:        "edit",
			Description: "Replace an exact text occurrence in a workspace file. Fails when the text is missing or matches multiple times without replace_all.",
			InputSchema: obj(map[string]any{
				"path":        strProp("File path, relative to the workspace or absolute inside it."),
				"old":         strProp("Exact text to replace."),
				"new":         strProp("Replacement text."),
				"replace_all": boolProp("Replace every occurrence instead of requiring a unique match."),
			}, "path", "old", "new"),
		},
		{
			Name:        "glob",
			Description: "List workspace files matching a glob pattern (up to 200, skipped dirs excluded).",
			InputSchema: obj(map[string]any{
				"pattern": strProp("Glob pattern, e.g. \"**/*.go\"."),
			}, "pattern"),
		},
		{
			Name:        "grep",
			Description: "Search workspace text files line by line; hits are \"path:line:text\" (max 200 by default).",
			InputSchema: obj(map[string]any{
				"query":       strProp("Text or regular expression to find."),
				"regex":       boolProp("Treat query as a regular expression."),
				"ignore_case": boolProp("Case-insensitive matching."),
				"glob":        strProp("Limit search to files matching this glob pattern."),
				"path":        strProp("Subdirectory or file to search in instead of the whole workspace."),
				"max_results": intProp("Maximum hits to return (default 200, max 2000)."),
			}, "query"),
		},
		{
			Name:        "web_fetch",
			Description: "Fetch a URL and return its body as text (capped at 32 KiB).",
			InputSchema: obj(map[string]any{
				"url": strProp("http(s) URL to fetch."),
			}, "url"),
		},
		{
			Name:        "read_session",
			Description: "Read paginated user/assistant messages and optional compaction summary from another accessible Cathedral chat session on demand.",
			InputSchema: obj(map[string]any{
				"session_id":      strProp("ID of the referenced Cathedral session."),
				"offset":          intProp("0-based message index from start, or negative from end. Omit to read the latest messages."),
				"limit":           intProp("Maximum number of messages to return (default 10, max 50)."),
				"include_summary": boolProp("Include compaction summary if present (default true)."),
			}, "session_id"),
		},
		{
			Name:        "shell",
			Description: "Run a shell command in the workspace (guarded by Cathedral policy/approval and bwrap sandbox).",
			InputSchema: obj(map[string]any{
				"command": strProp("Bash command to execute."),
				"timeout": intProp("Seconds before the command is killed (default 300; 0 disables)."),
			}, "command"),
		},
		{
			Name:        "use_skill",
			Description: "Load the full SKILL.md instructions of one available skill by name. The prompt carries only the skill catalog (names and descriptions); call this to read a skill's complete instructions on demand.",
			InputSchema: obj(map[string]any{
				"name": strProp("Name of the skill from the available skills catalog."),
			}, "name"),
		},
	}
}

func acpMcpSubagentSchemas() []mcpToolSchema {
	return []mcpToolSchema{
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
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))

	sess.mu.RLock()
	candidates := append([]mcpToolSchema(nil), sess.deferredTools...)
	sess.mu.RUnlock()

	type scoredTool struct {
		score int
		tool  mcpToolSchema
	}
	var matched []scoredTool
	if len(terms) == 0 {
		for _, t := range candidates {
			matched = append(matched, scoredTool{score: 1, tool: t})
		}
	} else {
		for _, t := range candidates {
			nameLow := strings.ToLower(t.Name)
			descLow := strings.ToLower(t.Description)
			sc := 0
			for _, term := range terms {
				switch {
				case term == nameLow:
					sc += 100
				case strings.Contains(nameLow, term):
					sc += 3
				case strings.Contains(descLow, term):
					sc += 1
				}
			}
			if sc > 0 {
				matched = append(matched, scoredTool{score: sc, tool: t})
			}
		}
		sort.Slice(matched, func(i, j int) bool {
			if matched[i].score != matched[j].score {
				return matched[i].score > matched[j].score
			}
			return matched[i].tool.Name < matched[j].tool.Name
		})
	}
	if len(matched) > 10 {
		matched = matched[:10]
	}

	const maxBytes = 8000
	used := 0
	outTools := make([]map[string]any, 0, len(matched))
	sess.mu.Lock()
	if sess.unlockedTools == nil {
		sess.unlockedTools = map[string]bool{}
	}
	for _, m := range matched {
		sess.unlockedTools[m.tool.Name] = true
		entry := map[string]any{
			"name":        m.tool.Name,
			"description": m.tool.Description,
			"inputSchema": m.tool.InputSchema,
		}
		b, _ := json.Marshal(entry)
		if used+len(b) > maxBytes {
			compact := map[string]any{
				"name":        m.tool.Name,
				"description": m.tool.Description,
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
// Go implementations of the six builtin tools for the MCP execution path.
//
// The native LLM loop executes read/write/edit/glob/grep/web_fetch in Flick
// (BuiltinTools.fl). ACP agents, however, reach Cathedral tools over MCP,
// whose dispatch lives in Go (acp_mcp.go) and previously fell through
// executeToolRaw's switch for these names, returning empty output with an
// "ok" status. The implementations below mirror BuiltinTools.fl exactly
// (argument specs/normalization, workspace confinement via
// resolveSafePathIn, read windowing, binary refusal, edit snippet format,
// glob/grep skip dirs and limits, web_fetch 32 KiB cap) so both paths are
// indistinguishable to the agent. Policy enforcement, the tool journal row
// and the tool_started/tool_finished broadcasts stay in executeToolWithCallID
// / executeToolRaw, shared by every caller.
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
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return fallback
	}
	if maxVal > 0 && n > maxVal {
		return maxVal
	}
	return n
}

func parseBoolArg(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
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
	if len(b) == 0 {
		return "[empty file]", nil
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	total := len(lines)
	if offset > total {
		return fmt.Sprintf("[offset %d exceeds file length (%d lines)]", offset, total), nil
	}
	startIdx := offset - 1
	endIdx := startIdx + limit
	if endIdx > total {
		endIdx = total
	}
	const maxBytes = 32768
	var buf strings.Builder
	actualEnd := startIdx
	truncatedByBytes := false
	for i := startIdx; i < endIdx; i++ {
		line := fmt.Sprintf("%d: %s\n", i+1, lines[i])
		if buf.Len()+len(line) > maxBytes && actualEnd > startIdx {
			truncatedByBytes = true
			break
		}
		buf.WriteString(line)
		actualEnd = i + 1
	}
	if actualEnd < total || offset > 1 || truncatedByBytes {
		if actualEnd < total {
			fmt.Fprintf(&buf, "[showing lines %d-%d of %d; pass offset=%d to read more]", offset, actualEnd, total, actualEnd+1)
		} else {
			fmt.Fprintf(&buf, "[showing lines %d-%d of %d]", offset, actualEnd, total)
		}
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func formatEditSnippet(oldText, newText string) string {
	var buf strings.Builder
	const maxPreviewLines = 12
	writeBlock := func(prefix, text string) {
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		for i, line := range lines {
			if i >= maxPreviewLines {
				fmt.Fprintf(&buf, "%s... (%d more lines)\n", prefix, len(lines)-i)
				break
			}
			fmt.Fprintf(&buf, "%s %s\n", prefix, line)
		}
	}
	writeBlock("-", oldText)
	writeBlock("+", newText)
	return strings.TrimRight(buf.String(), "\n")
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
	orig := string(b)
	count := strings.Count(orig, oldText)
	if count == 0 {
		return "", errors.New("target text not found in file")
	}
	if count > 1 && !replaceAll {
		return "", fmt.Errorf("target text matched %d times; provide more surrounding context or pass replace_all=true", count)
	}
	firstPos := strings.Index(orig, oldText)
	lineNum := 1 + strings.Count(orig[:firstPos], "\n")
	var updated string
	if replaceAll {
		updated = strings.ReplaceAll(orig, oldText, newText)
	} else {
		updated = strings.Replace(orig, oldText, newText, 1)
	}
	if err := os.WriteFile(absPath, []byte(updated), 0o644); err != nil {
		return "", err
	}
	label := fmt.Sprintf("1 replacement at line %d", lineNum)
	if replaceAll && count > 1 {
		label = fmt.Sprintf("%d replacements (first at line %d)", count, lineNum)
	}
	return fmt.Sprintf("edited %s (%s)\n%s", relPath, label, formatEditSnippet(oldText, newText)), nil
}

func buildLineMatcher(query string, useRegex, ignoreCase bool) (func(string) bool, error) {
	if useRegex {
		expr := query
		if ignoreCase {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %w", err)
		}
		return re.MatchString, nil
	}
	if ignoreCase {
		needle := strings.ToLower(query)
		return func(line string) bool { return strings.Contains(strings.ToLower(line), needle) }, nil
	}
	return func(line string) bool { return strings.Contains(line, query) }, nil
}

func skipGrepDir(name string) bool {
	switch name {
	case ".git", "node_modules", ".flick", "dist", "build", "target", ".venv", "__pycache__":
		return true
	}
	return false
}

func (d *cathedralDaemon) grepWorkspace(ctx context.Context, wsRoot string, args map[string]string) (string, error) {
	query := args["query"]
	if query == "" {
		return "", errors.New("query is required")
	}
	useRegex := parseBoolArg(args["regex"])
	ignoreCase := parseBoolArg(args["ignore_case"])
	matcher, mErr := buildLineMatcher(query, useRegex, ignoreCase)
	if mErr != nil {
		return "", mErr
	}
	globPat := firstNonEmpty(args["glob"], "**/*")
	maxHits := parsePositiveInt(args["max_results"], 200, 2000)

	root := wsRoot
	if p := strings.TrimSpace(args["path"]); p != "" {
		rp, pErr := resolveSafePathIn(wsRoot, p)
		if pErr != nil {
			return "", pErr
		}
		root = rp
	}

	hits := make([]string, 0, 64)
	stopped := false
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, wErr error) error {
		if stopped {
			return filepath.SkipAll
		}
		if ctx != nil {
			select {
			case <-ctx.Done():
				stopped = true
				return filepath.SkipAll
			default:
			}
		}
		if wErr != nil {
			return nil
		}
		if entry.IsDir() {
			if skipGrepDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(wsRoot, path)
		if rErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		if ok, _ := doublestar.PathMatch(globPat, rel); !ok {
			return nil
		}
		return grepTextFile(path, rel, matcher, maxHits, &hits, &stopped)
	})
	return strings.Join(hits, "\n"), nil
}

// grepTextFile streams one file line-by-line; returning filepath.SkipAll when
// the hit budget is exhausted stops the whole walk early.
func grepTextFile(path, rel string, matcher func(string) bool, maxHits int, hits *[]string, stopped *bool) error {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 8192)
	n, _ := f.Read(head)
	if n > 0 && isBinaryBytes(head[:n]) {
		return nil
	}
	if _, sErr := f.Seek(0, io.SeekStart); sErr != nil {
		return nil
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if !matcher(line) {
			continue
		}
		*hits = append(*hits, fmt.Sprintf("%s:%d:%s", rel, lineNo, strings.TrimSpace(line)))
		if len(*hits) >= maxHits {
			*stopped = true
			return filepath.SkipAll
		}
	}
	return nil
}

type toolArgSpec struct {
	required []string
	optional []string
	aliases  map[string]string
}

var builtInToolSpecs = map[string]toolArgSpec{
	"read": {
		required: []string{"path"},
		optional: []string{"offset", "limit"},
		aliases: map[string]string{
			"file_path": "path",
			"filePath":  "path",
		},
	},
	"write": {
		required: []string{"path", "content"},
		aliases: map[string]string{
			"file_path": "path",
			"filePath":  "path",
		},
	},
	"edit": {
		required: []string{"path", "old", "new"},
		optional: []string{"replace_all"},
		aliases: map[string]string{
			"file_path":  "path",
			"filePath":   "path",
			"old_string": "old",
			"oldString":  "old",
			"new_string": "new",
			"newString":  "new",
			"replaceAll": "replace_all",
		},
	},
	"glob": {
		required: []string{"pattern"},
		aliases: map[string]string{
			"file_path": "path",
			"filePath":  "path",
		},
	},
	"grep": {
		required: []string{"query"},
		optional: []string{"regex", "ignore_case", "glob", "path", "max_results"},
		aliases: map[string]string{
			"pattern":   "query",
			"file_path": "path",
			"filePath":  "path",
		},
	},
	"use_skill": {
		required: []string{"name"},
		aliases: map[string]string{
			"skill": "name",
		},
	},
	"read_session": {
		required: []string{"session_id"},
		optional: []string{"offset", "limit", "include_summary"},
		aliases: map[string]string{
			"id":        "session_id",
			"sessionId": "session_id",
		},
	},
}

func formatExpectedParams(spec toolArgSpec) string {
	if len(spec.optional) == 0 {
		return fmt.Sprintf("expected: %s", strings.Join(spec.required, ", "))
	}
	return fmt.Sprintf("expected: %s, optional: %s", strings.Join(spec.required, ", "), strings.Join(spec.optional, ", "))
}

func normalizeToolArgs(tool string, raw map[string]string) (map[string]string, error) {
	spec, ok := builtInToolSpecs[tool]
	if !ok {
		return raw, nil
	}
	norm := make(map[string]string, len(raw))
	for k, v := range raw {
		norm[k] = v
	}
	for alias, canonical := range spec.aliases {
		val, hasAlias := norm[alias]
		if !hasAlias {
			continue
		}
		if cur, hasCanonical := norm[canonical]; !hasCanonical || cur == "" {
			norm[canonical] = val
		}
		delete(norm, alias)
	}

	allowed := make(map[string]bool, len(spec.required)+len(spec.optional))
	for _, k := range spec.required {
		allowed[k] = true
	}
	for _, k := range spec.optional {
		allowed[k] = true
	}
	for k := range norm {
		if !allowed[k] {
			return nil, fmt.Errorf("unknown parameter %q for tool %q (%s)", k, tool, formatExpectedParams(spec))
		}
	}
	for _, k := range spec.required {
		val, exists := norm[k]
		if !exists || (k != "new" && k != "content" && strings.TrimSpace(val) == "") || (k == "old" && val == "") {
			return nil, fmt.Errorf("missing required parameter %q (%s)", k, formatExpectedParams(spec))
		}
	}
	return norm, nil
}

// runBuiltinToolGo executes one of the six builtin tools (plus `use_skill`,
// which loads a skill's full SKILL.md from the discovery roots) against
// wsRoot. Returns handled=false for any other tool name so the caller keeps
// its existing dispatch (shell, subagent_*).
func (d *cathedralDaemon) runBuiltinToolGo(ctx context.Context, wsRoot, name string, args map[string]string) (out string, err error, handled bool) {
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
			if _, isBuiltin := builtInToolSpecs[name]; isBuiltin {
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

	case "read":
		p, pErr := resolveSafePathIn(wsRoot, args["path"])
		if pErr != nil {
			return "", pErr, true
		}
		offset := parsePositiveInt(args["offset"], 1, 0)
		limit := parsePositiveInt(args["limit"], 400, 2000)
		out, err = readFileWindow(p, offset, limit)
		return out, err, true

	case "write":
		p, pErr := resolveSafePathIn(wsRoot, args["path"])
		if pErr != nil {
			return "", pErr, true
		}
		_, statErr := os.Stat(p)
		existed := statErr == nil
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		content := args["content"]
		if wErr := os.WriteFile(p, []byte(content), 0o644); wErr != nil {
			return "", wErr, true
		}
		verb := "created"
		if existed {
			verb = "overwrote"
		}
		lineCount := 0
		if len(content) > 0 {
			lineCount = strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1
		}
		return fmt.Sprintf("%s %s (%d lines, %d bytes)", verb, args["path"], lineCount, len(content)), nil, true

	case "edit":
		p, pErr := resolveSafePathIn(wsRoot, args["path"])
		if pErr != nil {
			return "", pErr, true
		}
		out, err = editFileSnippet(p, args["path"], args["old"], args["new"], parseBoolArg(args["replace_all"]))
		return out, err, true

	case "glob":
		pat := args["pattern"]
		matches := []string{}
		_ = filepath.WalkDir(wsRoot, func(path string, entry os.DirEntry, wErr error) error {
			if wErr != nil {
				return nil
			}
			n := entry.Name()
			if entry.IsDir() && (n == ".git" || n == "node_modules" || n == ".flick" || n == "dist") {
				return filepath.SkipDir
			}
			if !entry.IsDir() {
				rel, _ := filepath.Rel(wsRoot, path)
				if ok, _ := doublestar.PathMatch(pat, filepath.ToSlash(rel)); ok {
					matches = append(matches, rel)
					if len(matches) >= 200 {
						return filepath.SkipAll
					}
				}
			}
			return nil
		})
		return strings.Join(matches, "\n"), nil, true

	case "grep":
		out, err = d.grepWorkspace(ctx, wsRoot, args)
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

func truncateRunesWithMarker(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + fmt.Sprintf("\n…[сокращено: %d символов, показано %d]", len(r), maxRunes)
}

func (d *cathedralDaemon) readSessionToolGo(args map[string]string) (string, error) {
	target := strings.TrimSpace(args["session_id"])
	if target == "" {
		return "", fmt.Errorf("session_id is required")
	}
	if d.store == nil {
		return "", fmt.Errorf("session not found: %s", target)
	}
	sess, err := d.store.getSession(target)
	if err != nil || sess == nil || !d.accessibleWorkspaceGo(sess.Workspace) {
		return "", fmt.Errorf("session not found: %s", target)
	}
	branch := d.activeBranchMessages(target, sess.ActiveHeadID)
	type convEntry struct {
		author  string
		content string
	}
	entries := make([]convEntry, 0, len(branch))
	for _, m := range branch {
		if m.Author == "user" || m.Author == "assistant" {
			entries = append(entries, convEntry{author: m.Author, content: m.Content})
		}
	}
	compactions, _ := d.store.listCompactions(target)
	summary := ""
	if len(compactions) > 0 {
		summary = strings.TrimSpace(compactions[len(compactions)-1].Summary)
	}

	limit := 10
	if raw := strings.TrimSpace(args["limit"]); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			if v > 50 {
				v = 50
			}
			limit = v
		}
	}
	total := len(entries)
	start := total - limit
	if start < 0 {
		start = 0
	}
	if raw := strings.TrimSpace(args["offset"]); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			if v < 0 {
				start = total + v
				if start < 0 {
					start = 0
				}
			} else if v > total {
				start = total
			} else {
				start = v
			}
		}
	}
	end := start + limit
	if end > total {
		end = total
	}
	includeSummary := true
	switch strings.ToLower(strings.TrimSpace(args["include_summary"])) {
	case "false", "0", "no", "off":
		includeSummary = false
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Session %q (id: %s, workspace: %s, messages: %d, showing: %d..%d)",
		sess.Title, target, sess.Workspace, total, start, end)
	if includeSummary && summary != "" {
		b.WriteString("\n\n<compaction_summary>\n")
		b.WriteString(truncateRunesWithMarker(summary, 8000))
		b.WriteString("\n</compaction_summary>")
	}
	if start < end {
		for i := start; i < end; i++ {
			fmt.Fprintf(&b, "\n\n[%d] %s:\n%s", i, entries[i].author, truncateRunesWithMarker(entries[i].content, 8000))
		}
	} else if !includeSummary || summary == "" {
		b.WriteString("\n(no messages)")
	}
	return truncateRunesWithMarker(b.String(), 32000), nil
}
