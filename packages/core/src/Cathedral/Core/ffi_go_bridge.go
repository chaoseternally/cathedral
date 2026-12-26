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
