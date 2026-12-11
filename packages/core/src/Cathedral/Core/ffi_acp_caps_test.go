package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeACPStdin struct{ bytes.Buffer }

func (f *fakeACPStdin) Close() error { return nil }

func TestACPApplyInitResultParsesCapabilities(t *testing.T) {
	fixture := `{
		"protocolVersion": 2,
		"agentCapabilities": {
			"loadSession": true,
			"promptCapabilities": {"image": true, "audio": false},
			"sessionCapabilities": {
				"list": {},
				"delete": true,
				"resume": {"_meta": {}},
				"close": false
			}
		},
		"authMethods": [
			{"id": "oauth", "name": "OAuth"},
			{"id": "api-key", "name": "API key"},
			{"name": "no id is skipped"},
			{"id": "  padded  "}
		]
	}`
	var result map[string]any
	if err := json.Unmarshal([]byte(fixture), &result); err != nil {
		t.Fatal(err)
	}

	s := &agyACPSession{}
	s.applyInitResult(result)

	if s.protocolVersion != 2 {
		t.Fatalf("protocolVersion = %d, want negotiated 2", s.protocolVersion)
	}
	if !s.canLoad {
		t.Fatal("canLoad should be true from loadSession:true")
	}
	if !s.canList {
		t.Fatal("canList should be true from sessionCapabilities.list object")
	}
	if !s.canDelete {
		t.Fatal("canDelete should be true from sessionCapabilities.delete:true")
	}
	if !s.canResume {
		t.Fatal("canResume should be true from sessionCapabilities.resume object")
	}
	if s.canClose {
		t.Fatal("canClose should stay false from sessionCapabilities.close:false")
	}
	if s.supportsImages == nil || !*s.supportsImages {
		t.Fatalf("supportsImages = %v, want true from promptCapabilities.image", s.supportsImages)
	}
	wantMethods := []string{"oauth", "api-key", "padded"}
	if len(s.authMethods) != len(wantMethods) {
		t.Fatalf("authMethods = %v, want %v", s.authMethods, wantMethods)
	}
	for i, want := range wantMethods {
		if s.authMethods[i] != want {
			t.Fatalf("authMethods[%d] = %q, want %q (all: %v)", i, s.authMethods[i], want, s.authMethods)
		}
	}
}

func TestACPApplyInitResultDefaults(t *testing.T) {
	s := &agyACPSession{}
	s.applyInitResult(map[string]any{})

	if s.canLoad {
		t.Fatal("canLoad should be cleared when loadSession is absent")
	}
	if s.protocolVersion != 0 || s.canList || s.canDelete || s.canResume || s.canClose {
		t.Fatalf("expected zero capabilities, got protocol=%d list=%v delete=%v resume=%v close=%v",
			s.protocolVersion, s.canList, s.canDelete, s.canResume, s.canClose)
	}
	if len(s.authMethods) != 0 {
		t.Fatalf("authMethods = %v, want empty", s.authMethods)
	}
	if s.supportsImages != nil {
		t.Fatalf("supportsImages = %v, want nil (unknown)", *s.supportsImages)
	}
}

func TestACPClientCapabilities(t *testing.T) {
	for _, provider := range []string{"agy-acp", "codex-acp"} {
		caps := acpClientCapabilities(provider)
		fs, ok := caps["fs"].(map[string]any)
		if !ok || fs["readTextFile"] != false || fs["writeTextFile"] != false {
			t.Fatalf("%s fs = %v, want read/write false", provider, caps["fs"])
		}
		if caps["terminal"] != false {
			t.Fatalf("%s terminal = %v, want false", provider, caps["terminal"])
		}
		elicitation, ok := caps["elicitation"].(map[string]any)
		if !ok {
			t.Fatalf("%s elicitation = %v, want form object", provider, caps["elicitation"])
		}
		if _, ok := elicitation["form"].(map[string]any); !ok {
			t.Fatalf("%s elicitation.form = %v, want empty object", provider, elicitation["form"])
		}
		if _, present := caps["session"]; present {
			t.Fatalf("%s must not advertise session capabilities: %v", provider, caps["session"])
		}
	}

	for _, provider := range []string{"opencode", "opencode-acp"} {
		caps := acpClientCapabilities(provider)
		session, ok := caps["session"].(map[string]any)
		if !ok {
			t.Fatalf("%s session = %v, want compaction object", provider, caps["session"])
		}
		if _, ok := session["compaction"].(map[string]any); !ok {
			t.Fatalf("%s session.compaction = %v, want empty object", provider, session["compaction"])
		}
	}
}

func TestACPAgentReplyForRequest(t *testing.T) {
	result, isError, code := acpAgentReplyForRequest("elicitation/create")
	if isError || code != 0 {
		t.Fatalf("elicitation/create: isError=%v code=%d, want result cancel", isError, code)
	}
	if result["action"] != "cancel" {
		t.Fatalf("elicitation/create result = %v, want action:cancel", result)
	}

	for _, method := range []string{"fs/read_text_file", "fs/write_text_file", "terminal/create", "terminal/output", "unknown/method"} {
		result, isError, code := acpAgentReplyForRequest(method)
		if !isError || code != -32601 || result != nil {
			t.Fatalf("%s: result=%v isError=%v code=%d, want -32601 error", method, result, isError, code)
		}
	}
}

func TestACPReplyUnsupportedAgentRequestWrites(t *testing.T) {
	stdin := &fakeACPStdin{}
	s := &agyACPSession{stdin: stdin}
	s.replyUnsupportedAgentRequest(agyRPCMessage{ID: 7, Method: "elicitation/create"})
	s.replyUnsupportedAgentRequest(agyRPCMessage{ID: "abc", Method: "fs/read_text_file"})

	lines := strings.Split(strings.TrimSpace(stdin.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrote %d lines (%q), want 2 replies", len(lines), stdin.String())
	}

	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["id"] != float64(7) {
		t.Fatalf("first reply id = %v, want 7", first["id"])
	}
	if _, hasError := first["error"]; hasError {
		t.Fatalf("elicitation reply must not be an error: %v", first)
	}
	result, ok := first["result"].(map[string]any)
	if !ok || result["action"] != "cancel" {
		t.Fatalf("elicitation reply result = %v, want action:cancel", first["result"])
	}

	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if second["id"] != "abc" {
		t.Fatalf("second reply id = %v, want abc", second["id"])
	}
	rpcErr, ok := second["error"].(map[string]any)
	if !ok || rpcErr["code"] != float64(-32601) {
		t.Fatalf("fs reply error = %v, want code -32601", second["error"])
	}
	if msg, _ := rpcErr["message"].(string); !strings.Contains(msg, "fs/read_text_file") {
		t.Fatalf("fs reply message = %q, want method named", msg)
	}
}

func TestIsACPAuthError(t *testing.T) {
	authCases := []error{
		&agyRPCError{Code: 401, Message: "unauthorized"},
		errors.New("ACP RPC error 401: unauthorized"),
		errors.New("please authenticate to continue"),
		errors.New("Authentication required"),
		errors.New("not logged in"),
		errors.New("please login first"),
		errors.New("log in with your account"),
	}
	for _, err := range authCases {
		if !isACPAuthError(err) {
			t.Fatalf("isACPAuthError(%v) = false, want true", err)
		}
	}

	for _, err := range []error{nil, errors.New("session not found"), errors.New("ACP RPC error -32601: method not found")} {
		if isACPAuthError(err) {
			t.Fatalf("isACPAuthError(%v) = true, want false", err)
		}
	}
}

func TestACPTryAuthenticateSkips(t *testing.T) {
	cause := errors.New("authentication required")

	// agy/antigravity: browser login would block stdio, surface as-is.
	for _, provider := range []string{"agy", "agy-acp", "antigravity"} {
		s := &agyACPSession{provider: provider, authMethods: []string{"oauth"}}
		ok, err := s.tryAuthenticate(context.Background(), cause)
		if ok || err != cause {
			t.Fatalf("%s: ok=%v err=%v, want (false, original cause)", provider, ok, err)
		}
	}

	// No advertised methods: original error unchanged.
	s := &agyACPSession{provider: "codex-acp"}
	ok, err := s.tryAuthenticate(context.Background(), cause)
	if ok || err != cause {
		t.Fatalf("no methods: ok=%v err=%v, want (false, original cause)", ok, err)
	}

	// Non-auth failure: never authenticates.
	s = &agyACPSession{provider: "codex-acp", authMethods: []string{"oauth"}}
	other := errors.New("session not found")
	ok, err = s.tryAuthenticate(context.Background(), other)
	if ok || err != other {
		t.Fatalf("non-auth: ok=%v err=%v, want (false, original cause)", ok, err)
	}
}
