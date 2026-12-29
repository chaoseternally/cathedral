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
