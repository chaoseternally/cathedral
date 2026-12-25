package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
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

// openAIToolCallAcc accumulates streamed tool-call name/argument fragments in
// builders while keeping the public JSON shape unchanged. String() is O(1) on
// a strings.Builder, so keeping call.Function in sync on every delta is cheap.
type openAIToolCallAcc struct {
	call openAIToolCall
	name strings.Builder
	args strings.Builder
}

func newOpenAIToolCallAcc() *openAIToolCallAcc {
	return &openAIToolCallAcc{call: openAIToolCall{Type: "function"}}
}

func (a *openAIToolCallAcc) appendName(delta string) {
	if delta == "" {
		return
	}
	if a.name.Len() == 0 && a.call.Function.Name != "" {
		a.name.WriteString(a.call.Function.Name)
	}
	a.name.WriteString(delta)
	a.call.Function.Name = a.name.String()
}

func (a *openAIToolCallAcc) setName(name string) {
	a.name.Reset()
	a.name.WriteString(name)
	a.call.Function.Name = name
}

func (a *openAIToolCallAcc) appendArguments(delta string) {
	if delta == "" {
		return
	}
	if a.args.Len() == 0 && a.call.Function.Arguments != "" {
		a.args.WriteString(a.call.Function.Arguments)
	}
	a.args.WriteString(delta)
	a.call.Function.Arguments = a.args.String()
}

func (a *openAIToolCallAcc) setArguments(args string) {
	a.args.Reset()
	a.args.WriteString(args)
	a.call.Function.Arguments = args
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
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "read",
				"description": "Read a text file from the current project workspace with 1-based line numbers. Supports line ranges via offset and limit.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":   map[string]any{"type": "string", "description": "Relative path to the file inside the workspace."},
						"offset": map[string]any{"type": "integer", "description": "1-based starting line number (default 1)."},
						"limit":  map[string]any{"type": "integer", "description": "Maximum number of lines to return (default 400, max 2000)."},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "write",
				"description": "Create or overwrite a file in the current project workspace.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Relative path to write."},
						"content": map[string]any{"type": "string", "description": "Full file contents."},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "edit",
				"description": "Replace an exact text snippet in a workspace file. Fails if `old` matches more than once unless `replace_all` is true.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":        map[string]any{"type": "string", "description": "Relative path to the file."},
						"old":         map[string]any{"type": "string", "description": "Exact existing text to replace."},
						"new":         map[string]any{"type": "string", "description": "Replacement text."},
						"replace_all": map[string]any{"type": "boolean", "description": "Replace every occurrence instead of requiring a unique match (default false)."},
					},
					"required": []string{"path", "old", "new"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "glob",
				"description": "Find workspace files matching a glob pattern (e.g. '**/*.fl' or 'packages/ui/**/*').",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"pattern": map[string]any{"type": "string", "description": "Glob pattern relative to workspace root."},
					},
					"required": []string{"pattern"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "grep",
				"description": "Search workspace text files for a literal substring or regular expression. Optional glob/path filters narrow the search; binary files are skipped and text files of any size are scanned.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query":       map[string]any{"type": "string", "description": "Substring (or regex, when regex=true) to search for."},
						"regex":       map[string]any{"type": "boolean", "description": "Treat query as a Go regular expression (default false)."},
						"ignore_case": map[string]any{"type": "boolean", "description": "Case-insensitive matching (default false)."},
						"glob":        map[string]any{"type": "string", "description": "Only search files matching this workspace-relative glob (default '**/*', e.g. 'packages/ui/**/*.ts')."},
						"path":        map[string]any{"type": "string", "description": "Restrict the search to this file or directory (workspace-relative)."},
						"max_results": map[string]any{"type": "integer", "description": "Maximum number of matching lines to return (default 200, max 2000)."},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "shell",
				"description": "Run a shell command in the workspace (guarded by policy/approval and bwrap sandbox). Output streams live and the command is killed after the timeout.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{"type": "string", "description": "Bash command to execute."},
						"timeout": map[string]any{"type": "integer", "description": "Seconds before the command is killed (default 300; pass 0 to disable)."},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "web_fetch",
				"description": "Fetch text content from an HTTP/HTTPS URL (guarded by net policy).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{"type": "string", "description": "URL to fetch."},
					},
					"required": []string{"url"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "read_session",
				"description": "Read paginated user/assistant messages and optional compaction summary from another accessible Cathedral chat session on demand.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"session_id":      map[string]any{"type": "string", "description": "ID of the referenced Cathedral session."},
						"offset":          map[string]any{"type": "integer", "description": "0-based message index from start, or negative from end. Omit to read the latest messages."},
						"limit":           map[string]any{"type": "integer", "description": "Maximum number of messages to return (default 10, max 50)."},
						"include_summary": map[string]any{"type": "boolean", "description": "Include compaction summary if present (default true)."},
					},
					"required": []string{"session_id"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "use_skill",
				"description": "Load the full SKILL.md instructions of one available skill by name. The prompt carries only the skill catalog (names and descriptions); call this to read a skill's complete instructions on demand.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{"type": "string", "description": "Name of the skill from the available skills catalog."},
					},
					"required": []string{"name"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "subagent_spawn",
				"description": "Start a background subagent with an existing role. Returns immediately; use subagent_wait to collect its result.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"role":   map[string]any{"type": "string", "description": "Existing role id or name."},
						"prompt": map[string]any{"type": "string", "description": "Self-contained assignment and facts for the subagent."},
					},
					"required": []string{"role", "prompt"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "subagent_wait",
				"description": "Wait for subagent tasks in this chat and return their status and last message.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"task_ids": map[string]any{"type": "string", "description": "Comma-separated task ids; empty waits for all."},
					},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "subagent_cancel",
				"description": "Cancel a running subagent task.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"task_id": map[string]any{"type": "string", "description": "Task id to stop."},
					},
					"required": []string{"task_id"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "subagent_status",
				"description": "List recent subagent tasks of this chat with status and results.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"task_ids": map[string]any{"type": "string", "description": "Comma-separated task ids; empty lists all."},
					},
				},
			},
		},
	}
}

// withoutUseSkillTool drops the `use_skill` definition from a built-in
// tool payload; used when the `cathedral-skills` plugin is disabled, on the
// legacy paths that still take the static built-in list.
func withoutUseSkillTool(tools []map[string]any) []map[string]any {
	filtered := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if name != "use_skill" {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

// withoutSubagentTools drops the four `cathedral-subagents` definitions
// from a built-in tool payload; used when that plugin is disabled, on
// the legacy paths that still take the static built-in list.
func withoutSubagentTools(tools []map[string]any) []map[string]any {
	filtered := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if !isSubagentTool(name) {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

// withoutCoreTools drops the seven `cathedral-core-tools` definitions
// from a built-in tool payload; used when that plugin is disabled, on
// the legacy paths that still take the static built-in list.
func withoutCoreTools(tools []map[string]any) []map[string]any {
	filtered := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if !isCoreTool(name) {
			filtered = append(filtered, tool)
		}
	}
	return filtered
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
	filtered := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if isSubagent && strings.HasPrefix(name, "subagent_") {
			continue
		}
		// A role policy override that denies (or asks, which becomes deny
		// without an approver) an effect also hides its tools from the
		// subagent, so the model is not offered actions it can never run.
		if isSubagent {
			effect, _ := toolEffectAndDetail(name, map[string]string{})
			if effect != "" {
				if level, ok := runtime.overrides[effect]; ok && level != "allow" {
					continue
				}
			}
		}
		// A read-only cron is never even offered a mutating tool; the
		// policy check in enforcePolicy stays as the backstop.
		if readOnlyCron && !isReadOnlyTool(name) {
			continue
		}
		filtered = append(filtered, tool)
	}
	return filtered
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
		toolPayload = builtInOpenAIToolsFor(ctx)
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

// thinkingDialect selects the wire shape a provider/model expects for a
// thinking level. It is transport encoding, not policy: the catalog's
// thinking_modes still decide what the UI may offer.
type thinkingDialect int

const (
	dialectReasoningEffort thinkingDialect = iota
	dialectDeepSeek
	dialectQwen
	dialectOpenRouter
)

func thinkingDialectFor(provider, model string) thinkingDialect {
	provider = strings.ToLower(strings.TrimSpace(provider))
	model = strings.ToLower(strings.TrimSpace(model))
	switch provider {
	case "openrouter":
		return dialectOpenRouter
	case "deepseek":
		return dialectDeepSeek
	case "qwen", "dashscope":
		return dialectQwen
	}
	switch {
	case strings.Contains(model, "deepseek"):
		return dialectDeepSeek
	case strings.Contains(model, "qwen"), strings.Contains(model, "qwq"):
		return dialectQwen
	}
	return dialectReasoningEffort
}

// supportsOff reports whether the dialect can switch thinking off.
func (d thinkingDialect) supportsOff() bool { return d != dialectReasoningEffort }

// thinkingBodyFor builds the provider-specific thinking fields. A level the
// dialect cannot encode yields no fields rather than a rejected request.
func thinkingBodyFor(provider, model, level string) map[string]any {
	level = strings.TrimSpace(level)
	if level == "" {
		return nil
	}
	off := level == "off"
	switch thinkingDialectFor(provider, model) {
	case dialectDeepSeek:
		if off {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{
			"thinking":         map[string]any{"type": "enabled"},
			"reasoning_effort": level,
		}
	case dialectQwen:
		return map[string]any{"enable_thinking": !off}
	case dialectOpenRouter:
		if off {
			return map[string]any{"reasoning": map[string]any{"enabled": false}}
		}
		return map[string]any{"reasoning": map[string]any{"effort": level}}
	default:
		if off {
			return nil
		}
		return map[string]any{"reasoning_effort": level}
	}
}

// thinkingLevelFor resolves the level actually encoded. A dialect without an
// off switch falls back to the model default instead of sending "off".
func (d *cathedralDaemon) thinkingLevelFor(ctx context.Context, provider, model, level string) string {
	level = strings.TrimSpace(level)
	if level != "off" || thinkingDialectFor(provider, model).supportsOff() {
		return level
	}
	if info, ok := d.findCatalogModel(ctx, provider, model); ok {
		if fallback := strings.TrimSpace(info.DefaultThinking); fallback != "" && fallback != "off" {
			return fallback
		}
	}
	return ""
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
	if onToolArgs == nil {
		onToolArgs = func(string) {}
	}
	if d.modelUsesResponsesAPI(ctx, provider, model) {
		return d.streamOpenAIResponsesStepWith(
			ctx, sessionID, spec, model, thinking, msgs, toolPayload, includeTools,
			onUsage, onThinking, onDelta, onToolArgs,
		)
	}
	payload := map[string]any{
		"model":          model,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"messages":       msgs,
	}
	if includeTools {
		payload["tools"] = toolPayload
		payload["tool_choice"] = "auto"
	}
	reasoningField := d.reasoningFieldFor(ctx, provider, model)
	for i := range msgs {
		if msgs[i].Reasoning != "" && msgs[i].ReasoningField == "" {
			msgs[i].ReasoningField = reasoningField
		}
	}
	if provider == "opencode-go" && strings.Contains(strings.ToLower(model), "claude") && len(msgs) > 0 {
		ephemeral := map[string]any{"type": "ephemeral"}
		if msgs[0].Role == "system" {
			msgs[0].CacheControl = ephemeral
		}
		if len(msgs) > 1 {
			msgs[len(msgs)-1].CacheControl = ephemeral
		}
	}
	for key, value := range thinkingBodyFor(provider, model, d.thinkingLevelFor(ctx, provider, model, thinking)) {
		payload[key] = value
	}
	bodyBytes, _ := json.Marshal(payload)
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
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
	toolCallsByIdx := map[int]*openAIToolCallAcc{}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Usage *struct {
				PromptTokens         int `json:"prompt_tokens"`
				CompletionTokens     int `json:"completion_tokens"`
				InputTokens          int `json:"input_tokens"`
				OutputTokens         int `json:"output_tokens"`
				PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
				CacheReadInputTokens int `json:"cache_read_input_tokens"`
				PromptTokensDetails  *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				InputTokensDetails *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"input_tokens_details"`
			} `json:"usage"`
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Thinking         string `json:"thinking"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil {
			if chunk.Usage != nil {
				input := firstNonZero(chunk.Usage.PromptTokens, chunk.Usage.InputTokens)
				output := firstNonZero(chunk.Usage.CompletionTokens, chunk.Usage.OutputTokens)
				cached := firstNonZero(chunk.Usage.PromptCacheHitTokens, chunk.Usage.CacheReadInputTokens)
				if cached == 0 && chunk.Usage.PromptTokensDetails != nil {
					cached = chunk.Usage.PromptTokensDetails.CachedTokens
				}
				if cached == 0 && chunk.Usage.InputTokensDetails != nil {
					cached = chunk.Usage.InputTokensDetails.CachedTokens
				}
				if input > 0 || output > 0 {
					onUsage(providerUsage{InputTokens: input, OutputTokens: output, CacheReadTokens: cached})
				}
			}
			if len(chunk.Choices) > 0 {
				del := chunk.Choices[0].Delta
				thoughtDelta := firstRawNonEmpty(del.ReasoningContent, del.Reasoning, del.Thinking)
				if thoughtDelta != "" {
					stepThought.WriteString(thoughtDelta)
					onThinking(thoughtDelta)
				}
				if del.Content != "" {
					stepContent.WriteString(del.Content)
					onDelta(del.Content)
				}
				for _, tcDelta := range del.ToolCalls {
					acc, ok := toolCallsByIdx[tcDelta.Index]
					if !ok {
						acc = newOpenAIToolCallAcc()
						toolCallsByIdx[tcDelta.Index] = acc
					}
					if tcDelta.ID != "" {
						acc.call.ID = tcDelta.ID
					}
					if tcDelta.Type != "" {
						acc.call.Type = tcDelta.Type
					}
					if tcDelta.Function.Name != "" {
						acc.appendName(tcDelta.Function.Name)
					}
					if tcDelta.Function.Arguments != "" {
						acc.appendArguments(tcDelta.Function.Arguments)
						onToolArgs(tcDelta.Function.Arguments)
					} else if tcDelta.Function.Name != "" {
						// The call name is generated output too, and often the first visible token.
						onToolArgs(tcDelta.Function.Name)
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}

	indices := make([]int, 0, len(toolCallsByIdx))
	for idx := range toolCallsByIdx {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	toolCalls := make([]openAIToolCall, 0, len(indices))
	for _, idx := range indices {
		tc := toolCallsByIdx[idx].call
		if tc.Function.Name == "" {
			continue
		}
		if tc.ID == "" {
			tc.ID = newID("call")
		}
		if tc.Type == "" {
			tc.Type = "function"
		}
		toolCalls = append(toolCalls, tc)
	}
	return stepThought.String(), stepContent.String(), toolCalls, nil
}

func buildOpenAIResponsesInput(msgs []openAIChatMsg) (string, []map[string]any) {
	var systemParts []string
	input := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case "system":
			if text, ok := m.Content.(string); ok && strings.TrimSpace(text) != "" {
				systemParts = append(systemParts, text)
			}
		case "user":
			switch c := m.Content.(type) {
			case string:
				input = append(input, map[string]any{"role": "user", "content": c})
			case []map[string]any:
				parts := make([]map[string]any, 0, len(c))
				for _, part := range c {
					kind, _ := part["type"].(string)
					switch kind {
					case "text":
						if text, ok := part["text"].(string); ok {
							parts = append(parts, map[string]any{"type": "input_text", "text": text})
						}
					case "image_url":
						if img, ok := part["image_url"].(map[string]any); ok {
							if url, ok := img["url"].(string); ok && url != "" {
								parts = append(parts, map[string]any{"type": "input_image", "image_url": url})
							}
						}
					}
				}
				if len(parts) > 0 {
					input = append(input, map[string]any{"role": "user", "content": parts})
				}
			}
		case "assistant":
			if text, ok := m.Content.(string); ok && strings.TrimSpace(text) != "" {
				input = append(input, map[string]any{"role": "assistant", "content": text})
			}
			for _, tc := range m.ToolCalls {
				if tc.ID == "" || tc.Function.Name == "" {
					continue
				}
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   tc.ID,
					"name":      tc.Function.Name,
					"arguments": args,
				})
			}
		case "tool":
			if m.ToolCallID == "" {
				continue
			}
			outStr := ""
			if text, ok := m.Content.(string); ok {
				outStr = text
			} else if m.Content != nil {
				outStr = fmt.Sprint(m.Content)
			}
			input = append(input, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  outStr,
			})
		}
	}
	return strings.Join(systemParts, "\n\n"), input
}

func openAIResponsesTools(toolPayload []map[string]any) []map[string]any {
	tools := make([]map[string]any, 0, len(toolPayload))
	for _, tool := range toolPayload {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if strings.TrimSpace(name) == "" {
			continue
		}
		entry := map[string]any{
			"type": "function",
			"name": name,
		}
		if desc, ok := fn["description"].(string); ok && desc != "" {
			entry["description"] = desc
		}
		if params, ok := fn["parameters"]; ok && params != nil {
			entry["parameters"] = params
		}
		tools = append(tools, entry)
	}
	return tools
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
	instructions, input := buildOpenAIResponsesInput(msgs)
	payload := map[string]any{
		"model":  model,
		"stream": true,
		"input":  input,
	}
	if instructions != "" {
		payload["instructions"] = instructions
	}
	if includeTools {
		payload["tools"] = openAIResponsesTools(toolPayload)
		payload["tool_choice"] = "auto"
	}
	if thinking != "" {
		payload["reasoning"] = map[string]any{"effort": thinking}
	}
	if sessionID != "" {
		payload["prompt_cache_key"] = sessionID
	}
	bodyBytes, _ := json.Marshal(payload)
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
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
	toolCallsByIdx := map[int]*openAIToolCallAcc{}

	ensureToolCall := func(idx int) *openAIToolCallAcc {
		acc, ok := toolCallsByIdx[idx]
		if !ok {
			acc = newOpenAIToolCallAcc()
			toolCallsByIdx[idx] = acc
		}
		return acc
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev struct {
			Type        string `json:"type"`
			Delta       string `json:"delta"`
			OutputIndex int    `json:"output_index"`
			Name        string `json:"name"`
			Arguments   string `json:"arguments"`
			Item        *struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"item"`
			Response *struct {
				Usage *struct {
					InputTokens        int `json:"input_tokens"`
					OutputTokens       int `json:"output_tokens"`
					InputTokensDetails *struct {
						CachedTokens int `json:"cached_tokens"`
					} `json:"input_tokens_details"`
				} `json:"usage"`
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "response.output_text.delta":
			if ev.Delta != "" {
				stepContent.WriteString(ev.Delta)
				onDelta(ev.Delta)
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning.delta":
			if ev.Delta != "" {
				stepThought.WriteString(ev.Delta)
				onThinking(ev.Delta)
			}
		case "response.output_item.added":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				acc := ensureToolCall(ev.OutputIndex)
				if id := firstNonEmpty(ev.Item.CallID, ev.Item.ID); id != "" {
					acc.call.ID = id
				}
				if ev.Item.Name != "" {
					acc.setName(ev.Item.Name)
					onToolArgs(ev.Item.Name)
				}
				if ev.Item.Arguments != "" {
					acc.setArguments(ev.Item.Arguments)
				}
			}
		case "response.function_call_arguments.delta":
			if ev.Delta != "" {
				acc := ensureToolCall(ev.OutputIndex)
				acc.appendArguments(ev.Delta)
				onToolArgs(ev.Delta)
			}
		case "response.function_call_arguments.done":
			acc := ensureToolCall(ev.OutputIndex)
			if ev.Name != "" {
				acc.setName(ev.Name)
			}
			if ev.Arguments != "" {
				acc.setArguments(ev.Arguments)
			}
		case "response.output_item.done":
			if ev.Item == nil {
				continue
			}
			if ev.Item.Type == "function_call" {
				acc := ensureToolCall(ev.OutputIndex)
				if id := firstNonEmpty(ev.Item.CallID, ev.Item.ID); id != "" {
					acc.call.ID = id
				}
				if ev.Item.Name != "" {
					acc.setName(ev.Item.Name)
				}
				if ev.Item.Arguments != "" {
					acc.setArguments(ev.Item.Arguments)
				}
			} else if ev.Item.Type == "message" && stepContent.Len() == 0 {
				for _, part := range ev.Item.Content {
					if part.Type == "output_text" && part.Text != "" {
						stepContent.WriteString(part.Text)
						onDelta(part.Text)
					}
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil && ev.Response.Usage != nil {
				inTok := ev.Response.Usage.InputTokens
				outTok := ev.Response.Usage.OutputTokens
				cached := 0
				if ev.Response.Usage.InputTokensDetails != nil {
					cached = ev.Response.Usage.InputTokensDetails.CachedTokens
				}
				if inTok > 0 || outTok > 0 {
					onUsage(providerUsage{InputTokens: inTok, OutputTokens: outTok, CacheReadTokens: cached})
				}
			}
		case "response.failed", "error":
			msg := ""
			if ev.Response != nil && ev.Response.Error != nil {
				msg = ev.Response.Error.Message
			}
			if msg == "" && ev.Error != nil {
				msg = ev.Error.Message
			}
			if msg == "" {
				msg = data
			}
			return stepThought.String(), stepContent.String(), nil, fmt.Errorf("provider error: %s", msg)
		}
	}
	if err := scanner.Err(); err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}

	indices := make([]int, 0, len(toolCallsByIdx))
	for idx := range toolCallsByIdx {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	toolCalls := make([]openAIToolCall, 0, len(indices))
	for _, idx := range indices {
		tc := toolCallsByIdx[idx].call
		if tc.Function.Name == "" {
			continue
		}
		if tc.ID == "" {
			tc.ID = newID("call")
		}
		if tc.Type == "" {
			tc.Type = "function"
		}
		toolCalls = append(toolCalls, tc)
	}
	return stepThought.String(), stepContent.String(), toolCalls, nil
}

// openAIToolsFromSpecs is the thin conversion of Flick-resolved definitions.
// Provider restrictions stay here: subagent tools are unavailable inside a
// subagent runtime, exactly like the legacy built-in payload.
func openAIToolsFromSpecs(ctx context.Context, specs []toolSpec) []map[string]any {
	tools := make([]map[string]any, 0, len(specs))
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			continue
		}
		if subagentRuntimeOf(ctx) != nil && strings.HasPrefix(name, "subagent_") {
			continue
		}
		parameters := json.RawMessage(`{"type":"object","properties":{}}`)
		if raw := strings.TrimSpace(spec.ParametersJSON); raw != "" && json.Valid([]byte(raw)) {
			parameters = json.RawMessage(raw)
		}
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": spec.Description,
				"parameters":  parameters,
			},
		})
	}
	return tools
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
	return fmt.Sprintf(
		"<attachment name=%q mime=\"%s\" size=\"%d\" lines=\"%d\">\n%s\n</attachment>",
		item.Name, item.Mime, item.Size, item.LineCount, strings.TrimRight(text, "\n"),
	)
}

// attachmentOmitted marks a text attachment whose stored body is gone. The turn
// still records that the user attached something instead of dropping it silently.
func attachmentOmitted(item attachmentRecord) string {
	return fmt.Sprintf("<attachment name=%q omitted=\"файл недоступен\"/>", item.Name)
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
		images = append(images, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": url},
		})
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
	parts := make([]string, 0, len(ctx.References))
	for _, ref := range ctx.References {
		if strings.TrimSpace(ref.Content) == "" {
			continue
		}
		parts = append(parts, ref.Content)
	}
	return strings.Join(parts, "\n\n")
}

// attachedContextBlock wraps resolved references and text attachments in one
// explicit `<attached_context>` section of the user turn: the model can tell
// the user's own words from context the composer attached for it.
func attachedContextBlock(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return "<attached_context>\n" + strings.Join(kept, "\n\n") + "\n</attached_context>"
}

// joinTurnText appends an attached-context block to the user's own text.
func joinTurnText(content, block string) string {
	if block == "" {
		return content
	}
	if content == "" {
		return block
	}
	return content + "\n\n" + block
}

func (d *cathedralDaemon) buildOpenAIMessages(systemPrompt string, history []messageRecord) []openAIChatMsg {
	msgs := []openAIChatMsg{}
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, openAIChatMsg{Role: "system", Content: systemPrompt})
	}
	for _, m := range history {
		switch m.Author {
		case "user":
			content := truncateForModel(m.Content, modelMessageLimit)
			blocks, images := d.userAttachments(m.Attachments)
			content = joinTurnText(content, attachedContextBlock(referenceBlocks(m.Context), blocks))
			if len(images) > 0 {
				parts := []map[string]any{}
				if content != "" {
					parts = append(parts, map[string]any{"type": "text", "text": content})
				}
				parts = append(parts, images...)
				msgs = append(msgs, openAIChatMsg{Role: "user", Content: parts})
				continue
			}
			msgs = append(msgs, openAIChatMsg{Role: "user", Content: content})
		case "assistant":
			appendToolGroup := func(text string, group []toolCallLog, logged map[string]bool, reasoning string) {
				calls := make([]openAIToolCall, 0, len(group))
				kept := make([]toolCallLog, 0, len(group))
				for _, tc := range group {
					if tc.CallID == "" || logged[tc.CallID] {
						continue
					}
					arguments := tc.Arguments
					if strings.TrimSpace(arguments) == "" {
						arguments = "{}"
					}
					calls = append(calls, openAIToolCall{
						ID:   tc.CallID,
						Type: "function",
						Function: openAIToolCallFn{
							Name:      tc.Tool,
							Arguments: arguments,
						},
					})
					logged[tc.CallID] = true
					kept = append(kept, tc)
				}
				if len(calls) == 0 {
					if trimmed := strings.TrimSpace(text); trimmed != "" {
						msgs = append(msgs, openAIChatMsg{Role: "assistant", Content: truncateForModel(trimmed, modelMessageLimit)})
					}
					return
				}
				var assistantContent any
				if trimmed := strings.TrimSpace(text); trimmed != "" {
					assistantContent = truncateForModel(trimmed, modelMessageLimit)
				}
				msgs = append(msgs, openAIChatMsg{Role: "assistant", Content: assistantContent, ToolCalls: calls, Reasoning: reasoning})
				for _, tc := range kept {
					msgs = append(msgs, openAIChatMsg{
						Role:       "tool",
						ToolCallID: tc.CallID,
						Name:       tc.Tool,
						Content:    truncateForModel(tc.Output, modelToolOutputLimit),
					})
				}
			}

			logged := map[string]bool{}
			if len(m.Parts) > 0 {
				pendingText := ""
				for _, part := range m.Parts {
					switch part.PartType {
					case "text":
						if trimmed := strings.TrimSpace(part.Text); trimmed != "" {
							if pendingText != "" {
								pendingText += "\n" + trimmed
							} else {
								pendingText = trimmed
							}
						}
					case "tools":
						appendToolGroup(pendingText, part.ToolCalls, logged, "")
						pendingText = ""
					}
				}
				if pendingText != "" {
					msgs = append(msgs, openAIChatMsg{Role: "assistant", Content: truncateForModel(pendingText, modelMessageLimit)})
				}
				continue
			}

			content := strings.TrimSpace(m.Content)
			if len(m.ToolCalls) > 0 {
				if strings.HasPrefix(m.ID, "step_") {
					// In-flight step from AgentRun: text was emitted alongside
					// tool_calls BEFORE the tools ran, so keep it on the
					// assistant tool_call message and end the prompt with role:tool.
					appendToolGroup(content, m.ToolCalls, logged, m.Thinking)
				} else {
					appendToolGroup("", m.ToolCalls, logged, "")
					if content != "" {
						msgs = append(msgs, openAIChatMsg{Role: "assistant", Content: truncateForModel(content, modelMessageLimit)})
					}
				}
			} else if content != "" {
				msgs = append(msgs, openAIChatMsg{Role: "assistant", Content: truncateForModel(content, modelMessageLimit)})
			}
		}
	}
	return msgs
}

func (d *cathedralDaemon) streamOpenAICompat(ctx context.Context, sessionID string, spec *pluginLLMProviderSpec, model, thinking, systemPrompt string, history []messageRecord, onUsage func(providerUsage), onThinking func(string), onDelta func(string)) (string, string, []toolCallLog, error) {
	msgs := d.buildOpenAIMessages(systemPrompt, history)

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

			if len(out) > 32768 {
				out = out[:32768] + "\n...[truncated]"
			}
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

// stringListFromAny accepts the shapes providers use for mode names: plain
// strings or objects with id/name/mode/value.
func stringListFromAny(value any) []string {
	out := []string{}
	appendValue := func(item any) {
		switch v := item.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				out = append(out, strings.TrimSpace(v))
			}
		case map[string]any:
			for _, key := range []string{"id", "name", "mode", "value", "effort"} {
				if text, ok := v[key].(string); ok && strings.TrimSpace(text) != "" {
					out = append(out, strings.TrimSpace(text))
					break
				}
			}
		}
	}
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			appendValue(item)
		}
	case string:
		appendValue(v)
	case map[string]any:
		appendValue(v)
	}
	return out
}

// extractThinkingMeta reads provider metadata tolerantly because the catalog
// shape differs between OpenAI-compatible gateways and ACP agents.
func extractThinkingMeta(meta map[string]any) ([]string, string) {
	modes := []string{}
	defaultMode := ""
	collect := func(value any) {
		for _, mode := range stringListFromAny(value) {
			if !containsString(modes, mode) {
				modes = append(modes, mode)
			}
		}
	}
	for _, key := range []string{"thinking_modes", "thinkingModes", "reasoning_modes", "reasoningModes", "thinking_efforts", "reasoning_efforts"} {
		if value, ok := meta[key]; ok {
			collect(value)
		}
	}
	// Some providers nest the effort list under reasoning/thinking.
	for _, key := range []string{"reasoning", "thinking"} {
		if nested, ok := meta[key].(map[string]any); ok {
			for _, nestedKey := range []string{"modes", "efforts", "thinking_modes", "thinkingModes"} {
				if value, ok := nested[nestedKey]; ok {
					collect(value)
				}
			}
		}
	}
	// models.dev / OpenCode catalog shape:
	// capabilities.reasoning.effort = ["low", "medium", ...]
	if caps, ok := meta["capabilities"].(map[string]any); ok {
		if reasoning, ok := caps["reasoning"].(map[string]any); ok {
			for _, key := range []string{"effort", "efforts", "modes"} {
				if value, ok := reasoning[key]; ok {
					collect(value)
				}
			}
		}
	}
	// OpenRouter-style supported_parameters tells us reasoning exists but not
	// its levels; only use it when no explicit levels were reported.
	if len(modes) == 0 {
		if params, ok := meta["supported_parameters"].([]any); ok {
			for _, param := range params {
				if text, ok := param.(string); ok && (text == "reasoning" || text == "reasoning_effort") {
					for _, mode := range []string{"low", "medium", "high"} {
						if !containsString(modes, mode) {
							modes = append(modes, mode)
						}
					}
					break
				}
			}
		}
	}
	for _, key := range []string{"default_thinking", "defaultThinking", "default_mode", "defaultMode", "default_effort"} {
		if text, ok := meta[key].(string); ok && strings.TrimSpace(text) != "" {
			defaultMode = strings.TrimSpace(text)
			break
		}
	}
	if defaultMode == "" && len(modes) > 0 {
		defaultMode = modes[0]
	}
	return modes, defaultMode
}

// extractVisionSupport reads the three provider metadata shapes Cathedral
// already consumes. nil means the provider made no claim, not "unsupported".
func extractVisionSupport(meta map[string]any) *bool {
	truth := func(value bool) *bool { return &value }
	// OpenCode Go publishes concrete MIME types ("image/png") while other
	// gateways use the literal "image"; both mean the same capability.
	isImage := func(text string) bool {
		normalized := strings.ToLower(strings.TrimSpace(text))
		return normalized == "image" || strings.HasPrefix(normalized, "image/")
	}
	hasImage := func(value any) (bool, bool) {
		switch list := value.(type) {
		case []any:
			for _, item := range list {
				if text, ok := item.(string); ok && isImage(text) {
					return true, true
				}
			}
			return false, true
		case []string:
			for _, text := range list {
				if isImage(text) {
					return true, true
				}
			}
			return false, true
		case string:
			return isImage(list), true
		}
		return false, false
	}
	// Explicit capability claims win over inferred input modalities.
	for _, key := range []string{"supports_images", "supportsImages", "vision", "attachment"} {
		if value, ok := meta[key].(bool); ok {
			return truth(value)
		}
	}
	if caps, ok := meta["capabilities"].(map[string]any); ok {
		for _, key := range []string{"vision", "images", "image_input", "imageInput", "attachment"} {
			switch value := caps[key].(type) {
			case bool:
				return truth(value)
			case map[string]any:
				if enabled, ok := value["supported"].(bool); ok {
					return truth(enabled)
				}
			}
		}
	}
	if modalities, ok := meta["modalities"].(map[string]any); ok {
		if supported, present := hasImage(modalities["input"]); present {
			return truth(supported)
		}
	}
	if architecture, ok := meta["architecture"].(map[string]any); ok {
		if supported, present := hasImage(architecture["input_modalities"]); present {
			return truth(supported)
		}
	}
	return nil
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var body struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := make([]modelInfo, 0, len(body.Data))
	for _, raw := range body.Data {
		var m struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Limit *struct {
				Context int `json:"context"`
				Input   int `json:"input"`
				Output  int `json:"output"`
			} `json:"limit"`
			ContextWindow  int                        `json:"context_window"`
			MaxInput       int                        `json:"max_input_tokens"`
			MaxOutput      int                        `json:"max_output_tokens"`
			RecommendedAPI string                     `json:"recommended_api"`
			API            map[string]json.RawMessage `json:"api"`
			Compatibility  struct {
				ReasoningField string `json:"reasoning_field"`
			} `json:"compatibility"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
			continue
		}
		var apiCompat struct {
			Compatibility struct {
				ReasoningField string `json:"reasoning_field"`
			} `json:"compatibility"`
		}
		if chat, ok := m.API["chat-completions"]; ok {
			_ = json.Unmarshal(chat, &apiCompat)
		}
		var meta map[string]any
		_ = json.Unmarshal(raw, &meta)
		modes, defaultMode := extractThinkingMeta(meta)
		if len(modes) > 0 && thinkingDialectFor(provider, m.ID).supportsOff() && !containsString(modes, "off") {
			modes = append(modes, "off")
		}
		recommendedAPI := strings.ToLower(strings.TrimSpace(m.RecommendedAPI))
		if recommendedAPI == "" && len(m.API) > 0 {
			_, hasResponses := m.API["responses"]
			_, hasChat := m.API["chat-completions"]
			if hasResponses && !hasChat {
				recommendedAPI = "responses"
			}
		}
		info := modelInfo{
			ID:              m.ID,
			Name:            firstNonEmpty(m.Name, m.ID),
			Provider:        provider,
			ThinkingModes:   modes,
			DefaultThinking: defaultMode,
			SupportsImages:  extractVisionSupport(meta),
			RecommendedAPI:  recommendedAPI,
			ReasoningField:  firstNonEmpty(strings.TrimSpace(apiCompat.Compatibility.ReasoningField), strings.TrimSpace(m.Compatibility.ReasoningField)),
		}
		if m.Limit != nil {
			// `context` is the window; `input` is the narrower per-request cap
			// when a model publishes one.
			info.ContextLimit = firstNonZero(m.Limit.Context, m.Limit.Input, m.ContextWindow, m.MaxInput)
			info.OutputLimit = firstNonZero(m.Limit.Output, m.MaxOutput)
		} else {
			info.ContextLimit = firstNonZero(m.ContextWindow, m.MaxInput)
			info.OutputLimit = m.MaxOutput
		}
		out = append(out, info)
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

// sessionThinking resolves the remembered mode for a model, falling back to the
// provider's default only when the remembered mode is gone.
func (d *cathedralDaemon) sessionThinking(ctx context.Context, sess *sessionRecord, provider, model string) string {
	info, ok := d.findCatalogModel(ctx, provider, model)
	mode := thinkingChoicesMap(sess.ThinkingByModel)[model]
	if mode != "" {
		for _, supported := range info.ThinkingModes {
			if supported == mode {
				return mode
			}
		}
	}
	if ok && info.DefaultThinking != "" {
		for _, supported := range info.ThinkingModes {
			if supported == info.DefaultThinking {
				return info.DefaultThinking
			}
		}
	}
	if ok && len(info.ThinkingModes) > 0 {
		return info.ThinkingModes[0]
	}
	return ""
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
