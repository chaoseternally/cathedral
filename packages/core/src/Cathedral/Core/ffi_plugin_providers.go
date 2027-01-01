package main

import (
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ============================================================================
// Plugin-registered LLM (`llm_provider`) and ACP (`acp_provider`) providers.
//
// Flick (`Cathedral.Core.PluginProviders`) discovers enabled wrap plugins,
// calls `llm_provider/list` / `acp_provider/list`, validates IDs and shapes,
// and pushes the validated snapshot here via `ffiSetPluginProviders`.
// Go consumes the registry across model catalog refresh, native OpenAI-compat
// streaming, custom RPC completions, compaction, `llm/complete`, and ACP
// dialect/launch/auth resolution.
// ============================================================================

type pluginProviderKV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type pluginProviderModelSpec struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	ContextLimit    int      `json:"context_limit"`
	OutputLimit     int      `json:"output_limit"`
	ThinkingModes   []string `json:"thinking_modes"`
	DefaultThinking string   `json:"default_thinking"`
	SupportsImages  *bool    `json:"supports_images"`
	RecommendedAPI  string   `json:"recommended_api"`
	ReasoningField  string   `json:"reasoning_field"`
}

type builtinProvider struct {
	ID          string `json:"id"`
	PluginID    string `json:"plugin_id"`
	Port        string `json:"port"`
	KeyEnv      string `json:"key_env"`
	KeySetting  string `json:"key_setting"`
	BaseEnv     string `json:"base_env"`
	BaseSetting string `json:"base_setting"`
	BaseURL     string `json:"base_url"`
}

type pluginLLMProviderSpec struct {
	chatGPT    bool
	builtin    *builtinProvider
	ID         string                    `json:"id"`
	Name       string                    `json:"name"`
	Subtitle   string                    `json:"subtitle"`
	PluginID   string                    `json:"plugin_id"`
	PluginRoot string                    `json:"plugin_root"`
	ProjectID  string                    `json:"project_id"`
	Transport  string                    `json:"transport"` // "openai_compat" | "rpc"
	Configured bool                      `json:"configured"`
	Source     string                    `json:"source"`
	MaskedHint string                    `json:"masked_hint"`
	BaseURL    string                    `json:"base_url"`
	APIKey     string                    `json:"api_key"`
	Headers    []pluginProviderKV        `json:"headers"`
	Models     []pluginProviderModelSpec `json:"models"`
}

type pluginACPProviderSpec struct {
	builtin                bool
	ID                     string             `json:"id"`
	Name                   string             `json:"name"`
	Subtitle               string             `json:"subtitle"`
	PluginID               string             `json:"plugin_id"`
	PluginRoot             string             `json:"plugin_root"`
	ProjectID              string             `json:"project_id"`
	Capabilities           []string           `json:"capabilities"`
	Command                string             `json:"command"`
	Args                   []string           `json:"args"`
	Env                    []pluginProviderKV `json:"env"`
	ScrubEnv               []string           `json:"scrub_env"`
	SkipAuthenticate       bool               `json:"skip_authenticate"`
	AuthHint               string             `json:"auth_hint"`
	InstallHint            string             `json:"install_hint"`
	ClientCapabilitiesJSON string             `json:"client_capabilities_json"`
}

type pluginProviderSnapshot struct {
	Builtins []builtinProvider       `json:"builtins"`
	Failures []string                `json:"failures"`
	LLM      []pluginLLMProviderSpec `json:"llm"`
	ACP      []pluginACPProviderSpec `json:"acp"`
}

func ffiPluginProviders(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.pluginProvidersMu.RLock()
	defer d.pluginProvidersMu.RUnlock()
	return d.pluginProvidersJSON
}

func ffiSetPluginProviders(_ *flickrt.Fiber, daemonVal, jsonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	raw := strings.TrimSpace(flickrt.AsString(jsonVal))
	if d == nil || raw == "" {
		return flickrt.Unit
	}
	var snap pluginProviderSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return flickrt.Unit
	}
	for _, failure := range snap.Failures {
		log.Printf("provider discovery: %s", failure)
	}
	d.publishPluginProviders(snap, raw)
	return flickrt.Unit
}

func (d *cathedralDaemon) publishPluginProviders(snap pluginProviderSnapshot, raw string) {
	if d == nil {
		return
	}
	llmMap := make(map[string]pluginLLMProviderSpec, len(snap.LLM))
	llmOrder := make([]string, 0, len(snap.LLM))
	acpMap := make(map[string]pluginACPProviderSpec, len(snap.ACP))
	acpOrder := make([]string, 0, len(snap.ACP))
	for i := range snap.Builtins {
		b := &snap.Builtins[i]
		switch b.Port {
		case "llm_provider":
			llmMap[b.ID] = pluginLLMProviderSpec{ID: b.ID, PluginID: b.PluginID, Transport: "openai_compat", builtin: b}
			llmOrder = append(llmOrder, b.ID)
		case "acp_provider":
			acpMap[b.ID] = pluginACPProviderSpec{ID: b.ID, PluginID: b.PluginID, builtin: true}
			acpOrder = append(acpOrder, b.ID)
		}
	}
	for _, item := range snap.LLM {
		id := strings.TrimSpace(item.ID)
		if id == "" || item.ProjectID != "" {
			continue
		}
		if _, exists := llmMap[id]; exists {
			continue
		}
		llmMap[id] = item
		llmOrder = append(llmOrder, id)
	}
	for _, item := range snap.ACP {
		id := strings.TrimSpace(item.ID)
		if id == "" || item.ProjectID != "" {
			continue
		}
		if _, exists := acpMap[id]; exists {
			continue
		}
		acpMap[id] = item
		acpOrder = append(acpOrder, id)
	}
	d.pluginProvidersMu.Lock()
	d.pluginProvidersJSON = raw
	d.pluginLLMProviders = llmMap
	d.pluginLLMOrder = llmOrder
	d.pluginACPProviders = acpMap
	d.pluginACPOrder = acpOrder
	d.pluginProvidersMu.Unlock()
}

func (d *cathedralDaemon) pluginLLMProvider(id string) (pluginLLMProviderSpec, bool) {
	if d == nil {
		return pluginLLMProviderSpec{}, false
	}
	d.pluginProvidersMu.RLock()
	defer d.pluginProvidersMu.RUnlock()
	spec, ok := d.pluginLLMProviders[strings.TrimSpace(id)]
	return spec, ok
}

func (d *cathedralDaemon) pluginLLMProviderList() []pluginLLMProviderSpec {
	if d == nil {
		return nil
	}
	d.pluginProvidersMu.RLock()
	defer d.pluginProvidersMu.RUnlock()
	out := make([]pluginLLMProviderSpec, 0, len(d.pluginLLMOrder))
	for _, id := range d.pluginLLMOrder {
		if spec, ok := d.pluginLLMProviders[id]; ok {
			out = append(out, spec)
		}
	}
	return out
}

func (d *cathedralDaemon) pluginACPProvider(id string) (pluginACPProviderSpec, bool) {
	if d == nil {
		return pluginACPProviderSpec{}, false
	}
	d.pluginProvidersMu.RLock()
	defer d.pluginProvidersMu.RUnlock()
	spec, ok := d.pluginACPProviders[strings.TrimSpace(id)]
	return spec, ok
}

func (d *cathedralDaemon) allACPProviderIDs() []string {
	if d == nil {
		return nil
	}
	d.pluginProvidersMu.RLock()
	defer d.pluginProvidersMu.RUnlock()
	return d.pluginACPOrder // immutable after publication
}

func (spec *pluginLLMProviderSpec) applyHeaders(req *http.Request) {
	if spec.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+spec.APIKey)
	}
	for _, kv := range spec.Headers {
		req.Header.Set(kv.Key, kv.Value)
	}
}

func pluginModelsToCatalog(provider string, items []pluginProviderModelSpec) []modelInfo {
	out := make([]modelInfo, 0, len(items))
	for _, m := range items {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		out = append(out, modelInfo{
			ID:              id,
			Name:            name,
			Provider:        provider,
			ContextLimit:    m.ContextLimit,
			OutputLimit:     m.OutputLimit,
			ThinkingModes:   m.ThinkingModes,
			DefaultThinking: m.DefaultThinking,
			SupportsImages:  m.SupportsImages,
			RecommendedAPI:  m.RecommendedAPI,
			ReasoningField:  m.ReasoningField,
		})
	}
	return out
}

// callProviderPluginRPC invokes an RPC method on the plugin owning a
// `llm_provider` spec, transparently supporting both `stdio-jsonrpc` and
// `wasm` plugin runtimes.
func (d *cathedralDaemon) callProviderPluginRPC(ctx context.Context, spec pluginLLMProviderSpec, method string, params any) (string, error) {
	if d == nil {
		return "", errors.New("daemon is unavailable")
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	if d.plugins != nil && d.plugins.hasConfig(spec.ProjectID, spec.PluginID) {
		proc, err := d.plugins.admit(spec.ProjectID, spec.PluginID)
		if err != nil {
			return "", err
		}
		val, err := proc.callContext(ctx, method, string(rawParams), false)
		if err != nil {
			return "", err
		}
		return flickrt.AsString(val), nil
	}
	entry, err := d.wasmPool().admit(spec.ProjectID, spec.PluginID)
	if err != nil {
		return "", err
	}
	return entry.callContext(ctx, method, string(rawParams))
}

type pluginLLMModelsResponse struct {
	Models []pluginProviderModelSpec `json:"models"`
}

// fetchPluginLLMModels resolves the model catalog for a plugin-registered LLM
// provider: inline models win if declared, otherwise `openai_compat` fetches
// `/models` and `rpc` invokes `llm_provider/models`.
func (d *cathedralDaemon) fetchPluginLLMModels(ctx context.Context, spec pluginLLMProviderSpec) ([]modelInfo, error) {
	if len(spec.Models) > 0 {
		return pluginModelsToCatalog(spec.ID, spec.Models), nil
	}
	if spec.Transport == "rpc" {
		raw, err := d.callProviderPluginRPC(ctx, spec, "llm_provider/models", map[string]any{
			"provider": spec.ID,
		})
		if err != nil {
			return nil, err
		}
		var resp pluginLLMModelsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			return nil, fmt.Errorf("invalid llm_provider/models response: %w", err)
		}
		return pluginModelsToCatalog(spec.ID, resp.Models), nil
	}
	return d.fetchOpenAICompatModels(ctx, &spec)
}

type providerDelta struct {
	RequestID int64  `json:"request_id"`
	Thinking  string `json:"thinking"`
	Content   string `json:"content"`
}

type providerStreamKey struct{}
type providerStream struct {
	thinking, content     strings.Builder
	onThinking, onContent func(string)
}

func (s *providerStream) emit(delta providerDelta) {
	if delta.Thinking != "" {
		s.thinking.WriteString(delta.Thinking)
		if s.onThinking != nil {
			s.onThinking(delta.Thinking)
		}
	}
	if delta.Content != "" {
		s.content.WriteString(delta.Content)
		if s.onContent != nil {
			s.onContent(delta.Content)
		}
	}
}

type pluginRPCToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type pluginRPCCompleteResponse struct {
	Content         string              `json:"content"`
	Thinking        string              `json:"thinking"`
	ToolCalls       []pluginRPCToolCall `json:"tool_calls"`
	InputTokens     int                 `json:"input_tokens"`
	OutputTokens    int                 `json:"output_tokens"`
	CacheReadTokens *int                `json:"cache_read_tokens"`
}

// runPluginLLMCompleteStep runs one completion turn through a custom `rpc`
// `llm_provider` plugin (`llm_provider/complete`), emitting thinking/content
// deltas, token usage, and structured tool calls for Cathedral's native loop.
func (d *cathedralDaemon) runPluginLLMCompleteStep(
	ctx context.Context,
	spec pluginLLMProviderSpec,
	model, thinking, systemPrompt string,
	msgs []openAIChatMsg,
	tools []map[string]any,
	withTools bool,
	onUsage func(providerUsage),
	onThinking func(string),
	onDelta func(string),
) (string, string, []openAIToolCall, error) {
	payload := map[string]any{
		"provider":      spec.ID,
		"model":         model,
		"thinking":      thinking,
		"system_prompt": systemPrompt,
		"messages":      msgs,
		"with_tools":    withTools,
	}
	if withTools && len(tools) > 0 {
		payload["tools"] = tools
	}
	stream := &providerStream{onThinking: onThinking, onContent: onDelta}
	ctx = context.WithValue(ffiCallContext(ctx), providerStreamKey{}, stream)
	raw, err := d.callProviderPluginRPC(ctx, spec, "llm_provider/complete", payload)
	if err != nil {
		return "", "", nil, err
	}
	var resp pluginRPCCompleteResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return "", "", nil, fmt.Errorf("invalid llm_provider/complete response: %w", err)
	}
	// A streamed field may be omitted or repeated verbatim in the final result.
	final := providerDelta{}
	if stream.thinking.Len() == 0 {
		final.Thinking = resp.Thinking
	}
	if stream.content.Len() == 0 {
		final.Content = resp.Content
	}
	stream.emit(final)
	resp.Thinking, resp.Content = stream.thinking.String(), stream.content.String()
	if onUsage != nil && (resp.InputTokens > 0 || resp.OutputTokens > 0 || resp.CacheReadTokens != nil) {
		var cached int
		if resp.CacheReadTokens != nil {
			cached = *resp.CacheReadTokens
		}
		onUsage(providerUsage{
			InputTokens:     resp.InputTokens,
			OutputTokens:    resp.OutputTokens,
			CacheReadTokens: cached,
			CacheReported:   resp.CacheReadTokens != nil,
		})
	}
	calls := make([]openAIToolCall, 0, len(resp.ToolCalls))
	for _, tc := range resp.ToolCalls {
		name := strings.TrimSpace(tc.Name)
		if name == "" {
			continue
		}
		id := strings.TrimSpace(tc.ID)
		if id == "" {
			id = newID("plugin_call")
		}
		args := tc.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		calls = append(calls, openAIToolCall{
			ID:   id,
			Type: "function",
			Function: openAIToolCallFn{
				Name:      name,
				Arguments: args,
			},
		})
	}
	return resp.Thinking, resp.Content, calls, nil
}

// ============================================================================
// Plugin ACP Dialect
// ============================================================================

// acpPluginDialect adapts a plugin-registered ACP provider spec into
// Cathedral's shared `acpDialect` interface, inheriting generic JSON-RPC
// framing, handshake, streaming, tool tracking and child-session routing from
// `acpPlainDialect`.
type acpPluginDialect struct {
	acpPlainDialect
	spec pluginACPProviderSpec
}

func (p acpPluginDialect) launch(provider, workspaceDir string) (acpLaunchSpec, error) {
	cmdName := strings.TrimSpace(p.spec.Command)
	if cmdName == "" {
		return acpLaunchSpec{}, fmt.Errorf("ACP provider %q has no command configured", provider)
	}
	bin, err := resolvePluginExecutable(p.spec.PluginRoot, cmdName)
	if err != nil {
		return acpLaunchSpec{}, err
	}
	env := append([]string{}, os.Environ()...)
	for _, kv := range p.spec.Env {
		if k := strings.TrimSpace(kv.Key); k != "" {
			env = append(env, k+"="+kv.Value)
		}
	}
	env = p.scrubEnv(env)
	args := append([]string{}, p.spec.Args...)
	return acpLaunchSpec{
		provider: provider,
		bin:      bin,
		args:     args,
		cmdDir:   workspaceDir,
		env:      env,
		isNPX:    filepath.Base(bin) == "npx",
	}, nil
}

func (p acpPluginDialect) clientCapabilities(caps map[string]any) map[string]any {
	raw := strings.TrimSpace(p.spec.ClientCapabilitiesJSON)
	if raw == "" {
		return caps
	}
	var extra map[string]any
	if err := json.Unmarshal([]byte(raw), &extra); err != nil || len(extra) == 0 {
		return caps
	}
	if caps == nil {
		caps = map[string]any{}
	}
	for k, v := range extra {
		caps[k] = v
	}
	return caps
}

func (p acpPluginDialect) scrubEnv(env []string) []string {
	if len(p.spec.ScrubEnv) == 0 {
		return env
	}
	drop := make(map[string]bool, len(p.spec.ScrubEnv))
	for _, key := range p.spec.ScrubEnv {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			drop[trimmed] = true
		}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if idx := strings.Index(kv, "="); idx > 0 && drop[kv[:idx]] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (p acpPluginDialect) skipAuthenticate() bool {
	return p.spec.SkipAuthenticate
}
