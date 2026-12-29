package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

func waitPluginRun(t *testing.T, p *pluginProcess, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	seq := 0
	for time.Now().Before(deadline) {
		raw, _ := json.Marshal(map[string]any{"run_id": id, "after_seq": seq})
		v, e := p.handleCallback("agents/poll", raw)
		if e != nil {
			t.Fatal(e)
		}
		events := v.(map[string]any)["events"].([]map[string]any)
		if events == nil {
			t.Fatal("poll must encode empty events as [], not null")
		}
		for _, ev := range events {
			seq++
			if ev["seq"] != seq {
				t.Fatal("out of order")
			}
			switch ev["type"] {
			case "run_completed", "run_failed", "run_cancelled":
				return ev
			case "usage":
				t.Logf("usage %v", ev)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("run timed out")
	return nil
}

func TestPluginAgentLifecycle(t *testing.T) {
	p := pluginLLMTestProc(t, nil, true, nil)
	p.cfg.ProjectID = "" // Default workspace.
	defer p.daemon.stopPlugins()
	req := json.RawMessage(`{"provider":"fake","model":"fake-default","input":{"mode":"snapshot","messages":[{"role":"user","content":"hello"}]}}`)
	if _, e := p.handleCallback("agents/run", req); e == nil || e.Code != -32001 {
		t.Fatal("missing gate")
	}
	p.cfg.Capabilities = []string{"agent_run"}
	for _, cancel := range []bool{false, true} {
		v, e := p.handleCallback("agents/run", req)
		if e != nil {
			t.Fatal(e)
		}
		id := v.(map[string]any)["run_id"].(string)
		raw, _ := json.Marshal(map[string]any{"run_id": id})
		other := &pluginProcess{daemon: p.daemon, cfg: p.cfg}
		other.cfg.ProjectID = "two"
		if _, e := other.handleCallback("agents/cancel", raw); e == nil {
			t.Fatal("cross-project cancel")
		}
		want := "run_completed"
		if cancel {
			want = "run_cancelled"
			if _, e := p.handleCallback("agents/cancel", raw); e != nil {
				t.Fatal(e)
			}
		}
		if ev := waitPluginRun(t, p, id); ev["type"] != want {
			t.Fatalf("bad event %v", ev)
		}
	}
}

func TestPluginAgentIsolation(t *testing.T) {
	p := pluginLLMTestProc(t, []string{"agent_run"}, false, nil)
	p.cfg.ProjectID = "one"
	req := `{"provider":"opencode-acp","model":"test","session":{"mode":"persistent","scope_key":"reed"},"input":{"mode":"snapshot","messages":[{"role":"user","content":"hello"}]}}`
	if _, e := p.handleCallback("agents/run", json.RawMessage(req)); e == nil || e.Message != "ACP_ISOLATION_UNAVAILABLE" {
		t.Fatal(e)
	}
	// Any registered ACP provider (e.g. agy-acp, codex-acp, or plugin ACP) is supported via capabilities.
	for _, prov := range []string{"opencode-acp", "agy-acp", "codex-acp"} {
		capReq := fmt.Sprintf(`{"provider":%q,"model":"test"}`, prov)
		v, e := p.handleCallback("agents/capabilities", json.RawMessage(capReq))
		if e != nil || v.(map[string]any)["backend"] != "acp" {
			t.Fatalf("expected acp capabilities for %s, got %v err=%v", prov, v, e)
		}
	}
}

// Explicitly opt in. Two synthetic calls, no project context or tools.
func TestPluginAgentLiveOpenCode(t *testing.T) {
	if os.Getenv("CATHEDRAL_TEST_PLUGIN_OPENCODE") != "1" {
		t.Skip("live provider")
	}
	p := pluginLLMTestProc(t, []string{"agent_run"}, false, nil)
	p.cfg.ProjectID = "test"
	defer p.daemon.stopPlugins()
	id := ""
	for i, mode := range []string{"snapshot", "delta"} {
		msg := "Remember this code: windmill632. Reply only OK."
		if i == 1 {
			msg = "Reply with the code I gave you, nothing else."
		}
		req := fmt.Sprintf(`{"provider":"opencode-acp","model":"opencode-go/deepseek-v4.1-flash","session":{"mode":"persistent","scope_key":"reed","expected_session_id":%q,"expected_revision":%d},"isolation":{"strict":false,"provider_persistence":"allow"},"input":{"mode":%q,"messages":[{"role":"user","content":%q}]}}`, id, i, mode, msg)
		v, e := p.handleCallback("agents/run", json.RawMessage(req))
		if e != nil {
			t.Fatal(e)
		}
		ev := waitPluginRun(t, p, v.(map[string]any)["run_id"].(string))
		if ev["revision"] != i+1 || i == 1 && ev["content"] != "windmill632" {
			t.Fatalf("unexpected result: status=%v error=%v", ev["type"], ev["code"])
		}
		id = ev["agent_session_id"].(string)
		if i == 1 {
			if _, e := p.handleCallback("agents/run", json.RawMessage(req)); e == nil || e.Message != "SESSION_STALE" {
				t.Fatal("stale delta accepted")
			}
		}
	}
}

func TestPluginBridgeOnlyForwardsDeclaredTool(t *testing.T) {
	server := &acpMcpServer{}
	bridge := &pluginAgentBridge{tools: []mcpToolSchema{{Name: "recall"}}}
	sess := &acpMcpSession{pluginAgent: bridge}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	list, e := server.dispatch(ctx, sess, "tools/list", nil)
	if e != nil || len(list.(map[string]any)["tools"].([]mcpToolSchema)) != 1 {
		t.Fatal("unexpected catalogue")
	}
	for _, name := range []string{"shell", "tool_call", "tool_search", "recall"} {
		if _, e := server.dispatch(ctx, sess, "tools/call", map[string]any{"name": name}); e == nil {
			t.Fatalf("allowed %s between runs", name)
		}
	}
	r := &pluginAgentRun{id: "r", status: "running"}
	bridge.run = r
	bridge.ctx = ctx
	bridge.left = 2
	if _, e := server.dispatch(ctx, sess, "tools/call", map[string]any{"name": "shell"}); e == nil {
		t.Fatal("allowed shell")
	}
	// First call times out; pending state must clear so a late result is rejected
	// and a subsequent tool call receives its own result cleanly.
	bridge.timeout = 20
	if _, e := server.dispatch(ctx, sess, "tools/call", map[string]any{"name": "recall"}); e == nil {
		t.Fatal("expected tool timeout")
	}
	r.mu.Lock()
	if r.pending != "" || r.result != nil {
		r.mu.Unlock()
		t.Fatalf("pending tool state leaked after timeout: pending=%q result=%v", r.pending, r.result != nil)
	}
	r.mu.Unlock()

	bridge.timeout = 1000
	done := make(chan error, 1)
	go func() {
		_, e := server.dispatch(ctx, sess, "tools/call", map[string]any{"name": "recall"})
		if e != nil {
			done <- fmt.Errorf("%v", e)
			return
		}
		done <- nil
	}()
	deadline := time.Now().Add(time.Second)
	sent := false
	for time.Now().Before(deadline) {
		r.mu.Lock()
		ch := r.result
		if ch != nil {
			r.pending = ""
			r.result = nil
			ch <- "test"
			sent = true
		}
		r.mu.Unlock()
		if sent {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !sent {
		t.Fatal("tool call never became pending")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(r.events) != 3 || r.events[0]["name"] != "recall" || r.events[1]["name"] != "recall" || r.events[2]["type"] != "tool_call_finished" {
		t.Fatal(r.events)
	}
}

func TestNativeToolGuard(t *testing.T) {
	var g nativeToolGuard
	a := nativeCallKey("grep", `{"q":"abc","max":2}`)
	b := nativeCallKey("grep", `{ "max": 2, "q": "abc" }`)
	if !g.allow("grep", a) || !g.allow("grep", b) || g.allow("grep", a) {
		t.Fatal("third identical call ran")
	}
	if !g.allow("grep", "different") || g.allow("grep", a) {
		t.Fatal("cooldown should be specific to arguments")
	}
	for range 4 {
		if !g.allow("subagent_wait", "wait") {
			t.Fatal("waiting blocked")
		}
	}
	if !g.allow("grep", a) {
		t.Fatal("cooldown never expired")
	}
	for g.calls < 24 {
		g.allow("read", "file")
	}
	if msg, done := g.phase(73, 24); done || msg == "" {
		t.Fatal("missing strategy change")
	}
	for g.calls < 36 {
		if _, done := g.phase(73, 24); done {
			t.Fatal("recovery ended early")
		}
		g.allow("grep", "again")
		g.progress("grep", "again")
	}
	if _, done := g.phase(73, 24); !done {
		t.Fatal("missing final request")
	}
}
func TestNativeToolGuardProgress(t *testing.T) {
	var g nativeToolGuard
	for i := 1; i <= 72; i++ {
		key := fmt.Sprint(i)
		if !g.allow("edit", key) {
			t.Fatal(i)
		}
		g.progress("edit", key)
		if msg, done := g.phase(73, 24); done != (i == 72) || (!done && msg != "") {
			t.Fatal(i, msg)
		}
	}
	g = nativeToolGuard{}
	g.allow("write", "a")
	g.progress("write", "a")
	g.allow("write", "a")
	g.progress("write", "a")
	if g.sinceProgress != 1 {
		t.Fatal("duplicate write extended budget")
	}
	if _, done := g.phase(3, 0); !done {
		t.Fatal("hard limit must reserve final request")
	}
}
