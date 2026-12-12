package main

import (
	"context"
	"strings"
	"testing"
)

// The `cathedral-mcp` gate: effectively enabled by default, refused
// after an explicit disable (the same tri-state the HTTP route gate and
// the Flick `tools:wrap:0` discovery consult), and restored when
// re-enabled. While disabled the Go MCP bridge lists and calls nothing.
func TestMcpPluginEnabledGate(t *testing.T) {
	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`); err != nil {
		t.Fatalf("create plugin_states: %v", err)
	}
	d := &cathedralDaemon{store: store}
	if !d.mcpPluginEnabled() {
		t.Fatal("mcpPluginEnabled must default to true for a built-in")
	}

	srv := &acpMcpServer{daemon: d}
	sess := &acpMcpSession{}
	if len(srv.listTools(sess)) == 0 {
		t.Fatal("listTools must offer tools while cathedral-mcp is enabled")
	}

	if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('cathedral-mcp', 0)`); err != nil {
		t.Fatalf("disable mcp: %v", err)
	}
	if d.mcpPluginEnabled() {
		t.Fatal("mcpPluginEnabled must be false after explicit disable")
	}
	if tools := srv.listTools(sess); len(tools) != 0 {
		t.Fatalf("listTools while disabled: got %d tools, want 0", len(tools))
	}
	call := srv.callTool(context.Background(), sess, "read", map[string]any{"path": "hello.txt"})
	text, _ := call["content"].([]map[string]any)[0]["text"].(string)
	if !strings.Contains(text, "cathedral-mcp is disabled") {
		t.Fatalf("callTool while disabled: text=%q", text)
	}

	if _, err := store.db.Exec(`UPDATE plugin_states SET enabled = 1 WHERE plugin_id = 'cathedral-mcp'`); err != nil {
		t.Fatalf("re-enable mcp: %v", err)
	}
	if !d.mcpPluginEnabled() {
		t.Fatal("mcpPluginEnabled must be true after re-enable")
	}
	if len(srv.listTools(sess)) == 0 {
		t.Fatal("listTools must offer tools again after re-enable")
	}
}
