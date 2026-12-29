package main

import (
	"context"
	"encoding/json"
	"flick.app/flickrt"
	"fmt"
	"os"
	"strings"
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

func TestAgentLifecycleProjectAndBlock(t *testing.T) {
	p := pluginLLMTestProc(t, []string{"agent_run"}, true, nil)
	defer p.daemon.stopPlugins()
	p.cfg.ProjectID = "proj"
	events := make(chan string, 4)
	p.daemon.pluginAgents.lifecycle = func(ctx context.Context, project, raw string) string {
		var wire map[string]string
		var body map[string]any
		if project != "proj" || strings.Contains(raw, "PRIVATE") || json.Unmarshal([]byte(raw), &wire) != nil || json.Unmarshal([]byte(wire["payload"]), &body) != nil || body["agent_id"] != "ice" || body["plugin_id"] != p.cfg.PluginID || body["project_id"] != project || wire["session_id"] != "plugin-run:"+fmt.Sprint(body["run_id"]) {
			t.Errorf("bad envelope %s", raw)
		}
		events <- wire["hook_event"]
		if wire["hook_event"] == "context" {
			return `{"blocked":true}`
		}
		return "{}"
	}
	req := json.RawMessage(`{"agent_id":"ice","provider":"fake","model":"fake-default","input":{"mode":"snapshot","system_prompt":"PRIVATE","messages":[{"role":"user","content":"PRIVATE"}]}}`)
	p.lifecycleDepth.Add(1)
	if _, e := p.handleCallback("agents/run", req); e == nil || e.Message != "LIFECYCLE_RECURSION" {
		t.Fatal("recursive run allowed")
	}
	p.lifecycleDepth.Add(-1)
	v, e := p.handleCallback("agents/run", req)
	if e != nil {
		t.Fatal(e)
	}
	ev := waitPluginRun(t, p, v.(map[string]any)["run_id"].(string))
	if ev["code"] != "LIFECYCLE_BLOCKED" {
		t.Fatal(ev)
	}
	for _, want := range []string{"before_agent_start", "context", "turn_end"} {
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("missing " + want)
		}
	}
}

func TestAgentLifecycleMCP(t *testing.T) {
	r := &pluginAgentRun{status: "running", id: "a", owner: pluginAgentOwner{"project", "bots"}}
	events := []string{}
	r.dispatch = agentDispatch{store: &steerStore{}, call: func(ctx context.Context, project, raw string) string {
		var wire map[string]string
		if strings.Contains(raw, "PRIVATE") || json.Unmarshal([]byte(raw), &wire) != nil {
			t.Fatal(raw)
		}
		events = append(events, wire["event"])
		if wire["event"] == "tool/before" {
			return `{"blocked":true,"reason":"denied"}`
		}
		return `{"payload":"{\"steer\":\"change strategy\"}"}`
	}}
	b := &pluginAgentBridge{run: r, ctx: context.Background(), tools: []mcpToolSchema{{Name: "recall"}}, timeout: 10}
	v, e := b.call("recall", map[string]any{"q": "PRIVATE"})
	if e != nil || !strings.Contains(fmt.Sprint(v), "denied") || !strings.Contains(fmt.Sprint(v), "change strategy") || len(r.events) != 0 {
		t.Fatal(v, e, r.events)
	}
	if !strings.Contains(r.loopEvent(context.Background(), nativeLoop{period: 1}), "change strategy") {
		t.Fatal("lost loop steer")
	}
	if strings.Join(events, ",") != "tool/before,tool/after,tool_loop_detected" {
		t.Fatal(events)
	}
}

func TestAgentLifecycleRegisteredCallback(t *testing.T) {
	d := &cathedralDaemon{}
	handle := putHandle(d)
	defer handleRegistry.Delete(handle)
	flickrt.Scope(flickBridgeFiber(), func(fb *flickrt.Fiber, owner, outer flickrt.Value) flickrt.Value {
		callback := flickrt.Fn2(func(child *flickrt.Fiber, a, b flickrt.Value) flickrt.Value {
			return flickrt.Eff(func(_ *flickrt.Fiber) flickrt.Value { return flickrt.AsString(a) + ":" + flickrt.AsString(b) })
		})
		ffiRegisterAgentLifecycle(flickrt.WithOwnerEvidence(fb, owner), handle, callback)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if got := d.pluginAgents.lifecycle(ctx, "project", "event"); got != "project:event" {
			t.Errorf("callback returned %q", got)
		}
		return flickrt.Unit
	})
}
