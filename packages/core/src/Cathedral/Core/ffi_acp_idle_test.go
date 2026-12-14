package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newCatalogTestStore(t *testing.T) *sqliteStore {
	t.Helper()
	store, err := newSQLiteStore(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.close() })
	ddl := []string{
		"CREATE TABLE settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )",
		"CREATE TABLE sessions ( id TEXT PRIMARY KEY, workspace TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', role_snapshot_json TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', thinking_by_model_json TEXT NOT NULL DEFAULT '{}', acp_session_id TEXT NOT NULL DEFAULT '', acp_synced_head_id TEXT NOT NULL DEFAULT '', active_head_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '' )",
		"CREATE TABLE subagent_tasks ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL DEFAULT '', role_snapshot_json TEXT NOT NULL DEFAULT '{}', prompt TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', result_text TEXT NOT NULL DEFAULT '', error_text TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '', started_at TEXT NOT NULL DEFAULT '', finished_at TEXT NOT NULL DEFAULT '', delivered INTEGER NOT NULL DEFAULT 0, notification_pending INTEGER NOT NULL DEFAULT 0 )",
	}
	for _, stmt := range ddl {
		if _, err := store.db.Exec(stmt); err != nil {
			t.Fatalf("create schema: %v", err)
		}
	}
	return store
}

func TestACPIdleTimeoutFromEnv(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Duration
	}{
		{"", acpIdleDefaultTimeout},
		{"0", 0},
		{"-5", 0},
		{"120", 120 * time.Second},
		{"30s", acpIdleMinTimeout}, // clamped up to the floor
		{"5m", 5 * time.Minute},
		{"nonsense", acpIdleDefaultTimeout},
	}
	for _, tc := range cases {
		t.Setenv("CATHEDRAL_ACP_IDLE_TIMEOUT", tc.raw)
		if got := acpIdleTimeout(); got != tc.want {
			t.Errorf("acpIdleTimeout(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func idleSession(provider string, lastActive time.Time) *agyACPSession {
	done := make(chan struct{})
	close(done) // already dead: close() must return without waiting
	s := &agyACPSession{provider: provider, doneCh: done}
	s.lastActive.Store(lastActive.UnixNano())
	return s
}

func TestReapIdleACPSessionsKeepsBusyRecentAndUntracked(t *testing.T) {
	t.Setenv("CATHEDRAL_ACP_IDLE_TIMEOUT", "10m")
	store := newCatalogTestStore(t)
	if _, err := store.db.Exec("INSERT INTO sessions(id, acp_session_id) VALUES('ses_idle','acp-keep-me')"); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	now := time.Now()
	old := now.Add(-time.Hour)
	d := &cathedralDaemon{
		store: store,
		acpSessions: map[string]*agyACPSession{
			"ses_idle":      idleSession("agy-acp", old),
			"ses_busy":      idleSession("agy-acp", old),
			"ses_recent":    idleSession("agy-acp", now.Add(-time.Minute)),
			"ses_untouched": {provider: "agy-acp", doneCh: closedChan()},
		},
		activeTurns:     map[string]*activeTurn{"ses_busy": {}},
		btwTurns:        map[string]*btwTurn{},
		approvals:       map[string]*pendingApproval{},
		elicitations:    map[string]*pendingElicitation{},
		pendingSteers:   map[string]*steerRequest{},
		subagentCancels: map[string]context.CancelFunc{},
	}

	d.reapIdleACPSessions(now)

	if _, ok := d.acpSessions["ses_idle"]; ok {
		t.Fatal("idle session was not evicted")
	}
	for _, kept := range []string{"ses_busy", "ses_recent", "ses_untouched"} {
		if _, ok := d.acpSessions[kept]; !ok {
			t.Fatalf("%s must survive the reaper", kept)
		}
	}
	// Eviction is a process decision: the provider session id stays so the
	// next turn can resume the very same session.
	if got := store.getSessionACPID("ses_idle"); got != "acp-keep-me" {
		t.Fatalf("persisted acp session id = %q, want acp-keep-me", got)
	}
}

func closedChan() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func TestReapIdleACPSessionsRespectsPendingInteraction(t *testing.T) {
	t.Setenv("CATHEDRAL_ACP_IDLE_TIMEOUT", "10m")
	now := time.Now()
	old := now.Add(-time.Hour)
	d := &cathedralDaemon{
		acpSessions: map[string]*agyACPSession{
			"ses_approval":   idleSession("agy-acp", old),
			"ses_elicit":     idleSession("agy-acp", old),
			"ses_btw":        idleSession("agy-acp", old),
			"ses_steer":      idleSession("agy-acp", old),
			"ses_steer_done": idleSession("agy-acp", old),
		},
		activeTurns: map[string]*activeTurn{},
		btwTurns:    map[string]*btwTurn{"ses_btw": {}},
		approvals: map[string]*pendingApproval{
			"apr_1": {ID: "apr_1", SessionID: "ses_approval"},
		},
		elicitations: map[string]*pendingElicitation{
			"el_1": {ID: "el_1", SessionID: "ses_elicit"},
		},
		pendingSteers:   map[string]*steerRequest{"ses_steer": {Content: "next"}},
		subagentCancels: map[string]context.CancelFunc{},
	}

	d.reapIdleACPSessions(now)

	for _, kept := range []string{"ses_approval", "ses_elicit", "ses_btw", "ses_steer"} {
		if _, ok := d.acpSessions[kept]; !ok {
			t.Fatalf("%s is still waiting on the live agent and must not be evicted", kept)
		}
	}
	if _, ok := d.acpSessions["ses_steer_done"]; ok {
		t.Fatal("idle session without pending work should be evicted")
	}
}

func TestReapIdleACPSessionsKeepsRunningSubagentSession(t *testing.T) {
	t.Setenv("CATHEDRAL_ACP_IDLE_TIMEOUT", "10m")
	store := newCatalogTestStore(t)
	if _, err := store.db.Exec("INSERT INTO subagent_tasks(id, session_id, status) VALUES('task_1','ses_sub','running')"); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}
	now := time.Now()
	old := now.Add(-time.Hour)
	d := &cathedralDaemon{
		store: store,
		acpSessions: map[string]*agyACPSession{
			"ses_sub":  idleSession("agy-acp", old),
			"ses_free": idleSession("agy-acp", old),
		},
		activeTurns:     map[string]*activeTurn{},
		btwTurns:        map[string]*btwTurn{},
		approvals:       map[string]*pendingApproval{},
		elicitations:    map[string]*pendingElicitation{},
		pendingSteers:   map[string]*steerRequest{},
		subagentCancels: map[string]context.CancelFunc{},
	}

	d.reapIdleACPSessions(now)

	if _, ok := d.acpSessions["ses_sub"]; !ok {
		t.Fatal("session with a running subagent must not be evicted")
	}
	if _, ok := d.acpSessions["ses_free"]; ok {
		t.Fatal("idle session without subagents should be evicted")
	}
}

func TestPersistedModelCatalogSkipsProbe(t *testing.T) {
	store := newCatalogTestStore(t)
	snapshot := modelCatalogSnapshot{
		Models: []modelInfo{{
			ID: "gemini-4-neon", Name: "Gemini 4 Neon", Provider: "agy-acp",
			ContextLimit: 200000, OutputLimit: 8192, ThinkingModes: []string{"high"},
		}},
		Errors:    map[string]string{},
		FetchedAt: time.Now().Add(-24 * time.Hour),
	}
	store.saveModelCatalog(snapshot)
	// A launch override that cannot resolve: any probe attempt would land in
	// cachedModErrs instead of silently passing.
	if err := store.setSetting("acp_launch_agy_command", "/nonexistent/agy-for-test"); err != nil {
		t.Fatalf("seed override: %v", err)
	}

	d := &cathedralDaemon{store: store, acpModelLimits: map[string]int{}}
	d.installPersistedModelCatalog()
	d.ensureModelCatalog(context.Background())

	if !d.modelsLoaded {
		t.Fatal("persisted catalog must count as loaded")
	}
	if len(d.cachedModErrs) != 0 {
		t.Fatalf("catalog read probed a provider: errors = %v", d.cachedModErrs)
	}
	info, ok := d.findCatalogModel(context.Background(), "agy-acp", "gemini-4-neon")
	if !ok || info.ContextLimit != 200000 {
		t.Fatalf("stale persisted model not resolvable: ok=%v info=%+v", ok, info)
	}
	// Observed limits from real turns win over the catalog window.
	d.acpModelLimits["agy-acp::gemini-4-neon"] = 111111
	if limit, known := d.cachedModelLimit("agy-acp", "gemini-4-neon"); !known || limit != 111111 {
		t.Fatalf("cachedModelLimit = (%d, %v), want (111111, true)", limit, known)
	}
}

func TestModelCatalogRoundTripThroughStore(t *testing.T) {
	store := newCatalogTestStore(t)
	vision := true
	want := modelCatalogSnapshot{
		Models: []modelInfo{{
			ID: "m1", Name: "M1", Provider: "opencode-acp", ContextLimit: 128000,
			ThinkingModes: []string{"low", "high"}, SupportsImages: &vision,
		}},
		Errors:    map[string]string{"codex-acp": "boom"},
		FetchedAt: time.Now().Truncate(time.Second),
	}
	store.saveModelCatalog(want)
	got, ok := store.loadModelCatalog()
	if !ok {
		t.Fatal("saved catalog not found")
	}
	if len(got.Models) != 1 || got.Models[0].ID != "m1" || got.Models[0].ContextLimit != 128000 {
		t.Fatalf("models round-trip broken: %+v", got.Models)
	}
	if got.Models[0].SupportsImages == nil || !*got.Models[0].SupportsImages {
		t.Fatalf("supports_images round-trip broken: %+v", got.Models[0])
	}
	if got.Errors["codex-acp"] != "boom" {
		t.Fatalf("errors round-trip broken: %v", got.Errors)
	}
}

func TestACPShallowAuthCheckUsesUsageSnapshotForAgy(t *testing.T) {
	agyUsageMu.Lock()
	origCache, origAttempt := agyUsageCache, agyLastAttempt
	agyUsageMu.Unlock()
	t.Cleanup(func() {
		agyUsageMu.Lock()
		agyUsageCache, agyLastAttempt = origCache, origAttempt
		agyUsageMu.Unlock()
	})

	setSnapshot := func(u quotaProviderUsage) {
		agyUsageMu.Lock()
		agyUsageCache = &u
		agyLastAttempt = time.Now()
		agyUsageMu.Unlock()
	}

	d := &cathedralDaemon{}
	setSnapshot(quotaProviderUsage{Provider: "agy-acp", Status: "ready"})
	if entry, ok := d.acpAuthFromCheapProbe("agy-acp"); !ok || entry.State != "ok" {
		t.Fatalf("ready usage snapshot = (%+v, %v), want ok", entry, ok)
	}

	setSnapshot(quotaProviderUsage{Provider: "agy-acp", Status: "unavailable", Message: agySignInMessage})
	entry, ok := d.acpAuthFromCheapProbe("agy-acp")
	if !ok || entry.State != "auth_required" || entry.Hint == "" {
		t.Fatalf("signed-out usage snapshot = (%+v, %v), want auth_required with hint", entry, ok)
	}

	// Non-agy providers keep their existing probe path.
	if _, ok := d.acpAuthFromCheapProbe("opencode-acp"); ok {
		t.Fatal("opencode-acp must not be answered from the agy usage snapshot")
	}
}
