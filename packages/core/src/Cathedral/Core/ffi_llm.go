package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The fake provider is deterministic on purpose: every test can rely on a
// known window and on thinking modes being offered.
const (
	fakeContextLimit = 128000
	fakeOutputLimit  = 8192
)

// fakeModels is a deterministic catalog for tests: a normal model, a second
// model with a different thinking set, and one with no known window.
func fakeModels() []modelInfo {
	vision := true
	noVision := false
	return []modelInfo{
		{
			ID: "fake-default", Name: "Fake LLM", Provider: "fake",
			ContextLimit: fakeContextLimit, OutputLimit: fakeOutputLimit,
			ThinkingModes: []string{"low", "high"}, DefaultThinking: "low",
			SupportsImages: &vision,
		},
		{
			ID: "fake-alt", Name: "Fake Alt", Provider: "fake",
			ContextLimit: 16384, OutputLimit: 4096,
			ThinkingModes: []string{"medium"}, DefaultThinking: "medium",
			SupportsImages: &noVision,
		},
		{
			ID: "fake-no-window", Name: "Fake No Window", Provider: "fake",
			ContextLimit: 0, OutputLimit: 0,
		},
	}
}

func fakeModelInfo() modelInfo { return fakeModels()[0] }

// ---- LlmProtocol Flick bridge seams (thin JSON conversions) ----

type llmChatMsgWire struct {
	CodexReasoning []codexReasoning `json:"codex_reasoning,omitempty"`
	Role           string           `json:"role"`
	Content        any              `json:"content"`
	ToolCalls      []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID     string           `json:"tool_call_id,omitempty"`
	Name           string           `json:"name,omitempty"`
	Reasoning      string           `json:"reasoning,omitempty"`
	ReasoningField string           `json:"reasoning_field,omitempty"`
	CacheControl   map[string]any   `json:"cache_control,omitempty"`
}

type llmChatRequestInput struct {
	Provider        string           `json:"provider"`
	Model           string           `json:"model"`
	Thinking        string           `json:"thinking"`
	DefaultThinking string           `json:"default_thinking"`
	ReasoningField  string           `json:"reasoning_field"`
	IncludeTools    bool             `json:"include_tools"`
	Messages        []llmChatMsgWire `json:"messages"`
	Tools           []map[string]any `json:"tools"`
}

type llmResponsesRequestInput struct {
	Provider     string           `json:"provider"`
	Model        string           `json:"model"`
	Thinking     string           `json:"thinking"`
	CacheKey     string           `json:"cache_key"`
	IncludeTools bool             `json:"include_tools"`
	Messages     []llmChatMsgWire `json:"messages"`
	Tools        []map[string]any `json:"tools"`
}

type llmStreamDelta struct {
	DeltaKind string `json:"delta_kind"`
	Text      string `json:"text"`
}

type llmStreamUsage struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	CacheReadTokens *int `json:"cache_read_tokens"`
}

type llmStreamFold struct {
	State        json.RawMessage  `json:"state"`
	Deltas       []llmStreamDelta `json:"deltas"`
	Usage        *llmStreamUsage  `json:"usage"`
	Done         bool             `json:"done"`
	ErrorMessage string           `json:"error_message"`
}

type llmStreamFinalCall struct {
	ID        string `json:"id"`
	CallType  string `json:"call_type"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type llmStreamFinal struct {
	Thinking string               `json:"thinking"`
	Content  string               `json:"content"`
	Calls    []llmStreamFinalCall `json:"calls"`
}

type llmModelWire struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Provider        string   `json:"provider"`
	ContextLimit    int      `json:"context_limit"`
	OutputLimit     int      `json:"output_limit"`
	ThinkingModes   []string `json:"thinking_modes"`
	DefaultThinking string   `json:"default_thinking"`
	SupportsImages  *bool    `json:"supports_images"`
	RecommendedAPI  string   `json:"recommended_api"`
	ReasoningField  string   `json:"reasoning_field"`
}

type llmHistoryToolCall struct {
	CallID    string `json:"call_id"`
	Tool      string `json:"tool"`
	Output    string `json:"output"`
	Arguments string `json:"arguments"`
}

type llmHistoryPart struct {
	PartType  string               `json:"part_type"`
	Text      string               `json:"text"`
	ToolCalls []llmHistoryToolCall `json:"tool_calls"`
}

type llmHistoryReference struct {
	Content string `json:"content"`
}

type llmHistoryAttachment struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	LineCount int    `json:"line_count"`
	Text      string `json:"text,omitempty"`
	Missing   bool   `json:"missing,omitempty"`
	URL       string `json:"url,omitempty"`
}

type llmHistoryMessage struct {
	Author      string                 `json:"author"`
	ID          string                 `json:"id"`
	Content     string                 `json:"content"`
	Thinking    string                 `json:"thinking"`
	Parts       []llmHistoryPart       `json:"parts"`
	ToolCalls   []llmHistoryToolCall   `json:"tool_calls"`
	References  []llmHistoryReference  `json:"references"`
	Attachments []llmHistoryAttachment `json:"attachments"`
}

type llmHistoryInput struct {
	SystemPrompt string              `json:"system_prompt"`
	History      []llmHistoryMessage `json:"history"`
}

func chatMessagesWire(msgs []openAIChatMsg) []llmChatMsgWire {
	out := make([]llmChatMsgWire, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, llmChatMsgWire{
			Role:           m.Role,
			Content:        m.Content,
			ToolCalls:      m.ToolCalls,
			ToolCallID:     m.ToolCallID,
			Name:           m.Name,
			Reasoning:      m.Reasoning,
			ReasoningField: m.ReasoningField,
			CacheControl:   m.CacheControl,
		})
	}
	return out
}

func normalizeMessageContent(content any) any {
	items, ok := content.([]any)
	if !ok {
		return content
	}
	parts := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if part, ok := item.(map[string]any); ok {
			parts = append(parts, part)
		}
	}
	return parts
}

func callLlmOpenAIBuiltinToolsFlick(core, skills, subagent bool) []map[string]any {
	input, _ := json.Marshal(map[string]bool{"core": core, "skills": skills, "subagent": subagent})
	raw := F_Cathedral_Core_LlmProtocol__openai_builtin_tools_json(flickBridgeFiber(), string(input))
	var tools []map[string]any
	if json.Unmarshal([]byte(raw), &tools) != nil || tools == nil {
		return []map[string]any{}
	}
	return tools
}

func callLlmFilterOpenAIToolsFlick(tools []map[string]any, dropNames, dropGroups []string, dropPrefix string) []map[string]any {
	input, _ := json.Marshal(map[string]any{
		"tools":       tools,
		"drop_names":  dropNames,
		"drop_groups": dropGroups,
		"drop_prefix": dropPrefix,
	})
	raw := F_Cathedral_Core_LlmProtocol__filter_openai_tools_json(flickBridgeFiber(), string(input))
	var out []map[string]any
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []map[string]any{}
	}
	return out
}

func callLlmOpenAIToolsFromSpecsFlick(specs []toolSpec, subagent bool) []map[string]any {
	items := make([]map[string]any, 0, len(specs))
	for _, spec := range specs {
		items = append(items, map[string]any{
			"name":            spec.Name,
			"description":     spec.Description,
			"parameters_json": spec.ParametersJSON,
		})
	}
	input, _ := json.Marshal(map[string]any{"specs": items, "subagent": subagent})
	raw := F_Cathedral_Core_LlmProtocol__openai_tools_from_specs_json(flickBridgeFiber(), string(input))
	var out []map[string]any
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []map[string]any{}
	}
	return out
}

func callLlmThinkingBodyFlick(provider, model, level string) map[string]any {
	input, _ := json.Marshal(map[string]string{"provider": provider, "model": model, "level": level})
	raw := F_Cathedral_Core_LlmProtocol__thinking_body_json(flickBridgeFiber(), string(input))
	var out map[string]any
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

func callLlmThinkingSupportsOffFlick(provider, model string) bool {
	input, _ := json.Marshal(map[string]string{"provider": provider, "model": model})
	return F_Cathedral_Core_LlmProtocol__thinking_supports_off_query(flickBridgeFiber(), string(input))
}

func callLlmResolveThinkingLevelFlick(provider, model, level, defaultThinking string) string {
	input, _ := json.Marshal(map[string]string{
		"provider":         provider,
		"model":            model,
		"level":            level,
		"default_thinking": defaultThinking,
	})
	return F_Cathedral_Core_LlmProtocol__resolve_thinking_level(flickBridgeFiber(), string(input))
}

func callLlmChooseThinkingFlick(requested string, supported []string, defaultMode string, found bool) string {
	input, _ := json.Marshal(map[string]any{
		"requested": requested,
		"supported": supported,
		"default":   defaultMode,
		"found":     found,
	})
	return F_Cathedral_Core_LlmProtocol__choose_thinking(flickBridgeFiber(), string(input))
}

func callLlmExtractThinkingMetaFlick(meta map[string]any) ([]string, string) {
	rawMeta, _ := json.Marshal(meta)
	raw := F_Cathedral_Core_LlmProtocol__extract_thinking_meta_json(flickBridgeFiber(), string(rawMeta))
	var res struct {
		Modes   []string `json:"modes"`
		Default string   `json:"default"`
	}
	if json.Unmarshal([]byte(raw), &res) != nil {
		return []string{}, ""
	}
	if res.Modes == nil {
		res.Modes = []string{}
	}
	return res.Modes, res.Default
}

func callLlmExtractVisionSupportFlick(meta map[string]any) *bool {
	rawMeta, _ := json.Marshal(meta)
	raw := F_Cathedral_Core_LlmProtocol__extract_vision_support_json(flickBridgeFiber(), string(rawMeta))
	var value *bool
	if json.Unmarshal([]byte(raw), &value) != nil {
		return nil
	}
	return value
}

func (d *cathedralDaemon) streamProvider(ctx context.Context, sessionID, assistantID, provider, model, thinking, systemPrompt string, history []messageRecord, onUsage func(providerUsage), onThinking func(string), onDelta func(string)) (string, string, []toolCallLog, error) {
	// Go-built paths (subagent runs, deliveries, jobs) get the same
	// guarantee as the native loop: the base prompt always leads.
	systemPrompt = withCathedralBasePrompt(systemPrompt)
	if onThinking == nil {
		onThinking = func(string) {}
	}
	if onDelta == nil {
		onDelta = func(string) {}
	}
	if onUsage == nil {
		onUsage = func(providerUsage) {}
	}
	if d.fakeLLM || provider == "fake" || provider == "" {
		t, r, err := d.streamFake(ctx, model, thinking, history, onThinking, onDelta)
		if err == nil {
			// The fake provider is deterministic: report the same accounting shape
			// the real providers return so the measured/estimated split is testable.
			onUsage(providerUsage{InputTokens: estimateHistoryTokens(history), OutputTokens: estimateTextTokens(r)})
		}
		return t, r, nil, err
	}
	if isACPProvider(provider) {
		res, err := d.streamACP(ctx, provider, sessionID, assistantID, model, thinking, systemPrompt, history, onUsage, onThinking, onDelta)
		return res.Thinking, res.Content, nil, err
	}
	spec, err := d.resolveNativeProvider(provider)
	if err != nil {
		return "", "", nil, err
	}
	if spec.Transport == "rpc" {
		msgs := d.buildOpenAIMessages(systemPrompt, history)
		t, r, _, err := d.runPluginLLMCompleteStep(ctx, spec, model, thinking, systemPrompt, msgs, nil, false, onUsage, onThinking, onDelta)
		return t, r, nil, err
	}
	return d.streamOpenAICompat(ctx, sessionID, &spec, model, thinking, systemPrompt, history, onUsage, onThinking, onDelta)
}

func (d *cathedralDaemon) streamFake(ctx context.Context, model, thinking string, history []messageRecord, onThinking func(string), onDelta func(string)) (string, string, error) {
	lastPrompt := ""
	if len(history) > 0 {
		lastPrompt = history[len(history)-1].Content
	}
	thinkingLabel := ""
	if thinking != "" {
		thinkingLabel = " thinking=" + thinking
	}
	thought := fmt.Sprintf("Анализирую запрос (%d символов) и формирую ответ для %s%s.", len(lastPrompt), model, thinkingLabel)
	var fullThought strings.Builder
	for i, w := range strings.Split(thought, " ") {
		if ctx.Err() != nil {
			return fullThought.String(), "", ctx.Err()
		}
		chunk := w
		if i > 0 {
			chunk = " " + w
		}
		fullThought.WriteString(chunk)
		onThinking(chunk)
		select {
		case <-ctx.Done():
			return fullThought.String(), "", ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}

	imageNote := ""
	if len(history) > 0 && len(history[len(history)-1].Attachments) > 0 {
		imageNote = fmt.Sprintf(" [images: %d]", len(history[len(history)-1].Attachments))
	}
	reply := fmt.Sprintf("[fake:%s] Получил запрос: %s%s", model, lastPrompt, imageNote)
	var full strings.Builder
	for i, w := range strings.Split(reply, " ") {
		if ctx.Err() != nil {
			return fullThought.String(), full.String(), ctx.Err()
		}
		chunk := w
		if i > 0 {
			chunk = " " + w
		}
		full.WriteString(chunk)
		onDelta(chunk)
		select {
		case <-ctx.Done():
			return fullThought.String(), full.String(), ctx.Err()
		case <-time.After(12 * time.Millisecond):
		}
	}
	return fullThought.String(), full.String(), nil
}

type openAIToolCallFn struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function openAIToolCallFn `json:"function"`
}

const defaultReasoningField = "reasoning_content"

type openAIChatMsg struct {
	Role           string           `json:"role"`
	Content        any              `json:"content"`
	ToolCalls      []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID     string           `json:"tool_call_id,omitempty"`
	Name           string           `json:"name,omitempty"`
	Reasoning      string           `json:"-"`
	ReasoningField string           `json:"-"`
	CacheControl   map[string]any   `json:"-"`
}

// MarshalJSON writes the reasoning field under the provider's catalog name
// (compatibility.reasoning_field) and omits it when no reasoning was captured.
// Some providers (DeepSeek) validate the exact value, so an empty replay is
// never synthesised.
func (m openAIChatMsg) MarshalJSON() ([]byte, error) {
	payload := map[string]any{"role": m.Role, "content": m.Content}
	if len(m.ToolCalls) > 0 {
		payload["tool_calls"] = m.ToolCalls
	}
	if m.ToolCallID != "" {
		payload["tool_call_id"] = m.ToolCallID
	}
	if m.Name != "" {
		payload["name"] = m.Name
	}
	if m.Reasoning != "" {
		field := strings.TrimSpace(m.ReasoningField)
		if field == "" {
			field = defaultReasoningField
		}
		payload[field] = m.Reasoning
	}
	if len(m.CacheControl) > 0 {
		payload["cache_control"] = m.CacheControl
	}
	return json.Marshal(payload)
}

func builtInOpenAITools() []map[string]any {
	return callLlmOpenAIBuiltinToolsFlick(true, true, true)
}

// withoutUseSkillTool drops the `use_skill` definition from a built-in
// tool payload; used when the `cathedral-skills` plugin is disabled, on the
// legacy paths that still take the static built-in list.
func withoutUseSkillTool(tools []map[string]any) []map[string]any {
	return callLlmFilterOpenAIToolsFlick(tools, nil, []string{"skills"}, "")
}

// withoutSubagentTools drops the four `cathedral-subagents` definitions
// from a built-in tool payload; used when that plugin is disabled, on
// the legacy paths that still take the static built-in list.
func withoutSubagentTools(tools []map[string]any) []map[string]any {
	return callLlmFilterOpenAIToolsFlick(tools, nil, []string{"subagent"}, "")
}

// withoutCoreTools drops the core `cathedral-core-tools` definitions
// from a built-in tool payload; used when that plugin is disabled, on
// the legacy paths that still take the static built-in list.
func withoutCoreTools(tools []map[string]any) []map[string]any {
	return callLlmFilterOpenAIToolsFlick(tools, nil, []string{"core"}, "")
}

func builtInOpenAIToolsForPolicy(ctx context.Context, pol policyProfile) []map[string]any {
	tools := builtInOpenAITools()
	runtime := subagentRuntimeOf(ctx)
	isSubagent := runtime != nil
	cronRuntime := cronRuntimeOf(ctx)
	readOnlyCron := cronRuntime != nil && cronRuntime.permissionMode != "workspace_auto"
	dropped := []string{}
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if isSubagent && strings.HasPrefix(name, "subagent_") {
			dropped = append(dropped, name)
			continue
		}
		effect, _ := toolEffectAndDetail(name, map[string]string{})
		if effect == "" {
			continue
		}
		rule := policyRuleForEffect(pol, effect)
		if isSubagent {
			if level, ok := runtime.overrides[effect]; ok {
				rule = level
			}
			// Subagents have no interactive approver, so ask becomes deny.
			if rule != "allow" {
				dropped = append(dropped, name)
			}
			continue
		}
		if cronRuntime != nil {
			if readOnlyCron && !isReadOnlyTool(name) {
				dropped = append(dropped, name)
				continue
			}
			if level, ok := cronRuntime.overrides[effect]; ok {
				rule = level
			}
			if rule == "deny" {
				dropped = append(dropped, name)
			}
			continue
		}
		if rule == "deny" {
			dropped = append(dropped, name)
		}
	}
	if len(dropped) == 0 {
		return tools
	}
	return callLlmFilterOpenAIToolsFlick(tools, dropped, nil, "")
}

func builtInOpenAIToolsFor(ctx context.Context) []map[string]any {
	tools := builtInOpenAITools()
	runtime := subagentRuntimeOf(ctx)
	isSubagent := runtime != nil
	cronRuntime := cronRuntimeOf(ctx)
	readOnlyCron := cronRuntime != nil && cronRuntime.permissionMode != "workspace_auto"
	if !isSubagent && !readOnlyCron {
		return tools
	}
	dropped := []string{}
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if isSubagent && strings.HasPrefix(name, "subagent_") {
			dropped = append(dropped, name)
			continue
		}
		// A role policy override that denies (or asks, which becomes deny
		// without an approver) an effect also hides its tools from the
		// subagent, so the model is not offered actions it can never run.
		if isSubagent {
			effect, _ := toolEffectAndDetail(name, map[string]string{})
			if effect != "" {
				if level, ok := runtime.overrides[effect]; ok && level != "allow" {
					dropped = append(dropped, name)
					continue
				}
			}
		}
		// A read-only cron is never even offered a mutating tool; the
		// policy check in enforcePolicy stays as the backstop.
		if readOnlyCron && !isReadOnlyTool(name) {
			dropped = append(dropped, name)
		}
	}
	return callLlmFilterOpenAIToolsFlick(tools, dropped, nil, "")
}

// isReadOnlyTool reports whether a built-in tool only reads (its effect is
// fs_read), i.e. it may be offered to a read-only cron run.
func isReadOnlyTool(name string) bool {
	effect, _ := toolEffectAndDetail(name, map[string]string{})
	return effect == "fs_read"
}

func parseToolArgs(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]string{}, nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(parsed))
	for k, v := range parsed {
		switch val := v.(type) {
		case string:
			out[k] = val
		case nil:
			out[k] = ""
		default:
			if b, err := json.Marshal(val); err == nil {
				out[k] = string(b)
			} else {
				out[k] = fmt.Sprint(val)
			}
		}
	}
	return out, nil
}

func (d *cathedralDaemon) streamOpenAICompatStep(
	ctx context.Context,
	sessionID string, spec *pluginLLMProviderSpec, model, thinking string,
	msgs []openAIChatMsg,
	includeTools bool,
	onUsage func(providerUsage),
	onThinking func(string),
	onDelta func(string),
	onToolArgs func(string),
) (string, string, []openAIToolCall, error) {
	toolPayload := []map[string]any(nil)
	if includeTools {
		toolPayload = builtInOpenAIToolsForPolicy(ctx, d.activePolicyProfile())
		if !d.skillsPluginEnabled() {
			toolPayload = withoutUseSkillTool(toolPayload)
		}
		if !d.coreToolsPluginEnabled() {
			toolPayload = withoutCoreTools(toolPayload)
		}
		if !d.subagentsPluginEnabled() {
			toolPayload = withoutSubagentTools(toolPayload)
		}
	}
	return d.streamOpenAICompatStepWith(
		ctx, sessionID, spec, model, thinking, msgs, toolPayload, includeTools,
		onUsage, onThinking, onDelta, onToolArgs,
	)
}

// thinkingBodyFor builds provider-specific thinking fields through Flick.
func thinkingBodyFor(provider, model, level string) map[string]any {
	return callLlmThinkingBodyFlick(provider, model, level)
}

// thinkingLevelFor resolves the level actually encoded. A dialect without an
// off switch falls back to the model default instead of sending "off".
func (d *cathedralDaemon) thinkingLevelFor(ctx context.Context, provider, model, level string) string {
	trimmed := strings.TrimSpace(level)
	defaultThinking := ""
	if trimmed == "off" && !callLlmThinkingSupportsOffFlick(provider, model) {
		if info, ok := d.findCatalogModel(ctx, provider, model); ok {
			defaultThinking = info.DefaultThinking
		}
	}
	return callLlmResolveThinkingLevelFlick(provider, model, level, defaultThinking)
}

func finalizeLlmStreamFlick(stateJSON string) ([]openAIToolCall, error) {
	raw := F_Cathedral_Core_LlmProtocol__finalize_stream_state_json(flickBridgeFiber(), stateJSON)
	var final llmStreamFinal
	if err := json.Unmarshal([]byte(raw), &final); err != nil {
		return nil, err
	}
	toolCalls := make([]openAIToolCall, 0, len(final.Calls))
	for _, c := range final.Calls {
		if c.Name == "" {
			continue
		}
		id := c.ID
		if id == "" {
			id = newID("call")
		}
		callType := c.CallType
		if callType == "" {
			callType = "function"
		}
		toolCalls = append(toolCalls, openAIToolCall{
			ID:       id,
			Type:     callType,
			Function: openAIToolCallFn{Name: c.Name, Arguments: c.Arguments},
		})
	}
	return toolCalls, nil
}

func applyLlmStreamFold(resultRaw string, stateJSON *string, onUsage func(providerUsage), onThinking, onDelta, onToolArgs func(string), stepThought, stepContent *strings.Builder) string {
	var res llmStreamFold
	if json.Unmarshal([]byte(resultRaw), &res) != nil {
		return ""
	}
	if len(res.State) > 0 {
		*stateJSON = string(res.State)
	}
	if res.Usage != nil {
		var cached int
		if res.Usage.CacheReadTokens != nil {
			cached = *res.Usage.CacheReadTokens
		}
		onUsage(providerUsage{
			InputTokens:     res.Usage.InputTokens,
			OutputTokens:    res.Usage.OutputTokens,
			CacheReadTokens: cached,
			CacheReported:   res.Usage.CacheReadTokens != nil,
		})
	}
	for _, delta := range res.Deltas {
		switch delta.DeltaKind {
		case "thinking":
			stepThought.WriteString(delta.Text)
			onThinking(delta.Text)
		case "content":
			stepContent.WriteString(delta.Text)
			onDelta(delta.Text)
		case "tool_args":
			onToolArgs(delta.Text)
		}
	}
	return res.ErrorMessage
}

// streamOpenAICompatStepWith sends an already-resolved provider tool payload.
func (d *cathedralDaemon) streamOpenAICompatStepWith(
	ctx context.Context,
	sessionID string, spec *pluginLLMProviderSpec, model, thinking string,
	msgs []openAIChatMsg,
	toolPayload []map[string]any,
	includeTools bool,
	onUsage func(providerUsage),
	onThinking func(string),
	onDelta func(string),
	onToolArgs func(string),
) (string, string, []openAIToolCall, error) {
	provider := spec.ID
	if onUsage == nil {
		onUsage = func(providerUsage) {}
	}
	if onThinking == nil {
		onThinking = func(string) {}
	}
	if onDelta == nil {
		onDelta = func(string) {}
	}
	if onToolArgs == nil {
		onToolArgs = func(string) {}
	}
	if spec.chatGPT || d.modelUsesResponsesAPI(ctx, provider, model) {
		return d.streamOpenAIResponsesStepWith(
			ctx, sessionID, spec, model, thinking, msgs, toolPayload, includeTools,
			onUsage, onThinking, onDelta, onToolArgs,
		)
	}
	reasoningField := d.reasoningFieldFor(ctx, provider, model)
	if provider == "opencode-go" && strings.Contains(strings.ToLower(model), "claude") && len(msgs) > 0 {
		ephemeral := map[string]any{"type": "ephemeral"}
		if msgs[0].Role == "system" {
			msgs[0].CacheControl = ephemeral
		}
		if len(msgs) > 1 {
			msgs[len(msgs)-1].CacheControl = ephemeral
		}
	}
	defaultThinking := ""
	if strings.TrimSpace(thinking) == "off" && !callLlmThinkingSupportsOffFlick(provider, model) {
		if info, ok := d.findCatalogModel(ctx, provider, model); ok {
			defaultThinking = info.DefaultThinking
		}
	}
	request := llmChatRequestInput{
		Provider:        provider,
		Model:           model,
		Thinking:        thinking,
		DefaultThinking: defaultThinking,
		ReasoningField:  reasoningField,
		IncludeTools:    includeTools,
		Messages:        chatMessagesWire(msgs),
		Tools:           toolPayload,
	}
	encoded, _ := json.Marshal(request)
	body := F_Cathedral_Core_LlmProtocol__build_chat_request_json(flickBridgeFiber(), string(encoded))
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	spec.applyHeaders(req)
	req.Header.Set("User-Agent", "cathedral/0.2.0")
	if provider == "opencode-go" {
		sid := firstNonEmpty(sessionID, newID("ses"))
		req.Header.Set("x-opencode-session", sid)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", "", nil, fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var stepThought strings.Builder
	var stepContent strings.Builder
	stateJSON := ""
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		resultRaw := F_Cathedral_Core_LlmProtocol__fold_chat_sse(flickBridgeFiber(), stateJSON, scanner.Text())
		var res llmStreamFold
		if json.Unmarshal([]byte(resultRaw), &res) != nil {
			continue
		}
		if errMsg := applyLlmStreamFold(resultRaw, &stateJSON, onUsage, onThinking, onDelta, onToolArgs, &stepThought, &stepContent); errMsg != "" {
			return stepThought.String(), stepContent.String(), nil, errors.New(errMsg)
		}
		if res.Done {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}
	toolCalls, err := finalizeLlmStreamFlick(stateJSON)
	if err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}
	return stepThought.String(), stepContent.String(), toolCalls, nil
}

// A headless run has one logical thread and window per Cathedral session.
// Derive distinct, stable UUIDv8 values without keeping a global session map.
func codexRoutingID(kind, session string) string {
	id := sha256.Sum256([]byte("cathedral/codex/" + kind + "/" + session))
	id[6] = id[6]&0x0f | 0x80
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

func setCodexRouting(headers http.Header, provider, session, affinity string) {
	if provider != "openai-codex" || session == "" {
		return
	}
	// Only session-id follows the parent; thread and window belong to the child.
	headers.Set("session-id", affinity)
	headers.Set("thread-id", codexRoutingID("thread", session))
	headers.Set("x-codex-window-id", codexRoutingID("window", session))
}

// Each tool loop owns its opaque state. Never persist it in messages or
// share it with a fork, even when both use the same prompt cache route.
type codexTurnKey struct{}
type codexScopeKey struct{}
type codexTurn struct {
	endpoint, model, session string
	header                   string
	items                    map[string][]codexReasoning
	bytes                    int
}

type codexReasoning struct {
	Type      string            `json:"type"`
	ID        string            `json:"id,omitempty"`
	Encrypted string            `json:"encrypted_content"`
	Summary   []json.RawMessage `json:"summary"`
}

func withCodexTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, codexTurnKey{}, &codexTurn{})
}

func codexTurnFor(ctx context.Context, endpoint, model, session string) *codexTurn {
	t, _ := ctx.Value(codexTurnKey{}).(*codexTurn)
	if t != nil && (t.items == nil || t.endpoint != endpoint || t.model != model || t.session != session) {
		*t = codexTurn{endpoint: endpoint, model: model, session: session, items: make(map[string][]codexReasoning)}
	}
	return t
}

// Only replay opaque items alongside the corresponding tool calls. History
// truncation can remove a call, in which case its reasoning is omitted too.
func (t *codexTurn) attach(messages []llmChatMsgWire) {
	for i, m := range messages {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			for _, call := range m.ToolCalls {
				messages[i].CodexReasoning = append(messages[i].CodexReasoning, t.items[call.ID]...)
			}
		}
	}
}

func (t *codexTurn) remember(header string, items []codexReasoning, calls []openAIToolCall) {
	if t.header == "" && len(header) <= 8192 {
		t.header = header
	}
	if len(items) == 0 || len(calls) == 0 || calls[0].ID == "" {
		return
	}
	raw, err := json.Marshal(items)
	if err == nil && t.bytes+len(raw) <= 8<<20 {
		t.items[calls[0].ID] = items
		t.bytes += len(raw)
	}
}

func collectCodexReasoning(line string, items []codexReasoning) []codexReasoning {
	if !strings.HasPrefix(line, "data:") || !strings.Contains(line, "encrypted_content") {
		return items
	}
	var event struct {
		Type     string         `json:"type"`
		Item     codexReasoning `json:"item"`
		Response struct {
			Output []codexReasoning `json:"output"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(line[5:]), &event) != nil {
		return items
	}
	var output []codexReasoning
	switch event.Type {
	case "response.output_item.done":
		output = []codexReasoning{event.Item}
	case "response.completed":
		if len(items) > 0 {
			return items
		}
		output = event.Response.Output
	}
	for _, item := range output {
		if item.Type == "reasoning" && item.Encrypted != "" {
			if item.Summary == nil {
				item.Summary = []json.RawMessage{}
			}
			items = append(items, item)
		}
	}
	return items
}

// Keep identity headers independent from cache routing. A project route
// includes worktree forks without sending local paths to the provider.
func codexCacheKey(mode, baseURL, model, session, project string) string {
	switch mode {
	case "session":
		return session
	case "project":
		if project != "" {
			return codexRoutingID("project", project)
		}
	case "none":
		return ""
	default:
		// Only direct OpenAI Responses uses the model-specific no-key policy.
		// Codex backend and custom gateways default to session affinity.
		if strings.TrimRight(baseURL, "/") == codexResource && (model == "gpt-6" || strings.HasPrefix(model, "gpt-6-") || model == "gpt-5.6" || strings.HasPrefix(model, "gpt-5.6-")) {
			return ""
		}
		return session
	}
	return ""
}

// streamOpenAIResponsesStepWith speaks the OpenAI Responses API (/responses)
// for models that declare recommended_api: "responses" (e.g. subq-savant,
// gpt-5/6, grok on OpenCode Go) so tool results go as function_call_output
// instead of failing through a chat-completions proxy translation.
func (d *cathedralDaemon) streamOpenAIResponsesStepWith(
	ctx context.Context,
	sessionID string, spec *pluginLLMProviderSpec, model, thinking string,
	msgs []openAIChatMsg,
	toolPayload []map[string]any,
	includeTools bool,
	onUsage func(providerUsage),
	onThinking func(string),
	onDelta func(string),
	onToolArgs func(string),
) (string, string, []openAIToolCall, error) {
	provider := spec.ID
	if onUsage == nil {
		onUsage = func(providerUsage) {}
	}
	if onThinking == nil {
		onThinking = func(string) {}
	}
	if onDelta == nil {
		onDelta = func(string) {}
	}
	if onToolArgs == nil {
		onToolArgs = func(string) {}
	}
	request := llmResponsesRequestInput{
		Provider:     provider,
		Model:        model,
		Thinking:     thinking,
		CacheKey:     sessionID,
		IncludeTools: includeTools,
		Messages:     chatMessagesWire(msgs),
		Tools:        toolPayload,
	}
	var turn *codexTurn
	route := sessionID
	if provider == "openai-codex" {
		mode := os.Getenv("CATHEDRAL_CODEX_CACHE_MODE")
		project, _ := ctx.Value(codexScopeKey{}).(string)
		if child := subagentRuntimeOf(ctx); child != nil {
			route = firstNonEmpty(child.parentSession, sessionID)
			if child.pluginScope != nil {
				project = child.pluginScope.ScopeID
			}
		}
		if mode == "project" && project == "" && route != "" {
			project = d.projectRootForSession(route)
		}
		request.CacheKey = codexCacheKey(mode, spec.BaseURL, model, route, project)
		turn = codexTurnFor(ctx, spec.BaseURL, model, sessionID)
		if turn != nil {
			turn.attach(request.Messages)
		}
	}
	encoded, _ := json.Marshal(request)
	body := F_Cathedral_Core_LlmProtocol__build_responses_request_json(flickBridgeFiber(), string(encoded))
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	spec.applyHeaders(req)
	setCodexRouting(req.Header, provider, sessionID, route)
	if turn != nil && turn.header != "" {
		req.Header.Set("X-Codex-Turn-State", turn.header)
	}
	req.Header.Set("User-Agent", "cathedral/0.2.0")
	if provider == "opencode-go" {
		sid := firstNonEmpty(sessionID, newID("ses"))
		req.Header.Set("x-opencode-session", sid)
	}

	resp, err := d.providerHTTP(req, spec)
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", "", nil, fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var stepThought strings.Builder
	var stepContent strings.Builder
	stateJSON := ""
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	var opaque []codexReasoning
	for scanner.Scan() {
		line := scanner.Text()
		if turn != nil {
			opaque = collectCodexReasoning(line, opaque)
		}
		resultRaw := F_Cathedral_Core_LlmProtocol__fold_responses_sse(flickBridgeFiber(), stateJSON, line)
		var res llmStreamFold
		if json.Unmarshal([]byte(resultRaw), &res) != nil {
			continue
		}
		if errMsg := applyLlmStreamFold(resultRaw, &stateJSON, onUsage, onThinking, onDelta, onToolArgs, &stepThought, &stepContent); errMsg != "" {
			return stepThought.String(), stepContent.String(), nil, fmt.Errorf("provider error: %s", errMsg)
		}
		// The provider can keep HTTP open after the terminal SSE event.
		// Apply final usage first, then finalize any tool calls below.
		if res.Done {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}
	toolCalls, err := finalizeLlmStreamFlick(stateJSON)
	if err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}
	if turn != nil {
		turn.remember(resp.Header.Get("X-Codex-Turn-State"), opaque, toolCalls)
	}
	return stepThought.String(), stepContent.String(), toolCalls, nil
}

// openAIToolsFromSpecs is the thin conversion of Flick-resolved definitions.
// Provider restrictions stay here: subagent tools are unavailable inside a
// subagent runtime, exactly like the legacy built-in payload.
func openAIToolsFromSpecs(ctx context.Context, specs []toolSpec) []map[string]any {
	return callLlmOpenAIToolsFromSpecsFlick(specs, subagentRuntimeOf(ctx) != nil)
}

const (
	attachmentCacheMaxEntries = 64
	attachmentCacheMaxBytes   = 64 << 20
)

type attachmentCacheKey struct {
	path  string
	kind  byte // 't' for decoded text, 'b' for base64-encoded bytes
	mtime int64
	size  int64
}

type attachmentCacheEntry struct {
	value  string
	bytes  int
	usedAt uint64
}

// attachmentCache is a small bounded (64 entries / 64 MiB) LRU-ish cache of
// attachment contents on the daemon. Keys include the file's mtime and size,
// so replacing or truncating the backing file invalidates automatically.
type attachmentCache struct {
	mu      sync.Mutex
	entries map[attachmentCacheKey]attachmentCacheEntry
	total   int
	clock   uint64
}

func (c *attachmentCache) get(key attachmentCacheKey) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	c.clock++
	entry.usedAt = c.clock
	c.entries[key] = entry
	return entry.value, true
}

func (c *attachmentCache) put(key attachmentCacheKey, value string) {
	size := len(value)
	if size > attachmentCacheMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[attachmentCacheKey]attachmentCacheEntry{}
	}
	if old, ok := c.entries[key]; ok {
		c.total -= old.bytes
	}
	c.clock++
	c.entries[key] = attachmentCacheEntry{value: value, bytes: size, usedAt: c.clock}
	c.total += size
	for len(c.entries) > attachmentCacheMaxEntries || c.total > attachmentCacheMaxBytes {
		var oldestKey attachmentCacheKey
		var oldestAt uint64
		first := true
		for k, entry := range c.entries {
			if first || entry.usedAt < oldestAt {
				oldestKey, oldestAt, first = k, entry.usedAt, false
			}
		}
		if first {
			break
		}
		c.total -= c.entries[oldestKey].bytes
		delete(c.entries, oldestKey)
	}
}

// attachmentSource resolves the backing file path and MIME type of an
// attachment record without reading the file contents.
func (d *cathedralDaemon) attachmentSource(item attachmentRecord) (string, string, error) {
	if item.inlinePath != "" {
		return item.inlinePath, item.Mime, nil
	}
	row, err := d.store.getAttachment(item.ID)
	if err != nil {
		return "", "", err
	}
	return row.StoragePath, row.Attachment.Mime, nil
}

func (d *cathedralDaemon) attachmentStatKey(item attachmentRecord, kind byte) (attachmentCacheKey, string, error) {
	path, mime, err := d.attachmentSource(item)
	if err != nil {
		return attachmentCacheKey{}, "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return attachmentCacheKey{}, "", err
	}
	return attachmentCacheKey{
		path:  path,
		kind:  kind,
		mtime: info.ModTime().UnixNano(),
		size:  info.Size(),
	}, mime, nil
}

func (d *cathedralDaemon) attachmentBytes(item attachmentRecord) ([]byte, string, error) {
	path, mime, err := d.attachmentSource(item)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	return data, mime, nil
}

func (d *cathedralDaemon) attachmentText(item attachmentRecord) (string, error) {
	key, _, err := d.attachmentStatKey(item, 't')
	if err != nil {
		return "", err
	}
	if value, ok := d.attachmentCache.get(key); ok {
		return value, nil
	}
	data, err := os.ReadFile(key.path)
	if err != nil {
		return "", err
	}
	value := string(data)
	d.attachmentCache.put(key, value)
	return value, nil
}

func (d *cathedralDaemon) attachmentBase64(item attachmentRecord) (string, string, error) {
	key, mime, err := d.attachmentStatKey(item, 'b')
	if err != nil {
		return "", "", err
	}
	if encoded, ok := d.attachmentCache.get(key); ok {
		return mime, encoded, nil
	}
	data, err := os.ReadFile(key.path)
	if err != nil {
		return "", "", err
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	d.attachmentCache.put(key, encoded)
	return mime, encoded, nil
}

func (d *cathedralDaemon) attachmentDataURL(item attachmentRecord) (string, error) {
	mime, encoded, err := d.attachmentBase64(item)
	if err != nil {
		return "", err
	}
	return "data:" + mime + ";base64," + encoded, nil
}

// attachmentBlock renders one stored text attachment as an explicit block. The
// body is never truncated (only the newline right before the closing tag is
// dropped): a paste the user attached is context the model must see whole,
// unlike plain chat history.
func attachmentBlock(item attachmentRecord, text string) string {
	meta, _ := json.Marshal(map[string]any{
		"name":       item.Name,
		"mime":       item.Mime,
		"size":       item.Size,
		"line_count": item.LineCount,
	})
	return F_Cathedral_Core_LlmProtocol__attachment_block_json(flickBridgeFiber(), string(meta), text)
}

// attachmentOmitted marks a text attachment whose stored body is gone. The turn
// still records that the user attached something instead of dropping it silently.
func attachmentOmitted(item attachmentRecord) string {
	return F_Cathedral_Core_LlmProtocol__attachment_omitted_name(flickBridgeFiber(), item.Name)
}

// userAttachments returns the text attachment blocks of one user turn and the
// vision parts that must travel separately. Images stay vision parts; text
// attachments become explicit blocks and are never gated by image support.
func (d *cathedralDaemon) userAttachments(attachments []attachmentRecord) (string, []map[string]any) {
	blocks := ""
	images := []map[string]any{}
	for _, item := range attachments {
		if item.isTextAttachment() {
			block := attachmentOmitted(item)
			if text, err := d.attachmentText(item); err == nil {
				block = attachmentBlock(item, text)
			}
			if blocks != "" {
				blocks += "\n\n"
			}
			blocks += block
			continue
		}
		url, err := d.attachmentDataURL(item)
		if err != nil {
			continue
		}
		raw := F_Cathedral_Core_LlmProtocol__image_part_json(flickBridgeFiber(), url)
		var part map[string]any
		if json.Unmarshal([]byte(raw), &part) != nil || part == nil {
			continue
		}
		images = append(images, part)
	}
	return blocks, images
}

// referenceBlocks renders the resolved `@` references of one user turn. The
// content is the snapshotted block the turn saw, so a retry or a fork replays
// the same text and nothing is dropped by the chat truncation cap.
func referenceBlocks(ctx *messageContext) string {
	if ctx == nil || len(ctx.References) == 0 {
		return ""
	}
	contents := make([]string, 0, len(ctx.References))
	for _, ref := range ctx.References {
		contents = append(contents, ref.Content)
	}
	encoded, _ := json.Marshal(contents)
	return F_Cathedral_Core_LlmProtocol__reference_blocks_json(flickBridgeFiber(), string(encoded))
}

// attachedContextBlock wraps resolved references and text attachments in one
// explicit `<attached_context>` section of the user turn: the model can tell
// the user's own words from context the composer attached for it.
func attachedContextBlock(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	return F_Cathedral_Core_LlmProtocol__attached_context_block_json(flickBridgeFiber(), string(encoded))
}

// joinTurnText appends an attached-context block to the user's own text.
func joinTurnText(content, block string) string {
	return F_Cathedral_Core_LlmProtocol__join_turn_text(flickBridgeFiber(), content, block)
}

func llmHistoryToolCalls(calls []toolCallLog) []llmHistoryToolCall {
	out := make([]llmHistoryToolCall, 0, len(calls))
	for _, call := range calls {
		out = append(out, llmHistoryToolCall{
			CallID:    call.CallID,
			Tool:      call.Tool,
			Output:    call.Output,
			Arguments: call.Arguments,
		})
	}
	return out
}

func (d *cathedralDaemon) llmHistoryWire(history []messageRecord) []llmHistoryMessage {
	out := make([]llmHistoryMessage, 0, len(history))
	for _, m := range history {
		item := llmHistoryMessage{
			Author:    m.Author,
			ID:        m.ID,
			Content:   m.Content,
			Thinking:  m.Thinking,
			ToolCalls: llmHistoryToolCalls(m.ToolCalls),
		}
		for _, part := range m.Parts {
			item.Parts = append(item.Parts, llmHistoryPart{
				PartType:  part.PartType,
				Text:      part.Text,
				ToolCalls: llmHistoryToolCalls(part.ToolCalls),
			})
		}
		if m.Context != nil {
			for _, ref := range m.Context.References {
				item.References = append(item.References, llmHistoryReference{Content: ref.Content})
			}
		}
		if m.Author == "user" {
			for _, att := range m.Attachments {
				if att.isTextAttachment() {
					entry := llmHistoryAttachment{
						Kind:      "text",
						Name:      att.Name,
						Mime:      att.Mime,
						Size:      att.Size,
						LineCount: att.LineCount,
					}
					if text, err := d.attachmentText(att); err != nil {
						entry.Missing = true
					} else {
						entry.Text = text
					}
					item.Attachments = append(item.Attachments, entry)
					continue
				}
				url, err := d.attachmentDataURL(att)
				if err != nil {
					continue
				}
				item.Attachments = append(item.Attachments, llmHistoryAttachment{Kind: "image", URL: url})
			}
		}
		out = append(out, item)
	}
	return out
}

func (d *cathedralDaemon) buildOpenAIMessages(systemPrompt string, history []messageRecord) []openAIChatMsg {
	input := llmHistoryInput{SystemPrompt: systemPrompt, History: d.llmHistoryWire(history)}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil
	}
	raw := F_Cathedral_Core_LlmProtocol__build_openai_messages_json(flickBridgeFiber(), string(encoded))
	var wire []llmChatMsgWire
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		return nil
	}
	msgs := make([]openAIChatMsg, 0, len(wire))
	for _, item := range wire {
		msgs = append(msgs, openAIChatMsg{
			Role:           item.Role,
			Content:        normalizeMessageContent(item.Content),
			ToolCalls:      item.ToolCalls,
			ToolCallID:     item.ToolCallID,
			Name:           item.Name,
			Reasoning:      item.Reasoning,
			ReasoningField: item.ReasoningField,
			CacheControl:   item.CacheControl,
		})
	}
	return msgs
}

func (d *cathedralDaemon) streamOpenAICompat(ctx context.Context, sessionID string, spec *pluginLLMProviderSpec, model, thinking, systemPrompt string, history []messageRecord, onUsage func(providerUsage), onThinking func(string), onDelta func(string)) (string, string, []toolCallLog, error) {
	msgs := d.buildOpenAIMessages(systemPrompt, history)

	ctx = withCodexTurn(ctx)
	var fullThought strings.Builder
	var fullContent strings.Builder
	var toolLogs []toolCallLog

	appendStepText := func(stepThought, stepContent string) {
		if stepThought != "" {
			if fullThought.Len() > 0 {
				fullThought.WriteString("\n")
			}
			fullThought.WriteString(stepThought)
		}
		if stepContent != "" {
			if fullContent.Len() > 0 {
				fullContent.WriteString("\n")
			}
			fullContent.WriteString(stepContent)
		}
	}

	for {
		needContentSep := fullContent.Len() > 0
		needThoughtSep := fullThought.Len() > 0
		stepThought, stepContent, toolCalls, err := d.streamOpenAICompatStep(
			ctx, sessionID, spec, model, thinking, msgs, true,
			onUsage,
			func(t string) {
				if needThoughtSep {
					onThinking("\n")
					needThoughtSep = false
				}
				onThinking(t)
			},
			func(c string) {
				if needContentSep {
					onDelta("\n")
					needContentSep = false
				}
				onDelta(c)
			},
			nil,
		)
		if err != nil {
			return fullThought.String(), fullContent.String(), toolLogs, err
		}
		appendStepText(stepThought, stepContent)

		if len(toolCalls) == 0 {
			return fullThought.String(), fullContent.String(), toolLogs, nil
		}

		var assistantContent any = stepContent
		if stepContent == "" {
			assistantContent = nil
		}
		msgs = append(msgs, openAIChatMsg{
			Role:      "assistant",
			Content:   assistantContent,
			ToolCalls: toolCalls,
			Reasoning: stepThought,
		})

		for _, tc := range toolCalls {
			args, parseErr := parseToolArgs(tc.Function.Arguments)
			var out string
			status := "ok"
			detail := ""
			started := time.Now()
			if parseErr != nil {
				status = "error"
				detail = tc.Function.Arguments
				out = "invalid tool arguments JSON: " + parseErr.Error()
				d.hub.broadcast(map[string]any{
					"type": "tool_started", "session_id": sessionID, "call_id": tc.ID, "tool": tc.Function.Name, "detail": detail, "arguments": tc.Function.Arguments,
				})
				d.hub.broadcast(map[string]any{
					"type": "tool_finished", "session_id": sessionID, "call_id": tc.ID, "tool": tc.Function.Name, "detail": detail, "status": status, "output": out, "arguments": tc.Function.Arguments, "duration_ms": 0,
				})
			} else {
				_, detail = toolEffectAndDetail(tc.Function.Name, args)
				var tErr error
				out, tErr = d.executeToolWithCallID(ctx, sessionID, tc.ID, tc.Function.Name, args)
				if ctx.Err() != nil {
					return fullThought.String(), fullContent.String(), toolLogs, ctx.Err()
				}
				if tErr != nil {
					status = "error"
					if out == "" {
						out = tErr.Error()
					}
				}
			}

			out = truncateStoredToolOutput(tc.Function.Name, out)
			toolLogs = append(toolLogs, toolCallLog{
				CallID:     tc.ID,
				Tool:       tc.Function.Name,
				Detail:     detail,
				Arguments:  tc.Function.Arguments,
				Status:     status,
				Output:     out,
				DurationMs: time.Since(started).Milliseconds(),
			})
			msgs = append(msgs, openAIChatMsg{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    out,
			})
		}
	}
}

// truncateStoredToolOutput mirrors LlmProtocol.truncate_stored_tool_output for
// Go-side tool loops: keeps 64 KB so 50 KB read outputs stay intact and long
// shell logs preserve both head and tail.
func truncateStoredToolOutput(tool, output string) string {
	const limit = 65536
	if len(output) <= limit {
		return output
	}
	if tool == "shell" {
		const headLimit = 16384
		const tailLimit = 49152
		headCut := utf8HeadCut(output, headLimit)
		tailCut := utf8TailCut(output, len(output)-tailLimit)
		omitted := len(output) - headLimit - tailLimit
		if omitted < 0 {
			omitted = 0
		}
		return fmt.Sprintf("%s\n...[truncated %d bytes]...\n%s", output[:headCut], omitted, output[tailCut:])
	}
	if tool == "read" {
		if idx := strings.LastIndex(output, "\n"); idx >= 0 {
			last := output[idx+1:]
			if strings.HasPrefix(last, "[showing lines ") {
				body := output[:idx]
				bodyLimit := limit - len(last) - 20
				if bodyLimit < 0 {
					bodyLimit = 0
				}
				cut := utf8HeadCut(body, bodyLimit)
				return body[:cut] + "\n...[truncated]\n" + last
			}
		}
	}
	cut := utf8HeadCut(output, limit)
	return output[:cut] + "\n...[truncated]"
}

func utf8HeadCut(s string, limit int) int {
	if limit >= len(s) {
		return len(s)
	}
	if limit <= 0 {
		return 0
	}
	cut := limit
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return cut
}

func utf8TailCut(s string, start int) int {
	if start <= 0 {
		return 0
	}
	if start >= len(s) {
		return len(s)
	}
	cut := start
	for cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut++
	}
	return cut
}

// ============================================================================
// Dynamic Model Discovery across Connected Providers (GET /api/models)
// ============================================================================

func (d *cathedralDaemon) invalidateModelCache() {
	d.modelsMu.Lock()
	d.modelsGeneration++
	d.modelsFetched = time.Time{}
	// A saved launch override or a settings change means the catalog a probe
	// would report is unknown again; the next read refreshes it once.
	d.modelsLoaded = false
	d.modelsMu.Unlock()
}

// extractThinkingMeta reads provider metadata through Flick's catalog parser
// because the catalog shape differs between gateways and ACP agents.
func extractThinkingMeta(meta map[string]any) ([]string, string) {
	return callLlmExtractThinkingMetaFlick(meta)
}

// extractVisionSupport reads the provider vision claim through Flick. nil
// means the provider made no claim, not "unsupported".
func extractVisionSupport(meta map[string]any) *bool {
	return callLlmExtractVisionSupportFlick(meta)
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func (d *cathedralDaemon) fetchOpenAICompatModels(ctx context.Context, spec *pluginLLMProviderSpec) ([]modelInfo, error) {
	provider := spec.ID
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	spec.applyHeaders(req)
	req.Header.Set("User-Agent", "cathedral/0.2.0")
	resp, err := d.providerHTTP(req, spec)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &probe); err != nil {
		return nil, err
	}
	if spec.chatGPT && probe["models"] != nil {
		return chatGPTModels(rawBody)
	}
	modelsRaw := F_Cathedral_Core_LlmProtocol__parse_models_response_json(flickBridgeFiber(), provider, string(rawBody))
	var wires []llmModelWire
	if err := json.Unmarshal([]byte(modelsRaw), &wires); err != nil {
		return nil, err
	}
	out := make([]modelInfo, 0, len(wires))
	for _, wire := range wires {
		out = append(out, modelInfo{
			ID:              wire.ID,
			Name:            wire.Name,
			Provider:        provider,
			ContextLimit:    wire.ContextLimit,
			OutputLimit:     wire.OutputLimit,
			ThinkingModes:   wire.ThinkingModes,
			DefaultThinking: wire.DefaultThinking,
			SupportsImages:  wire.SupportsImages,
			RecommendedAPI:  wire.RecommendedAPI,
			ReasoningField:  wire.ReasoningField,
		})
	}
	return out, nil
}

// fetchACPModels probes one ACP provider's model catalog. It reuses the
// shared ACP transport/handshake (startACPSession: initialize, one
// authenticate retry on auth-looking failures, session/new, trailing
// usage capture, unified stderr-annotated errors) instead of hand-rolling
// a second initialize/scan loop; the probe session's verbatim
// session/new result is retained on the session for catalog parsing.
func (d *cathedralDaemon) fetchACPModels(ctx context.Context, provider string) ([]modelInfo, error) {
	spec, err := d.resolveACPLaunchFor(provider, d.workspaceDir)
	if err != nil {
		return nil, nil
	}
	timeout := 8 * time.Second
	if spec.isNPX {
		timeout = 20 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	s, err := d.startACPSessionForMCP(reqCtx, provider, d.workspaceDir, "", "", "", nil)
	if err != nil {
		d.recordACPAuth(provider, err)
		return nil, err
	}
	d.recordACPAuth(provider, nil)
	defer s.close()

	out, err := parseACPCatalogModels(provider, s.setupRaw, s.supportsImages)
	if err != nil {
		return nil, err
	}
	if size := s.lastUsageSize; size > 0 {
		current := acpSetupCurrentModel(s.setupRaw)
		for i := range out {
			if current == "" || out[i].ID == current {
				out[i].ContextLimit = size
			}
		}
	}
	// Remove the probe session so agents with persistent storage do not
	// accumulate an empty session per catalog refresh.
	s.cleanupNativeSession(500 * time.Millisecond)
	return out, nil
}

// refreshModelCatalog queries every configured provider and replaces the cache.
// The caller serializes concurrent refreshes with modelsFetchMu.
func (d *cathedralDaemon) refreshModelCatalog(ctx context.Context) ([]modelInfo, map[string]string) {
	d.modelsMu.Lock()
	generation := d.modelsGeneration
	d.modelsMu.Unlock()

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		models = []modelInfo{}
		errs   = map[string]string{}
	)

	for _, pluginSpec := range d.pluginLLMProviderList() {
		spec := d.withCredentials(pluginSpec)
		if !spec.Configured {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := d.fetchPluginLLMModels(ctx, spec)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[spec.ID] = err.Error()
			} else {
				models = append(models, list...)
			}
		}()
	}

	for _, acpProvider := range d.allACPProviderIDs() {
		if !d.acpProviderAvailableFor(acpProvider) {
			continue
		}
		p := acpProvider
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := d.fetchACPModels(ctx, p)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[p] = err.Error()
			} else {
				models = append(models, list...)
			}
		}()
	}

	wg.Wait()

	d.modelsMu.Lock()
	// Settings may have changed while the provider requests were in flight.
	if generation == d.modelsGeneration {
		goLimits := map[string]int{}
		for _, m := range models {
			if m.Provider == "opencode-go" && m.ContextLimit > 0 {
				goLimits[m.ID] = m.ContextLimit
			}
		}
		for i := range models {
			if !isACPProvider(models[i].Provider) {
				continue
			}
			if limit := d.acpModelLimits[models[i].Provider+"::"+models[i].ID]; limit > 0 {
				models[i].ContextLimit = limit
				continue
			}
			// An ACP agent that omits a numeric window can usually be backed by
			// the same model served through opencode-go; keep the conservative
			// fallback only when nothing matches.
			if inherited := inheritOpencodeLimit(models[i].ID, goLimits); inherited > 0 {
				models[i].ContextLimit = inherited
				continue
			}
			if models[i].ContextLimit <= 0 {
				models[i].ContextLimit = acpFallbackContextLimit
			}
		}
		d.cachedModels = models
		d.cachedModErrs = errs
		if len(models) > 0 || len(errs) == 0 {
			d.modelsFetched = time.Now()
		}
		d.modelsLoaded = true
		snapshot := modelCatalogSnapshot{Models: models, Errors: errs, FetchedAt: d.modelsFetched}
		d.modelsMu.Unlock()
		// Persist outside the lock: a read path must never wait on SQLite.
		if d.store != nil {
			d.store.saveModelCatalog(snapshot)
		}
		return models, errs
	}
	d.modelsMu.Unlock()
	return models, errs
}

func inheritOpencodeLimit(id string, goLimits map[string]int) int {
	if limit := goLimits[id]; limit > 0 {
		return limit
	}
	if trimmed := strings.TrimPrefix(id, "opencode-go/"); trimmed != id {
		if limit := goLimits[trimmed]; limit > 0 {
			return limit
		}
	}
	if idx := strings.LastIndex(id, "/"); idx >= 0 {
		if limit := goLimits[id[idx+1:]]; limit > 0 {
			return limit
		}
	}
	return 0
}

func (d *cathedralDaemon) recordModelContextLimit(provider, model string, limit int) {
	if provider == "" || model == "" || limit <= 0 {
		return
	}
	key := provider + "::" + model
	d.modelsMu.Lock()
	if d.acpModelLimits == nil {
		d.acpModelLimits = map[string]int{}
	}
	changed := d.acpModelLimits[key] != limit
	d.acpModelLimits[key] = limit
	for i := range d.cachedModels {
		if d.cachedModels[i].Provider == provider && d.cachedModels[i].ID == model {
			d.cachedModels[i].ContextLimit = limit
		}
	}
	d.modelsMu.Unlock()
	if changed {
		_ = d.store.saveModelContextLimit(provider, model, limit)
	}
}

// ensureModelCatalog refreshes the catalog only when the daemon has no catalog
// at all (first run on this machine, or a cache invalidation after a launch
// override). A persisted snapshot is always considered usable, however stale:
// refreshing it is an explicit caller decision (?refresh=1), never a side
// effect of reading the context window or validating a model.
func (d *cathedralDaemon) ensureModelCatalog(ctx context.Context) {
	d.modelsFetchMu.Lock()
	defer d.modelsFetchMu.Unlock()
	d.modelsMu.Lock()
	loaded := d.modelsLoaded
	d.modelsMu.Unlock()
	if loaded {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, _ = d.refreshModelCatalog(reqCtx)
}

// installPersistedModelCatalog restores the snapshot saved by a previous
// daemon run (or by this run's last explicit refresh).
func (d *cathedralDaemon) installPersistedModelCatalog() {
	if d.store == nil {
		return
	}
	snapshot, ok := d.store.loadModelCatalog()
	if !ok {
		return
	}
	d.modelsMu.Lock()
	d.cachedModels = snapshot.Models
	d.cachedModErrs = snapshot.Errors
	d.modelsFetched = snapshot.FetchedAt
	d.modelsLoaded = true
	d.modelsMu.Unlock()
}

// cachedModelLimit resolves a model's window from observed limits first, then
// from the catalog currently held in memory. `known` reports that the catalog
// is loaded rather than that it is fresh: a stale catalog still answers.
func (d *cathedralDaemon) cachedModelLimit(provider, model string) (limit int, known bool) {
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if provider != "" {
		if observed := d.acpModelLimits[provider+"::"+model]; observed > 0 {
			return observed, true
		}
	}
	if !d.modelsLoaded {
		return 0, false
	}
	for _, m := range d.cachedModels {
		if m.ID == model && (provider == "" || m.Provider == provider) {
			return m.ContextLimit, true
		}
	}
	return 0, true
}

// findCatalogModel resolves an exact provider/model pair from the catalog held
// in memory. The fake provider is always available in test/sandbox mode.
func (d *cathedralDaemon) findCatalogModel(ctx context.Context, provider, model string) (modelInfo, bool) {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" || model == "" {
		return modelInfo{}, false
	}
	if provider == "fake" {
		for _, m := range fakeModels() {
			if m.ID == model {
				return m, true
			}
		}
		return modelInfo{}, false
	}
	d.ensureModelCatalog(ctx)
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if !d.modelsLoaded {
		return modelInfo{}, false
	}
	for _, m := range d.cachedModels {
		if m.ID == model && m.Provider == provider {
			return m, true
		}
	}
	return modelInfo{}, false
}

// validateSessionModel rejects a missing, unknown or windowless model. There is
// deliberately no fallback: the UI must ask the user to pick a usable model.
func (d *cathedralDaemon) validateSessionModel(ctx context.Context, provider, model string) error {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" || model == "" {
		return errors.New("model is not selected")
	}
	info, ok := d.findCatalogModel(ctx, provider, model)
	if !ok {
		return fmt.Errorf("model %s/%s is not available", provider, model)
	}
	if info.ContextLimit <= 0 {
		return fmt.Errorf("model %s/%s has no known context window", provider, model)
	}
	return nil
}

func thinkingChoicesMap(choices []thinkingChoice) map[string]string {
	out := map[string]string{}
	for _, choice := range choices {
		if choice.Model != "" && choice.Mode != "" {
			out[choice.Model] = choice.Mode
		}
	}
	return out
}

// sessionThinking resolves the remembered mode for a model through Flick's
// Router.choose_thinking, falling back to the provider default only when the
// remembered mode is gone.
func (d *cathedralDaemon) sessionThinking(ctx context.Context, sess *sessionRecord, provider, model string) string {
	info, ok := d.findCatalogModel(ctx, provider, model)
	mode := thinkingChoicesMap(sess.ThinkingByModel)[model]
	return callLlmChooseThinkingFlick(mode, info.ThinkingModes, info.DefaultThinking, ok)
}

func (d *cathedralDaemon) providerConfigured(provider string) bool {
	if isACPProvider(provider) {
		return d.acpProviderAvailableFor(provider)
	}
	_, err := d.resolveNativeProvider(provider)
	return err == nil
}

func (d *cathedralDaemon) modelUsesResponsesAPI(ctx context.Context, provider, model string) bool {
	if model == "" || provider == "fake" || isACPProvider(provider) {
		return false
	}
	if info, ok := d.findCatalogModel(ctx, provider, model); ok {
		return info.RecommendedAPI == "responses"
	}
	return false
}

func (d *cathedralDaemon) reasoningFieldFor(ctx context.Context, provider, model string) string {
	if info, ok := d.findCatalogModel(ctx, provider, model); ok {
		if field := strings.TrimSpace(info.ReasoningField); field != "" {
			return field
		}
	}
	return defaultReasoningField
}

// modelContextLimit looks up a fresh provider-reported window, or returns 0
// when the model has no known window.
func (d *cathedralDaemon) modelContextLimit(ctx context.Context, provider, model string) int {
	if model == "" {
		return 0
	}
	if provider == "fake" {
		if info, ok := d.findCatalogModel(ctx, provider, model); ok {
			return info.ContextLimit
		}
		return 0
	}
	if limit, fresh := d.cachedModelLimit(provider, model); fresh {
		return limit
	}
	if provider != "" && !d.providerConfigured(provider) {
		return 0
	}
	d.ensureModelCatalog(ctx)
	limit, _ := d.cachedModelLimit(provider, model)
	return limit
}

// envContextLimit is the explicit test/debug override of the request budget.
func envContextLimit() (int, bool) {
	raw := strings.TrimSpace(os.Getenv("CATHEDRAL_CONTEXT_LIMIT"))
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// resolveContextLimit resolves one request: the explicit env override wins,
// then the catalog window of the model, then the stored setting. It returns the
// catalog window separately, so callers can show the model window even when a
// narrower or wider effective budget applies.
func (d *cathedralDaemon) resolveContextLimit(ctx context.Context, provider, model string) (int, string, int) {
	modelLimit := d.modelContextLimit(ctx, provider, model)
	if n, ok := envContextLimit(); ok {
		return n, "env", modelLimit
	}
	if modelLimit > 0 {
		return modelLimit, "model", modelLimit
	}
	return d.contextLimit(), "settings", modelLimit
}

// effectiveContextLimit is the budget auto-compaction measures against.
func (d *cathedralDaemon) effectiveContextLimit(ctx context.Context, provider, model string) (int, string) {
	limit, source, _ := d.resolveContextLimit(ctx, provider, model)
	return limit, source
}

// ffiWarmModels is the FFI entry point: it starts the non-blocking model
// catalog refresh the daemon used to start itself.
func ffiWarmModels(ctx context.Context, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if d.fakeLLM {
		return flickrt.Unit
	}
	// Warming runs detached after this call returns (the fiber context is
	// cancelled then), so the goroutine keeps its own timeout context;
	// the fiber context only gates whether warming starts at all.
	if ffiCallContext(ctx).Err() != nil {
		return flickrt.Unit
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// No-op when a persisted catalog is already installed: warming the
		// catalog must not spawn an ACP agent on every daemon start.
		d.ensureModelCatalog(ctx)
	}()
	return flickrt.Unit
}
