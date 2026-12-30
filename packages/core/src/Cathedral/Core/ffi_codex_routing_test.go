package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestCodexRouting(t *testing.T) {
	route := func(provider, session string) http.Header {
		h := make(http.Header)
		setCodexRouting(h, provider, session, session)
		return h
	}
	const provider = "openai-codex"
	a, b, c := route(provider, "ses_a"), route(provider, "ses_a"), route(provider, "ses_b")
	for _, key := range []string{"session-id", "thread-id", "x-codex-window-id"} {
		if a.Get(key) == "" || a.Get(key) != b.Get(key) || a.Get(key) == c.Get(key) {
			t.Errorf("unexpected routing for %s", key)
		}
	}
	if a.Get("session-id") != "ses_a" || a.Get("thread-id") == a.Get("x-codex-window-id") {
		t.Fatal(a)
	}
	child := make(http.Header)
	setCodexRouting(child, provider, "ses_b", "ses_a")
	if child.Get("session-id") != a.Get("session-id") || child.Get("thread-id") != c.Get("thread-id") || child.Get("x-codex-window-id") != c.Get("x-codex-window-id") {
		t.Fatal("child affinity")
	}
	if len(route(provider, "")) != 0 || len(route("opencode-go", "ses_a")) != 0 {
		t.Fatal("unexpected headers")
	}
}

func TestCodexCacheKey(t *testing.T) {
	for _, model := range []string{"gpt-6-luna", "gpt-5.6", "gpt-5.6-luna"} {
		if codexCacheKey("", codexResource, model, "a", "") != "" || codexCacheKey("", "https://chatgpt.com/backend-api/codex", model, "a", "") != "a" {
			t.Fatal(model)
		}
	}
	if codexCacheKey("", codexResource, "other", "a", "") != "a" || codexCacheKey("session", codexResource, "gpt-6-luna", "a", "") != "a" || codexCacheKey("none", codexResource, "other", "a", "") != "" {
		t.Fatal("cache policy")
	}
	a := codexCacheKey("project", codexResource, "gpt-6-luna", "a", "/one")
	if a == "" || a == "/one" || a != codexCacheKey("project", codexResource, "gpt-6-luna", "fork", "/one") || a == codexCacheKey("project", codexResource, "gpt-6-luna", "b", "/two") {
		t.Fatal("project affinity")
	}
}

func TestCodexTurnReplay(t *testing.T) {
	ctx := withCodexTurn(context.Background())
	turn := codexTurnFor(ctx, "endpoint", "model", "session")
	const item = `{"type":"reasoning","id":"rs_test","encrypted_content":"opaque-test"}`
	done := "data: " + `{"type":"response.output_item.done","item":` + item + "}"
	final := "data: " + `{"type":"response.completed","response":{"output":[` + item + "]}}"
	items := collectCodexReasoning(done, nil)
	if len(collectCodexReasoning(final, items)) != 1 || len(collectCodexReasoning(final, nil)) != 1 {
		t.Fatal("missing or duplicated reasoning")
	}
	turn.remember("state-a", items, []openAIToolCall{{ID: "a"}, {ID: "b"}})
	turn.remember("state-b", nil, nil)
	msgs := []llmChatMsgWire{{Role: "assistant", ToolCalls: []openAIToolCall{{ID: "old"}}}, {Role: "assistant", ToolCalls: []openAIToolCall{{ID: "a"}, {ID: "b"}}}}
	turn.attach(msgs)
	if turn.header != "state-a" || len(msgs[0].CodexReasoning) != 0 || len(msgs[1].CodexReasoning) != 1 {
		t.Fatal("wrong replay")
	}
	raw, _ := json.Marshal(msgs[1].CodexReasoning)
	if string(raw) != `[{"type":"reasoning","id":"rs_test","encrypted_content":"opaque-test","summary":[]}]` {
		t.Fatal(string(raw))
	}
	for _, other := range []*codexTurn{codexTurnFor(withCodexTurn(ctx), "endpoint", "model", "session"), codexTurnFor(ctx, "endpoint", "model", "child")} {
		if other.header != "" || len(other.items) != 0 {
			t.Fatal("state crossed turn boundary")
		}
	}
}
