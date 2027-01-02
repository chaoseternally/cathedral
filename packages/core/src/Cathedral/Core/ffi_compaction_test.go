package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newCompactionTestStore(t *testing.T) *sqliteStore {
	t.Helper()
	store, err := newSQLiteStore(filepath.Join(t.TempDir(), "compaction.db"))
	if err != nil {
		t.Fatalf("newSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.close() })
	ddl := []string{
		"CREATE TABLE IF NOT EXISTS sessions ( id TEXT PRIMARY KEY, workspace TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', role_snapshot_json TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', thinking_by_model_json TEXT NOT NULL DEFAULT '{}', acp_session_id TEXT NOT NULL DEFAULT '', acp_synced_head_id TEXT NOT NULL DEFAULT '', active_head_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '' )",
		"CREATE TABLE IF NOT EXISTS messages ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL, parent_id TEXT NOT NULL DEFAULT '', author TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', content TEXT NOT NULL DEFAULT '', tool_calls_json TEXT NOT NULL DEFAULT '', attachments_json TEXT NOT NULL DEFAULT '', context_json TEXT NOT NULL DEFAULT '', parts_json TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '', ttft_ms INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'done' )",
		"CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )",
		"CREATE TABLE IF NOT EXISTS session_compactions ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL, covered_through_id TEXT NOT NULL, summary TEXT NOT NULL, created_at TEXT NOT NULL )",
		"CREATE TABLE IF NOT EXISTS session_usage ( session_id TEXT PRIMARY KEY, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0, model TEXT NOT NULL DEFAULT '', measured_at TEXT NOT NULL DEFAULT '' )",
		"CREATE TABLE IF NOT EXISTS model_context_limits ( provider TEXT NOT NULL, model TEXT NOT NULL, context_limit INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL DEFAULT '', PRIMARY KEY (provider, model) )",
		pendingHooksDDL,
	}
	for _, stmt := range ddl {
		if _, err := store.db.Exec(stmt); err != nil {
			t.Fatalf("create compaction schema: %v", err)
		}
	}
	return store
}

func insertCompactionTestSession(t *testing.T, store *sqliteStore, sess sessionRecord) {
	t.Helper()
	if _, err := store.db.Exec(
		"INSERT INTO sessions(id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at) VALUES(?,?,?,?,?,?,?,?)",
		sess.ID, sess.Workspace, sess.Title, sess.Provider, sess.Model, "{}", sess.ActiveHeadID, sess.CreatedAt,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func init() {
	init_Std_Base()
	init_Instances()
	init_Cathedral_Core_Http()
	init_Cathedral_Core_JsonObject()
	init_Cathedral_Contract()
	init_Cathedral_Core_Context()
	init_Cathedral_Core_SmartCompaction()
	init_Cathedral_Core_CompactionLogic()
	init_Cathedral_Core_LlmProtocol()
	init_Cathedral_Core_AcpTrackerState()
	init_Cathedral_Core_AcpDialectLogic()
}

func TestSummarizeWithProviderOpencodeGoUsesStreamingAndSessionHeader(t *testing.T) {
	var gotSessionHeader string
	var gotStream bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		gotSessionHeader = r.Header.Get("x-opencode-session")
		var body struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotStream = body.Stream
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Краткая сводка\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	d := &cathedralDaemon{modelsLoaded: true}
	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{
			{
				ID:         "opencode-go",
				Name:       "OpenCode Go",
				Transport:  "openai_compat",
				Configured: true,
				BaseURL:    srv.URL + "/v1",
				APIKey:     "sk-opencode-test",
			},
		},
	})

	summary, err := d.summarizeWithProviderForSession(context.Background(), "ses_compact_1", "opencode-go", "deepseek-v4.1-flash", "", "hello", "")
	if err != nil {
		t.Fatalf("summarizeWithProviderForSession: %v", err)
	}
	if !gotStream {
		t.Fatal("expected opencode-go summarizer to use streaming chat/completions")
	}
	if gotSessionHeader != "ses_compact_1" {
		t.Fatalf("x-opencode-session = %q, want ses_compact_1", gotSessionHeader)
	}
	if summary != "Краткая сводка" {
		t.Fatalf("summary = %q, want Краткая сводка", summary)
	}
}

func TestCompactSessionBranchSurfacesProviderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"upstream failed"}`, http.StatusBadGateway)
	}))
	defer srv.Close()

	store := newCompactionTestStore(t)
	sess := sessionRecord{
		ID:           "ses_err_1",
		Title:        "test",
		Provider:     "opencode-go",
		Model:        "deepseek-v4.1-flash",
		Workspace:    t.TempDir(),
		ActiveHeadID: "m2",
		CreatedAt:    "2026-01-01T00:00:00Z",
	}
	insertCompactionTestSession(t, store, sess)
	for _, m := range []messageRecord{
		{ID: "m1", SessionID: sess.ID, Author: "user", Content: "first message", CreatedAt: "2026-01-01T00:00:01Z", Status: "done"},
		{ID: "m2", SessionID: sess.ID, ParentID: "m1", Author: "assistant", Model: sess.Model, Content: "first reply", CreatedAt: "2026-01-01T00:00:02Z", Status: "done"},
	} {
		if err := store.insertMessage(m); err != nil {
			t.Fatalf("insertMessage: %v", err)
		}
	}

	d := newSyntheticTestDaemon(store)
	d.modelsLoaded = true
	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{
			{
				ID:         "opencode-go",
				Name:       "OpenCode Go",
				Transport:  "openai_compat",
				Configured: true,
				BaseURL:    srv.URL + "/v1",
				APIKey:     "sk-opencode-test",
			},
		},
	})

	_, _, err := d.compactSessionBranch(context.Background(), &sess, sess.Provider, sess.Model, false, "")
	if err == nil {
		t.Fatal("expected compactSessionBranch to fail on provider HTTP 502")
	}
	if !strings.Contains(err.Error(), "compaction summarizer failed") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCompactACPSessionRejectsWhenCompactCommandNotAdvertised(t *testing.T) {
	store := newCompactionTestStore(t)
	seedSyntheticSession(t, store)
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil {
		t.Fatalf("getSession: %v", err)
	}

	s := newDispatchTestSession()
	s.acpSessionID = "acp_root"
	s.workspaceDir = sess.Workspace
	s.availableCommands = []acpAvailableCommand{{Name: "clear"}}
	s.ensureDispatch()
	defer close(s.msgCh)
	defer close(s.doneCh)

	d := newSyntheticTestDaemon(store)
	d.workspaceDir = t.TempDir()
	sess.Workspace = d.workspaceDir
	if _, err := store.db.Exec("UPDATE sessions SET workspace=? WHERE id=?", d.workspaceDir, sess.ID); err != nil {
		t.Fatalf("update workspace: %v", err)
	}
	s.workspaceDir = d.workspaceDir
	d.setPluginProviders(pluginProviderSnapshot{
		ACP: []pluginACPProviderSpec{{ID: "opencode-acp", builtin: true}},
	})
	d.acpSessions[sess.ID] = s

	_, _, err = d.compactSessionBranch(context.Background(), sess, "opencode-acp", "m1", false, "")
	if err == nil {
		t.Fatal("expected error when /compact is not advertised")
	}
	if !strings.Contains(err.Error(), "does not support native compaction") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, stillLive := d.acpSessions[sess.ID]; !stillLive {
		t.Fatal("ACP session should remain intact after unsupported compaction refusal")
	}
}

func TestCompactACPSessionSendsSlashCompactAndMarksCompacted(t *testing.T) {
	store := newCompactionTestStore(t)
	seedSyntheticSession(t, store)
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil {
		t.Fatalf("getSession: %v", err)
	}

	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	s := newDispatchTestSession()
	s.acpSessionID = "acp_root"
	s.workspaceDir = sess.Workspace
	s.stdin = pw
	s.availableCommands = []acpAvailableCommand{{Name: "compact"}}
	s.ensureDispatch()
	defer close(s.msgCh)
	defer close(s.doneCh)

	d := newSyntheticTestDaemon(store)
	d.workspaceDir = t.TempDir()
	sess.Workspace = d.workspaceDir
	if _, err := store.db.Exec("UPDATE sessions SET workspace=? WHERE id=?", d.workspaceDir, sess.ID); err != nil {
		t.Fatalf("update workspace: %v", err)
	}
	s.workspaceDir = d.workspaceDir
	d.setPluginProviders(pluginProviderSnapshot{
		ACP: []pluginACPProviderSpec{{ID: "opencode-acp", builtin: true}},
	})
	d.acpSessions[sess.ID] = s

	reqTextCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(pr)
		if !scanner.Scan() {
			return
		}
		var req struct {
			ID     float64 `json:"id"`
			Method string  `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return
		}
		if len(req.Params.Prompt) > 0 {
			reqTextCh <- req.Params.Prompt[0].Text
		}
		s.msgCh <- agyRPCMessage{Method: "session/update", Params: map[string]any{
			"sessionId": "acp_root",
			"update": map[string]any{
				"sessionUpdate": "compaction_update",
				"compactionId":  "cmp_1",
				"status":        "completed",
				"summary":       "Compacted by ACP agent",
			},
		}}
		s.msgCh <- agyRPCMessage{Method: "session/update", Params: map[string]any{
			"sessionId": "acp_root",
			"update": map[string]any{
				"sessionUpdate": "usage_update",
				"used":          float64(1200),
				"size":          float64(128000),
			},
		}}
		s.msgCh <- agyRPCMessage{ID: req.ID, Result: map[string]any{"stopReason": "end_turn"}}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err = d.compactSessionBranch(ctx, sess, "opencode-acp", "m1", false, "keep codeword")
	if err != nil {
		t.Fatalf("compactSessionBranch(ACP): %v", err)
	}

	select {
	case got := <-reqTextCh:
		if got != "/compact keep codeword" {
			t.Fatalf("sent prompt = %q, want %q", got, "/compact keep codeword")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ACP /compact prompt")
	}

	if !s.consumeCompacted() {
		t.Fatal("expected ACP session to be marked compacted so next turn re-injects instructions")
	}
	if s.consumeCompacted() {
		t.Fatal("expected consumeCompacted to clear marker on first read")
	}
	compactions, err := store.listCompactions(sess.ID)
	if err != nil {
		t.Fatalf("listCompactions: %v", err)
	}
	if len(compactions) != 0 {
		t.Fatalf("expected 0 Cathedral compaction rows for native ACP compaction, got %d", len(compactions))
	}
	usage, ok, err := store.getSessionUsage(sess.ID)
	if err != nil || !ok {
		t.Fatalf("getSessionUsage: ok=%v err=%v", ok, err)
	}
	if usage.InputTokens != 1200 {
		t.Fatalf("usage.InputTokens = %d, want 1200", usage.InputTokens)
	}
}

func TestCompactSessionBranchUsesConfiguredCompactionModel(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Summary from configured compaction model"}}]}`)
	}))
	defer srv.Close()

	store := newCompactionTestStore(t)
	if err := store.setSetting("compaction_provider", "openrouter"); err != nil {
		t.Fatalf("setSetting compaction_provider: %v", err)
	}
	if err := store.setSetting("compaction_model", "fast-summarizer"); err != nil {
		t.Fatalf("setSetting compaction_model: %v", err)
	}
	if err := store.setSetting("compaction_thinking", "low"); err != nil {
		t.Fatalf("setSetting compaction_thinking: %v", err)
	}

	sess := sessionRecord{
		ID:           "ses_model_1",
		Title:        "test",
		Provider:     "opencode-go",
		Model:        "heavy-main-model",
		Workspace:    t.TempDir(),
		ActiveHeadID: "m2",
		CreatedAt:    "2026-01-01T00:00:00Z",
	}
	insertCompactionTestSession(t, store, sess)
	for _, m := range []messageRecord{
		{ID: "m1", SessionID: sess.ID, Author: "user", Content: "first message", CreatedAt: "2026-01-01T00:00:01Z", Status: "done"},
		{ID: "m2", SessionID: sess.ID, ParentID: "m1", Author: "assistant", Model: sess.Model, Content: "first reply", CreatedAt: "2026-01-01T00:00:02Z", Status: "done"},
	} {
		if err := store.insertMessage(m); err != nil {
			t.Fatalf("insertMessage: %v", err)
		}
	}

	d := newSyntheticTestDaemon(store)
	d.modelsLoaded = true
	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{
			{
				ID:         "openrouter",
				Name:       "OpenRouter",
				Transport:  "openai_compat",
				Configured: true,
				BaseURL:    srv.URL + "/v1",
				APIKey:     "sk-or-test",
			},
		},
	})

	// ACP sessions ignore the native compaction model setting.
	if p, m, th := d.compactionTarget("opencode-acp", "agent-model"); p != "opencode-acp" || m != "agent-model" || th != "" {
		t.Fatalf("compactionTarget(ACP) = (%q, %q, %q), want unchanged", p, m, th)
	}
	if p, m, th := d.compactionTarget(sess.Provider, sess.Model); p != "openrouter" || m != "fast-summarizer" || th != "low" {
		t.Fatalf("compactionTarget(native) = (%q, %q, %q), want (openrouter, fast-summarizer, low)", p, m, th)
	}

	rec, _, err := d.compactSessionBranch(context.Background(), &sess, sess.Provider, sess.Model, false, "")
	if err != nil {
		t.Fatalf("compactSessionBranch: %v", err)
	}
	if gotModel != "fast-summarizer" {
		t.Fatalf("summarizer model = %q, want fast-summarizer", gotModel)
	}
	if rec.Summary != "Summary from configured compaction model" {
		t.Fatalf("summary = %q, want configured model summary", rec.Summary)
	}
}
