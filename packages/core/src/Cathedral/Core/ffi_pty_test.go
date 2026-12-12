package main

import (
	"strings"
	"testing"
)

// The `cathedral-terminal` gate: effectively enabled by default, refused
// after an explicit disable (the same tri-state the HTTP and WebSocket
// gates consult), and restored when re-enabled.
func TestTerminalPluginEnabledGate(t *testing.T) {
	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`); err != nil {
		t.Fatalf("create plugin_states: %v", err)
	}
	d := &cathedralDaemon{
		store:     store,
		terminals: map[string]*ptyTerminal{},
	}
	if !d.terminalPluginEnabled() {
		t.Fatal("terminalPluginEnabled must default to true for a built-in")
	}

	if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('cathedral-terminal', 0)`); err != nil {
		t.Fatalf("disable terminal: %v", err)
	}
	if d.terminalPluginEnabled() {
		t.Fatal("terminalPluginEnabled must be false after explicit disable")
	}
	if _, err := d.startTerminal("proj_test", t.TempDir()); err == nil || !strings.Contains(err.Error(), "cathedral-terminal is disabled") {
		t.Fatalf("startTerminal while disabled: err=%v", err)
	}
	if _, err := store.db.Exec(`UPDATE plugin_states SET enabled = 1 WHERE plugin_id = 'cathedral-terminal'`); err != nil {
		t.Fatalf("re-enable terminal: %v", err)
	}
	if !d.terminalPluginEnabled() {
		t.Fatal("terminalPluginEnabled must be true after re-enable")
	}
}
