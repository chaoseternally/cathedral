package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pluginSessionsTestDaemon builds a daemon over a real SQLite store with
// the tables the sessions/subagents plugin host services touch, plus two
// project workspaces (own/foreign) registered in the projects table.
func pluginSessionsTestDaemon(t *testing.T) (*cathedralDaemon, *sqliteStore, string, string) {
	t.Helper()
	store := newCheckpointTestStore(t)
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`,
		`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`,
		`CREATE TABLE IF NOT EXISTS roles ( id TEXT PRIMARY KEY, name TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL, system_prompt TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', policy_overrides_json TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL )`,
		`CREATE TABLE IF NOT EXISTS subagent_tasks ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL, role_snapshot_json TEXT NOT NULL, prompt TEXT NOT NULL, status TEXT NOT NULL, result_text TEXT NOT NULL DEFAULT '', error_text TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, started_at TEXT NOT NULL DEFAULT '', finished_at TEXT NOT NULL DEFAULT '', delivered INTEGER NOT NULL DEFAULT 0, notification_pending INTEGER NOT NULL DEFAULT 0 )`,
		`CREATE TABLE IF NOT EXISTS projects ( id TEXT PRIMARY KEY, name TEXT NOT NULL, root_path TEXT NOT NULL UNIQUE, layout_json TEXT NOT NULL DEFAULT '', last_opened_at TEXT NOT NULL )`,
		`CREATE TABLE IF NOT EXISTS tool_logs ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL, tool_name TEXT NOT NULL DEFAULT '', effect_kind TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '', output TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '' )`,
	}
	for _, stmt := range ddl {
		if _, err := store.db.Exec(stmt); err != nil {
			t.Fatalf("create schema %s: %v", stmt, err)
		}
	}
	if err := store.ensureSessionWorktreeColumns(); err != nil {
		t.Fatal(err)
	}
	ownWS := t.TempDir()
	foreignWS := t.TempDir()
	for id, root := range map[string]string{"proj_own": ownWS, "proj_foreign": foreignWS} {
		if _, err := store.db.Exec(
			"INSERT INTO projects(id, name, root_path, last_opened_at) VALUES(?,?,?,?)",
			id, id, root, "2026-01-01T00:00:00Z",
		); err != nil {
			t.Fatalf("insert project %s: %v", id, err)
		}
	}
	d := &cathedralDaemon{
		store:           store,
		hub:             newWSHub(),
		workspaceDir:    ownWS,
		fakeLLM:         true,
		approvals:       map[string]*pendingApproval{},
		activeTurns:     map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
		subagentCancels: map[string]context.CancelFunc{},
		subagentWaits:   map[string]int{},
		subagentLimit:   4,
	}
	d.plugins = newPluginPool(d)
	return d, store, ownWS, foreignWS
}

func pluginSessionsProc(d *cathedralDaemon, projectID string, caps []string) *pluginProcess {
	return &pluginProcess{
		daemon: d,
		cfg: pluginLaunchConfig{
			ProjectID:    projectID,
			PluginID:     "demo-plugin",
			Capabilities: caps,
		},
	}
}

func seedPluginSession(t *testing.T, store *sqliteStore, id string, workspace string, sourceWorkspace string, provider string, model string, createdAt string) {
	t.Helper()
	if _, err := store.db.Exec(
		"INSERT INTO sessions(id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at, source_workspace) VALUES(?,?,?,?,?,?,?,?,?)",
		id, workspace, "title-"+id, provider, model, "{}", "", createdAt, sourceWorkspace,
	); err != nil {
		t.Fatalf("seed session %s: %v", id, err)
	}
}

// seedPluginSessions creates the own/foreign/worktree fixture sessions.
func seedPluginSessions(t *testing.T, store *sqliteStore, ownWS string, foreignWS string) {
	t.Helper()
	seedPluginSession(t, store, "ses_own", ownWS, "", "fake", "fake-default", "2026-01-01T00:00:01Z")
	seedPluginSession(t, store, "ses_foreign", foreignWS, "", "fake", "fake-default", "2026-01-01T00:00:02Z")
	seedPluginSession(t, store, "ses_worktree", filepath.Join(foreignWS, "wt"), ownWS, "fake", "fake-default", "2026-01-01T00:00:03Z")
	seedPluginSession(t, store, "ses_legacy", filepath.Base(ownWS), "", "fake", "fake-default", "2026-01-01T00:00:04Z")
}

func decodePluginResult(t *testing.T, result any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode result %s: %v", raw, err)
	}
	return out
}

func sessionIDs(t *testing.T, result any) []string {
	t.Helper()
	out := decodePluginResult(t, result)
	raw, _ := json.Marshal(out["sessions"])
	var sessions []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &sessions); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	ids := []string{}
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	return ids
}

func expectRPCCode(t *testing.T, result any, rpcErr *pluginRPCError, code int, context string) {
	t.Helper()
	if result != nil || rpcErr == nil {
		t.Fatalf("%s: result=%v err=%v, want denial code %d", context, result, rpcErr, code)
	}
	if rpcErr.Code != code {
		t.Fatalf("%s: code=%d message=%q, want %d", context, rpcErr.Code, rpcErr.Message, code)
	}
}

var allPluginCaps = []string{"sessions_read", "sessions_write", "subagent"}

func TestPluginSessionsCapabilityGates(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)

	readOnly := pluginSessionsProc(d, "proj_own", []string{"sessions_read"})
	writeOnly := pluginSessionsProc(d, "proj_own", []string{"sessions_write"})
	noCaps := pluginSessionsProc(d, "proj_own", nil)

	params := json.RawMessage(`{"session_id":"ses_own","content":"hi","role":"worker","prompt":"hi","task_id":"sub_x"}`)
	for _, method := range []string{"sessions/list", "sessions/get", "sessions/messages"} {
		_, rpcErr := noCaps.handleCallback(method, params)
		if rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s without sessions_read: err=%v, want -32001", method, rpcErr)
		}
		_, rpcErr = writeOnly.handleCallback(method, params)
		if rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s with only sessions_write: err=%v, want -32001", method, rpcErr)
		}
	}
	for _, method := range []string{"sessions/create", "sessions/send"} {
		_, rpcErr := noCaps.handleCallback(method, params)
		if rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s without sessions_write: err=%v, want -32001", method, rpcErr)
		}
		_, rpcErr = readOnly.handleCallback(method, params)
		if rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s with only sessions_read: err=%v, want -32001", method, rpcErr)
		}
	}
	for _, method := range []string{"subagents/spawn", "subagents/cancel", "subagents/wait"} {
		_, rpcErr := noCaps.handleCallback(method, params)
		if rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s without subagent capability: err=%v, want -32001", method, rpcErr)
		}
		// sessions_read+sessions_write do not imply the subagent capability.
		_, rpcErr = pluginSessionsProc(d, "proj_own", []string{"sessions_read", "sessions_write"}).handleCallback(method, params)
		if rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s with sessions caps only: err=%v, want -32001", method, rpcErr)
		}
	}
}

func TestPluginSubagentsDisabledGate(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('cathedral-subagents', 0)`); err != nil {
		t.Fatal(err)
	}
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)
	params := json.RawMessage(`{"session_id":"ses_own","role":"worker","prompt":"hi","task_id":"sub_x"}`)
	for _, method := range []string{"subagents/spawn", "subagents/cancel", "subagents/wait"} {
		result, rpcErr := proc.handleCallback(method, params)
		expectRPCCode(t, result, rpcErr, -32001, method+" with plugin disabled")
		if !strings.Contains(rpcErr.Message, "disabled") {
			t.Fatalf("%s message=%q, want disabled denial", method, rpcErr.Message)
		}
	}
}

func TestPluginSessionsCreateListGetMessages(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)

	// create: workspace is forced to the plugin's project root.
	result, rpcErr := proc.handleCallback("sessions/create", json.RawMessage(`{"title":"made by plugin","provider":"fake","model":"fake-default"}`))
	if rpcErr != nil {
		t.Fatalf("create: %v", rpcErr)
	}
	created := decodePluginResult(t, result)["session"].(map[string]any)
	createdID, _ := created["id"].(string)
	if createdID == "" || created["workspace"] != filepath.Clean(ownWS) || created["title"] != "made by plugin" {
		t.Fatalf("created session = %v, want own workspace %s", created, ownWS)
	}
	if row, err := store.getSession(createdID); err != nil || row == nil || row.Workspace != filepath.Clean(ownWS) {
		t.Fatalf("persisted created session = %+v err=%v", row, err)
	}

	// list: own sessions (incl. the worktree one via source_workspace and
	// the just-created one), never the foreign one.
	result, rpcErr = proc.handleCallback("sessions/list", json.RawMessage(`{}`))
	if rpcErr != nil {
		t.Fatalf("list: %v", rpcErr)
	}
	ids := sessionIDs(t, result)
	want := map[string]bool{"ses_own": true, "ses_worktree": true, createdID: true}
	for _, id := range ids {
		if id == "ses_foreign" {
			t.Fatalf("list leaked foreign session: %v", ids)
		}
		delete(want, id)
	}
	if len(want) != 0 {
		t.Fatalf("list = %v, missing %v", ids, want)
	}

	// get.
	result, rpcErr = proc.handleCallback("sessions/get", json.RawMessage(`{"session_id":"ses_own"}`))
	if rpcErr != nil {
		t.Fatalf("get: %v", rpcErr)
	}
	if got := decodePluginResult(t, result)["session"].(map[string]any); got["id"] != "ses_own" {
		t.Fatalf("get session = %v, want ses_own", got)
	}

	// messages.
	if err := store.insertMessage(messageRecord{
		ID: "msg_plugin_1", SessionID: "ses_own", ParentID: "", Author: "user",
		Content: "hello from plugin test", CreatedAt: "2026-01-01T00:01:00Z", Status: "done",
	}); err != nil {
		t.Fatal(err)
	}
	result, rpcErr = proc.handleCallback("sessions/messages", json.RawMessage(`{"session_id":"ses_own"}`))
	if rpcErr != nil {
		t.Fatalf("messages: %v", rpcErr)
	}
	raw, _ := json.Marshal(decodePluginResult(t, result)["messages"])
	var messages []struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &messages); err != nil || len(messages) != 1 || messages[0].Content != "hello from plugin test" {
		t.Fatalf("messages = %s err=%v", raw, err)
	}

	// A plugin launched without a project inherits the daemon workspace,
	// legacy basename sessions included.
	legacyProc := pluginSessionsProc(d, "", allPluginCaps)
	result, rpcErr = legacyProc.handleCallback("sessions/get", json.RawMessage(`{"session_id":"ses_legacy"}`))
	if rpcErr != nil {
		t.Fatalf("legacy get with daemon-workspace plugin: %v", rpcErr)
	}
	if got := decodePluginResult(t, result)["session"].(map[string]any); got["id"] != "ses_legacy" {
		t.Fatalf("legacy session = %v, want ses_legacy", got)
	}
}

func TestPluginSessionsCrossWorkspaceDenied(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)

	cases := []struct {
		method string
		params string
	}{
		{"sessions/get", `{"session_id":"ses_foreign"}`},
		{"sessions/messages", `{"session_id":"ses_foreign"}`},
		{"sessions/send", `{"session_id":"ses_foreign","content":"intruder"}`},
		{"sessions/create", `{"workspace":"` + foreignWS + `"}`},
		{"sessions/list", `{"workspace":"` + foreignWS + `"}`},
	}
	for _, tc := range cases {
		result, rpcErr := proc.handleCallback(tc.method, json.RawMessage(tc.params))
		expectRPCCode(t, result, rpcErr, -32001, tc.method+" cross-workspace")
	}
	// The denied send must not have queued anything on the foreign session.
	if items, err := store.listSessionQueueItems("ses_foreign"); err != nil || len(items) != 0 {
		t.Fatalf("foreign queue = %+v err=%v, want empty", items, err)
	}
	// Unknown sessions are params errors, not permission leaks.
	result, rpcErr := proc.handleCallback("sessions/get", json.RawMessage(`{"session_id":"ses_missing"}`))
	expectRPCCode(t, result, rpcErr, -32602, "sessions/get missing session")
}

func TestPluginSessionsSendQueuesThroughValidation(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	seedPluginSession(t, store, "ses_nomodel", ownWS, "", "", "", "2026-01-01T00:00:05Z")
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)

	result, rpcErr := proc.handleCallback("sessions/send", json.RawMessage(`{"session_id":"ses_own","content":"please continue"}`))
	if rpcErr != nil {
		t.Fatalf("send: %v", rpcErr)
	}
	out := decodePluginResult(t, result)
	if out["ok"] != true || out["status"] != "queued" || out["session_id"] != "ses_own" {
		t.Fatalf("send result = %v, want queued ok for ses_own", out)
	}
	items, err := store.listSessionQueueItems("ses_own")
	if err != nil || len(items) != 1 || items[0].Content != "please continue" {
		t.Fatalf("queue items = %+v err=%v, want the sent content queued", items, err)
	}

	// Empty content is a params error and queues nothing.
	result, rpcErr = proc.handleCallback("sessions/send", json.RawMessage(`{"session_id":"ses_own","content":"  "}`))
	expectRPCCode(t, result, rpcErr, -32602, "sessions/send empty content")

	// A session without a usable model fails model validation up front
	// instead of queueing a turn the turn shell would reject.
	result, rpcErr = proc.handleCallback("sessions/send", json.RawMessage(`{"session_id":"ses_nomodel","content":"hi"}`))
	expectRPCCode(t, result, rpcErr, -32602, "sessions/send invalid model")
	if items, _ := store.listSessionQueueItems("ses_nomodel"); len(items) != 0 {
		t.Fatalf("nomodel queue = %+v, want empty", items)
	}
}

func seedPluginRole(t *testing.T, store *sqliteStore) {
	t.Helper()
	if _, err := store.db.Exec(
		"INSERT INTO roles(id, name, provider, model, system_prompt, thinking, policy_overrides_json, created_at) VALUES(?,?,?,?,?,?,?,?)",
		"role_1", "worker", "fake", "fake-default", "", "", "[]", "2026-01-01T00:00:00Z",
	); err != nil {
		t.Fatalf("seed role: %v", err)
	}
}

func seedPluginTask(t *testing.T, store *sqliteStore, id string, sessionID string, status string) {
	t.Helper()
	task := subagentTaskRecord{
		ID:           id,
		SessionID:    sessionID,
		RoleSnapshot: roleRecord{ID: "role_1", Name: "worker", Provider: "fake", Model: "fake-default", PolicyOverrides: []roleOverride{}},
		Prompt:       "seeded task",
		Status:       status,
		CreatedAt:    "2026-01-01T00:02:00Z",
		Delivered:    true,
	}
	if status == "done" {
		task.ResultText = "seeded result"
		task.FinishedAt = "2026-01-01T00:02:30Z"
	}
	if err := store.createSubagentTask(task); err != nil {
		t.Fatalf("seed task %s: %v", id, err)
	}
}

func TestPluginSubagentsSpawnWaitAndCancel(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	seedPluginRole(t, store)
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)

	result, rpcErr := proc.handleCallback("subagents/spawn", json.RawMessage(`{"session_id":"ses_own","role":"worker","prompt":"do the thing"}`))
	if rpcErr != nil {
		t.Fatalf("spawn: %v", rpcErr)
	}
	out := decodePluginResult(t, result)
	taskID, _ := out["task_id"].(string)
	if taskID == "" || out["depth"] != float64(1) {
		t.Fatalf("spawn result = %v, want task_id and depth 1", out)
	}
	task, err := store.getSubagentTask(taskID)
	if err != nil || task == nil || task.SessionID != "ses_own" || task.Prompt != "do the thing" {
		t.Fatalf("persisted task = %+v err=%v", task, err)
	}

	// Wait until the fake run settles, then wait through the callback.
	deadline := time.Now().Add(10 * time.Second)
	for {
		task, _ = store.getSubagentTask(taskID)
		if task != nil && task.Status != "running" && task.Status != "queued" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("spawned task never settled: %+v", task)
		}
		time.Sleep(50 * time.Millisecond)
	}
	result, rpcErr = proc.handleCallback("subagents/wait", json.RawMessage(`{"session_id":"ses_own","task_id":"`+taskID+`"}`))
	if rpcErr != nil {
		t.Fatalf("wait: %v", rpcErr)
	}
	waitOut := decodePluginResult(t, result)
	if waitOut["ok"] != true || !strings.Contains(waitOut["result"].(string), taskID) {
		t.Fatalf("wait result = %v, want summary mentioning %s", waitOut, taskID)
	}

	// Cancel a queued task: deterministic, no goroutine behind it.
	seedPluginTask(t, store, "sub_queued", "ses_own", "queued")
	result, rpcErr = proc.handleCallback("subagents/cancel", json.RawMessage(`{"session_id":"ses_own","task_id":"sub_queued"}`))
	if rpcErr != nil {
		t.Fatalf("cancel: %v", rpcErr)
	}
	if got, _ := store.getSubagentTask("sub_queued"); got == nil || got.Status != "cancelled" {
		t.Fatalf("cancelled task = %+v, want cancelled", got)
	}
}

func TestPluginSubagentsSpawnRoleAndSessionValidation(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	seedPluginRole(t, store)
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)

	result, rpcErr := proc.handleCallback("subagents/spawn", json.RawMessage(`{"session_id":"ses_own","role":"no-such-role","prompt":"hi"}`))
	expectRPCCode(t, result, rpcErr, -32602, "spawn unknown role")

	result, rpcErr = proc.handleCallback("subagents/spawn", json.RawMessage(`{"role":"worker","prompt":"hi"}`))
	expectRPCCode(t, result, rpcErr, -32602, "spawn without session_id")

	result, rpcErr = proc.handleCallback("subagents/spawn", json.RawMessage(`{"session_id":"ses_foreign","role":"worker","prompt":"hi"}`))
	expectRPCCode(t, result, rpcErr, -32001, "spawn into foreign session")

	tasks, err := store.listAllSubagentTasks(10)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("tasks after denied spawns = %+v err=%v, want none", tasks, err)
	}
}

func TestPluginSubagentsSpawnPolicyDenyAndAsk(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	seedPluginRole(t, store)
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)
	spawnParams := json.RawMessage(`{"session_id":"ses_own","role":"worker","prompt":"hi"}`)
	setPolicy := func(level string) {
		t.Helper()
		raw := `{"fs_read":"allow","fs_write":"ask","shell":"ask","net":"deny","mcp":"ask","subagent":"` + level + `","use_bwrap":false}`
		if err := store.setSetting("policy_profile", raw); err != nil {
			t.Fatal(err)
		}
	}

	setPolicy("deny")
	result, rpcErr := proc.handleCallback("subagents/spawn", spawnParams)
	expectRPCCode(t, result, rpcErr, -32001, "spawn policy deny")
	if tasks, _ := store.listAllSubagentTasks(10); len(tasks) != 0 {
		t.Fatalf("tasks after policy deny = %+v, want none", tasks)
	}

	// `ask` parks on the approval gate; rejecting it (as the user would in
	// the UI) denies the spawn without creating a task.
	setPolicy("ask")
	type spawnOutcome struct {
		rpcErr *pluginRPCError
	}
	done := make(chan spawnOutcome, 1)
	go func() {
		_, err := proc.handleCallback("subagents/spawn", spawnParams)
		done <- spawnOutcome{err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		d.approvalMu.Lock()
		pending := make([]*pendingApproval, 0, len(d.approvals))
		for _, ap := range d.approvals {
			pending = append(pending, ap)
		}
		d.approvalMu.Unlock()
		if len(pending) == 1 {
			if pending[0].Effect != "subagent" {
				t.Fatalf("approval effect = %q, want subagent", pending[0].Effect)
			}
			pending[0].ch <- false
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("spawn with ask policy never reached the approval gate")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case outcome := <-done:
		if outcome.rpcErr == nil || outcome.rpcErr.Code != -32001 {
			t.Fatalf("ask-rejected spawn err = %v, want -32001", outcome.rpcErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ask-rejected spawn never returned")
	}
	if tasks, _ := store.listAllSubagentTasks(10); len(tasks) != 0 {
		t.Fatalf("tasks after ask rejection = %+v, want none", tasks)
	}
}

func TestPluginSubagentsCancelWaitOwnership(t *testing.T) {
	d, store, ownWS, foreignWS := pluginSessionsTestDaemon(t)
	seedPluginSessions(t, store, ownWS, foreignWS)
	seedPluginTask(t, store, "sub_own_done", "ses_own", "done")
	seedPluginTask(t, store, "sub_foreign_done", "ses_foreign", "done")
	proc := pluginSessionsProc(d, "proj_own", allPluginCaps)

	// Cancel: a foreign task (and a task addressed through a foreign
	// session) is denied; an own task addressed through the wrong own
	// session is denied too.
	result, rpcErr := proc.handleCallback("subagents/cancel", json.RawMessage(`{"session_id":"ses_foreign","task_id":"sub_foreign_done"}`))
	expectRPCCode(t, result, rpcErr, -32001, "cancel foreign task")
	result, rpcErr = proc.handleCallback("subagents/cancel", json.RawMessage(`{"task_id":"sub_foreign_done"}`))
	expectRPCCode(t, result, rpcErr, -32001, "cancel foreign task without session_id")
	result, rpcErr = proc.handleCallback("subagents/cancel", json.RawMessage(`{"session_id":"ses_worktree","task_id":"sub_own_done"}`))
	expectRPCCode(t, result, rpcErr, -32001, "cancel task of another own session")

	// Wait: foreign session scope and mismatched session are denied; the
	// happy path returns the seeded result.
	result, rpcErr = proc.handleCallback("subagents/wait", json.RawMessage(`{"session_id":"ses_foreign","task_id":"sub_foreign_done"}`))
	expectRPCCode(t, result, rpcErr, -32001, "wait foreign session")
	result, rpcErr = proc.handleCallback("subagents/wait", json.RawMessage(`{"session_id":"ses_worktree","task_id":"sub_own_done"}`))
	expectRPCCode(t, result, rpcErr, -32001, "wait task of another own session")
	result, rpcErr = proc.handleCallback("subagents/wait", json.RawMessage(`{"session_id":"ses_own","task_id":"sub_own_done"}`))
	if rpcErr != nil {
		t.Fatalf("wait own done task: %v", rpcErr)
	}
	if out := decodePluginResult(t, result); !strings.Contains(out["result"].(string), "seeded result") {
		t.Fatalf("wait result = %v, want seeded result summary", out)
	}

	result, rpcErr = proc.handleCallback("subagents/wait", json.RawMessage(`{"session_id":"ses_own","task_id":"sub_missing"}`))
	expectRPCCode(t, result, rpcErr, -32602, "wait missing task")
	result, rpcErr = proc.handleCallback("subagents/cancel", json.RawMessage(`{"session_id":"ses_own","task_id":"sub_missing"}`))
	expectRPCCode(t, result, rpcErr, -32602, "cancel missing task")
}
