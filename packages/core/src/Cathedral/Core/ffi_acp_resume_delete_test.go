package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestACPResumeFallback(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},

		// Auth wins over every other wording, including "not found".
		{"auth code 401", &agyRPCError{Code: 401, Message: "unauthorized"}, "auth"},
		{"auth flattened", errors.New("ACP RPC error 401: unauthorized"), "auth"},
		{"auth message", errors.New("authentication required"), "auth"},
		{"auth beats missing", errors.New("authentication required: session not found"), "auth"},
		{"login", errors.New("please login first"), "auth"},

		// Method-not-implemented routes to load, even though
		// "method not found" contains "not found".
		{"-32601 structured", &agyRPCError{Code: -32601, Message: "method not found"}, "load"},
		{"-32601 flattened", errors.New("ACP RPC error -32601: method not found"), "load"},
		{"method not found", errors.New("method not found: session/resume"), "load"},
		{"not implemented", errors.New("session/resume is not implemented"), "load"},
		{"method not implemented", errors.New("method not implemented"), "load"},

		// Session-missing routes straight to session/new.
		{"session not found", errors.New("session not found"), "new"},
		{"no such session", errors.New("ACP RPC error -32000: no such session"), "new"},
		{"unknown session", errors.New("unknown session: acp_1"), "new"},
		{"does not exist", errors.New("the session does not exist"), "new"},

		// Anything else falls through to session/load (lenient).
		{"other", errors.New("boom"), "load"},
		{"internal error", errors.New("ACP RPC error -32603: internal error"), "load"},
		{"deadline", errors.New("context deadline exceeded"), "load"},
	}
	for _, tc := range cases {
		if got := acpResumeFallback(tc.err); got != tc.want {
			t.Fatalf("%s: acpResumeFallback(%v) = %q, want %q", tc.name, tc.err, got, tc.want)
		}
	}
}

func TestACPDeleteNativeRequest(t *testing.T) {
	req := acpDeleteNativeRequest("acp_42", 7)
	if req["jsonrpc"] != "2.0" || req["id"] != 7 || req["method"] != "session/delete" {
		t.Fatalf("request = %v, want jsonrpc 2.0 / id 7 / session/delete", req)
	}
	params, ok := req["params"].(map[string]any)
	if !ok || params["sessionId"] != "acp_42" {
		t.Fatalf("params = %v, want sessionId acp_42", req["params"])
	}
}

func TestACPDeleteNativeSessionGating(t *testing.T) {
	openDone := func() chan struct{} { return make(chan struct{}) }
	closedDone := func() chan struct{} {
		ch := make(chan struct{})
		close(ch)
		return ch
	}

	cases := []struct {
		name string
		make func(stdin *fakeACPStdin) *agyACPSession
	}{
		{"canDelete false", func(stdin *fakeACPStdin) *agyACPSession {
			return &agyACPSession{stdin: stdin, acpSessionID: "acp_1", doneCh: openDone()}
		}},
		{"empty session id", func(stdin *fakeACPStdin) *agyACPSession {
			return &agyACPSession{stdin: stdin, canDelete: true, doneCh: openDone()}
		}},
		{"closed flag", func(stdin *fakeACPStdin) *agyACPSession {
			return &agyACPSession{stdin: stdin, canDelete: true, acpSessionID: "acp_1", closed: true, doneCh: openDone()}
		}},
		{"process exited", func(stdin *fakeACPStdin) *agyACPSession {
			return &agyACPSession{stdin: stdin, canDelete: true, acpSessionID: "acp_1", doneCh: closedDone()}
		}},
		{"no stdin", func(stdin *fakeACPStdin) *agyACPSession {
			return &agyACPSession{canDelete: true, acpSessionID: "acp_1", doneCh: openDone()}
		}},
	}
	for _, tc := range cases {
		stdin := &fakeACPStdin{}
		s := tc.make(stdin)
		if s.canDeleteNativeSession() {
			t.Fatalf("%s: canDeleteNativeSession() = true, want false", tc.name)
		}
		s.deleteNativeSession() // must return promptly without writing
		if stdin.Len() != 0 {
			t.Fatalf("%s: wrote %q, want no output", tc.name, stdin.String())
		}
	}

	var nilSession *agyACPSession
	if nilSession.canDeleteNativeSession() {
		t.Fatal("nil session: canDeleteNativeSession() = true, want false")
	}
	nilSession.deleteNativeSession() // must not panic
}

func TestACPDeleteNativeSessionWritesAndWaits(t *testing.T) {
	stdin := &fakeACPStdin{}
	s := &agyACPSession{
		stdin:        stdin,
		canDelete:    true,
		acpSessionID: "acp_42",
		msgCh:        make(chan agyRPCMessage, 1),
		doneCh:       make(chan struct{}),
	}
	if !s.canDeleteNativeSession() {
		t.Fatal("canDeleteNativeSession() = false, want true")
	}

	// First allocID on a fresh session is 1; pre-load its reply so the
	// wait cannot block regardless of goroutine scheduling.
	s.msgCh <- agyRPCMessage{ID: float64(1), Result: map[string]any{}}

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.deleteNativeSession()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("deleteNativeSession did not return after the reply")
	}

	lines := strings.Split(strings.TrimSpace(stdin.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("wrote %d lines (%q), want 1 session/delete", len(lines), stdin.String())
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &req); err != nil {
		t.Fatal(err)
	}
	if req["jsonrpc"] != "2.0" || req["method"] != "session/delete" {
		t.Fatalf("request = %v, want jsonrpc 2.0 session/delete", req)
	}
	if req["id"] != float64(1) {
		t.Fatalf("request id = %v, want 1", req["id"])
	}
	params, ok := req["params"].(map[string]any)
	if !ok || params["sessionId"] != "acp_42" {
		t.Fatalf("params = %v, want sessionId acp_42", req["params"])
	}
}
