package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Regression coverage for ACP agents calling Cathedral builtin tools over
// MCP: before acp_mcp_builtins.go these calls fell through executeToolRaw
// and returned empty output with status "ok" without touching the disk.
func TestACPMcpBuiltinToolsExecute(t *testing.T) {
	wsDir := t.TempDir()
	store := newCheckpointTestStore(t)
	for _, ddl := range []string{
		"CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )",
		"CREATE TABLE IF NOT EXISTS tool_logs ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL, tool_name TEXT NOT NULL, effect_kind TEXT NOT NULL, detail TEXT NOT NULL, output TEXT NOT NULL, status TEXT NOT NULL, created_at TEXT NOT NULL )",
	} {
		if _, err := store.db.Exec(ddl); err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	if err := store.setSetting("policy_profile", `{"fs_read":"allow","fs_write":"allow","shell":"allow","net":"allow","mcp":"allow","subagent":"allow","use_bwrap":false}`); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if _, err := store.db.Exec(
		"INSERT INTO sessions(id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at) VALUES(?,?,?,?,?,?,?,?)",
		"ses_mcp", wsDir, "t", "fake", "fake-default", "{}", "", "2026-01-01T00:00:00Z",
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	d := &cathedralDaemon{
		store:        store,
		hub:          newWSHub(),
		workspaceDir: wsDir,
		acpSessions:  map[string]*agyACPSession{},
		approvals:    map[string]*pendingApproval{},
	}
	srv, err := d.ensureACPMcpServer()
	if err != nil {
		t.Fatalf("ensureACPMcpServer: %v", err)
	}
	defer d.closeACPMcpServer()
	endpoint, token, revoke, err := srv.issueSession("ses_mcp", wsDir)
	if err != nil {
		t.Fatalf("issueSession: %v", err)
	}
	defer revoke()

	call := func(id int, method string, params map[string]any) map[string]any {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": method, "params": params,
		})
		req, _ := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		defer resp.Body.Close()
		var decoded map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
			t.Fatalf("%s decode: %v", method, err)
		}
		return decoded
	}
	toolText := func(resp map[string]any) (string, bool) {
		result, _ := resp["result"].(map[string]any)
		content, _ := result["content"].([]any)
		if len(content) == 0 {
			return "", true
		}
		first, _ := content[0].(map[string]any)
		text, _ := first["text"].(string)
		isErr, _ := result["isError"].(bool)
		return text, isErr
	}
	callTool := func(id int, name string, args map[string]any) (string, bool) {
		t.Helper()
		return toolText(call(id, "tools/call", map[string]any{"name": name, "arguments": args}))
	}

	// Catalog advertises the builtins by default.
	listResp := call(1, "tools/list", map[string]any{})
	result, _ := listResp["result"].(map[string]any)
	toolsArr, _ := result["tools"].([]any)
	names := map[string]bool{}
	for _, entry := range toolsArr {
		if m, ok := entry.(map[string]any); ok {
			if n, _ := m["name"].(string); n != "" {
				names[n] = true
			}
		}
	}
	for _, want := range []string{"read", "write", "edit", "glob", "grep", "web_fetch", "shell", "use_skill", "subagent_spawn"} {
		if !names[want] {
			t.Fatalf("tools/list missing %q (have %v)", want, names)
		}
	}

	// write -> read -> edit -> grep -> glob round-trip on a real file.
	text, isErr := callTool(2, "write", map[string]any{"path": "hello.txt", "content": "alpha\nbeta\n"})
	if isErr || !strings.Contains(text, "created hello.txt (2 lines, 11 bytes)") {
		t.Fatalf("write: text=%q isError=%v", text, isErr)
	}
	text, isErr = callTool(3, "read", map[string]any{"path": "hello.txt"})
	if isErr || text != "1: alpha\n2: beta" {
		t.Fatalf("read: text=%q isError=%v", text, isErr)
	}
	text, isErr = callTool(4, "edit", map[string]any{"path": "hello.txt", "old": "beta", "new": "gamma"})
	if isErr || !strings.Contains(text, "edited hello.txt (1 replacement at line 2)") {
		t.Fatalf("edit: text=%q isError=%v", text, isErr)
	}
	text, isErr = callTool(5, "grep", map[string]any{"query": "gamma"})
	if isErr || text != "hello.txt:2:gamma" {
		t.Fatalf("grep: text=%q isError=%v", text, isErr)
	}
	text, isErr = callTool(6, "glob", map[string]any{"pattern": "**/*.txt"})
	if isErr || !strings.Contains(text, "hello.txt") {
		t.Fatalf("glob: text=%q isError=%v", text, isErr)
	}

	// Aliases fold like the Flick path (file_path -> path).
	text, isErr = callTool(7, "read", map[string]any{"file_path": "hello.txt", "limit": 1})
	if isErr || text != "1: alpha\n[showing lines 1-1 of 2; pass offset=2 to read more]" {
		t.Fatalf("read alias: text=%q isError=%v", text, isErr)
	}

	// Workspace escape is refused.
	text, isErr = callTool(8, "read", map[string]any{"path": "../escape.txt"})
	if !isErr || !strings.Contains(text, "escapes workspace") {
		t.Fatalf("escape read: text=%q isError=%v", text, isErr)
	}

	// Missing required parameter is an error, mirroring normalizeToolArgs.
	text, isErr = callTool(9, "edit", map[string]any{"path": "hello.txt", "old": "alpha"})
	if !isErr || !strings.Contains(text, `missing required parameter "new"`) {
		t.Fatalf("edit missing new: text=%q isError=%v", text, isErr)
	}

	// Unknown tool: error, never empty ok (the original bug).
	text, isErr = callTool(10, "nope_tool", map[string]any{})
	if !isErr || !strings.Contains(text, "unknown tool") {
		t.Fatalf("unknown tool: text=%q isError=%v", text, isErr)
	}

	// web_fetch to a dead loopback port errors instead of returning empty ok.
	_, isErr = callTool(11, "web_fetch", map[string]any{"url": "http://127.0.0.1:1/nope"})
	if !isErr {
		t.Fatalf("web_fetch dead port: expected isError, got ok")
	}
}
