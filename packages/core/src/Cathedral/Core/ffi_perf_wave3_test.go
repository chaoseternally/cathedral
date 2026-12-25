package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWave3AttachmentCacheHitAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "attachment.bin")
	if err := os.WriteFile(path, []byte("AAAA"), 0o600); err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, t1, t1); err != nil {
		t.Fatal(err)
	}
	d := &cathedralDaemon{}
	item := attachmentRecord{ID: "att_image", Name: "pic.png", Mime: "image/png", inlinePath: path, Kind: "image"}

	url1, err := d.attachmentDataURL(item)
	if err != nil {
		t.Fatalf("attachmentDataURL initial: %v", err)
	}
	wantURL1 := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("AAAA"))
	if url1 != wantURL1 {
		t.Fatalf("initial data URL = %q, want %q", url1, wantURL1)
	}

	// Same size and restored mtime: the cache must serve the old encoded data
	// without re-reading the file.
	if err := os.WriteFile(path, []byte("BBBB"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, t1, t1); err != nil {
		t.Fatal(err)
	}
	urlHit, err := d.attachmentDataURL(item)
	if err != nil {
		t.Fatalf("attachmentDataURL cached: %v", err)
	}
	if urlHit != wantURL1 {
		t.Fatalf("cached data URL = %q, want unchanged %q", urlHit, wantURL1)
	}

	// mtime change invalidates automatically.
	t2 := t1.Add(time.Second)
	if err := os.Chtimes(path, t2, t2); err != nil {
		t.Fatal(err)
	}
	urlMTime, err := d.attachmentDataURL(item)
	if err != nil {
		t.Fatalf("attachmentDataURL after mtime change: %v", err)
	}
	wantURL2 := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("BBBB"))
	if urlMTime != wantURL2 {
		t.Fatalf("after mtime change data URL = %q, want %q", urlMTime, wantURL2)
	}

	// size change invalidates even when mtime is restored to the cached value.
	if err := os.WriteFile(path, []byte("CCCCDD"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, t2, t2); err != nil {
		t.Fatal(err)
	}
	urlSize, err := d.attachmentDataURL(item)
	if err != nil {
		t.Fatalf("attachmentDataURL after size change: %v", err)
	}
	wantURL3 := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("CCCCDD"))
	if urlSize != wantURL3 {
		t.Fatalf("after size change data URL = %q, want %q", urlSize, wantURL3)
	}

	// Text attachments use the same cache and the same invalidation rules.
	textItem := attachmentRecord{ID: "att_text", Name: "note.txt", Mime: "text/plain", inlinePath: path, Kind: attachmentKindText}
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, t2, t2); err != nil {
		t.Fatal(err)
	}
	text1, err := d.attachmentText(textItem)
	if err != nil || text1 != "hello" {
		t.Fatalf("attachmentText initial = %q, %v; want hello", text1, err)
	}
	if err := os.WriteFile(path, []byte("world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, t2, t2); err != nil {
		t.Fatal(err)
	}
	textHit, err := d.attachmentText(textItem)
	if err != nil || textHit != "hello" {
		t.Fatalf("attachmentText cached = %q, %v; want hello", textHit, err)
	}
	t3 := t2.Add(time.Second)
	if err := os.Chtimes(path, t3, t3); err != nil {
		t.Fatal(err)
	}
	textNew, err := d.attachmentText(textItem)
	if err != nil || textNew != "world" {
		t.Fatalf("attachmentText after mtime change = %q, %v; want world", textNew, err)
	}

	blocks, images := d.userAttachments([]attachmentRecord{textItem, item})
	if !strings.Contains(blocks, "world") || len(images) != 1 {
		t.Fatalf("userAttachments = %q / %d images", blocks, len(images))
	}
	wantURL4 := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("world"))
	img, _ := images[0]["image_url"].(map[string]any)
	if img == nil || img["url"] != wantURL4 {
		t.Fatalf("userAttachments image url = %#v, want %q", img, wantURL4)
	}
}

func TestWave3AttachmentCacheBounded(t *testing.T) {
	var cache attachmentCache
	for i := 0; i < attachmentCacheMaxEntries+10; i++ {
		cache.put(attachmentCacheKey{path: fmt.Sprintf("/tmp/p%d", i), kind: 't', mtime: int64(i), size: 1}, "x")
	}
	cache.mu.Lock()
	entries, total := len(cache.entries), cache.total
	cache.mu.Unlock()
	if entries > attachmentCacheMaxEntries {
		t.Fatalf("cache entries = %d, want <= %d", entries, attachmentCacheMaxEntries)
	}
	if total > attachmentCacheMaxBytes {
		t.Fatalf("cache bytes = %d, want <= %d", total, attachmentCacheMaxBytes)
	}
	oversized := strings.Repeat("x", attachmentCacheMaxBytes+1)
	cache.put(attachmentCacheKey{path: "/tmp/huge", kind: 'b'}, oversized)
	if _, ok := cache.get(attachmentCacheKey{path: "/tmp/huge", kind: 'b'}); ok {
		t.Fatal("oversized value must not enter the cache")
	}
}

func wave3NoopUsage(providerUsage) {}
func wave3NoopString(string)       {}

func TestWave3StreamChatToolDeltaConcatenation(t *testing.T) {
	deltas := make([]string, 300)
	for i := range deltas {
		deltas[i] = fmt.Sprintf("{\"i\":%d,\"text\":\"fragment-%03d\"};", i, i)
	}
	wantArgs := strings.Join(deltas, "")
	contentParts := []string{"Hello ", "streaming ", "world"}
	thoughtParts := []string{"think ", "carefully"}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path %q", r.URL.Path)
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(payload any) {
			raw, _ := json.Marshal(payload)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		for i, part := range thoughtParts {
			write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": part, "content": contentParts[i]}}}})
			_ = i
		}
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": contentParts[len(contentParts)-1]}}}})
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "rec"},
		}}}}}})
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "function": map[string]any{"name": "all"},
		}}}}}})
		for _, delta := range deltas {
			write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "function": map[string]any{"arguments": delta},
			}}}}}})
		}
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	d := &cathedralDaemon{
		modelsLoaded: true,
		cachedModels: []modelInfo{{ID: "test-model", Provider: "test-provider"}},
	}
	spec := &pluginLLMProviderSpec{ID: "test-provider", BaseURL: srv.URL}
	var thinking, content, streamedArgs strings.Builder
	_, returnedContent, calls, err := d.streamOpenAICompatStepWith(
		context.Background(), "", spec, "test-model", "",
		[]openAIChatMsg{{Role: "user", Content: "hi"}}, nil, false,
		wave3NoopUsage,
		func(s string) { thinking.WriteString(s) },
		func(s string) { content.WriteString(s) },
		func(s string) { streamedArgs.WriteString(s) },
	)
	if err != nil {
		t.Fatalf("streamOpenAICompatStepWith: %v", err)
	}
	if returnedContent != strings.Join(contentParts, "") {
		t.Fatalf("returned content = %q, want %q", returnedContent, strings.Join(contentParts, ""))
	}
	if got := thinking.String(); got != strings.Join(thoughtParts, "") {
		t.Fatalf("thinking = %q, want %q", got, strings.Join(thoughtParts, ""))
	}
	if got := content.String(); got != strings.Join(contentParts, "") {
		t.Fatalf("content = %q, want %q", got, strings.Join(contentParts, ""))
	}
	if len(calls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(calls))
	}
	if calls[0].Function.Name != "recall" {
		t.Fatalf("tool name = %q, want recall", calls[0].Function.Name)
	}
	if calls[0].Function.Arguments != wantArgs {
		t.Fatalf("tool arguments length = %d, want %d (prefix mismatch)", len(calls[0].Function.Arguments), len(wantArgs))
	}
	if got := streamedArgs.String(); got != "recall"+wantArgs {
		t.Fatalf("streamed tool args mismatch: got %d bytes, want %d bytes", len(got), len("recall")+len(wantArgs))
	}
}

func TestWave3StreamResponsesToolDeltaConcatenation(t *testing.T) {
	deltas := make([]string, 300)
	for i := range deltas {
		deltas[i] = fmt.Sprintf("{\"i\":%d,\"text\":\"fragment-%03d\"};", i, i)
	}
	wantArgs := strings.Join(deltas, "")
	contentParts := []string{"Hello ", "responses"}
	thoughtParts := []string{"reason ", "here"}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("unexpected path %q", r.URL.Path)
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(payload any) {
			raw, _ := json.Marshal(payload)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		for i, part := range contentParts {
			write(map[string]any{"type": "response.output_text.delta", "delta": part})
			if i < len(thoughtParts) {
				write(map[string]any{"type": "response.reasoning_summary_text.delta", "delta": thoughtParts[i]})
			}
		}
		write(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{
			"type": "function_call", "call_id": "call_1", "name": "recall", "arguments": "",
		}})
		for _, delta := range deltas {
			write(map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": delta})
		}
		write(map[string]any{"type": "response.completed", "response": map[string]any{"usage": map[string]any{
			"input_tokens": 3, "output_tokens": 4,
		}}})
	}))
	defer srv.Close()

	d := &cathedralDaemon{
		modelsLoaded: true,
		cachedModels: []modelInfo{{ID: "test-model", Provider: "test-provider", RecommendedAPI: "responses"}},
	}
	spec := &pluginLLMProviderSpec{ID: "test-provider", BaseURL: srv.URL}
	var thinking, content, streamedArgs strings.Builder
	_, returnedContent, calls, err := d.streamOpenAICompatStepWith(
		context.Background(), "", spec, "test-model", "",
		[]openAIChatMsg{{Role: "user", Content: "hi"}}, nil, false,
		wave3NoopUsage,
		func(s string) { thinking.WriteString(s) },
		func(s string) { content.WriteString(s) },
		func(s string) { streamedArgs.WriteString(s) },
	)
	if err != nil {
		t.Fatalf("streamOpenAICompatStepWith responses: %v", err)
	}
	if got := thinking.String(); got != strings.Join(thoughtParts, "") {
		t.Fatalf("thinking = %q, want %q", got, strings.Join(thoughtParts, ""))
	}
	if got := content.String(); got != strings.Join(contentParts, "") {
		t.Fatalf("content = %q, want %q", got, strings.Join(contentParts, ""))
	}
	if returnedContent != strings.Join(contentParts, "") {
		t.Fatalf("returned content = %q, want %q", returnedContent, strings.Join(contentParts, ""))
	}
	if len(calls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(calls))
	}
	if calls[0].Function.Name != "recall" || calls[0].Function.Arguments != wantArgs {
		t.Fatalf("tool call = %q / %d bytes, want recall / %d bytes", calls[0].Function.Name, len(calls[0].Function.Arguments), len(wantArgs))
	}
	if got := streamedArgs.String(); got != "recall"+wantArgs {
		t.Fatalf("streamed tool args mismatch: got %d bytes, want %d bytes", len(got), len("recall")+len(wantArgs))
	}
}
