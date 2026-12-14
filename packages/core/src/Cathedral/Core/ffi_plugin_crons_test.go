package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pluginCronsTestProcess builds a fake-LLM daemon (newCronTestDaemon) and one
// plugin process over it, declaring the given capabilities.
func pluginCronsTestProcess(t *testing.T, capabilities []string) (*pluginProcess, *cathedralDaemon, *sqliteStore, string) {
	t.Helper()
	d, store, ws := newCronTestDaemon(t)
	d.plugins = newPluginPool(d)
	proc := &pluginProcess{
		daemon: d,
		cfg: pluginLaunchConfig{
			PluginID:     "demo-plugin",
			Capabilities: capabilities,
		},
	}
	return proc, d, store, ws
}

func decodeCronCallback(t *testing.T, result any, rpcErr *pluginRPCError) map[string]any {
	t.Helper()
	if rpcErr != nil {
		t.Fatalf("crons callback error %d: %s", rpcErr.Code, rpcErr.Message)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode crons result %s: %v", raw, err)
	}
	return out
}

func TestPluginCronsCapabilityGate(t *testing.T) {
	proc, _, store, _ := pluginCronsTestProcess(t, []string{"fs_read"})
	params := map[string]string{
		"crons/list":    `{}`,
		"crons/create":  `{"name":"x","schedule":"0 3 * * *","prompt":"hi"}`,
		"crons/delete":  `{"id":"cron_x"}`,
		"crons/trigger": `{"id":"cron_x"}`,
	}
	for method, body := range params {
		result, rpcErr := proc.handleCallback(method, json.RawMessage(body))
		if result != nil || rpcErr == nil {
			t.Fatalf("%s result=%v err=%v, want denial", method, result, rpcErr)
		}
		if rpcErr.Code != -32001 {
			t.Fatalf("%s code=%d, want -32001 (%s)", method, rpcErr.Code, rpcErr.Message)
		}
	}
	// The gate runs before any storage write.
	crons, err := store.listCrons()
	if err != nil {
		t.Fatal(err)
	}
	if len(crons) != 0 {
		t.Fatalf("store has %d crons after denied calls, want 0", len(crons))
	}
}

func TestPluginCronsCreateListTriggerDelete(t *testing.T) {
	proc, d, store, ws := pluginCronsTestProcess(t, []string{"cron"})

	// Another plugin's cron and a plain user cron are invisible to this plugin.
	seedCronRow(t, store, cronRecord{
		ID: "cron_other", Name: "[plugin:other-plugin] theirs", Schedule: "0 4 * * *",
		Prompt: "theirs", Workspace: ws, PermissionMode: "read_only", Enabled: true,
	})
	seedCronRow(t, store, cronRecord{
		ID: "cron_user", Name: "mine (user)", Schedule: "0 5 * * *",
		Prompt: "user prompt", Workspace: ws, PermissionMode: "read_only", Enabled: true,
	})

	result, rpcErr := proc.handleCallback("crons/create", json.RawMessage(
		`{"name":"nightly check","schedule":"0 3 * * *","prompt":"say hello from plugin",`+
			`"provider":"fake","model":"fake-default"}`))
	created := decodeCronCallback(t, result, rpcErr)
	cronRaw, ok := created["cron"].(map[string]any)
	if !ok {
		t.Fatalf("create result = %v, want a cron object", created)
	}
	id, _ := cronRaw["id"].(string)
	if id == "" || id == "cron_other" || id == "cron_user" {
		t.Fatalf("created id = %q, want a host-generated id", id)
	}
	if cronRaw["name"] != "[plugin:demo-plugin] nightly check" {
		t.Fatalf("created name = %v, want the host plugin tag prefix", cronRaw["name"])
	}
	if cronRaw["plugin_id"] != "demo-plugin" {
		t.Fatalf("created plugin_id = %v, want demo-plugin", cronRaw["plugin_id"])
	}
	if cronRaw["permission_mode"] != "read_only" {
		t.Fatalf("created permission_mode = %v, want the read_only default", cronRaw["permission_mode"])
	}
	if cronRaw["next_run_at"] == "" {
		t.Fatal("created next_run_at is empty for an enabled cron")
	}

	stored, err := store.getCron(id)
	if err != nil || stored == nil {
		t.Fatalf("stored cron: %v (err=%v)", stored, err)
	}
	if stored.Workspace != ws {
		t.Fatalf("stored workspace = %q, want the project workspace %q", stored.Workspace, ws)
	}
	if stored.Prompt != "say hello from plugin" || !stored.Enabled {
		t.Fatalf("stored cron = %+v, want the prompt and enabled", stored)
	}
	if _, scheduled := d.cronEntries[id]; !scheduled {
		t.Fatal("created cron was not added to the scheduler")
	}

	// List returns only this plugin's cron.
	result, rpcErr = proc.handleCallback("crons/list", json.RawMessage(`{}`))
	listed := decodeCronCallback(t, result, rpcErr)
	crons, ok := listed["crons"].([]any)
	if !ok || len(crons) != 1 {
		t.Fatalf("list = %v, want exactly this plugin's one cron", listed)
	}

	// Trigger starts a real (fake-provider) run.
	result, rpcErr = proc.handleCallback("crons/trigger", json.RawMessage(`{"id":"`+id+`"}`))
	triggered := decodeCronCallback(t, result, rpcErr)
	runID, _ := triggered["run_id"].(string)
	if runID == "" {
		t.Fatalf("trigger result = %v, want a run_id", triggered)
	}
	run := waitForCronRunStatus(t, store, runID, "done", 10*time.Second)
	if run.Trigger != "manual" || run.CronID != id {
		t.Fatalf("run = %+v, want a manual run of %s", run, id)
	}

	// Delete unschedules and removes the row (runs go with it); a second
	// delete reports the cron as gone.
	result, rpcErr = proc.handleCallback("crons/delete", json.RawMessage(`{"id":"`+id+`"}`))
	deleted := decodeCronCallback(t, result, rpcErr)
	if deleted["deleted"] != id {
		t.Fatalf("delete result = %v, want deleted=%s", deleted, id)
	}
	if _, scheduled := d.cronEntries[id]; scheduled {
		t.Fatal("deleted cron is still in the scheduler")
	}
	if gone, err := store.getCron(id); err != nil || gone != nil {
		t.Fatalf("cron after delete = %v (err=%v), want gone", gone, err)
	}
	if _, ok, err := store.getCronRun(runID); err != nil || ok {
		t.Fatalf("run after delete ok=%v err=%v, want the run deleted with its cron", ok, err)
	}
	_, rpcErr = proc.handleCallback("crons/delete", json.RawMessage(`{"id":"`+id+`"}`))
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("second delete err=%v, want -32602 not found", rpcErr)
	}
}

func TestPluginCronsCannotTouchOtherOwnersCrons(t *testing.T) {
	proc, _, store, ws := pluginCronsTestProcess(t, []string{"cron"})
	seedCronRow(t, store, cronRecord{
		ID: "cron_other", Name: "[plugin:other-plugin] theirs", Schedule: "0 4 * * *",
		Prompt: "theirs", Workspace: ws, PermissionMode: "read_only", Enabled: true,
	})
	seedCronRow(t, store, cronRecord{
		ID: "cron_user", Name: "user cron", Schedule: "0 5 * * *",
		Prompt: "user prompt", Workspace: ws, PermissionMode: "read_only", Enabled: true,
	})
	for _, id := range []string{"cron_other", "cron_user"} {
		for _, method := range []string{"crons/delete", "crons/trigger"} {
			result, rpcErr := proc.handleCallback(method, json.RawMessage(`{"id":"`+id+`"}`))
			if result != nil || rpcErr == nil || rpcErr.Code != -32001 {
				t.Fatalf("%s %s result=%v err=%v, want -32001 ownership denial", method, id, result, rpcErr)
			}
		}
		if row, err := store.getCron(id); err != nil || row == nil {
			t.Fatalf("cron %s vanished after denied calls (row=%v err=%v)", id, row, err)
		}
	}
}

func TestPluginCronsCreateValidation(t *testing.T) {
	proc, _, store, ws := pluginCronsTestProcess(t, []string{"cron"})
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing name", `{"schedule":"0 3 * * *","prompt":"hi"}`, "name is required"},
		{"missing schedule", `{"name":"x","prompt":"hi"}`, "schedule is required"},
		{"invalid schedule", `{"name":"x","schedule":"bogus","prompt":"hi"}`, "invalid cron schedule"},
		{"seconds schedule rejected by the scheduler parser", `{"name":"x","schedule":"*/5 * * * * *","prompt":"hi"}`, "invalid cron schedule"},
		{"missing prompt", `{"name":"x","schedule":"0 3 * * *"}`, "prompt is required"},
		{"blank prompt", `{"name":"x","schedule":"0 3 * * *","prompt":"  "}`, "prompt is required"},
		{"invalid permission mode", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","permission_mode":"root"}`, "invalid permission_mode"},
		{"provider without model", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","provider":"fake"}`, "provider and model must be provided together"},
		{"unknown model", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","provider":"fake","model":"nope"}`, "not available"},
		{"unsupported thinking", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","provider":"fake","model":"fake-default","thinking":"bogus"}`, "thinking mode"},
		{"workspace escapes the project", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","workspace":"../outside"}`, "outside"},
		{"workspace missing", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","workspace":"nope"}`, "existing directory"},
		{"unknown role", `{"name":"x","schedule":"0 3 * * *","prompt":"hi","role_id":"ghost"}`, "unknown role_id"},
	}
	for _, tc := range cases {
		result, rpcErr := proc.handleCallback("crons/create", json.RawMessage(tc.body))
		if result != nil || rpcErr == nil {
			t.Fatalf("%s: result=%v err=%v, want rejection", tc.name, result, rpcErr)
		}
		if rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, tc.want) {
			t.Fatalf("%s: err=%d %q, want -32602 containing %q", tc.name, rpcErr.Code, rpcErr.Message, tc.want)
		}
	}
	if crons, err := store.listCrons(); err != nil || len(crons) != 0 {
		t.Fatalf("rejected creates stored %d crons (err=%v), want 0", len(crons), err)
	}

	// A workspace inside the project and a role-based cron are accepted; the
	// role table is created the way ffi_cron_test.go seeds its role tests.
	if _, err := store.db.Exec(`CREATE TABLE roles ( id TEXT PRIMARY KEY, name TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL, system_prompt TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', policy_overrides_json TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL )`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO roles(id, name, provider, model, created_at) VALUES('role_1','worker','fake','fake-default','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	result, rpcErr := proc.handleCallback("crons/create", json.RawMessage(
		`{"name":"sub cron","schedule":"@daily","prompt":"hi","workspace":"sub","role_id":"role_1","enabled":false}`))
	created := decodeCronCallback(t, result, rpcErr)
	cronRaw, _ := created["cron"].(map[string]any)
	if cronRaw["workspace"] != filepath.Join(ws, "sub") {
		t.Fatalf("workspace = %v, want %s", cronRaw["workspace"], filepath.Join(ws, "sub"))
	}
	if cronRaw["enabled"] != false || cronRaw["next_run_at"] != "" {
		t.Fatalf("disabled cron = %v, want enabled=false and no next run", cronRaw)
	}
}

func TestPluginCronsTriggerUnknownCron(t *testing.T) {
	proc, _, _, _ := pluginCronsTestProcess(t, []string{"cron"})
	_, rpcErr := proc.handleCallback("crons/trigger", json.RawMessage(`{"id":"cron_missing"}`))
	if rpcErr == nil || rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, "cron not found") {
		t.Fatalf("err=%v, want -32602 cron not found", rpcErr)
	}
	_, rpcErr = proc.handleCallback("crons/trigger", json.RawMessage(`{}`))
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("missing id err=%v, want -32602", rpcErr)
	}
}
