package main

import (
	"encoding/json"
	"errors"

	"flick.app/flickrt"
)

func ffiGoBridgeLinked(_ *flickrt.Fiber, probeVal flickrt.Value) flickrt.Value {
	return probeVal
}

func flickBridgeFiber() *flickrt.Fiber {
	return flickrt.LocalStateContext(nil)
}

type bridgeFrontmatter struct {
	Name                   string `json:"name"`
	Description            string `json:"description"`
	DisableModelInvocation bool   `json:"disable_model_invocation"`
}

type bridgeNormalizeResult struct {
	OK    bool              `json:"ok"`
	Args  map[string]string `json:"args"`
	Error string            `json:"error"`
}

func callParseSkillFrontmatterFlick(fallback, content string) (string, string, bool) {
	raw := F_Cathedral_Core_GoBridge__parse_skill_frontmatter_json(flickBridgeFiber(), fallback, content)
	var fm bridgeFrontmatter
	if err := json.Unmarshal([]byte(raw), &fm); err != nil {
		return fallback, "", false
	}
	return fm.Name, fm.Description, fm.DisableModelInvocation
}

func callNormalizeToolArgsFlick(tool string, raw map[string]string) (map[string]string, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	out := F_Cathedral_Core_GoBridge__normalize_tool_args_json(flickBridgeFiber(), tool, string(encoded))
	var res bridgeNormalizeResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, errors.New(res.Error)
	}
	if res.Args == nil {
		return map[string]string{}, nil
	}
	return res.Args, nil
}

type bridgeSkillCatalogItem struct {
	Name                   string `json:"name"`
	Description            string `json:"description"`
	DisableModelInvocation bool   `json:"disable_model_invocation"`
}

type bridgeToolCandidate struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func callValidSkillNameFlick(name string) bool {
	return F_Cathedral_Core_GoBridge__valid_skill_name(flickBridgeFiber(), name)
}

func callWithBasePromptFlick(prompt string) string {
	return F_Cathedral_Core_GoBridge__with_base_prompt(flickBridgeFiber(), prompt)
}

func callJoinPromptLayersFlick(layers []string) string {
	encoded, err := json.Marshal(layers)
	if err != nil {
		return callWithBasePromptFlick("")
	}
	return F_Cathedral_Core_GoBridge__join_prompt_layers_json(flickBridgeFiber(), string(encoded))
}

func callSkillCatalogSectionFlick(skills []discoveredSkill) string {
	if len(skills) == 0 {
		return ""
	}
	items := make([]bridgeSkillCatalogItem, 0, len(skills))
	for _, skill := range skills {
		items = append(items, bridgeSkillCatalogItem{
			Name:                   skill.Name,
			Description:            skill.Description,
			DisableModelInvocation: skill.DisableModelInvocation,
		})
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return ""
	}
	return F_Cathedral_Core_GoBridge__skill_catalog_section_json(flickBridgeFiber(), string(encoded))
}

func callToolSearchNamesFlick(query string, candidates []mcpToolSchema) []string {
	if len(candidates) == 0 {
		return nil
	}
	items := make([]bridgeToolCandidate, 0, len(candidates))
	for _, t := range candidates {
		items = append(items, bridgeToolCandidate{
			Name:        t.Name,
			Description: t.Description,
		})
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	raw := F_Cathedral_Core_GoBridge__tool_search_json(flickBridgeFiber(), query, string(encoded))
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil
	}
	return names
}

func callParseInstructionsFlagFlick(raw string) (bool, bool) {
	switch F_Cathedral_Core_GoBridge__parse_instructions_flag_code(flickBridgeFiber(), raw) {
	case 1:
		return true, true
	case 0:
		return false, true
	default:
		return false, false
	}
}

func callTruncateInstructionsFlick(body string) string {
	return F_Cathedral_Core_GoBridge__truncate_instructions(flickBridgeFiber(), body)
}

func callValidPluginIDFlick(id string) bool {
	return F_Cathedral_Core_GoBridge__valid_plugin_id(flickBridgeFiber(), id)
}

func callValidatePluginKVScopeFlick(pluginID, key string) error {
	if msg := F_Cathedral_Core_GoBridge__validate_plugin_kv_scope(flickBridgeFiber(), pluginID, key); msg != "" {
		return errors.New(msg)
	}
	return nil
}

func callACPChildEventKindFlick(status string) string {
	return F_Cathedral_Core_GoBridge__acp_child_event_kind(flickBridgeFiber(), status)
}

func callACPIsTerminalChildStatusFlick(status string) bool {
	return F_Cathedral_Core_GoBridge__acp_is_terminal_child_status(flickBridgeFiber(), status)
}

func callACPChildEndStatusFlick(status string) string {
	return F_Cathedral_Core_GoBridge__acp_child_end_status(flickBridgeFiber(), status)
}

func callACPNormalizeToolStatusFlick(raw string) (string, bool) {
	status := F_Cathedral_Core_GoBridge__acp_normalize_tool_status(flickBridgeFiber(), raw)
	return status, status == "ok" || status == "error"
}

func callACPFormatDiffBlockFlick(path, oldText, newText string) string {
	return F_Cathedral_Core_GoBridge__acp_format_diff_block(flickBridgeFiber(), path, oldText, newText)
}

func callIsBuiltinToolFlick(name string) bool {
	return F_Cathedral_Core_GoBridge__is_builtin_tool(flickBridgeFiber(), name)
}

func callParsePositiveIntFlick(raw string, fallback, maxVal int) int {
	return int(
		F_Cathedral_Core_GoBridge__parse_positive_int(
			flickBridgeFiber(),
			raw,
			int32(fallback),
			int32(maxVal),
		),
	)
}

func callParseBoolArgFlick(raw string) bool {
	return F_Cathedral_Core_GoBridge__parse_bool_arg(flickBridgeFiber(), raw)
}

func callFormatEditSnippetFlick(oldText, newText string) string {
	return F_Cathedral_Core_GoBridge__format_edit_snippet(flickBridgeFiber(), oldText, newText)
}

type bridgePluginToolDef struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	ParametersJSON string `json:"parameters_json"`
}

func callToolSchemasFlick(group string) []mcpToolSchema {
	raw := F_Cathedral_Core_GoBridge__tool_schemas_json(flickBridgeFiber(), group)
	var defs []bridgePluginToolDef
	if err := json.Unmarshal([]byte(raw), &defs); err != nil || len(defs) == 0 {
		return nil
	}
	out := make([]mcpToolSchema, 0, len(defs))
	for _, def := range defs {
		var schema map[string]any
		if err := json.Unmarshal([]byte(def.ParametersJSON), &schema); err != nil || schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, mcpToolSchema{
			Name:        def.Name,
			Description: def.Description,
			InputSchema: schema,
		})
	}
	return out
}
