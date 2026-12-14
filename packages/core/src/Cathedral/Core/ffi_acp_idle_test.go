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
