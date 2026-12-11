package main

import (
	"strings"
	"testing"
)

func TestDialectSelectionAndAuthPolicy(t *testing.T) {
	cases := map[string]bool{
		"agy-acp":         true,
		"agy":             true,
		"antigravity":     true,
		"antigravity-acp": true,
		"opencode-acp":    false,
		"opencode":        false,
		"codex-acp":       false,
		"codex":           false,
		"totally-unknown": false,
		"":                false,
	}
	for provider, want := range cases {
		if got := acpDialectFor(provider).skipAuthenticate(); got != want {
			t.Errorf("acpDialectFor(%q).skipAuthenticate() = %v, want %v", provider, got, want)
		}
		if got := acpSkipAuthenticate(provider); got != want {
			t.Errorf("acpSkipAuthenticate(%q) = %v, want %v", provider, got, want)
		}
	}
	if _, err := acpDialectFor("totally-unknown").launch("totally-unknown", "."); err == nil ||
		!strings.Contains(err.Error(), "unsupported ACP provider") {
		t.Fatalf("plain dialect launch error = %v, want unsupported provider", err)
	}
}

func TestAgyDialectScrubEnv(t *testing.T) {
	env := []string{"PATH=/bin", "GEMINI_API_KEY=secret", "GOOGLE_API_KEY=secret2", "HOME=/home/x"}
	got := acpAgyDialect{}.scrubEnv(env)
	for _, kv := range got {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") || strings.HasPrefix(kv, "GOOGLE_API_KEY=") {
			t.Fatalf("scrubbed env still carries %q: %v", kv, got)
		}
	}
	if len(got) != 2 || got[0] != "PATH=/bin" || got[1] != "HOME=/home/x" {
		t.Fatalf("scrubbed env = %v, want only PATH and HOME kept in order", got)
	}
	// Other dialects pass the environment through untouched.
	plain := acpPlainDialect{}.scrubEnv(env)
	if len(plain) != len(env) {
		t.Fatalf("plain scrubEnv altered env: %v", plain)
	}
}

func TestOpencodeDialectCapabilitiesChildAndReceipts(t *testing.T) {
	caps := acpClientCapabilities("opencode-acp")
	session, ok := caps["session"].(map[string]any)
	if !ok {
		t.Fatalf("opencode caps missing session object: %v", caps)
	}
	if _, ok := session["compaction"]; !ok {
		t.Fatalf("opencode caps missing session.compaction: %v", caps)
	}
	for _, p := range []string{"agy-acp", "codex-acp"} {
		if _, ok := acpClientCapabilities(p)["session"]; ok {
			t.Fatalf("%s caps must not advertise session capability", p)
		}
	}

	d := acpOpencodeDialect{}
	upd := map[string]any{"_meta": map[string]any{
		"opencode/child-session": map[string]any{"id": "ses_child", "title": "scout"},
	}}
	if got := d.childSessionID(nil, upd, "ses_root"); got != "ses_child" {
		t.Fatalf("childSessionID via _meta = %q, want ses_child", got)
	}
	// Plain/codex routing knows the generic sessionId fields but not the
	// OpenCode _meta tag.
	codex := acpCodexDialect{}
	if got := codex.childSessionID(nil, upd, "ses_root"); got != "" {
		t.Fatalf("codex childSessionID via _meta = %q, want empty", got)
	}
	generic := map[string]any{"sessionId": "child-1"}
	if got := codex.childSessionID(nil, generic, "root-1"); got != "child-1" {
		t.Fatalf("codex childSessionID via sessionId = %q, want child-1", got)
	}

	if got := d.backgroundSession("working in the background (sessionID: ses_bg1)"); got != "ses_bg1" {
		t.Fatalf("prose receipt = %q, want ses_bg1", got)
	}
	ends := d.subagentEnds(`<subagent sessionID="ses_bg1" state="completed">`)
	if len(ends) != 1 || ends[0].Session != "ses_bg1" || ends[0].Status != "ok" {
		t.Fatalf("subagentEnds = %+v, want one ok end for ses_bg1", ends)
	}
	if got := codex.subagentEnds(`<subagent sessionID="ses_bg1" state="completed">`); got != nil {
		t.Fatalf("codex subagentEnds = %+v, want nil (no <subagent> notify dialect)", got)
	}
}

func TestTrackerPollIdleOutcomesEndsBackgroundTask(t *testing.T) {
	orig := acpOpenCodeIdleOutcomes
	defer func() { acpOpenCodeIdleOutcomes = orig }()

	newBackgroundTracker := func() (*acpToolTracker, *acpTaskState) {
		tracker := newTrackerForTest()
		tracker.handleToolUpdate(toolFrame("call_1", "agent", "scout", "in_progress", "", map[string]any{
			"rawInput": map[string]any{"agent": "explore", "description": "scout"},
		}), "")
		tracker.noteBackgroundReceipt("ses_bg")
		task := tracker.taskForCall("call_1")
		if task == nil || !task.background {
			t.Fatalf("setup: want a background task, got %+v", task)
		}
		return tracker, task
	}

	acpOpenCodeIdleOutcomes = func(ids []string) map[string]string {
		if len(ids) == 1 && ids[0] == "ses_bg" {
			return map[string]string{"ses_bg": "ok"}
		}
		return nil
	}
	tracker, task := newBackgroundTracker()
	if !tracker.pollIdleOutcomes() {
		t.Fatal("poll with a terminal idle outcome must end the task")
	}
	if !task.ended || task.status != "ok" {
		t.Fatalf("task after ok poll = ended %v status %q, want ended ok", task.ended, task.status)
	}
	if tracker.pollIdleOutcomes() {
		t.Fatal("second poll must be a no-op once the task ended")
	}

	// "stopped" maps onto the tracker's error vocabulary, like a
	// cancelled subagent notify.
	acpOpenCodeIdleOutcomes = func(ids []string) map[string]string {
		return map[string]string{"ses_bg": "stopped"}
	}
	tracker2, task2 := newBackgroundTracker()
	if !tracker2.pollIdleOutcomes() || !task2.ended || task2.status != "error" {
		t.Fatalf("stopped poll must end task as error, got ended %v status %q", task2.ended, task2.status)
	}

	// Dialects without a side channel never end anything.
	acpOpenCodeIdleOutcomes = func(ids []string) map[string]string {
		return map[string]string{"ses_bg": "ok"}
	}
	tracker3, task3 := newBackgroundTracker()
	tracker3.dialect = acpCodexDialect{}
	if tracker3.pollIdleOutcomes() || task3.ended {
		t.Fatal("codex dialect poll must not end tasks")
	}
}

func TestOpenCodeIdleOutcomesMissingDatabase(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if got := openCodeIdleOutcomesFromDB([]string{"ses_child"}); len(got) != 0 {
		t.Fatalf("missing opencode.db outcomes = %v, want empty", got)
	}
	if got := openCodeIdleOutcomesFromDB(nil); len(got) != 0 {
		t.Fatalf("no ids outcomes = %v, want empty", got)
	}
}
