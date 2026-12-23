package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestACPContentText(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{name: "string", in: "hello", want: "hello"},
		{name: "empty string", in: "", want: ""},
		{name: "map text", in: map[string]any{"type": "text", "text": "hi"}, want: "hi"},
		{name: "map content string", in: map[string]any{"content": "nested"}, want: "nested"},
		{name: "map content map text", in: map[string]any{"content": map[string]any{"text": "deep"}}, want: "deep"},
		{name: "map empty text falls to content", in: map[string]any{"text": "", "content": "fallback"}, want: "fallback"},
		{name: "array joins in order", in: []any{
			"a",
			map[string]any{"text": "b"},
			map[string]any{"content": []any{"c", map[string]any{"text": "d"}}},
		}, want: "abcd"},
		{name: "nested array", in: []any{[]any{"x", "y"}, "z"}, want: "xyz"},
		{name: "nil", in: nil, want: ""},
		{name: "number", in: float64(42), want: ""},
		{name: "empty map", in: map[string]any{}, want: ""},
	}
	for _, tc := range cases {
		if got := acpContentText(tc.in); got != tc.want {
			t.Errorf("%s: acpContentText(%#v) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestACPChunkThinking(t *testing.T) {
	thinking := map[string]any{"type": "thinking", "text": "reasoning"}
	text := map[string]any{"type": "text", "text": "answer"}
	cases := []struct {
		name string
		in   any
		want bool
	}{
		{name: "thinking map", in: thinking, want: true},
		{name: "text map", in: text, want: false},
		{name: "map without type", in: map[string]any{"text": "x"}, want: false},
		{name: "all thinking array", in: []any{thinking, map[string]any{"type": "thinking", "text": "more"}}, want: true},
		{name: "mixed array", in: []any{thinking, text}, want: false},
		{name: "plain string array", in: []any{"hello"}, want: false},
		{name: "string", in: "hello", want: false},
		{name: "empty array", in: []any{}, want: false},
		{name: "nil", in: nil, want: false},
		{name: "textless array", in: []any{map[string]any{"type": "image"}}, want: false},
	}
	for _, tc := range cases {
		if got := acpChunkThinking(tc.in); got != tc.want {
			t.Errorf("%s: acpChunkThinking(%#v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestACPStopReasonError(t *testing.T) {
	cases := []struct {
		name    string
		in      map[string]any
		wantMsg string
		wantBad bool
	}{
		{name: "nil", in: nil, wantMsg: "", wantBad: false},
		{name: "empty", in: map[string]any{}, wantMsg: "", wantBad: false},
		{name: "end_turn", in: map[string]any{"stopReason": "end_turn"}, wantMsg: "", wantBad: false},
		{name: "end_turn snake padded uppercase", in: map[string]any{"stop_reason": " END_TURN "}, wantMsg: "", wantBad: false},
		{name: "cancelled", in: map[string]any{"stopReason": "cancelled"}, wantMsg: "", wantBad: false},
		{name: "max_tokens", in: map[string]any{"stopReason": "max_tokens"}, wantMsg: "Достигнут лимит ответа агента (max_tokens)", wantBad: true},
		{name: "max_tokens snake", in: map[string]any{"stop_reason": "max_tokens"}, wantMsg: "Достигнут лимит ответа агента (max_tokens)", wantBad: true},
		{name: "max_turn_requests", in: map[string]any{"stopReason": "max_turn_requests"}, wantMsg: "Достигнут лимит шагов агента (max_turn_requests)", wantBad: true},
		{name: "refusal", in: map[string]any{"stopReason": "refusal"}, wantMsg: "Агент отказался выполнять запрос (refusal)", wantBad: true},
		{name: "unknown", in: map[string]any{"stopReason": "token_limit_exceeded"}, wantMsg: "Агент завершился с ошибкой (token_limit_exceeded)", wantBad: true},
	}
	for _, tc := range cases {
		msg, bad := acpStopReasonError(tc.in)
		if msg != tc.wantMsg || bad != tc.wantBad {
			t.Errorf("%s: acpStopReasonError(%v) = (%q, %v), want (%q, %v)", tc.name, tc.in, msg, bad, tc.wantMsg, tc.wantBad)
		}
	}
}

func TestACPRetryInfo(t *testing.T) {
	future := time.Now().Add(90 * time.Second).UTC().Format(time.RFC3339)

	// OpenCode meta retry: attempt 3 is displayed as 2.
	upd := map[string]any{
		"_meta": map[string]any{
			"opencode/retry": map[string]any{
				"attempt":     float64(3),
				"nextRetryAt": future,
				"error":       map[string]any{"message": "boom"},
			},
		},
	}
	attempt, delayMs, message, cleared, ok := acpRetryInfo(upd)
	if !ok || cleared {
		t.Fatalf("meta retry: ok=%v cleared=%v, want ok=true cleared=false", ok, cleared)
	}
	if attempt != 2 {
		t.Fatalf("meta retry attempt = %d, want 2 (3-1)", attempt)
	}
	if delayMs < 0 || delayMs > 90_000 {
		t.Fatalf("meta retry delayMs = %d, want within [0, 90000]", delayMs)
	}
	if message != "boom" {
		t.Fatalf("meta retry message = %q, want %q", message, "boom")
	}

	// First attempt clamps to 1; json.Number attempts are accepted.
	upd = map[string]any{
		"_meta": map[string]any{
			"opencode/retry": map[string]any{"attempt": json.Number("1"), "error": "oops"},
		},
	}
	attempt, _, message, _, ok = acpRetryInfo(upd)
	if !ok || attempt != 1 || message != "oops" {
		t.Fatalf("meta retry clamp: got attempt=%d message=%q ok=%v, want 1/oops/true", attempt, message, ok)
	}

	// Null retry clears a pending retry.
	upd = map[string]any{
		"_meta": map[string]any{"opencode/retry": nil},
	}
	attempt, delayMs, message, cleared, ok = acpRetryInfo(upd)
	if !ok || !cleared || attempt != 0 || delayMs != 0 || message != "" {
		t.Fatalf("cleared retry: got (%d, %d, %q, %v, %v), want (0, 0, \"\", true, true)", attempt, delayMs, message, cleared, ok)
	}

	// No retry anywhere: not recognized.
	if _, _, _, _, ok = acpRetryInfo(map[string]any{"sessionUpdate": "session_info_update"}); ok {
		t.Fatal("plain session_info_update must not be recognized as a retry")
	}
	if _, _, _, _, ok = acpRetryInfo(nil); ok {
		t.Fatal("nil update must not be recognized as a retry")
	}

	// Direct top-level fallback fields (past nextRetryAt clamps delay to 0).
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	attempt, delayMs, message, cleared, ok = acpRetryInfo(map[string]any{
		"attempt":     2,
		"nextRetryAt": past,
		"message":     "again",
	})
	if !ok || cleared || attempt != 1 || delayMs != 0 || message != "again" {
		t.Fatalf("direct retry: got attempt=%d delay=%d message=%q cleared=%v ok=%v, want 1/0/again/false/true", attempt, delayMs, message, cleared, ok)
	}

	// Meta without a numeric attempt falls through to the direct attempt.
	attempt, _, _, _, ok = acpRetryInfo(map[string]any{
		"attempt": 5,
		"_meta":   map[string]any{"opencode/retry": map[string]any{"message": "ignored attempt source"}},
	})
	if !ok || attempt != 4 {
		t.Fatalf("fallthrough retry: got attempt=%d ok=%v, want 4/true", attempt, ok)
	}
}

func TestACPCostNumbers(t *testing.T) {
	cases := []struct {
		name     string
		in       map[string]any
		wantAmt  float64
		wantCurr string
		wantOK   bool
	}{
		{name: "nested cost", in: map[string]any{"cost": map[string]any{"amount": 1.5, "currency": "USD"}}, wantAmt: 1.5, wantCurr: "USD", wantOK: true},
		{name: "nested int amount", in: map[string]any{"cost": map[string]any{"amount": 2, "currency": "EUR"}}, wantAmt: 2, wantCurr: "EUR", wantOK: true},
		{name: "direct cost keys", in: map[string]any{"cost_amount": 2.5, "cost_currency": "EUR"}, wantAmt: 2.5, wantCurr: "EUR", wantOK: true},
		{name: "direct amount only", in: map[string]any{"amount": 3.0}, wantAmt: 3, wantCurr: "", wantOK: true},
		{name: "empty", in: map[string]any{}, wantAmt: 0, wantCurr: "", wantOK: false},
		{name: "nil", in: nil, wantAmt: 0, wantCurr: "", wantOK: false},
	}
	for _, tc := range cases {
		amt, curr, ok := acpCostNumbers(tc.in)
		if amt != tc.wantAmt || curr != tc.wantCurr || ok != tc.wantOK {
			t.Errorf("%s: acpCostNumbers(%v) = (%v, %q, %v), want (%v, %q, %v)", tc.name, tc.in, amt, curr, ok, tc.wantAmt, tc.wantCurr, tc.wantOK)
		}
	}
}

func TestACPImageBlocked(t *testing.T) {
	supported := true
	unsupported := false
	cases := []struct {
		name     string
		supports *bool
		n        int
		want     bool
	}{
		{name: "unknown support with images", supports: nil, n: 2, want: false},
		{name: "supported with images", supports: &supported, n: 2, want: false},
		{name: "unsupported with images", supports: &unsupported, n: 1, want: true},
		{name: "unsupported without images", supports: &unsupported, n: 0, want: false},
		{name: "unknown without images", supports: nil, n: 0, want: false},
	}
	for _, tc := range cases {
		if got := acpImageBlocked(tc.supports, tc.n); got != tc.want {
			t.Errorf("%s: acpImageBlocked(%v, %d) = %v, want %v", tc.name, tc.supports, tc.n, got, tc.want)
		}
	}
}

func TestTruncateRunesTail(t *testing.T) {
	if got := truncateRunesTail("short", 10); got != "short" {
		t.Fatalf("short string changed: %q", got)
	}
	if got := truncateRunesTail("anything", 0); got != "anything" {
		t.Fatalf("limit 0 must return input, got %q", got)
	}
	if got := truncateRunesTail("anything", -1); got != "anything" {
		t.Fatalf("negative limit must return input, got %q", got)
	}
	if got, want := truncateRunesTail("0123456789ABCDEF", 5), "…\nBCDEF"; got != want {
		t.Fatalf("truncateRunesTail kept head instead of tail: got %q, want %q", got, want)
	}
	if got, want := truncateRunesTail("абвгдеж", 3), "…\nдеж"; got != want {
		t.Fatalf("unicode tail: got %q, want %q", got, want)
	}
}

func TestBuildACPContextPromptReplaysLastTen(t *testing.T) {
	d := &cathedralDaemon{}
	history := []messageRecord{}
	for i := 1; i <= 15; i++ {
		author := "user"
		if i%2 == 0 {
			author = "assistant"
		}
		history = append(history, messageRecord{
			ID:      fmt.Sprintf("msg_%02d", i),
			Author:  author,
			Content: fmt.Sprintf("message-%02d", i),
		})
	}
	history = append(history, messageRecord{ID: "msg_current", Author: "user", Content: "current request"})

	prefix := d.buildACPContextPrompt("", "SYS", history, "", false)
	if !prefix.HasSystem {
		t.Fatal("fresh session prefix must carry the system prompt")
	}
	if !strings.Contains(prefix.Text, "SYS") {
		t.Fatalf("prefix missing system prompt, got: %q", prefix.Text)
	}
	if !strings.Contains(prefix.Text, "message-15") {
		t.Fatalf("prefix missing newest prior message (message-15), got: %q", prefix.Text)
	}
	if !strings.Contains(prefix.Text, "message-06") {
		t.Fatalf("prefix missing tail start (message-06), got: %q", prefix.Text)
	}
	for _, dropped := range []string{"message-01", "message-05"} {
		if strings.Contains(prefix.Text, dropped) {
			t.Fatalf("prefix must replay only the last 10 prior messages, but contains %q: %q", dropped, prefix.Text)
		}
	}
}

func TestACPBackgroundShellDoesNotBlock(t *testing.T) {
	tracker := newACPToolTracker(&cathedralDaemon{}, "ses_test")
	tracker.handleToolUpdate(map[string]any{
		"toolCallId": "call_shell",
		"kind":       "execute",
		"title":      "shell",
		"status":     "running",
		"rawInput":   map[string]any{"background": true, "command": "sleep 5"},
	}, "")
	if !tracker.hasOpenWork() {
		t.Fatal("background shell tool is still open work")
	}
	if tracker.hasBlockingOpenWork() {
		t.Fatal("background shell command must not hold the turn open")
	}

	// JSON-string rawInput with cmd is recognized too.
	tracker.handleToolUpdate(map[string]any{
		"toolCallId": "call_shell_2",
		"kind":       "execute",
		"title":      "shell",
		"status":     "running",
		"rawInput":   `{"background":true,"cmd":"sleep 5"}`,
	}, "")
	if !tracker.hasOpenWork() || tracker.hasBlockingOpenWork() {
		t.Fatalf("JSON-string background shell: hasOpenWork=%v hasBlockingOpenWork=%v, want true/false", tracker.hasOpenWork(), tracker.hasBlockingOpenWork())
	}

	// A plain unfinished tool still blocks.
	tracker.handleToolUpdate(map[string]any{
		"toolCallId": "call_plain",
		"kind":       "execute",
		"title":      "shell",
		"status":     "running",
		"rawInput":   map[string]any{"command": "sleep 5"},
	}, "")
	if !tracker.hasBlockingOpenWork() {
		t.Fatal("plain unfinished tool must be blocking open work")
	}
}

func TestACPBackgroundShellFinishAllMarker(t *testing.T) {
	tracker := newACPToolTracker(&cathedralDaemon{}, "ses_test")
	tracker.handleToolUpdate(map[string]any{
		"toolCallId": "call_shell",
		"kind":       "execute",
		"title":      "shell",
		"status":     "running",
		"rawInput":   map[string]any{"background": true, "command": "sleep 5"},
	}, "")

	logs := tracker.finishAll(false)
	if len(logs) != 1 {
		t.Fatalf("finishAll logs = %d, want 1", len(logs))
	}
	if logs[0].Status != "ok" {
		t.Fatalf("background shell status = %q, want fallback ok", logs[0].Status)
	}
	if !strings.Contains(logs[0].Output, "[фоновая shell-команда продолжается вне хода]") {
		t.Fatalf("background shell output missing continuation marker: %q", logs[0].Output)
	}
}

func TestACPReferenceLinesPathOnly(t *testing.T) {
	ctx := &messageContext{References: []referenceSnapshot{
		{Kind: "file", Target: "src/main.go", Status: "ok", Content: "<file path=\"src/main.go\">\nSECRET BODY\n</file>"},
		{Kind: "dir", Target: "docs", Status: "truncated", Content: "<dir>whole tree</dir>"},
		{Kind: "file", Target: "gone.txt", Status: "missing", Content: "<file path=\"gone.txt\" status=\"missing\"/>"},
		{Kind: "session", Target: "ses_abc", Status: "ok", Content: "<session id=\"ses_abc\">excerpt</session>"},
	}}
	got := acpReferenceLines(ctx)
	for _, want := range []string{"@src/main.go", "@docs (частично)", "@gone.txt (недоступен)", "<session id=\"ses_abc\">excerpt</session>"} {
		if !strings.Contains(got, want) {
			t.Errorf("acpReferenceLines missing %q: %q", want, got)
		}
	}
	for _, leaked := range []string{"SECRET BODY", "whole tree"} {
		if strings.Contains(got, leaked) {
			t.Errorf("acpReferenceLines leaked inlined snapshot %q: %q", leaked, got)
		}
	}
	if got := acpReferenceLines(nil); got != "" {
		t.Errorf("acpReferenceLines(nil) = %q, want empty", got)
	}
}

func TestACPResourceLinks(t *testing.T) {
	root := t.TempDir()
	ctx := &messageContext{References: []referenceSnapshot{
		{Kind: "file", Target: "src/main.go", Status: "ok"},
		{Kind: "dir", Target: "docs", Status: "ok"},
		{Kind: "file", Target: "src/main.go", Status: "ok"}, // duplicate link
		{Kind: "file", Target: "../escape.txt", Status: "ok"},
		{Kind: "session", Target: "ses_abc", Status: "ok"},
	}}
	links := acpResourceLinks(ctx, root)
	if len(links) != 2 {
		t.Fatalf("links = %d, want 2 (file+dir, deduped, no escape/session): %#v", len(links), links)
	}
	if links[0]["type"] != "resource_link" || links[0]["name"] != "main.go" {
		t.Fatalf("first link = %#v, want resource_link main.go", links[0])
	}
	uri, _ := links[0]["uri"].(string)
	if !strings.HasPrefix(uri, "file://") || !strings.Contains(uri, "/src/main.go") {
		t.Fatalf("first link uri = %q, want file://…/src/main.go", uri)
	}
	if links[1]["name"] != "docs" {
		t.Fatalf("second link name = %#v, want docs", links[1]["name"])
	}
	if got := acpResourceLinks(ctx, ""); got != nil {
		t.Fatalf("links without workspace = %#v, want nil", got)
	}
}
