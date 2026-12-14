package main

import (
	"context"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"strings"
)

// acpAgyDialect is Antigravity's (`agy acp`) dialect. Its specifics are
// launch-time only: ambient GEMINI_API_KEY / GOOGLE_API_KEY switch `agy`
// off Google OAuth (subscription models then return 401), so they are
// scrubbed from the child environment, and its login is a browser flow
// that would block stdio, so ACP `authenticate` is skipped entirely and
// an auth failure surfaces unchanged.
type acpAgyDialect struct{ acpPlainDialect }

func (acpAgyDialect) launch(provider, workspaceDir string) (acpLaunchSpec, error) {
	bin, err := exec.LookPath("agy")
	if err != nil {
		return acpLaunchSpec{}, errors.New("agy CLI not found in PATH for agy-acp provider")
	}
	return acpLaunchSpec{
		provider: provider,
		bin:      bin,
		args:     []string{"acp"},
		cmdDir:   workspaceDir,
		env:      acpAgyDialect{}.scrubEnv(os.Environ()),
	}, nil
}

// scrubEnv drops the ambient API keys that switch `agy` off OAuth login.
func (acpAgyDialect) scrubEnv(raw []string) []string {
	env := make([]string, 0, len(raw))
	for _, kv := range raw {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") || strings.HasPrefix(kv, "GOOGLE_API_KEY=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func (acpAgyDialect) skipAuthenticate() bool { return true }

// subagentInputDetail recognizes Antigravity's invoke_subagent / start_subagent
// tool inputs (`Role` / `TypeName` / `Prompt`, or `Subagents[]`) in addition to
// the generic `agent` / `subagent_type` keys.
func (d acpAgyDialect) subagentInputDetail(upd map[string]any) (agent, description, prompt string, background bool) {
	if a, desc, p, bg := d.acpPlainDialect.subagentInputDetail(upd); a != "" {
		return a, desc, p, bg
	}
	rawIn, ok := upd["rawInput"].(map[string]any)
	if !ok {
		return "", "", "", false
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := rawIn[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if role := str("Role", "role", "TypeName", "typeName", "type_name"); role != "" {
		return role, str("Role", "description", "title"), str("Prompt", "prompt"), true
	}
	if subs, ok := rawIn["Subagents"].([]any); ok && len(subs) > 0 {
		if first, ok := subs[0].(map[string]any); ok {
			role, _ := first["Role"].(string)
			typeName, _ := first["TypeName"].(string)
			p, _ := first["Prompt"].(string)
			if a := firstNonEmpty(strings.TrimSpace(role), strings.TrimSpace(typeName), "subagent"); a != "" {
				return a, strings.TrimSpace(role), strings.TrimSpace(p), true
			}
		}
	}
	return "", "", "", false
}

// agyACPEnv is the scrubbed environment for the agy child process.
func agyACPEnv() []string {
	return acpAgyDialect{}.scrubEnv(os.Environ())
}

// ffiModelContextLimit is cache-first: a read of `/context` must not stall the
// single HTTP worker on a provider call. A stale catalog refreshes in the
// background and the next request sees it.
func ffiModelContextLimit(_ *flickrt.Fiber, daemonVal, providerVal, modelVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	provider := strings.TrimSpace(flickrt.AsString(providerVal))
	model := strings.TrimSpace(flickrt.AsString(modelVal))
	if model == "" {
		return int32(0)
	}
	if provider == "fake" {
		if info, ok := d.findCatalogModel(context.Background(), provider, model); ok {
			return int32(info.ContextLimit)
		}
		return int32(0)
	}
	d.modelsMu.Lock()
	if observed := d.acpModelLimits[provider+"::"+model]; observed > 0 && provider != "" {
		d.modelsMu.Unlock()
		return int32(observed)
	}
	limit := 0
	for _, info := range d.cachedModels {
		if info.ID == model && (provider == "" || info.Provider == provider) {
			limit = info.ContextLimit
			break
		}
	}
	d.modelsMu.Unlock()
	// Reading a window is a hot path (every composer keystroke re-estimates the
	// forecast). It must never spawn an ACP agent: an unknown model keeps the
	// last persisted answer until the user asks for a catalog refresh.
	return int32(limit)
}
