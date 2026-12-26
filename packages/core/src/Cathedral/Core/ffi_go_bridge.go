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
