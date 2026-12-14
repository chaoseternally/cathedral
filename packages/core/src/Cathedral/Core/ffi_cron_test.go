package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

// --- Cron runs: fake-provider execution recording, headless permission
// modes, cancellation, role resolution and daemon-restart recovery. ---

func newCronTestDaemon(t *testing.T) (*cathedralDaemon, *sqliteStore, string) {
	t.Helper()
	store, err := newSQLiteStore(filepath.Join(t.TempDir(), "cron.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.close() })
	ws := t.TempDir()
	d := &cathedralDaemon{
		store:           store,
		hub:             newWSHub(),
		workspaceDir:    ws,
		fakeLLM:         true,
		cronSched:       cron.New(),
		cronEntries:     map[string]cron.EntryID{},
		activeCronRuns:  map[string]*activeCronRun{},
		activeTurns:     map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
	}
	return d, store, ws
}

func seedCronRow(t *testing.T, store *sqliteStore, c cronRecord) cronRecord {
	t.Helper()
	if c.CreatedAt == "" {
		c.CreatedAt = "2026-01-01T00:00:00Z"
	}
	if err := store.upsertCron(c); err != nil {
		t.Fatalf("seed cron: %v", err)
	}
	return c
}

func waitForCronRunStatus(t *testing.T, store *sqliteStore, runID, want string, timeout time.Duration) cronRunRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		run, ok, err := store.getCronRun(runID)
		if err != nil {
			t.Fatalf("get cron run: %v", err)
		}
		if ok && run.Status == want {
			return run
		}
		time.Sleep(25 * time.Millisecond)
	}
	run, ok, _ := store.getCronRun(runID)
	t.Fatalf("cron run %s never reached %q (last=%+v ok=%v)", runID, want, run, ok)
	return cronRunRecord{}
}

func TestCronNextRun(t *testing.T) {
	for _, schedule := range []string{"0 3 * * *", "@daily"} {
		next, ok := cronNextRun(schedule)
		if !ok {
			t.Fatalf("cronNextRun(%q) must parse", schedule)
		}
		when, err := time.Parse(time.RFC3339, next)
		if err != nil {
			t.Fatalf("cronNextRun(%q) = %q, not RFC3339: %v", schedule, next, err)
		}
		if !when.After(time.Now().Add(-time.Second)) {
			t.Fatalf("next run %s must be in the future", next)
		}
	}
	for _, schedule := range []string{"", "bogus", "0 3 * *"} {
		if next, ok := cronNextRun(schedule); ok {
			t.Fatalf("cronNextRun(%q) = %q, must not parse", schedule, next)
		}
	}
}

func TestCronRunFakeExecutionRecorded(t *testing.T) {
	d, store, ws := newCronTestDaemon(t)
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello cron"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "nightly", Schedule: "0 3 * * *",
		Prompt: "say hello cron", Workspace: ws,
		Provider: "fake", Model: "fake-default",
		PermissionMode: "read_only", Enabled: true,
	})

	runID, err := d.startCronRun(c, "manual")
	if err != nil {
		t.Fatalf("startCronRun: %v", err)
	}
	// The running row and last_run_at are visible synchronously.
	running, ok, err := store.getCronRun(runID)
	if err != nil || !ok {
		t.Fatalf("run row must be persisted at start (ok=%v err=%v)", ok, err)
	}
	if running.Status != "running" || running.Trigger != "manual" {
		t.Fatalf("fresh run = %+v, want running/manual", running)
	}
	cronRow, err := store.getCron(running.CronID)
	if err != nil || cronRow == nil {
		t.Fatalf("get cron: %v", err)
	}
	if cronRow.LastRunAt != running.StartedAt {
		t.Fatalf("last_run_at = %q, want run start %q", cronRow.LastRunAt, running.StartedAt)
	}

	run := waitForCronRunStatus(t, store, runID, "done", 10*time.Second)
	if !strings.Contains(run.Content, "say hello cron") {
		t.Fatalf("run content %q must echo the prompt", run.Content)
	}
	if strings.TrimSpace(run.ThinkingText) == "" {
		t.Fatal("run thinking_text must be recorded")
	}
	if run.ErrorText != "" || run.FinishedAt == "" {
		t.Fatalf("done run must have no error and a finished_at: %+v", run)
	}
	if run.Provider != "fake" || run.Model != "fake-default" || run.PermissionMode != "read_only" {
		t.Fatalf("run executor snapshot = %+v", run)
	}
	if run.InputTokens <= 0 || run.OutputTokens <= 0 {
		t.Fatalf("run tokens must be recorded: in=%d out=%d", run.InputTokens, run.OutputTokens)
	}
	foundText := false
	for _, part := range run.Parts {
		if part.PartType == "text" && strings.Contains(part.Text, "say hello cron") {
			foundText = true
		}
		if part.ToolCalls == nil {
			t.Fatalf("part %+v must carry a tool_calls array, not null", part)
		}
	}
	if !foundText {
		t.Fatalf("run parts %+v must contain the answer text part", run.Parts)
	}
	if len(run.ToolCalls) != 0 {
		t.Fatalf("fake run must record no tool calls, got %+v", run.ToolCalls)
	}
	// The wire shape: parsed arrays, never null or a JSON string.
	raw, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"tool_calls":[]`) {
		t.Fatalf("run JSON must carry tool_calls as []: %s", raw)
	}
	if !strings.Contains(string(raw), `"parts":[{`) {
		t.Fatalf("run JSON must carry parts as an array of parts: %s", raw)
	}
}

func cronTestContext(d *cathedralDaemon, runID, ws, mode string, overrides map[string]string) context.Context {
	runtime := &cronRuntime{runID: runID, cronID: "cron_1", workspace: ws, permissionMode: mode, overrides: overrides}
	d.cronRunMu.Lock()
	d.ensureCronRunMapsLocked()
	d.activeCronRuns[runID] = &activeCronRun{id: runID, cronID: "cron_1", workspace: ws, runtime: runtime}
	d.cronRunMu.Unlock()
	return context.WithValue(context.Background(), cronContextKey{}, runtime)
}

func TestCronPermissionReadOnly(t *testing.T) {
	d, _, ws := newCronTestDaemon(t)
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello cron"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := cronTestContext(d, "cronrun_ro", ws, "read_only", map[string]string{})

	out, err := d.executeToolWithCallID(ctx, "cronrun_ro", "c_read", "read", map[string]string{"path": "hello.txt"})
	if err != nil || !strings.Contains(out, "hello cron") {
		t.Fatalf("read_only must allow fs_read tools: out=%q err=%v", out, err)
	}
	if _, err := d.executeToolWithCallID(ctx, "cronrun_ro", "c_glob", "glob", map[string]string{"pattern": "*.txt"}); err != nil {
		t.Fatalf("read_only must allow glob: %v", err)
	}
	if _, err := d.executeToolWithCallID(ctx, "cronrun_ro", "c_write", "write", map[string]string{"path": "new.txt", "content": "x"}); err == nil {
		t.Fatal("read_only must deny fs_write")
	}
	if _, statErr := os.Stat(filepath.Join(ws, "new.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("denied write must not create the file (stat err=%v)", statErr)
	}
	if _, err := d.executeToolWithCallID(ctx, "cronrun_ro", "c_shell", "shell", map[string]string{"command": "echo hi"}); err == nil {
		t.Fatal("read_only must deny shell without asking")
	}
	if _, err := d.executeToolWithCallID(ctx, "cronrun_ro", "c_spawn", "subagent_spawn", map[string]string{"role": "r", "prompt": "p"}); err == nil {
		t.Fatal("read_only must deny subagent tools")
	}
}

func TestCronPermissionWorkspaceAuto(t *testing.T) {
	d, store, ws := newCronTestDaemon(t)
	// Keep the shell on the plain path (no bwrap in the test sandbox) with
	// the default ask levels the mode must auto-allow.
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`); err != nil {
		t.Fatalf("create settings: %v", err)
	}
	if err := store.setSetting("policy_profile", `{"fs_read":"allow","fs_write":"ask","shell":"ask","net":"deny","mcp":"ask","subagent":"allow","use_bwrap":false}`); err != nil {
		t.Fatalf("set policy profile: %v", err)
	}
	ctx := cronTestContext(d, "cronrun_auto", ws, "workspace_auto", map[string]string{})

	// Default policy asks for fs_write/shell: headless, ask becomes allow.
	if _, err := d.executeToolWithCallID(ctx, "cronrun_auto", "c_write", "write", map[string]string{"path": "made.txt", "content": "made"}); err != nil {
		t.Fatalf("workspace_auto must allow writes inside the workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "made.txt")); err != nil {
		t.Fatalf("write must land in the cron workspace: %v", err)
	}
	out, err := d.executeToolWithCallID(ctx, "cronrun_auto", "c_shell", "shell", map[string]string{"command": "echo hi-auto"})
	if err != nil || !strings.Contains(out, "hi-auto") {
		t.Fatalf("workspace_auto must allow shell: out=%q err=%v", out, err)
	}

	// An explicit deny (here via role overrides) stays denied.
	denyCtx := cronTestContext(d, "cronrun_auto_deny", ws, "workspace_auto", map[string]string{"fs_write": "deny"})
	if _, err := d.executeToolWithCallID(denyCtx, "cronrun_auto_deny", "c_write2", "write", map[string]string{"path": "nope.txt", "content": "x"}); err == nil {
		t.Fatal("explicit deny must stay denied in workspace_auto")
	}
}

func TestCronReadOnlyToolOffering(t *testing.T) {
	ctx := context.WithValue(context.Background(), cronContextKey{}, &cronRuntime{permissionMode: "read_only"})
	names := []string{}
	for _, tool := range builtInOpenAIToolsFor(ctx) {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		names = append(names, name)
	}
	for _, name := range names {
		if !isReadOnlyTool(name) {
			t.Fatalf("read-only cron must not be offered mutating tool %q (offered %v)", name, names)
		}
	}
	if len(names) == 0 {
		t.Fatal("read-only cron must still be offered the read tools")
	}
}

func TestCronRunCancellation(t *testing.T) {
	d, store, ws := newCronTestDaemon(t)
	c := seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "long", Schedule: "0 3 * * *",
		Prompt: strings.Repeat("word ", 400), Workspace: ws,
		Provider: "fake", Model: "fake-default", Enabled: true,
	})
	runID, err := d.startCronRun(c, "manual")
	if err != nil {
		t.Fatalf("startCronRun: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if !d.cancelCronRunByID(runID) {
		t.Fatal("cancel of an active run must report true")
	}
	run := waitForCronRunStatus(t, store, runID, "cancelled", 10*time.Second)
	if run.ErrorText == "" {
		t.Fatalf("cancelled run must carry an error_text: %+v", run)
	}
	if d.cancelCronRunByID(runID) {
		t.Fatal("cancel after the run unregistered must report false")
	}
}

func TestCronRunRoleResolution(t *testing.T) {
	d, store, ws := newCronTestDaemon(t)
	if _, err := store.db.Exec(`CREATE TABLE roles ( id TEXT PRIMARY KEY, name TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL, system_prompt TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', policy_overrides_json TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL )`); err != nil {
		t.Fatalf("create roles: %v", err)
	}
	if _, err := store.db.Exec(
		"INSERT INTO roles(id, name, provider, model, system_prompt, thinking, policy_overrides_json, created_at) VALUES(?,?,?,?,?,?,?,?)",
		"role_1", "reader", "fake", "fake-alt", "ROLE PROMPT", "medium", "[]", "2026-01-01T00:00:00Z",
	); err != nil {
		t.Fatalf("seed role: %v", err)
	}
	c := seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "role job", Schedule: "0 3 * * *",
		Prompt: "role says hi", RoleID: "role_1", Workspace: ws, Enabled: true,
	})
	runID, err := d.startCronRun(c, "schedule")
	if err != nil {
		t.Fatalf("startCronRun: %v", err)
	}
	run := waitForCronRunStatus(t, store, runID, "done", 10*time.Second)
	if run.Provider != "fake" || run.Model != "fake-alt" {
		t.Fatalf("run must snapshot the role executor: provider=%q model=%q", run.Provider, run.Model)
	}
	if run.Thinking != "medium" || !strings.Contains(run.ThinkingText, "thinking=medium") {
		t.Fatalf("run must use the role thinking mode: thinking=%q text=%q", run.Thinking, run.ThinkingText)
	}
	if run.Trigger != "schedule" {
		t.Fatalf("trigger = %q, want schedule", run.Trigger)
	}
}

func TestCronRunMissingRoleFails(t *testing.T) {
	d, store, ws := newCronTestDaemon(t)
	c := seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "bad role", Schedule: "0 3 * * *",
		Prompt: "hi", RoleID: "role_missing", Workspace: ws, Enabled: true,
	})
	runID, err := d.startCronRun(c, "manual")
	if err != nil {
		t.Fatalf("startCronRun: %v", err)
	}
	run := waitForCronRunStatus(t, store, runID, "failed", 10*time.Second)
	if !strings.Contains(run.ErrorText, "role") {
		t.Fatalf("failed run must name the role problem: %+v", run)
	}
}

func TestFailRunningCronRunsOnRestart(t *testing.T) {
	_, store, ws := newCronTestDaemon(t)
	seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "nightly", Schedule: "0 3 * * *",
		Prompt: "hi", Workspace: ws, Enabled: true,
	})
	if err := store.upsertCronRun(cronRunRecord{
		ID: "cronrun_left", CronID: "cron_1", Status: "running", Trigger: "schedule",
		Prompt: "hi", StartedAt: "2026-01-01T00:00:00Z",
		ToolCalls: []toolCallLog{}, Parts: []messagePartRecord{},
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	if err := store.failRunningCronRuns("daemon restarted"); err != nil {
		t.Fatalf("failRunningCronRuns: %v", err)
	}
	run, ok, err := store.getCronRun("cronrun_left")
	if err != nil || !ok {
		t.Fatalf("get run: ok=%v err=%v", ok, err)
	}
	if run.Status != "failed" || run.ErrorText != "daemon restarted" || run.FinishedAt == "" {
		t.Fatalf("leftover run must settle as failed/daemon restarted: %+v", run)
	}
}

func TestCronRunRoundTripToolsAndParts(t *testing.T) {
	_, store, ws := newCronTestDaemon(t)
	seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "nightly", Schedule: "0 3 * * *",
		Prompt: "hi", Workspace: ws, Enabled: true,
	})
	call := toolCallLog{CallID: "c1", Tool: "read", Detail: "hello.txt", Arguments: `{"path":"hello.txt"}`, Status: "ok", Output: "hello"}
	run := cronRunRecord{
		ID: "cronrun_1", CronID: "cron_1", Status: "done", Trigger: "manual",
		Workspace: ws, Provider: "fake", Model: "fake-default", PermissionMode: "workspace_auto",
		Prompt: "hi", ThinkingText: "thought", Content: "answer",
		ToolCalls: []toolCallLog{call},
		Parts: []messagePartRecord{
			{PartType: "thinking", Text: "thought"},
			{PartType: "tools", ToolCalls: []toolCallLog{call}},
			{PartType: "text", Text: "answer"},
		},
		InputTokens: 11, OutputTokens: 22, DurationMs: 33,
		StartedAt: "2026-01-01T00:00:01Z", FinishedAt: "2026-01-01T00:00:02Z",
	}
	if err := store.upsertCronRun(run); err != nil {
		t.Fatalf("upsert run: %v", err)
	}
	if err := store.upsertCronRun(cronRunRecord{
		ID: "cronrun_2", CronID: "cron_1", Status: "failed", Trigger: "schedule",
		StartedAt: "2026-01-01T00:00:05Z", ToolCalls: []toolCallLog{}, Parts: []messagePartRecord{},
	}); err != nil {
		t.Fatalf("upsert newer run: %v", err)
	}

	got, ok, err := store.getCronRun("cronrun_1")
	if err != nil || !ok {
		t.Fatalf("get run: ok=%v err=%v", ok, err)
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].Tool != "read" || got.ToolCalls[0].Output != "hello" {
		t.Fatalf("tool calls must round-trip: %+v", got.ToolCalls)
	}
	if len(got.Parts) != 3 || got.Parts[1].PartType != "tools" || len(got.Parts[1].ToolCalls) != 1 {
		t.Fatalf("parts must round-trip with tool calls inside: %+v", got.Parts)
	}
	if got.Parts[0].ToolCalls == nil {
		t.Fatal("text/thinking parts must read back with a tool_calls array")
	}
	if got.InputTokens != 11 || got.OutputTokens != 22 || got.DurationMs != 33 {
		t.Fatalf("counters must round-trip: %+v", got)
	}

	runs, err := store.listCronRuns("cron_1", 50)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 2 || runs[0].ID != "cronrun_2" || runs[1].ID != "cronrun_1" {
		t.Fatalf("runs must list newest first: %+v", runs)
	}
}

func TestCronReadOnlyRespectsExplicitFsReadDeny(t *testing.T) {
	// Role override deny wins over read_only's fs_read allowance.
	d, _, ws := newCronTestDaemon(t)
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello cron"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := cronTestContext(d, "cronrun_ro_deny", ws, "read_only", map[string]string{"fs_read": "deny"})
	if _, err := d.executeToolWithCallID(ctx, "cronrun_ro_deny", "c_read", "read", map[string]string{"path": "hello.txt"}); err == nil {
		t.Fatal("read_only must respect an explicit fs_read deny override")
	}
	if err := d.enforcePolicy(ctx, "cronrun_ro_deny", "read", "fs_read", "hello.txt"); err == nil {
		t.Fatal("enforcePolicy must deny fs_read when the role override denies it")
	}

	// Global policy deny also wins.
	d2, store2, ws2 := newCronTestDaemon(t)
	if _, err := store2.db.Exec(`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`); err != nil {
		t.Fatalf("create settings: %v", err)
	}
	if err := store2.setSetting("policy_profile", `{"fs_read":"deny","fs_write":"ask","shell":"ask","net":"deny","mcp":"ask","subagent":"allow","use_bwrap":false}`); err != nil {
		t.Fatalf("set policy profile: %v", err)
	}
	ctx2 := cronTestContext(d2, "cronrun_ro_global_deny", ws2, "read_only", map[string]string{})
	if err := d2.enforcePolicy(ctx2, "cronrun_ro_global_deny", "read", "fs_read", "hello.txt"); err == nil {
		t.Fatal("read_only must respect a global fs_read deny")
	}
	// Without a deny it still allows.
	ctx3 := cronTestContext(d2, "cronrun_ro_allow", ws2, "read_only", map[string]string{"fs_read": "allow"})
	if err := d2.enforcePolicy(ctx3, "cronrun_ro_allow", "read", "fs_read", "hello.txt"); err != nil {
		t.Fatalf("explicit fs_read allow override must allow in read_only: %v", err)
	}
}

func TestEnforcePolicyCronRuntimeForSessionFallback(t *testing.T) {
	d, _, ws := newCronTestDaemon(t)
	// read_only run registered by session id only (the MCP/ACP path):
	// a bare Background context carries no cronRuntime.
	_ = cronTestContext(d, "cronrun_fb_ro", ws, "read_only", map[string]string{})
	if runtime := d.cronRuntimeForSession("cronrun_fb_ro"); runtime == nil || runtime.permissionMode != "read_only" {
		t.Fatalf("cronRuntimeForSession must return the registered runtime: %+v", runtime)
	}
	if runtime := d.cronRuntimeForSession("cronrun_missing"); runtime != nil {
		t.Fatalf("unknown session must have no cron runtime: %+v", runtime)
	}
	if runtime := d.cronRuntimeForSession(""); runtime != nil {
		t.Fatalf("empty session must have no cron runtime: %+v", runtime)
	}
	// fs_write asks under the default policy; the fallback must deny
	// immediately (read_only) instead of parking on an approval.
	if err := d.enforcePolicy(context.Background(), "cronrun_fb_ro", "write", "fs_write", "new.txt"); err == nil {
		t.Fatal("fallback read_only runtime must deny fs_write without asking")
	}
	if err := d.enforcePolicy(context.Background(), "cronrun_fb_ro", "read", "fs_read", "hello.txt"); err != nil {
		t.Fatalf("fallback read_only runtime must allow fs_read: %v", err)
	}

	// workspace_auto fallback turns ask into allow, still headless.
	_ = cronTestContext(d, "cronrun_fb_auto", ws, "workspace_auto", map[string]string{})
	if err := d.enforcePolicy(context.Background(), "cronrun_fb_auto", "write", "fs_write", "new.txt"); err != nil {
		t.Fatalf("fallback workspace_auto runtime must auto-allow ask: %v", err)
	}
	// Explicit deny via the fallback runtime's overrides stays denied.
	_ = cronTestContext(d, "cronrun_fb_deny", ws, "workspace_auto", map[string]string{"fs_write": "deny"})
	if err := d.enforcePolicy(context.Background(), "cronrun_fb_deny", "write", "fs_write", "new.txt"); err == nil {
		t.Fatal("fallback runtime overrides must keep an explicit deny denied")
	}
}

func TestCronOutputTokensAccumulation(t *testing.T) {
	run := cronRunRecord{}
	accumulateCronUsage(&run, providerUsage{InputTokens: 100, OutputTokens: 10})
	accumulateCronUsage(&run, providerUsage{InputTokens: 150, OutputTokens: 20})
	if run.InputTokens != 150 {
		t.Fatalf("InputTokens must track the latest step's context size: %d", run.InputTokens)
	}
	if run.OutputTokens != 30 {
		t.Fatalf("OutputTokens must sum across steps, got %d want 30", run.OutputTokens)
	}
	// A step without usage resets neither counter.
	accumulateCronUsage(&run, providerUsage{})
	if run.InputTokens != 150 || run.OutputTokens != 30 {
		t.Fatalf("zero usage must not reset counters: in=%d out=%d", run.InputTokens, run.OutputTokens)
	}
}

func TestScheduledCronOverlapSkip(t *testing.T) {
	d, store, ws := newCronTestDaemon(t)
	c := seedCronRow(t, store, cronRecord{
		ID: "cron_1", Name: "nightly", Schedule: "0 3 * * *",
		Prompt: "say hello cron", Workspace: ws,
		Provider: "fake", Model: "fake-default",
		PermissionMode: "read_only", Enabled: true,
	})
	// A fake active run for this cron (registered, not executing).
	_ = cronTestContext(d, "cronrun_active", ws, "read_only", map[string]string{})
	if !d.hasActiveCronRun("cron_1") {
		t.Fatal("hasActiveCronRun must see the registered active run")
	}
	if d.hasActiveCronRun("cron_other") || d.hasActiveCronRun("") {
		t.Fatal("hasActiveCronRun must be false for other/empty cron ids")
	}
	if runID, started := d.startScheduledCronRun(c); started || runID != "" {
		t.Fatalf("scheduled run must be skipped while active: id=%q started=%v", runID, started)
	}
	if runs, err := store.listCronRuns("cron_1", 50); err != nil || len(runs) != 0 {
		t.Fatalf("skipped scheduled run must not persist a row: runs=%+v err=%v", runs, err)
	}

	// Manual runs are not skipped by the overlap guard.
	manualID, err := d.startCronRun(c, "manual")
	if err != nil {
		t.Fatalf("manual run must still start while a scheduled run is active: %v", err)
	}
	_ = waitForCronRunStatus(t, store, manualID, "done", 10*time.Second)

	// Once no run is active, the scheduled path starts again.
	d.unregisterCronRun("cronrun_active")
	if d.hasActiveCronRun("cron_1") {
		t.Fatal("hasActiveCronRun must clear after unregister")
	}
	runID, started := d.startScheduledCronRun(c)
	if !started || runID == "" {
		t.Fatalf("scheduled run must start when idle: id=%q started=%v", runID, started)
	}
	run := waitForCronRunStatus(t, store, runID, "done", 10*time.Second)
	if run.Trigger != "schedule" {
		t.Fatalf("scheduled run trigger = %q, want schedule", run.Trigger)
	}
}
