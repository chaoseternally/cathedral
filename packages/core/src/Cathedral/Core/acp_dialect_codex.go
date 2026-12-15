package main

import (
	"context"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"strings"
)

// acpCodexDialect is Codex's (`codex-acp`) dialect. On the wire it is
// plain ACP — usage arrives in the standard usage_update frames the
// shared extraction already reads, and its initialize needs no extra
// client capabilities — so its specifics are launch-time: prefer a
// globally installed `codex-acp` binary, fall back to the pinned npx
// package run outside the project (npx would read the working
// directory's package.json), and hand the adapter the `codex` binary
// path through CODEX_PATH when it is not already set.
type acpCodexDialect struct{ acpPlainDialect }

func (acpCodexDialect) launch(provider, workspaceDir string) (acpLaunchSpec, error) {
	codexBin, _ := exec.LookPath("codex")
	if bin, err := exec.LookPath("codex-acp"); err == nil {
		return acpLaunchSpec{
			provider: provider,
			bin:      bin,
			cmdDir:   workspaceDir,
			env:      acpCodexDialect{}.launchEnv(codexBin),
		}, nil
	}
	if codexBin == "" {
		return acpLaunchSpec{}, errors.New("codex-acp or codex CLI not found in PATH for codex-acp provider")
	}
	npxBin, err := exec.LookPath("npx")
	if err != nil {
		return acpLaunchSpec{}, errors.New("codex-acp or npx not found in PATH for codex-acp provider")
	}
	return acpLaunchSpec{
		provider: provider,
		bin:      npxBin,
		args:     []string{"-y", "@agentclientprotocol/codex-acp@2.1.1"},
		cmdDir:   os.TempDir(),
		env:      acpCodexDialect{}.launchEnv(codexBin),
		isNPX:    true,
	}, nil
}

// launchEnv is the child environment with CODEX_PATH pointing at the
// installed `codex` binary (unless already set by the caller).
func (acpCodexDialect) launchEnv(codexBin string) []string {
	env := os.Environ()
	if codexBin != "" && os.Getenv("CODEX_PATH") == "" {
		env = append(env, "CODEX_PATH="+codexBin)
	}
	return env
}

// codexACPEnv is the launch environment for a resolved codex binary.
func codexACPEnv(codexBin string) []string {
	return acpCodexDialect{}.launchEnv(codexBin)
}

// childSessionID recognizes Codex's agentThreadId in _meta or update fields
// when it differs from the root session.
func (d acpCodexDialect) childSessionID(params, upd map[string]any, root string) string {
	if child := d.acpPlainDialect.childSessionID(params, upd, root); child != "" {
		return child
	}
	if upd == nil {
		return ""
	}
	if meta, ok := upd["_meta"].(map[string]any); ok {
		for _, key := range []string{"agentThreadId", "agent_thread_id", "codex/child-session"} {
			if tid, ok := meta[key].(string); ok && strings.TrimSpace(tid) != "" && strings.TrimSpace(tid) != root {
				return strings.TrimSpace(tid)
			}
		}
	}
	for _, key := range []string{"agentThreadId", "agent_thread_id"} {
		if tid, ok := upd[key].(string); ok && strings.TrimSpace(tid) != "" && strings.TrimSpace(tid) != root {
			return strings.TrimSpace(tid)
		}
	}
	return ""
}

// subagentInputDetail recognizes Codex's subagent spawn calls (`agentThreadId`,
// `role`, `prompt`, or title "Start subagent" / "Complete subagent").
func (d acpCodexDialect) subagentInputDetail(upd map[string]any) (agent, description, prompt string, background bool) {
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
	title, _ := upd["title"].(string)
	tid := str("agentThreadId", "agent_thread_id")
	role := str("role", "agent_role", "agentName")
	if tid != "" || role != "" || strings.Contains(strings.ToLower(title), "subagent") {
		return firstNonEmpty(role, "subagent"), firstNonEmpty(str("description", "title"), strings.TrimSpace(title), role), str("prompt", "message", "task"), true
	}
	return "", "", "", false
}

// ffiCatalogModelInfo resolves one catalog row for Router.validation in Flick.
func ffiCatalogModelInfo(ctx context.Context, daemonVal, providerVal, modelVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	info, found := d.findCatalogModel(ffiCallContext(ctx), flickrt.AsString(providerVal), flickrt.AsString(modelVal))
	modes := make([]flickrt.Value, 0, len(info.ThinkingModes))
	for _, mode := range info.ThinkingModes {
		modes = append(modes, mode)
	}
	supports := flickrt.None
	if info.SupportsImages != nil {
		supports = flickrt.Some(*info.SupportsImages)
	}
	return flatRecord(
		[]string{"found", "context_limit", "thinking_modes", "default_thinking", "supports_images"},
		[]flickrt.Value{found, int32(info.ContextLimit), modes, info.DefaultThinking, supports},
	)
}
