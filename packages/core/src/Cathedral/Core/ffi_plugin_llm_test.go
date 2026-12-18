package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// pluginLLMTestProc builds a plugin process over a real (minimal) store with
// the given capabilities and settings, for `llm/complete` callback tests.
func pluginLLMTestProc(t *testing.T, caps []string, fake bool, settings map[string]string) *pluginProcess {
	t.Helper()
	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`); err != nil {
		t.Fatalf("create settings: %v", err)
	}
	for key, value := range settings {
		if err := store.setSetting(key, value); err != nil {
			t.Fatalf("set setting %s: %v", key, err)
		}
	}
	d := &cathedralDaemon{
		store:        store,
		hub:          newWSHub(),
		workspaceDir: t.TempDir(),
		fakeLLM:      fake,
	}
	return &pluginProcess{
		daemon: d,
		cfg:    pluginLaunchConfig{PluginID: "llm-plugin", Capabilities: caps},
	}
}

func callPluginLLM(t *testing.T, proc *pluginProcess, params string) (pluginLLMResult, *pluginRPCError) {
	t.Helper()
	result, rpcErr := proc.handleCallback("llm/complete", json.RawMessage(params))
	if rpcErr != nil {
		return pluginLLMResult{}, rpcErr
	}
	out, ok := result.(pluginLLMResult)
	if !ok {
		t.Fatalf("llm/complete result type %T, want pluginLLMResult", result)
	}
	return out, nil
}

const pluginLLMUserMsg = `{"messages":[{"role":"user","content":"hello"}]}`

func TestPluginLLMCompleteCapabilityGate(t *testing.T) {
	for _, caps := range [][]string{nil, {}, {"net"}, {"fs_read"}} {
		proc := pluginLLMTestProc(t, caps, true, nil)
		out, rpcErr := callPluginLLM(t, proc, `{"provider":"fake","model":"fake-default",`+strings.TrimPrefix(pluginLLMUserMsg, "{"))
		if rpcErr == nil {
			t.Fatalf("caps=%v: got %+v, want -32001 denial", caps, out)
		}
		if rpcErr.Code != -32001 || rpcErr.Message != "llm denied: missing capability" {
			t.Fatalf("caps=%v: err = %+v, want -32001 llm denied: missing capability", caps, rpcErr)
		}
	}
}

func TestPluginLLMCompleteRefusesACPProviders(t *testing.T) {
	proc := pluginLLMTestProc(t, []string{"llm"}, false, nil)
	for _, provider := range []string{"agy-acp", "codex-acp", "opencode-acp"} {
		params := `{"provider":"` + provider + `","model":"some-model",` + strings.TrimPrefix(pluginLLMUserMsg, "{")
		_, rpcErr := callPluginLLM(t, proc, params)
		if rpcErr == nil || rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, "ACP providers are not supported") {
			t.Fatalf("provider=%s: err=%+v, want ACP refusal", provider, rpcErr)
		}
	}
}

func TestPluginLLMCompleteRejectsInvalidModelAndThinking(t *testing.T) {
	proc := pluginLLMTestProc(t, []string{"llm"}, true, nil)

	_, rpcErr := callPluginLLM(t, proc, `{"provider":"fake","model":"no-such-model",`+strings.TrimPrefix(pluginLLMUserMsg, "{"))
	if rpcErr == nil || rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, "is not available") {
		t.Fatalf("unknown model: err=%+v, want not-available rejection", rpcErr)
	}

	// fake-no-window exists in the catalog but has no context window.
	_, rpcErr = callPluginLLM(t, proc, `{"provider":"fake","model":"fake-no-window",`+strings.TrimPrefix(pluginLLMUserMsg, "{"))
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "no known context window") {
		t.Fatalf("windowless model: err=%+v, want window rejection", rpcErr)
	}

	_, rpcErr = callPluginLLM(t, proc, `{"provider":"fake","model":"fake-default","thinking":"ultra",`+strings.TrimPrefix(pluginLLMUserMsg, "{"))
	if rpcErr == nil || rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, "thinking mode") {
		t.Fatalf("bad thinking: err=%+v, want thinking rejection", rpcErr)
	}
}

func TestPluginLLMCompleteRejectsCredentialOverridesAndBadMessages(t *testing.T) {
	proc := pluginLLMTestProc(t, []string{"llm"}, true, nil)
	bad := []struct{ name, params string }{
		{"api_key", `{"provider":"fake","model":"fake-default","api_key":"sk-x",` + strings.TrimPrefix(pluginLLMUserMsg, "{")},
		{"base_url", `{"provider":"fake","model":"fake-default","base_url":"https://evil.example/v1",` + strings.TrimPrefix(pluginLLMUserMsg, "{")},
		{"no messages", `{"provider":"fake","model":"fake-default"}`},
		{"empty content", `{"provider":"fake","model":"fake-default","messages":[{"role":"user","content":" "}]}`},
		{"tool role", `{"provider":"fake","model":"fake-default","messages":[{"role":"tool","content":"x"}]}`},
		{"system only", `{"provider":"fake","model":"fake-default","messages":[{"role":"system","content":"only"}]}`},
	}
	for _, tc := range bad {
		_, rpcErr := callPluginLLM(t, proc, tc.params)
		if rpcErr == nil || rpcErr.Code != -32602 {
			t.Fatalf("%s: err=%+v, want -32602", tc.name, rpcErr)
		}
		if strings.Contains(tc.params, "sk-x") && strings.Contains(rpcErr.Message, "sk-x") {
			t.Fatalf("api_key value leaked into error: %q", rpcErr.Message)
		}
	}
}

func TestPluginLLMCompleteDefaultsFromSettings(t *testing.T) {
	proc := pluginLLMTestProc(t, []string{"llm"}, true, map[string]string{
		"default_provider": "fake",
		"default_model":    "fake-alt",
	})
	out, rpcErr := callPluginLLM(t, proc, pluginLLMUserMsg)
	if rpcErr != nil {
		t.Fatalf("settings default: %v", rpcErr)
	}
	if out.Provider != "fake" || out.Model != "fake-alt" {
		t.Fatalf("result = %+v, want fake/fake-alt from settings", out)
	}
	if !strings.Contains(out.Content, "[fake:fake-alt]") || !strings.Contains(out.Content, "hello") {
		t.Fatalf("content=%q, want fake reply to hello", out.Content)
	}
	if out.InputTokens <= 0 || out.OutputTokens <= 0 {
		t.Fatalf("usage = %d/%d, want positive fake accounting", out.InputTokens, out.OutputTokens)
	}
}

func TestPluginLLMCompleteProviderOnlyFallsBackToCatalogModel(t *testing.T) {
	// No settings at all: an explicit fake provider resolves fake-default.
	proc := pluginLLMTestProc(t, []string{"llm"}, true, nil)
	out, rpcErr := callPluginLLM(t, proc, `{"provider":"fake",`+strings.TrimPrefix(pluginLLMUserMsg, "{"))
	if rpcErr != nil {
		t.Fatalf("provider-only: %v", rpcErr)
	}
	if out.Provider != "fake" || out.Model != "fake-default" {
		t.Fatalf("result = %+v, want fake/fake-default", out)
	}
}

func TestPluginLLMTimeoutClamp(t *testing.T) {
	cases := map[int]time.Duration{
		0:       30 * time.Second,
		-500:    30 * time.Second,
		1:       1 * time.Second,
		999:     1 * time.Second,
		1500:    1500 * time.Millisecond,
		30000:   30 * time.Second,
		120000:  120 * time.Second,
		9999999: 120 * time.Second,
	}
	for ms, want := range cases {
		if got := pluginLLMTimeout(ms); got != want {
			t.Fatalf("pluginLLMTimeout(%d) = %v, want %v", ms, got, want)
		}
	}
}

// capturedProviderRequest is what the fake OpenAI-compatible server saw.
type capturedProviderRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Auth string
}

func pluginLLMNativeServer(t *testing.T) (*httptest.Server, *capturedProviderRequest) {
	t.Helper()
	captured := &capturedProviderRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.Auth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, captured)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking!\",\"content\":\"Hello \"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world\"}}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, captured
}

func pluginLLMNativeProc(t *testing.T, srvURL string) *pluginProcess {
	t.Helper()
	t.Setenv("OPENCODE_GO_BASE_URL", srvURL)
	t.Setenv("OPENCODE_GO_API_KEY", "test-key-secret")
	proc := pluginLLMTestProc(t, []string{"llm"}, false, nil)
	proc.daemon.publishPluginProviders(pluginProviderSnapshot{Builtins: []builtinProvider{{ID: "opencode-go", Port: "llm_provider", KeyEnv: "OPENCODE_GO_API_KEY", BaseEnv: "OPENCODE_GO_BASE_URL"}}}, "")
	proc.daemon.cachedModels = []modelInfo{{
		ID: "test-model", Name: "Test", Provider: "opencode-go",
		ContextLimit: 128000, OutputLimit: 4096,
		ThinkingModes: []string{"low", "high"}, DefaultThinking: "low",
	}}
	proc.daemon.modelsFetched = time.Now()
	proc.daemon.modelsLoaded = true
	return proc
}

func TestPluginLLMCompleteNativeSuccessPreservesBasePrompt(t *testing.T) {
	srv, captured := pluginLLMNativeServer(t)
	proc := pluginLLMNativeProc(t, srv.URL)

	// The plugin tries to lead with its own prompt (and even inlines the
	// base prompt at the tail); the daemon must still send the base prompt
	// first, exactly once, followed by the plugin layers.
	paramsRaw, err := json.Marshal(map[string]any{
		"provider":      "opencode-go",
		"model":         "test-model",
		"thinking":      "high",
		"system_prompt": "Be terse. " + cathedralBasePrompt,
		"messages": []map[string]string{
			{"role": "system", "content": "extra layer"},
			{"role": "user", "content": "hi"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, rpcErr := callPluginLLM(t, proc, string(paramsRaw))
	if rpcErr != nil {
		t.Fatalf("native completion: %v", rpcErr)
	}
	if out.Content != "Hello world" || out.Thinking != "thinking!" {
		t.Fatalf("result = %+v, want Hello world / thinking!", out)
	}
	if out.Provider != "opencode-go" || out.Model != "test-model" {
		t.Fatalf("result = %+v, want opencode-go/test-model", out)
	}
	if out.InputTokens != 11 || out.OutputTokens != 7 {
		t.Fatalf("usage = %d/%d, want 11/7", out.InputTokens, out.OutputTokens)
	}

	if captured.Model != "test-model" {
		t.Fatalf("provider saw model %q", captured.Model)
	}
	if len(captured.Messages) != 2 || captured.Messages[0].Role != "system" || captured.Messages[1].Role != "user" {
		t.Fatalf("provider messages = %+v", captured.Messages)
	}
	system := captured.Messages[0].Content
	if !strings.HasPrefix(system, cathedralBasePrompt) {
		t.Fatalf("system prompt does not lead with base prompt: %.120q", system)
	}
	if strings.Count(system, cathedralBasePrompt) != 1 {
		t.Fatalf("base prompt must appear exactly once: %q", system)
	}
	if !strings.Contains(system, "Be terse.") || !strings.Contains(system, "extra layer") {
		t.Fatalf("system prompt lost plugin layers: %q", system)
	}
	if captured.Messages[1].Content != "hi" {
		t.Fatalf("user message = %q", captured.Messages[1].Content)
	}
	if captured.Auth != "Bearer test-key-secret" {
		t.Fatalf("provider auth = %q, want daemon-side credential", captured.Auth)
	}

	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "test-key-secret") || strings.Contains(string(raw), srv.URL) {
		t.Fatalf("result leaked credential/endpoint: %s", raw)
	}
}

func TestPluginLLMCompleteCatalogModelFallback(t *testing.T) {
	srv, captured := pluginLLMNativeServer(t)
	proc := pluginLLMNativeProc(t, srv.URL)

	// Provider only: the (fresh, seeded) catalog supplies test-model.
	out, rpcErr := callPluginLLM(t, proc, `{"provider":"opencode-go",`+strings.TrimPrefix(pluginLLMUserMsg, "{"))
	if rpcErr != nil {
		t.Fatalf("catalog fallback: %v", rpcErr)
	}
	if out.Model != "test-model" || captured.Model != "test-model" {
		t.Fatalf("result/captured model = %q/%q, want test-model", out.Model, captured.Model)
	}
}
