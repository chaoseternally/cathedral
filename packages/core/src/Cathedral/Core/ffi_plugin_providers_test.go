package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (d *cathedralDaemon) setPluginProviders(snap pluginProviderSnapshot) {
	d.publishPluginProviders(snap, "")
}

func TestPluginLLMProviderOpenAICompatCatalogAndHeaders(t *testing.T) {
	var seenAuth, seenReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenReferer = r.Header.Get("HTTP-Referer")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"demo-model","name":"Demo Model","context_length":65536}]}`))
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Summary from plugin provider"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := &cathedralDaemon{modelsLoaded: true}
	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{
			{
				ID:         "openrouter",
				Name:       "OpenRouter",
				PluginID:   "or-plugin",
				Transport:  "openai_compat",
				Configured: true,
				BaseURL:    srv.URL + "/v1",
				APIKey:     "sk-test-1234",
				Headers:    []pluginProviderKV{{Key: "HTTP-Referer", Value: "https://cathedral.local"}},
			},
		},
	})

	if !d.providerConfigured("openrouter") {
		t.Fatal("expected plugin LLM provider to be configured")
	}
	spec, err := d.resolveNativeProvider("openrouter")
	baseURL, key := spec.BaseURL, spec.APIKey
	if err != nil {
		t.Fatalf("resolveNativeProvider: %v", err)
	}
	if baseURL != srv.URL+"/v1" || key != "sk-test-1234" {
		t.Fatalf("unexpected credentials: baseURL=%q key=%q", baseURL, key)
	}

	models, err := d.fetchPluginLLMModels(context.Background(), spec)
	if err != nil {
		t.Fatalf("fetchPluginLLMModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "demo-model" || models[0].Provider != "openrouter" {
		t.Fatalf("unexpected models: %+v", models)
	}
	if seenAuth != "Bearer sk-test-1234" || seenReferer != "https://cathedral.local" {
		t.Fatalf("headers not applied: auth=%q referer=%q", seenAuth, seenReferer)
	}

	summary, err := d.summarizeWithProvider(context.Background(), "openrouter", "demo-model", "hello", "")
	if err != nil {
		t.Fatalf("summarizeWithProvider: %v", err)
	}
	if summary != "Summary from plugin provider" {
		t.Fatalf("unexpected summary: %q", summary)
	}
}

func TestPluginLLMProviderStaticModels(t *testing.T) {
	vision := true
	d := &cathedralDaemon{modelsLoaded: true}
	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{
			{
				ID:         "local-rpc",
				Name:       "Local RPC",
				PluginID:   "local-plugin",
				Transport:  "rpc",
				Configured: true,
				Models: []pluginProviderModelSpec{
					{
						ID:              "local-1",
						Name:            "Local One",
						ContextLimit:    32768,
						OutputLimit:     4096,
						ThinkingModes:   []string{"low", "high"},
						DefaultThinking: "low",
						SupportsImages:  &vision,
					},
				},
			},
		},
	})

	spec, ok := d.pluginLLMProvider("local-rpc")
	if !ok {
		t.Fatal("expected local-rpc in registry")
	}
	models, err := d.fetchPluginLLMModels(context.Background(), spec)
	if err != nil {
		t.Fatalf("fetchPluginLLMModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "local-1" || models[0].ContextLimit != 32768 {
		t.Fatalf("unexpected static models: %+v", models)
	}
}

func TestPluginLLMProviderRPCCompleteAndModels(t *testing.T) {
	t.Setenv("CATHEDRAL_PLUGIN_BWRAP", "0")
	root := t.TempDir()
	script := filepath.Join(root, "plugin.sh")
	body := `#!/usr/bin/env sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"llm_provider/models"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"models":[{"id":"rpc-m1","name":"RPC Model","context_limit":16384}]}}\n' "$id"
      ;;
    *'"method":"llm_provider/complete"'*)
      printf '{"jsonrpc":"2.0","method":"llm_provider/delta","params":{"request_id":%s,"content":"do"}}\n' "$id"
      printf '{"jsonrpc":"2.0","method":"llm_provider/delta","params":{"request_id":%s,"content":"ne"}}\n' "$id"
      printf '%s\n' '{"jsonrpc":"2.0","id":'"$id"',"result":{"thinking":"plan","content":"done","tool_calls":[{"id":"c1","name":"read","arguments":"{\"path\":\"README.md\"}"}],"input_tokens":12,"output_tokens":7}}'
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unknown"}}\n' "$id"
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write stub script: %v", err)
	}

	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`); err != nil {
		t.Fatalf("create plugin_states: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('rpc-llm', 1)`); err != nil {
		t.Fatalf("enable rpc-llm: %v", err)
	}
	d := &cathedralDaemon{store: store, hub: newWSHub(), workspaceDir: root}
	d.plugins = newPluginPool(d)
	defer d.plugins.stopAll()
	d.plugins.configure(pluginLaunchConfig{
		ProjectID:    "",
		PluginID:     "rpc-llm",
		Root:         root,
		Command:      []string{"./plugin.sh"},
		TimeoutMS:    5000,
		Capabilities: []string{"net"},
	}, nil)

	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{
			{
				ID:         "my-rpc",
				Name:       "My RPC",
				PluginID:   "rpc-llm",
				PluginRoot: root,
				Transport:  "rpc",
				Configured: true,
			},
		},
	})

	spec, _ := d.pluginLLMProvider("my-rpc")
	models, err := d.fetchPluginLLMModels(context.Background(), spec)
	if err != nil {
		t.Fatalf("fetchPluginLLMModels(rpc): %v", err)
	}
	if len(models) != 1 || models[0].ID != "rpc-m1" || models[0].ContextLimit != 16384 {
		t.Fatalf("unexpected rpc models: %+v", models)
	}

	var chunks []string
	var gotThinking, gotDelta string
	var gotUsage providerUsage
	thinking, content, calls, err := d.runPluginLLMCompleteStep(
		context.Background(),
		spec,
		"rpc-m1",
		"low",
		"sys",
		[]openAIChatMsg{{Role: "user", Content: "hi"}},
		nil,
		true,
		func(u providerUsage) { gotUsage = u },
		func(s string) { gotThinking += s },
		func(s string) { chunks = append(chunks, s); gotDelta += s },
	)
	if err != nil {
		t.Fatalf("runPluginLLMCompleteStep: %v", err)
	}
	if strings.Join(chunks, "/") != "do/ne" {
		t.Fatalf("unexpected chunks %q", chunks)
	}
	if thinking != "plan" || gotThinking != "plan" || content != "done" || gotDelta != "done" {
		t.Fatalf("unexpected outputs: thinking=%q content=%q", thinking, content)
	}
	if gotUsage.InputTokens != 12 || gotUsage.OutputTokens != 7 {
		t.Fatalf("unexpected usage: %+v", gotUsage)
	}
	if len(calls) != 1 || calls[0].Function.Name != "read" || !strings.Contains(calls[0].Function.Arguments, "README.md") {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
}

func TestPluginACPProviderDialectLaunchAndMetadata(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	binPath := filepath.Join(binDir, "fake-acp")
	if err := os.WriteFile(binPath, []byte("#!/usr/bin/env sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake-acp: %v", err)
	}

	d := &cathedralDaemon{modelsLoaded: true}
	d.setPluginProviders(pluginProviderSnapshot{
		ACP: []pluginACPProviderSpec{
			{
				ID:                     "goose-acp",
				Name:                   "Goose ACP",
				Subtitle:               "Local Goose",
				PluginID:               "goose-plugin",
				PluginRoot:             root,
				Command:                "./bin/fake-acp",
				Args:                   []string{"acp", "--stdio"},
				Env:                    []pluginProviderKV{{Key: "GOOSE_TEST", Value: "1"}, {Key: "SECRET_DROP", Value: "nope"}},
				ScrubEnv:               []string{"SECRET_DROP"},
				SkipAuthenticate:       true,
				AuthHint:               "Run goose login",
				InstallHint:            "Install goose CLI",
				ClientCapabilitiesJSON: `{"customCap":true}`,
			},
		},
	})

	if !isACPProvider("goose-acp") {
		t.Fatal("expected goose-acp to be recognized as ACP provider")
	}
	ids := d.allACPProviderIDs()
	found := false
	for _, id := range ids {
		if id == "goose-acp" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("goose-acp missing from allACPProviderIDs: %v", ids)
	}
	if got := d.acpAuthHintFor("goose-acp"); got != "Run goose login" {
		t.Fatalf("acpAuthHintFor = %q, want %q", got, "Run goose login")
	}

	dialect := d.acpDialectFor("goose-acp")
	if !dialect.skipAuthenticate() {
		t.Fatal("expected skipAuthenticate=true")
	}
	stdin := &fakeACPStdin{}
	session := &agyACPSession{stdin: stdin, dialect: dialect}
	if err := session.writeInitialize(1); err != nil {
		t.Fatal(err)
	}
	var init struct {
		Params struct{ ClientCapabilities map[string]any }
	}
	if err := json.Unmarshal(stdin.Bytes(), &init); err != nil {
		t.Fatal(err)
	}
	caps := init.Params.ClientCapabilities
	if caps["customCap"] != true || caps["fs"] == nil {
		b, _ := json.Marshal(caps)
		t.Fatalf("unexpected clientCapabilities: %s", string(b))
	}

	spec, err := d.resolveACPLaunchFor("goose-acp", "/tmp")
	if err != nil {
		t.Fatalf("resolveACPLaunchFor: %v", err)
	}
	if spec.bin != binPath || len(spec.args) != 2 || spec.args[0] != "acp" || spec.args[1] != "--stdio" {
		t.Fatalf("unexpected launch spec: %+v", spec)
	}
	hasGoose := false
	for _, kv := range spec.env {
		if kv == "GOOSE_TEST=1" {
			hasGoose = true
		}
		if strings.HasPrefix(kv, "SECRET_DROP=") {
			t.Fatalf("expected SECRET_DROP to be scrubbed from env, found %q", kv)
		}
	}
	if !hasGoose {
		t.Fatal("expected GOOSE_TEST=1 in launch env")
	}
}

func TestProviderScopeAndRemovedACPOverride(t *testing.T) {
	d := &cathedralDaemon{}
	d.setPluginProviders(pluginProviderSnapshot{
		LLM: []pluginLLMProviderSpec{{ID: "private", ProjectID: "other"}},
		ACP: []pluginACPProviderSpec{{ID: "private-acp", ProjectID: "other"}},
	})
	if _, ok := d.pluginLLMProvider("private"); ok {
		t.Fatal("project provider entered daemon catalog")
	}
	if _, ok := d.pluginACPProvider("private-acp"); ok {
		t.Fatal("project ACP entered daemon catalog")
	}
	_, err := resolveACPLaunchWithDialectAndOverride(d.acpDialectFor("private-acp"), "private-acp", "", acpLaunchOverride{command: "sh"})
	if err == nil {
		t.Fatal("launch override revived an unregistered provider")
	}
}

func TestPluginACPHostEnvAndScrub(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "fake-acp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_HOST_TOKEN", "from-host")
	t.Setenv("SCRUB_ME", "secret")
	dialect := acpPluginDialect{spec: pluginACPProviderSpec{
		ID:         "demo-acp",
		PluginRoot: root,
		PluginID:   "demo",
		Command:    "./fake-acp",
		Env:        []pluginProviderKV{{Key: "CUSTOM", Value: "value"}},
		ScrubEnv:   []string{"SCRUB_ME"},
	}}
	spec, err := dialect.launch("demo-acp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var gotHost, gotCustom, gotScrub bool
	for _, kv := range spec.env {
		switch kv {
		case "TEST_HOST_TOKEN=from-host":
			gotHost = true
		case "CUSTOM=value":
			gotCustom = true
		}
		if strings.HasPrefix(kv, "SCRUB_ME=") {
			gotScrub = true
		}
	}
	if !gotHost || !gotCustom || gotScrub {
		t.Fatalf("unexpected launch env: host=%v custom=%v scrub=%v", gotHost, gotCustom, gotScrub)
	}
}

func TestWasmProviderRespectsCallerCancellation(t *testing.T) {
	entry, _, _ := wasmTestSetup(t, []string{"net"}, 5000, wasmLoopModule())
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := entry.daemon.callProviderPluginRPC(ctx, pluginLLMProviderSpec{PluginID: "wasm-demo"}, "llm_provider/complete", nil)
	if err == nil || ctx.Err() == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("caller cancellation not propagated: %v", err)
	}
}

func TestBuiltinProviderRemovalBlocksNewRequests(t *testing.T) {
	t.Setenv("TEST_PROVIDER_TOKEN", "token")
	d := &cathedralDaemon{}
	d.setPluginProviders(pluginProviderSnapshot{Builtins: []builtinProvider{
		{ID: "custom", Port: "llm_provider", KeyEnv: "TEST_PROVIDER_TOKEN", BaseURL: "https://example.invalid"},
		{ID: "agy-acp", Port: "acp_provider"},
	}})
	if spec, err := d.resolveNativeProvider("custom"); err != nil || spec.APIKey != "token" {
		t.Fatal("registered credentials missing", err)
	}
	if _, ok := d.acpDialectFor("agy-acp").(acpAgyDialect); !ok {
		t.Fatal("registered dialect missing")
	}
	d.setPluginProviders(pluginProviderSnapshot{})
	if _, err := d.resolveNativeProvider("custom"); err == nil {
		t.Fatal("disabled LLM still available")
	}
	if d.acpDialectFor("agy-acp") != nil || len(d.allACPProviderIDs()) != 0 {
		t.Fatal("disabled ACP still available")
	}
}
