package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestACPMcpServerAuthAndTools(t *testing.T) {
	d := &cathedralDaemon{
		hub:         newWSHub(),
		acpSessions: map[string]*agyACPSession{},
	}
	srv, err := d.ensureACPMcpServer()
	if err != nil {
		t.Fatalf("ensureACPMcpServer: %v", err)
	}
	defer d.closeACPMcpServer()

	endpoint, token, revoke, err := srv.issueSession("ses_test", "/tmp")
	if err != nil {
		t.Fatalf("issueSession: %v", err)
	}
	defer revoke()

	// Missing auth -> 401
	resp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	if err != nil {
		t.Fatalf("post unauthorized: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", resp.StatusCode)
	}

	// Valid initialize + tools/list via stdio bridge!
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := runACPMcpStdioBridge(strings.NewReader(input), &out, endpoint, token); err != nil {
		t.Fatalf("runACPMcpStdioBridge: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON-RPC responses (initialize + tools/list), got %d: %s", len(lines), out.String())
	}
	var listResp struct {
		ID     int `json:"id"`
		Result struct {
			Tools []mcpToolSchema `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) < 4 {
		t.Fatalf("expected at least 4 subagent tools, got %d", len(listResp.Result.Tools))
	}
	names := map[string]bool{}
	for _, tool := range listResp.Result.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"subagent_spawn", "subagent_wait", "subagent_cancel", "subagent_status"} {
		if !names[want] {
			t.Fatalf("missing expected MCP tool %q in %v", want, names)
		}
	}

	// After revoke -> 401
	revoke()
	req, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post after revoke: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revoke, got %d", resp2.StatusCode)
	}
}

func TestACPMcpServerEntriesNegotiation(t *testing.T) {
	httpSess := &agyACPSession{mcpHTTP: true}
	entries := acpMcpServerEntries(httpSess, "http://127.0.0.1:9999/mcp", "tok123")
	if len(entries) != 1 {
		t.Fatalf("expected 1 http entry, got %d", len(entries))
	}
	first := entries[0].(map[string]any)
	if first["type"] != "http" || first["url"] != "http://127.0.0.1:9999/mcp" {
		t.Fatalf("unexpected http mcpServer entry: %#v", first)
	}

	stdioSess := &agyACPSession{mcpHTTP: false}
	stdioEntries := acpMcpServerEntries(stdioSess, "http://127.0.0.1:9999/mcp", "tok123")
	if len(stdioEntries) != 1 {
		t.Fatalf("expected 1 stdio entry, got %d", len(stdioEntries))
	}
	second := stdioEntries[0].(map[string]any)
	if _, hasType := second["type"]; hasType {
		t.Fatalf("stdio mcpServer entry should omit type for ACP compatibility: %#v", second)
	}
	args := second["args"].([]string)
	if len(args) != 1 || args[0] != "mcp-bridge" {
		t.Fatalf("expected args [mcp-bridge], got %#v", args)
	}
}
