package main

import (
	"context"
	"encoding/json"
	"flick.app/flickrt"
	"strings"
	"time"
)

// ============================================================================
// Plugin `llm/complete` host service (stdio-jsonrpc callback) and the
// silent one-shot native step.
//
// A plugin process that declared the `llm` capability may ask the daemon to
// run one stateless completion. The daemon never hands credentials to the
// plugin: provider endpoints and keys stay server-side
// (`openAICompatCredentials`), custom `api_key`/`base_url` params are refused,
// and the step runs through the same native, broadcast-free machinery as
// `llm_step_silent` — no chat session, draft checkpoint or usage row is
// touched, and ACP providers are refused because they own a child process.
//
// This file also hosts `ffiLLMStepSilent` (moved verbatim from ffi_agent.go):
// `flick build` bundles only Go files a *used* `foreign effect` declaration
// names, and `llm_step_silent`'s declaration points here, which is what makes
// the `llm/complete` helper below part of the compiled module at all. The
// grouping is deliberate — both are silent, native, one-shot completions.
// ============================================================================

const (
	pluginLLMDefaultTimeout = 30 * time.Second
	pluginLLMMinTimeout     = 1 * time.Second
	pluginLLMMaxTimeout     = 120 * time.Second
)

// pluginLLMTimeout clamps a plugin-supplied timeout_ms into the bounded
// window; a missing or non-positive value means the default.
func pluginLLMTimeout(ms int) time.Duration {
	if ms <= 0 {
		return pluginLLMDefaultTimeout
	}
	d := time.Duration(ms) * time.Millisecond
	if d < pluginLLMMinTimeout {
		return pluginLLMMinTimeout
	}
	if d > pluginLLMMaxTimeout {
		return pluginLLMMaxTimeout
	}
	return d
}

type pluginLLMMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type pluginLLMRequest struct {
	Provider     string             `json:"provider"`
	Model        string             `json:"model"`
	Thinking     string             `json:"thinking"`
	SystemPrompt string             `json:"system_prompt"`
	Messages     []pluginLLMMessage `json:"messages"`
	TimeoutMS    int                `json:"timeout_ms"`
}

type pluginLLMResult struct {
	Content      string `json:"content"`
	Thinking     string `json:"thinking"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

// pluginLLMForbiddenKey reports whether a request key tries to smuggle a
// credential or endpoint override past the daemon-side resolution. Keys are
// compared normalised (case-folded, `_`/`-` stripped) so `apiKey`,
// `api-key` and `base_url` spellings all hit.
func pluginLLMForbiddenKey(key string) bool {
	normalised := strings.Map(func(r rune) rune {
		if r == '_' || r == '-' {
			return -1
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, strings.TrimSpace(key))
	switch normalised {
	case "apikey", "baseurl", "authorization", "bearer", "bearertoken",
		"accesstoken", "authtoken", "token", "password", "secret":
		return true
	}
	return false
}

// resolvePluginLLMModel fills an omitted provider/model from the daemon
// settings (`default_provider`/`default_model`, then the legacy
// `default_chat_*` pair), then from the model catalog: an explicit model
// resolves its provider, an explicit provider resolves its first usable
// catalog model. The fake pair is the last resort for a fake daemon.
func (d *cathedralDaemon) resolvePluginLLMModel(ctx context.Context, reqProvider, reqModel string) (string, string) {
	reqProvider = strings.TrimSpace(reqProvider)
	reqModel = strings.TrimSpace(reqModel)
	settings := map[string]string{}
	if d != nil && d.store != nil {
		if loaded, err := d.store.getSettings(); err == nil {
			settings = loaded
		}
	}
	defProvider := strings.TrimSpace(settings["default_provider"])
	defModel := strings.TrimSpace(settings["default_model"])
	chatProvider := strings.TrimSpace(settings["default_chat_provider"])
	chatModel := strings.TrimSpace(settings["default_chat_model"])

	provider := reqProvider
	// An explicit model with no provider resolves its provider from the
	// catalog rather than inheriting an unrelated default provider.
	if provider == "" && reqModel != "" {
		provider = d.catalogProviderForModel(ctx, reqModel)
	}
	if provider == "" {
		provider = firstNonEmpty(defProvider, chatProvider)
	}

	model := reqModel
	if model == "" {
		// The settings default model only applies to its own provider;
		// anything else falls through to the catalog search below.
		switch provider {
		case defProvider:
			model = defModel
		case chatProvider:
			model = chatModel
		}
	}
	if model == "" && provider != "" {
		model = d.catalogFirstModelForProvider(ctx, provider)
	}
	if provider == "" && model == "" {
		if d != nil && d.fakeLLM {
			return "fake", "fake-default"
		}
		provider, model = d.firstUsableCatalogModel(ctx)
	}
	if provider == "fake" && model == "" {
		model = "fake-default"
	}
	return provider, model
}

// catalogProviderForModel finds the provider owning a model id in the fake
// catalog or the fresh cached catalog.
func (d *cathedralDaemon) catalogProviderForModel(ctx context.Context, model string) string {
	for _, m := range fakeModels() {
		if m.ID == model {
			return m.Provider
		}
	}
	d.ensureModelCatalog(ctx)
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if !d.modelCatalogFreshLocked() {
		return ""
	}
	for _, m := range d.cachedModels {
		if m.ID == model {
			return m.Provider
		}
	}
	return ""
}

// catalogFirstModelForProvider returns the first catalog model with a known
// window for a provider (the fake catalog for `fake`).
func (d *cathedralDaemon) catalogFirstModelForProvider(ctx context.Context, provider string) string {
	if provider == "fake" {
		return "fake-default"
	}
	d.ensureModelCatalog(ctx)
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if !d.modelCatalogFreshLocked() {
		return ""
	}
	for _, m := range d.cachedModels {
		if m.Provider == provider && m.ContextLimit > 0 {
			return m.ID
		}
	}
	return ""
}

// firstUsableCatalogModel is the last-resort default: the first native,
// configured, windowed catalog model.
func (d *cathedralDaemon) firstUsableCatalogModel(ctx context.Context) (string, string) {
	d.ensureModelCatalog(ctx)
	d.modelsMu.Lock()
	models := append([]modelInfo(nil), d.cachedModels...)
	fresh := d.modelCatalogFreshLocked()
	d.modelsMu.Unlock()
	if !fresh {
		return "", ""
	}
	for _, m := range models {
		if m.ContextLimit <= 0 || isACPProvider(m.Provider) {
			continue
		}
		if d.store != nil && !d.providerConfigured(m.Provider) {
			continue
		}
		return m.Provider, m.ID
	}
	return "", ""
}

// handleLLMComplete is the `llm/complete` plugin callback. Capability is
// checked before anything else; every later failure is a params error
// (-32602) except provider/credential failures (-32603).
func (p *pluginProcess) handleLLMComplete(params json.RawMessage) (any, *pluginRPCError) {
	badParams := func(message string) *pluginRPCError {
		return &pluginRPCError{Code: -32602, Message: message}
	}
	if !hasCapability(p.cfg.Capabilities, "llm") {
		return nil, &pluginRPCError{Code: -32001, Message: "llm denied: missing capability"}
	}
	d := p.daemon
	if d == nil {
		return nil, &pluginRPCError{Code: -32603, Message: "llm/complete: daemon is unavailable"}
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(params, &raw); err != nil {
		return nil, badParams("llm/complete: invalid llm/complete params")
	}
	for key := range raw {
		if pluginLLMForbiddenKey(key) {
			return nil, badParams("llm/complete: api_key/base_url overrides are not accepted")
		}
	}
	var in pluginLLMRequest
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, badParams("llm/complete: invalid llm/complete params")
	}
	if len(in.Messages) == 0 {
		return nil, badParams("llm/complete: messages are required")
	}

	// Plugin-supplied system messages fold into the system prompt layers;
	// the rest become history rows for buildOpenAIMessages below.
	systemParts := []string{}
	if text := strings.TrimSpace(in.SystemPrompt); text != "" {
		systemParts = append(systemParts, text)
	}
	history := make([]messageRecord, 0, len(in.Messages))
	sawTurn := false
	for _, msg := range in.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		content := msg.Content
		switch role {
		case "system":
			if text := strings.TrimSpace(content); text != "" {
				systemParts = append(systemParts, text)
			}
		case "user":
			if strings.TrimSpace(content) == "" {
				return nil, badParams("llm/complete: message content is required")
			}
			sawTurn = true
			history = append(history, messageRecord{Author: "user", Content: content})
		case "assistant":
			if strings.TrimSpace(content) == "" {
				return nil, badParams("llm/complete: message content is required")
			}
			sawTurn = true
			history = append(history, messageRecord{Author: "assistant", Content: content})
		default:
			return nil, badParams("llm/complete: unsupported message role " + msg.Role)
		}
	}
	if !sawTurn {
		return nil, badParams("llm/complete: messages must include a user or assistant turn")
	}
	// The base prompt always leads, whatever the plugin sent.
	systemPrompt := withCathedralBasePrompt(strings.Join(systemParts, "\n\n"))

	timeout := pluginLLMTimeout(in.TimeoutMS)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	provider, model := d.resolvePluginLLMModel(ctx, in.Provider, in.Model)
	if isACPProvider(provider) {
		return nil, badParams("llm/complete: ACP providers are not supported (native only)")
	}
	if err := d.validateSessionModel(ctx, provider, model); err != nil {
		return nil, badParams("llm/complete: " + err.Error())
	}
	info, _ := d.findCatalogModel(ctx, provider, model)
	thinking := strings.TrimSpace(in.Thinking)
	if thinking != "" {
		if !containsString(info.ThinkingModes, thinking) {
			return nil, badParams("llm/complete: thinking mode " + thinking + " is not supported by " + provider + "/" + model)
		}
	} else if info.DefaultThinking != "" && containsString(info.ThinkingModes, info.DefaultThinking) {
		thinking = info.DefaultThinking
	} else if len(info.ThinkingModes) > 0 {
		thinking = info.ThinkingModes[0]
	}

	noopText := func(string) {}
	var usage providerUsage
	onUsage := func(u providerUsage) {
		if u.InputTokens > 0 || u.OutputTokens > 0 {
			usage = u
		}
	}
	// Native step path, mirroring ffiLLMStepSilent: no tools, no broadcast,
	// no checkpoint, no session-usage recording. The fake branch is reached
	// only for the explicit fake provider (or a fake test daemon), never via
	// streamProvider's default branch.
	var outThinking, outContent string
	var err error
	if d.fakeLLM || provider == "fake" {
		outThinking, outContent, err = d.streamFake(ctx, model, thinking, history, noopText, noopText)
		if err == nil {
			usage = providerUsage{InputTokens: estimateHistoryTokens(history), OutputTokens: estimateTextTokens(outContent)}
		}
	} else {
		baseURL, bearer, credErr := d.openAICompatCredentials(provider)
		if credErr != nil {
			return nil, &pluginRPCError{Code: -32603, Message: "llm/complete: " + credErr.Error()}
		}
		msgs := d.buildOpenAIMessages(systemPrompt, history)
		outThinking, outContent, _, err = d.streamOpenAICompatStepWith(
			ctx, "", provider, baseURL, bearer, model, thinking, msgs, nil, false,
			onUsage, noopText, noopText, noopText,
		)
	}
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, &pluginRPCError{Code: -32603, Message: "llm/complete: timed out after " + timeout.String()}
		}
		return nil, &pluginRPCError{Code: -32603, Message: "llm/complete: " + err.Error()}
	}
	return pluginLLMResult{
		Content:      outContent,
		Thinking:     outThinking,
		Provider:     provider,
		Model:        model,
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
	}, nil
}

// ffiLLMStepSilent is one stateless native provider step for callers that
// must not touch the chat feed: the widget-repair doctor. Unlike llmStep it
// never broadcasts deltas, never checkpoints a draft and never records
// session usage — the callbacks are no-ops and only the finished step
// returns. Tools are included only when the caller passes specs (the
// doctor passes none); ACP providers are refused because they own the
// session's child process.
func ffiLLMStepSilent(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	thinkingVal := rec.Get("thinking")
	systemVal := rec.Get("system_prompt")
	toolsVal := rec.Get("tools")
	historyVal := rec.Get("history")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	provider := flickrt.AsString(providerVal)
	model := flickrt.AsString(modelVal)
	thinking := flickrt.AsString(thinkingVal)
	systemPrompt := flickrt.AsString(systemVal)
	history := []messageRecord{}
	for _, item := range valuesFromList(historyVal) {
		history = append(history, messageFromValue(item))
	}
	startedAt := time.Now()
	var out llmStepData
	if isACPProvider(provider) && !d.fakeLLM && provider != "fake" {
		out.ErrorMessage = "silent step requires a native provider, not ACP"
		out.DurationMs = time.Since(startedAt).Milliseconds()
		return stepResultValue(out)
	}
	noopText := func(string) {}
	noopUsage := func(providerUsage) {}
	ctx := context.Background()
	var err error
	if d.fakeLLM || provider == "fake" || provider == "" {
		out.Thinking, out.Content, err = d.streamFake(ctx, model, thinking, history, noopText, noopText)
	} else {
		baseURL, bearer, credErr := d.openAICompatCredentials(provider)
		if credErr != nil {
			out.ErrorMessage = credErr.Error()
			out.DurationMs = time.Since(startedAt).Milliseconds()
			return stepResultValue(out)
		}
		msgs := d.buildOpenAIMessages(withCathedralBasePrompt(systemPrompt), history)
		specs := toolSpecsFromValue(toolsVal)
		withTools := len(specs) > 0
		var toolPayload []map[string]any
		if withTools {
			toolPayload = openAIToolsFromSpecs(ctx, specs)
		}
		out.Thinking, out.Content, _, err = d.streamOpenAICompatStepWith(
			ctx, sessionID, provider, baseURL, bearer, model, thinking, msgs, toolPayload, withTools,
			noopUsage, noopText, noopText, noopText,
		)
	}
	if err != nil {
		out.ErrorMessage = err.Error()
	}
	out.DurationMs = time.Since(startedAt).Milliseconds()
	return stepResultValue(out)
}
