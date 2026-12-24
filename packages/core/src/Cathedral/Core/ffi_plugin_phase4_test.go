package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// newPhase4DaemonOnStore builds a fresh daemon pointing at an existing store.
func newPhase4DaemonOnStore(store *sqliteStore, ws string) *cathedralDaemon {
	return &cathedralDaemon{
		store:           store,
		workspaceDir:    ws,
		fakeLLM:         true,
		pluginJobs:      map[string]*pluginJobRecord{},
		pluginAsks:      map[string]*pendingPluginAsk{},
		pluginGrantReqs: map[string]*pendingPluginGrantRequest{},
		activeCronRuns:  map[string]*activeCronRun{},
	}
}

func openPhase4Store(t *testing.T) (*sqliteStore, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "phase4.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, root_path TEXT NOT NULL UNIQUE, layout_json TEXT NOT NULL DEFAULT '', last_opened_at TEXT NOT NULL, system_prompt TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS plugin_states (plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS roles (id TEXT PRIMARY KEY, name TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL, system_prompt TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', policy_overrides_json TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	store := &sqliteStore{db: db}
	store.ensureCronSchema()
	store.ensurePluginScopeSchema()
	store.ensurePluginJobsSchema()
	return store, ws
}

func TestPhase4_DurablePluginJobsAcrossRestart(t *testing.T) {
	store, ws := openPhase4Store(t)
	d1 := newPhase4DaemonOnStore(store, ws)
	s1, err := store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create scope: %v", err)
	}
	p1 := newScopeTestProc(d1, "bots", []string{"scopes"})
	started, rpcErr := callScopesRPC(t, p1, "jobs/start", map[string]any{
		"title":    "Research memory",
		"detail":   "Collecting notes",
		"scope_id": s1.ID,
		"progress": 0.25,
	})
	if rpcErr != nil {
		t.Fatalf("jobs/start: %+v", rpcErr)
	}
	jobID := started["job_id"].(string)

	// Cross-plugin scope_id on jobs/start is denied.
	other := newScopeTestProc(d1, "other-plugin", []string{"scopes"})
	if _, rpcErr := callScopesRPC(t, other, "jobs/start", map[string]any{
		"title":    "Steal scope",
		"scope_id": s1.ID,
	}); rpcErr == nil || rpcErr.Code != -32001 {
		t.Fatalf("expected -32001 for cross-plugin scope_id on jobs/start, got %+v", rpcErr)
	}

	if _, rpcErr := callScopesRPC(t, p1, "jobs/update", map[string]any{
		"job_id":   jobID,
		"detail":   "Halfway there",
		"progress": 50,
	}); rpcErr != nil {
		t.Fatalf("jobs/update: %+v", rpcErr)
	}
	if _, rpcErr := callScopesRPC(t, p1, "jobs/finish", map[string]any{
		"job_id": jobID,
		"ok":     true,
		"detail": "Done!",
	}); rpcErr != nil {
		t.Fatalf("jobs/finish: %+v", rpcErr)
	}

	// Simulate daemon restart: brand-new daemon struct on the same SQLite store.
	d2 := newPhase4DaemonOnStore(store, ws)
	p2 := newScopeTestProc(d2, "bots", []string{"scopes"})
	listed, rpcErr := callScopesRPC(t, p2, "jobs/list", nil)
	if rpcErr != nil {
		t.Fatalf("jobs/list after restart: %+v", rpcErr)
	}
	jobs := listed["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 persisted job after restart, got %d", len(jobs))
	}
	j := jobs[0].(map[string]any)
	if j["id"] != jobID || j["scope_id"] != s1.ID || j["status"] != "done" || j["detail"] != "Done!" || j["progress"].(float64) != 100 {
		t.Fatalf("unexpected persisted job: %+v", j)
	}
}

func TestPhase4_CronOneShotPauseUpdateAndRevocation(t *testing.T) {
	store, ws := openPhase4Store(t)
	d := newPhase4DaemonOnStore(store, ws)
	s1, err := store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create scope: %v", err)
	}
	p := newScopeTestProc(d, "bots", []string{"scopes", "cron"})

	// Creating a scoped cron WITHOUT cron grant fails.
	future := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	if _, rpcErr := callScopesRPC(t, p, "crons/create", map[string]any{
		"name":     "Morning digest",
		"kind":     "once",
		"run_at":   future,
		"prompt":   "summarize",
		"scope_id": s1.ID,
	}); rpcErr == nil || !strings.Contains(rpcErr.Message, "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED without cron grant, got %+v", rpcErr)
	}

	// Grant cron permission and create one-shot schedule.
	if _, err := store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{
		{Kind: "cron", Mode: "allow", Config: map[string]any{"one_shot": true, "recurring": true, "max_active": 2}},
	}, "user"); err != nil {
		t.Fatalf("grant cron: %v", err)
	}
	created, rpcErr := callScopesRPC(t, p, "crons/create", map[string]any{
		"name":            "Morning digest",
		"kind":            "once",
		"run_at":          future,
		"prompt":          "summarize",
		"scope_id":        s1.ID,
		"delivery_target": "bot:reed",
	})
	if rpcErr != nil {
		t.Fatalf("crons/create once: %+v", rpcErr)
	}
	c := created["cron"].(map[string]any)
	cronID := c["id"].(string)
	if c["owner_plugin_id"] != "bots" || c["scope_id"] != s1.ID || c["kind"] != "once" || c["delivery_target"] != "bot:reed" {
		t.Fatalf("unexpected cron record: %+v", c)
	}

	// Update prompt & delivery_target atomically.
	updated, rpcErr := callScopesRPC(t, p, "crons/update", map[string]any{
		"id":              cronID,
		"prompt":          "summarize concisely",
		"delivery_target": "bot:reed:v2",
	})
	if rpcErr != nil {
		t.Fatalf("crons/update: %+v", rpcErr)
	}
	uc := updated["cron"].(map[string]any)
	if uc["prompt"] != "summarize concisely" || uc["delivery_target"] != "bot:reed:v2" {
		t.Fatalf("update did not persist: %+v", uc)
	}

	// Pause & resume.
	paused, rpcErr := callScopesRPC(t, p, "crons/pause", map[string]any{"id": cronID})
	if rpcErr != nil || paused["cron"].(map[string]any)["paused"] != true {
		t.Fatalf("crons/pause failed: %+v err=%+v", paused, rpcErr)
	}
	resumed, rpcErr := callScopesRPC(t, p, "crons/resume", map[string]any{"id": cronID})
	if rpcErr != nil || resumed["cron"].(map[string]any)["paused"] != false {
		t.Fatalf("crons/resume failed: %+v err=%+v", resumed, rpcErr)
	}

	// Revoking cron grant blocks execution immediately at fire time.
	if _, err := store.revokePluginScopeGrant(s1.ID, "cron", ""); err != nil {
		t.Fatalf("revoke cron grant: %v", err)
	}
	rec, _ := store.getCron(cronID)
	if d.cronExecutionAllowed(*rec) {
		t.Fatalf("expected cronExecutionAllowed=false after cron grant revoked")
	}
	if _, started := d.startScheduledCronRun(*rec); started {
		t.Fatalf("expected revoked cron NOT to start")
	}

	// Foreign plugin cannot list/update/pause/runs/cancel_run.
	other := newScopeTestProc(d, "other", []string{"cron"})
	if _, rpcErr := callScopesRPC(t, other, "crons/pause", map[string]any{"id": cronID}); rpcErr == nil || rpcErr.Code != -32001 {
		t.Fatalf("expected -32001 for cross-plugin crons/pause, got %+v", rpcErr)
	}
	if _, rpcErr := callScopesRPC(t, other, "crons/runs", map[string]any{"id": cronID}); rpcErr == nil || rpcErr.Code != -32001 {
		t.Fatalf("expected -32001 for cross-plugin crons/runs, got %+v", rpcErr)
	}
	_ = context.Background()
}

func TestPhase4_CronRestartCatchUpSingleOccurrence(t *testing.T) {
	store, ws := openPhase4Store(t)
	d := newPhase4DaemonOnStore(store, ws)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	threeDaysAgo := now.Add(-72 * time.Hour).Format(time.RFC3339)

	// Daily 09:00 UTC cron with 3 missed occurrences (Dec 22, Dec 23, Dec 24).
	daily := cronRecord{
		ID:        "cron_daily",
		Name:      "[plugin:bots] Daily",
		Schedule:  "0 9 * * *",
		Prompt:    "digest",
		Workspace: ws,
		Provider:  "fake",
		Model:     "fake",
		Enabled:   true,
		CreatedAt: threeDaysAgo,
		Kind:      "cron",
	}
	if err := store.upsertCron(daily); err != nil {
		t.Fatalf("upsert daily: %v", err)
	}

	// Paused cron must NOT catch up.
	pausedCron := daily
	pausedCron.ID = "cron_paused"
	pausedCron.Paused = true
	_ = store.upsertCron(pausedCron)

	// One-shot past due must catch up once and then disable itself.
	oncePast := cronRecord{
		ID:        "cron_once_past",
		Name:      "[plugin:bots] Once",
		Schedule:  "@once",
		Kind:      "once",
		RunAt:     now.Add(-1 * time.Hour).Format(time.RFC3339),
		Prompt:    "remind",
		Workspace: ws,
		Provider:  "fake",
		Model:     "fake",
		Enabled:   true,
		CreatedAt: threeDaysAgo,
	}
	_ = store.upsertCron(oncePast)

	// First catch-up claims exactly 2 (1 for daily = latest missed, 1 for oncePast), 0 for paused.
	first := d.catchUpMissedCrons(now)
	if first != 2 {
		t.Fatalf("expected exactly 2 catch-up launches, got %d", first)
	}
	dailyAfter, _ := store.getCron("cron_daily")
	wantKey := "cron:2026-12-24T09:00:00Z"
	if dailyAfter.LastClaimedOccurrence != wantKey {
		t.Fatalf("expected latest occurrence %q, got %q", wantKey, dailyAfter.LastClaimedOccurrence)
	}
	onceAfter, _ := store.getCron("cron_once_past")
	if onceAfter.Enabled {
		t.Fatalf("expected one-shot cron disabled after firing")
	}

	// Second catch-up at the same `now` claims 0 (idempotent).
	second := d.catchUpMissedCrons(now)
	if second != 0 {
		t.Fatalf("expected 0 duplicate catch-ups, got %d", second)
	}
	// Wait briefly for fake runs to finish so cleanup doesn't race db.Close().
	time.Sleep(150 * time.Millisecond)
}
