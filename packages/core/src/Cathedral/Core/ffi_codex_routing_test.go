package main

import (
	"net/http"
	"testing"
)

func TestCodexRouting(t *testing.T) {
	route := func(provider, session string) http.Header {
		h := make(http.Header)
		setCodexRouting(h, provider, session)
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
	if len(route(provider, "")) != 0 || len(route("opencode-go", "ses_a")) != 0 {
		t.Fatal("unexpected headers")
	}
}
