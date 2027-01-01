package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestACPInitTimeoutDefaultAndOverride(t *testing.T) {
	t.Setenv("CATHEDRAL_ACP_INIT_TIMEOUT", "")
	if got := acpInitTimeout(); got != 60*time.Second {
		t.Fatalf("default acpInitTimeout() = %v, want 60s", got)
	}
	if got := acpInitTimeout(false); got != 60*time.Second {
		t.Fatalf("default non-NPX acpInitTimeout(false) = %v, want 60s", got)
	}
	if got := acpInitTimeout(true); got != 30*time.Second {
		t.Fatalf("default NPX acpInitTimeout(true) = %v, want 30s", got)
	}

	cases := []struct {
		raw  string
		want time.Duration
		bad  bool
	}{
		{raw: "90", want: 90 * time.Second},
		{raw: "45s", want: 45 * time.Second},
		{raw: "2m", want: 2 * time.Minute},
		{raw: "1m30s", want: 90 * time.Second},
		{raw: "bogus", want: 60 * time.Second, bad: true},
		{raw: "0", want: 60 * time.Second, bad: true},
		{raw: "-5", want: 60 * time.Second, bad: true},
		{raw: "0s", want: 60 * time.Second, bad: true},
		{raw: "-1s", want: 60 * time.Second, bad: true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv("CATHEDRAL_ACP_INIT_TIMEOUT", tc.raw)
			if got := acpInitTimeout(); got != tc.want {
				t.Fatalf("acpInitTimeout() with %q = %v, want %v", tc.raw, got, tc.want)
			}
			if tc.bad {
				if got := acpInitTimeout(true); got != 60*time.Second {
					t.Fatalf("invalid override NPX acpInitTimeout(true) with %q = %v, want fallback 60s", tc.raw, got)
				}
			}
		})
	}
}

func TestConcurrentACPStartDoesNotDuplicate(t *testing.T) {
	root := t.TempDir()
	launchLog := filepath.Join(t.TempDir(), "launches.log")
	script := filepath.Join(root, "fake-acp.sh")
	body := fmt.Sprintf(`#!/usr/bin/env sh
printf 'launch\n' >> %q
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      sleep 0.25
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"sessionId":"acp-wave2-session"}}\n' "$id"
      ;;
  esac
done
`, launchLog)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write fake ACP script: %v", err)
	}

	store := newCheckpointTestStore(t)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`,
		`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`,
	} {
		if _, err := store.db.Exec(stmt); err != nil {
			t.Fatalf("create schema: %v", err)
		}
	}
	if _, err := store.db.Exec(`INSERT OR REPLACE INTO plugin_states(plugin_id, enabled) VALUES('cathedral-mcp', 0)`); err != nil {
		t.Fatalf("disable cathedral-mcp: %v", err)
	}
	if _, err := store.db.Exec(
		`INSERT INTO sessions(id, workspace, title, provider, model, created_at) VALUES(?,?,?,?,?,?)`,
		"ses_wave2", root, "wave2", "wave2-acp", "model", "2026-01-01T00:00:00Z",
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	d := &cathedralDaemon{
		store:        store,
		hub:          newWSHub(),
		workspaceDir: root,
		acpSessions:  map[string]*agyACPSession{},
	}
	d.setPluginProviders(pluginProviderSnapshot{
		ACP: []pluginACPProviderSpec{{
			ID:               "wave2-acp",
			Name:             "Wave2 ACP",
			PluginID:         "wave2-plugin",
			PluginRoot:       root,
			Command:          "./fake-acp.sh",
			SkipAuthenticate: true,
		}},
	})
	t.Cleanup(func() { d.closeAllACPSessions() })

	const workers = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	sessions := make([]*agyACPSession, workers)
	acquisitions := make([]acpAcquisition, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			sessions[i], acquisitions[i], errs[i] = d.getOrCreateACPSession(ctx, "wave2-acp", "ses_wave2", false)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d start: %v", i, err)
		}
	}
	for i := 1; i < workers; i++ {
		if sessions[i] != sessions[0] {
			t.Fatalf("worker %d got session %p, want shared %p", i, sessions[i], sessions[0])
		}
	}
	starts := 0
	for _, a := range acquisitions {
		switch a.process {
		case "started":
			starts++
		case "reused":
		default:
			t.Fatalf("unexpected acquisition: %+v", a)
		}
	}
	if starts != 1 {
		t.Fatalf("acquisitions: %+v", acquisitions)
	}
	raw, err := os.ReadFile(launchLog)
	if err != nil {
		t.Fatalf("read launch log: %v", err)
	}
	if got := len(strings.Fields(string(raw))); got != 1 {
		t.Fatalf("ACP launches = %d (%q), want exactly 1", got, string(raw))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, a, err := d.getOrCreateACPSession(ctx, "wave2-acp", "ses_wave2", true)
	if err != nil || a.process != "restarted" || a.resumed {
		t.Fatalf("forced replacement: %+v %v", a, err)
	}
}

func TestPluginRPCReaderNotBlockedByReentrantCallback(t *testing.T) {
	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`); err != nil {
		t.Fatalf("create plugin_states: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('self-rpc', 1)`); err != nil {
		t.Fatalf("enable self-rpc: %v", err)
	}
	d := &cathedralDaemon{
		store:        store,
		hub:          newWSHub(),
		workspaceDir: t.TempDir(),
	}
	d.plugins = newPluginPool(d)

	cfg := pluginLaunchConfig{
		PluginID:  "self-rpc",
		Requires:  []string{"self-rpc"},
		TimeoutMS: 5000,
	}
	p := newPluginProcess(d, cfg)
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	done := make(chan struct{})
	p.mu.Lock()
	p.status = "running"
	p.cmd = &exec.Cmd{}
	p.done = done
	p.writeCh = make(chan []byte, 16)
	p.mu.Unlock()

	// Register the pool config without the self-requires cycle so the
	// synthetic self service/call passes admission and exercises the reader.
	poolCfg := cfg
	poolCfg.Requires = nil
	d.plugins.mu.Lock()
	d.plugins.configs[cfg.key()] = poolCfg
	d.plugins.procs[cfg.key()] = p
	d.plugins.mu.Unlock()

	t.Cleanup(func() {
		p.mu.Lock()
		p.stopping = true
		p.retired = true
		p.status = "stopped"
		p.mu.Unlock()
		_ = stdoutW.Close()
		select {
		case <-done:
		default:
			close(done)
		}
	})
	go p.readLoop(stdoutR, done)

	writeFrame := func(v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal frame: %v", err)
		}
		if _, err := stdoutW.Write(append(b, '\n')); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}
	readWritten := func() []byte {
		t.Helper()
		select {
		case line := <-p.writeCh:
			return line
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for plugin RPC line")
			return nil
		}
	}

	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      900,
		"method":  "service/call",
		"params": map[string]any{
			"target": "self-rpc",
			"method": "echo",
			"params": map[string]any{},
		},
	})

	// The service/call callback re-enters the same process with an ordinary
	// RPC. Its response can only arrive if the reader is still running while
	// the callback goroutine waits.
	var forwarded pluginRPCEnvelope
	if err := json.Unmarshal(readWritten(), &forwarded); err != nil {
		t.Fatalf("decode forwarded RPC: %v", err)
	}
	if forwarded.Method != "echo" {
		t.Fatalf("forwarded method = %q, want echo", forwarded.Method)
	}
	var callID int64
	if err := json.Unmarshal(forwarded.ID, &callID); err != nil {
		t.Fatalf("decode forwarded id %s: %v", forwarded.ID, err)
	}
	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      callID,
		"result":  map[string]any{"echoed": true},
	})

	line := readWritten()
	var reply struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *pluginRPCError `json:"error"`
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatalf("decode callback reply %q: %v", string(line), err)
	}
	if string(reply.ID) != "900" {
		t.Fatalf("callback reply id = %s, want 900", reply.ID)
	}
	if reply.Error != nil {
		t.Fatalf("callback reply error = %+v, want success", reply.Error)
	}
	if !strings.Contains(string(reply.Result), `"echoed":true`) {
		t.Fatalf("callback reply result = %s, want echoed true", reply.Result)
	}
}

func assertIndexColumns(t *testing.T, db *sql.DB, name string, want []string) {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&count); err != nil {
		t.Fatalf("lookup index %s: %v", name, err)
	}
	if count != 1 {
		t.Fatalf("index %s missing (count=%d)", name, count)
	}
	rows, err := db.Query("SELECT name FROM pragma_index_info(?) ORDER BY seqno", name)
	if err != nil {
		t.Fatalf("index_info %s: %v", name, err)
	}
	defer rows.Close()
	got := []string{}
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			t.Fatalf("scan index_info %s: %v", name, err)
		}
		got = append(got, col)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("index_info rows %s: %v", name, err)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("index %s columns = %v, want %v", name, got, want)
	}
}

func TestSQLiteHotIndexesExist(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "hot-indexes.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE sessions (
			id TEXT PRIMARY KEY, workspace TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '', owner_plugin_id TEXT NOT NULL DEFAULT '',
			owner_scope_id TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE messages (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, parent_id TEXT NOT NULL DEFAULT '',
			author TEXT NOT NULL, content TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'done'
		)`,
		`CREATE TABLE tool_logs (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, tool_name TEXT NOT NULL,
			effect_kind TEXT NOT NULL, detail TEXT NOT NULL, output TEXT NOT NULL,
			status TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed schema: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw sqlite: %v", err)
	}

	store, err := newSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.close() })

	assertIndexColumns(t, store.reader(), "idx_messages_session_created", []string{"session_id", "created_at"})
	assertIndexColumns(t, store.reader(), "idx_tool_logs_session", []string{"session_id"})
	assertIndexColumns(t, store.reader(), "idx_sessions_owner_scope_created", []string{"owner_scope_id", "created_at"})
	assertIndexColumns(t, store.reader(), "idx_messages_status", []string{"status"})
}

func TestSQLiteReadPoolWorksAlongsideWrites(t *testing.T) {
	store := newCheckpointTestStore(t)
	if store.readDB == nil {
		t.Fatal("read pool not initialized")
	}
	if store.readDB == store.db {
		t.Fatal("read pool must be separate from writer connection")
	}
	seedCheckpointSession(t, store, "msg_user")

	ctx := context.Background()
	conn, err := store.readDB.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire read conn: %v", err)
	}
	defer conn.Close()
	var journal string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatalf("read PRAGMA journal_mode: %v", err)
	}
	if strings.ToLower(journal) != "wal" {
		t.Fatalf("read pool journal_mode = %q, want wal", journal)
	}
	var busyTimeout int
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("read PRAGMA busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("read pool busy_timeout = %d, want 5000", busyTimeout)
	}
	var queryOnly int
	if err := conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("read PRAGMA query_only: %v", err)
	}
	if queryOnly != 1 {
		t.Fatalf("read pool query_only = %d, want 1", queryOnly)
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO sessions(id, workspace, title, created_at) VALUES('ses_ro','ws','ro','2026-01-01T00:00:00Z')"); err == nil {
		t.Fatal("read pool accepted a write; want query_only rejection")
	}

	const rounds = 50
	runCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	errCh := make(chan error, 8)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if err := store.upsertMessage(messageRecord{
				ID:        fmt.Sprintf("msg_w_%d", i),
				SessionID: "ses_1",
				ParentID:  "msg_user",
				Author:    "assistant",
				Content:   fmt.Sprintf("write-%d", i),
				CreatedAt: fmt.Sprintf("2026-01-01T00:01:%02dZ", i),
				Status:    "done",
			}); err != nil {
				errCh <- fmt.Errorf("writer: %w", err)
				return
			}
			select {
			case <-runCtx.Done():
				errCh <- runCtx.Err()
				return
			default:
			}
		}
	}()

	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				if _, err := store.listMessages("ses_1"); err != nil {
					errCh <- fmt.Errorf("reader list: %w", err)
					return
				}
				if _, ok, err := store.getMessage("msg_user"); err != nil {
					errCh <- fmt.Errorf("reader get: %w", err)
					return
				} else if !ok {
					errCh <- fmt.Errorf("reader get: msg_user missing")
					return
				}
				select {
				case <-runCtx.Done():
					errCh <- runCtx.Err()
					return
				default:
				}
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-runCtx.Done():
		t.Fatal("concurrent read/write pool operations deadlocked or timed out")
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent IO: %v", err)
		}
	}

	msgs, err := store.listMessages("ses_1")
	if err != nil {
		t.Fatalf("final list: %v", err)
	}
	if want := 1 + rounds; len(msgs) != want {
		t.Fatalf("final message count = %d, want %d", len(msgs), want)
	}
}

func TestAppendMessageAtHeadRollsBackOnError(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	if _, err := store.db.Exec(`CREATE TRIGGER fail_head_move BEFORE UPDATE OF active_head_id ON sessions
		BEGIN SELECT RAISE(ABORT, 'head move failed'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	_, err := store.appendMessageAtHead(messageRecord{
		ID:        "msg_atomic",
		SessionID: "ses_1",
		Author:    "user",
		Content:   "should roll back",
		CreatedAt: "2026-01-01T00:00:03Z",
		Status:    "done",
	})
	if err == nil {
		t.Fatal("appendMessageAtHead succeeded despite failing head update")
	}
	if _, ok, getErr := store.getMessage("msg_atomic"); getErr != nil || ok {
		t.Fatalf("message insert was not rolled back: ok=%v err=%v", ok, getErr)
	}
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil {
		t.Fatalf("get session: %v", err)
	}
	if sess.ActiveHeadID != "msg_user" {
		t.Fatalf("active head = %q, want msg_user after rollback", sess.ActiveHeadID)
	}
}
