package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPluginAgentNativeTool(t *testing.T) {
	t.Run("allowed", func(t *testing.T) { testNativeHook(t, false) })
	t.Run("blocked", func(t *testing.T) { testNativeHook(t, true) })
}
func testNativeHook(t *testing.T, block bool) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) == 0 {
			t.Error("empty native request")
			w.WriteHeader(400)
			return
		}
		if block && !strings.Contains(fmt.Sprint(body.Messages[0].Content), "use evidence") {
			t.Error("context patch lost")
		}
		last := body.Messages[len(body.Messages)-1]
		w.Header().Set("Content-Type", "text/event-stream")
		if last.Role == "user" {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"recall","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		} else {
			if block {
				if last.Role != "tool" || !strings.Contains(fmt.Sprint(last.Content), "policy denied") {
					t.Errorf("missing block result: %v", last)
				}
			} else if last.Role != "tool" || last.Content != "memory" {
				t.Error("tool output lost")
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`)
		}
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	p := pluginLLMNativeProc(t, srv.URL)
	defer p.daemon.stopPlugins()
	p.cfg.ProjectID = "test"
	p.cfg.Capabilities = []string{"agent_run"}
	if block {
		p.daemon.pluginAgents.lifecycle = func(ctx context.Context, project, raw string) string {
			var wire map[string]string
			if json.Unmarshal([]byte(raw), &wire) != nil {
				t.Error("invalid lifecycle request")
			}
			switch wire["hook_event"] {
			case "context":
				return `{"payload":"{\"system_prompt\":\"use evidence\"}"}`
			case "tool_call":
				return `{"blocked":true,"reason":"policy denied"}`
			}
			return "{}"
		}
	}
	req := json.RawMessage(`{"provider":"opencode-go","model":"test-model","input":{"mode":"snapshot","messages":[{"role":"user","content":"hello"}]},"tools":[{"name":"recall","input_schema":{"type":"object"}}]}`)
	v, e := p.handleCallback("agents/run", req)
	if e != nil {
		t.Fatal(e)
	}
	id := v.(map[string]any)["run_id"].(string)
	raw, _ := json.Marshal(map[string]string{"run_id": id})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		page, e := p.handleCallback("agents/poll", raw)
		if e != nil {
			t.Fatal(e)
		}
		for _, ev := range page.(map[string]any)["events"].([]map[string]any) {
			if ev["type"] == "run_failed" {
				t.Fatal(ev)
			}
			if block && ev["type"] == "run_completed" && ev["content"] == "done" {
				return
			}
			if block && ev["type"] == "tool_call_started" {
				t.Fatal("blocked call executed")
			}
			if ev["type"] != "tool_call_started" {
				continue
			}
			data, _ := json.Marshal(map[string]any{"run_id": id, "call_id": ev["call_id"], "ok": true, "content": "memory"})
			if _, e := p.handleCallback("agents/tool_result", data); e != nil {
				t.Fatal(e)
			}
			if _, e := p.handleCallback("agents/tool_result", data); e == nil {
				t.Fatal("duplicate result accepted")
			}
			if done := waitPluginRun(t, p, id); done["content"] != "done" {
				t.Fatal(done)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no tool call")
}

func TestPluginAgentNativePersistentSession(t *testing.T) {
	var seenSessions []string
	var seenMessages [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenSessions = append(seenSessions, r.Header.Get("x-opencode-session"))
		var body struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			return
		}
		var roles []string
		for _, m := range body.Messages {
			roles = append(roles, fmt.Sprintf("%s:%v", m.Role, m.Content))
		}
		seenMessages = append(seenMessages, roles)
		w.Header().Set("Content-Type", "text/event-stream")
		reply := fmt.Sprintf("reply-%d", len(seenMessages))
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reply)
	}))
	defer srv.Close()
	p := pluginLLMNativeProc(t, srv.URL)
	defer p.daemon.stopPlugins()
	p.cfg.ProjectID = "test"
	p.cfg.Capabilities = []string{"agent_run"}

	req1 := json.RawMessage(`{"provider":"opencode-go","model":"test-model","session":{"mode":"persistent","scope_key":"bot-1","rotate":true},"input":{"mode":"snapshot","system_prompt":"SYS_FIXED","messages":[{"role":"user","content":"turn-1"}]}}`)
	v1, e := p.handleCallback("agents/run", req1)
	if e != nil {
		t.Fatalf("run1: %v", e)
	}
	m1 := v1.(map[string]any)
	sid := m1["agent_session_id"].(string)
	if sid == "" || m1["session_reused"].(bool) {
		t.Fatalf("unexpected run1 session metadata: %v", m1)
	}
	done1 := waitPluginRun(t, p, m1["run_id"].(string))
	if done1["content"] != "reply-1" || done1["agent_session_id"] != sid || done1["revision"] != 1 {
		t.Fatalf("unexpected done1: %v", done1)
	}

	st, e := p.handleCallback("agents/session/status", json.RawMessage(`{"scope_key":"bot-1"}`))
	if e != nil || !st.(map[string]any)["alive"].(bool) {
		t.Fatalf("expected alive native session, got %v err=%v", st, e)
	}

	// Wrong revision must return SESSION_STALE.
	stale := fmt.Sprintf(`{"provider":"opencode-go","model":"test-model","session":{"mode":"persistent","scope_key":"bot-1","expected_session_id":%q,"expected_revision":99},"input":{"mode":"delta","messages":[{"role":"user","content":"bad"}]}}`, sid)
	if _, e := p.handleCallback("agents/run", json.RawMessage(stale)); e == nil || e.Message != "SESSION_STALE" {
		t.Fatalf("expected SESSION_STALE, got %v", e)
	}

	// Delta turn reuses session, keeps system prompt and prior assistant reply.
	req2 := fmt.Sprintf(`{"provider":"opencode-go","model":"test-model","session":{"mode":"persistent","scope_key":"bot-1","expected_session_id":%q,"expected_revision":1},"input":{"mode":"delta","messages":[{"role":"user","content":"turn-2"}]}}`, sid)
	v2, e := p.handleCallback("agents/run", json.RawMessage(req2))
	if e != nil {
		t.Fatalf("run2: %v", e)
	}
	m2 := v2.(map[string]any)
	if m2["agent_session_id"] != sid || !m2["session_reused"].(bool) {
		t.Fatalf("expected reused session %s, got %v", sid, m2)
	}
	done2 := waitPluginRun(t, p, m2["run_id"].(string))
	if done2["content"] != "reply-2" || done2["revision"] != 2 {
		t.Fatalf("unexpected done2: %v", done2)
	}

	if len(seenSessions) != 2 || seenSessions[0] != sid || seenSessions[1] != sid {
		t.Fatalf("expected stable routing session header %q, got %v", sid, seenSessions)
	}
	if len(seenMessages) != 2 || len(seenMessages[1]) != 4 || seenMessages[1][0] != "system:SYS_FIXED" || seenMessages[1][2] != "assistant:reply-1" || seenMessages[1][3] != "user:turn-2" {
		t.Fatalf("unexpected delta history: %v", seenMessages)
	}
}

func TestPluginAgentNativePersistentSessionSurvivesRestart(t *testing.T) {
	var seenMessages [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			return
		}
		var roles []string
		for _, m := range body.Messages {
			roles = append(roles, fmt.Sprintf("%s:%v", m.Role, m.Content))
		}
		seenMessages = append(seenMessages, roles)
		w.Header().Set("Content-Type", "text/event-stream")
		reply := fmt.Sprintf("reply-%d", len(seenMessages))
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reply)
	}))
	defer srv.Close()

	dbPath := t.TempDir() + "/cathedral.db"
	st, err := newSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("newSQLiteStore: %v", err)
	}
	defer st.close()

	p := pluginLLMNativeProc(t, srv.URL)
	p.daemon.store = st
	defer p.daemon.stopPlugins()
	p.cfg.ProjectID = "test-proj"
	p.cfg.Capabilities = []string{"agent_run"}

	toolsJSON := `[{"name":"recall","description":"Search","input_schema":{"type":"object","properties":{"limit":{"type":"integer","minimum":1}}}}]`
	req1 := fmt.Sprintf(`{"provider":"opencode-go","model":"test-model","session":{"mode":"persistent","scope_key":"bot-1","rotate":true},"input":{"mode":"snapshot","system_prompt":"SYS_FIXED","messages":[{"role":"user","content":"turn-1"}]},"tools":%s}`, toolsJSON)
	v1, e := p.handleCallback("agents/run", json.RawMessage(req1))
	if e != nil {
		t.Fatalf("run1: %v", e)
	}
	sid := v1.(map[string]any)["agent_session_id"].(string)
	done1 := waitPluginRun(t, p, v1.(map[string]any)["run_id"].(string))
	if done1["revision"] != 1 {
		t.Fatalf("unexpected done1: %v", done1)
	}

	// Simulate plugin restart: stop clears RAM registry for this plugin, SQLite keeps Native session.
	p.daemon.pluginAgents.stop(p.cfg.PluginID)
	status, e := p.handleCallback("agents/session/status", json.RawMessage(`{"scope_key":"bot-1"}`))
	if e != nil || !status.(map[string]any)["alive"].(bool) || status.(map[string]any)["agent_session_id"] != sid {
		t.Fatalf("expected persisted session alive after plugin stop, got %v err=%v", status, e)
	}

	// Turn 2 after plugin restart must reuse the same session and full history.
	req2 := fmt.Sprintf(`{"provider":"opencode-go","model":"test-model","session":{"mode":"persistent","scope_key":"bot-1","expected_session_id":%q,"expected_revision":1},"input":{"mode":"delta","messages":[{"role":"user","content":"turn-2"}]},"tools":%s}`, sid, toolsJSON)
	v2, e := p.handleCallback("agents/run", json.RawMessage(req2))
	if e != nil {
		t.Fatalf("run2 after plugin restart: %v", e)
	}
	if v2.(map[string]any)["agent_session_id"] != sid || !v2.(map[string]any)["session_reused"].(bool) {
		t.Fatalf("expected reused session %s, got %v", sid, v2)
	}
	done2 := waitPluginRun(t, p, v2.(map[string]any)["run_id"].(string))
	if done2["revision"] != 2 {
		t.Fatalf("unexpected done2: %v", done2)
	}

	// Simulate full daemon restart: brand new pluginProcess + daemon sharing the same SQLite DB.
	p2 := pluginLLMNativeProc(t, srv.URL)
	p2.daemon.store = st
	defer p2.daemon.stopPlugins()
	p2.cfg.ProjectID = "test-proj"
	p2.cfg.PluginID = p.cfg.PluginID
	p2.cfg.Capabilities = []string{"agent_run"}

	req3 := fmt.Sprintf(`{"provider":"opencode-go","model":"test-model","session":{"mode":"persistent","scope_key":"bot-1","expected_session_id":%q,"expected_revision":2},"input":{"mode":"delta","messages":[{"role":"user","content":"turn-3"}]},"tools":%s}`, sid, toolsJSON)
	v3, e := p2.handleCallback("agents/run", json.RawMessage(req3))
	if e != nil {
		t.Fatalf("run3 after daemon restart: %v", e)
	}
	if v3.(map[string]any)["agent_session_id"] != sid || !v3.(map[string]any)["session_reused"].(bool) {
		t.Fatalf("expected reused session %s after daemon restart, got %v", sid, v3)
	}
	done3 := waitPluginRun(t, p2, v3.(map[string]any)["run_id"].(string))
	if done3["revision"] != 3 {
		t.Fatalf("unexpected done3: %v", done3)
	}

	if len(seenMessages) != 3 || len(seenMessages[2]) != 6 || seenMessages[2][0] != "system:SYS_FIXED" || seenMessages[2][4] != "assistant:reply-2" || seenMessages[2][5] != "user:turn-3" {
		t.Fatalf("unexpected history after restarts: %v", seenMessages)
	}

	// Explicit close removes the persisted session too.
	if _, e := p2.handleCallback("agents/session/close", json.RawMessage(`{"scope_key":"bot-1"}`)); e != nil {
		t.Fatalf("close: %v", e)
	}
	status2, e := p2.handleCallback("agents/session/status", json.RawMessage(`{"scope_key":"bot-1"}`))
	if e != nil || status2.(map[string]any)["alive"].(bool) {
		t.Fatalf("expected session closed, got %v err=%v", status2, e)
	}
}
