package main

import (
	"encoding/json"
	"flick.app/flickrt"
	"fmt"
	"strings"
)

// The acp_*.go modules are plain `package main` files, but flick/go only
// copies a .go file into the build when a `foreign … from "./<file>.go"`
// binding names it (see the Flick FFI reference). Each module therefore
// also hosts one pre-existing foreign implementation, moved verbatim
// from its old ffi_*.go home; Ffi.fl changed only the `from` path for
// those bindings — effect names and signatures (the wire contract) are
// untouched.
//
// acpDialect is everything one ACP agent adds to the shared transport,
// session and tracker machinery. The shared code (JSON-RPC framing,
// handshake, prompt streaming, tool tracking) talks only to this
// interface; provider specifics — launch command and environment,
// initialize capabilities, authentication policy, child-session tagging,
// background receipts and completion notifies, and the optional
// idle-outcome poll — live in the per-provider files
// (acp_dialect_opencode.go, acp_dialect_agy.go, acp_dialect_codex.go),
// mirroring projector's acp-dialect.ts + per-agent dialect.ts split.
type acpDialect interface {
	// launch resolves the executable for this provider (errors keep the
	// historical "CLI not found in PATH" wording).
	launch(provider, workspaceDir string) (acpLaunchSpec, error)
	// clientCapabilities extends the shared initialize capabilities.
	clientCapabilities(caps map[string]any) map[string]any
	// scrubEnv drops ambient variables that would change the agent's
	// login mode (agy: ambient API keys switch it off Google OAuth).
	scrubEnv(env []string) []string
	// skipAuthenticate reports that login is a browser flow which would
	// block stdio, so an auth failure must surface unchanged (agy).
	skipAuthenticate() bool
	// childSessionID tells which child session an update belongs to,
	// or "" for the root session's own stream.
	childSessionID(params, upd map[string]any, root string) string
	// backgroundSession / backgroundReceiptText read a background launch
	// receipt (tool output / parent text chunk) naming its child session.
	backgroundSession(output string) string
	backgroundReceiptText(text string) string
	// subagentEnds reads a later notify that a subagent finished.
	subagentEnds(text string) []acpSubagentEnd
	// subagentInputDetail reads the call that starts a subagent from its
	// rawInput: agent type, description, prompt, background flag.
	subagentInputDetail(upd map[string]any) (agent, description, prompt string, background bool)
	// pollIdleOutcomes reports, per child session id, a terminal status
	// ("ok", "error", "stopped") for children already finished behind
	// the agent's back. Nil/empty means "keep holding" (the plain
	// dialect and every provider without such a side channel).
	pollIdleOutcomes(ids []string) map[string]string
	// hydrateChild enriches a child runtime from a provider side-channel
	// (e.g. OpenCode's SQLite session_part table) when the ACP wire does
	// not stream the child's own tool calls or final text. Returns true
	// if any field on child changed.
	hydrateChild(child *acpChildRuntime) bool
}

// acpPlainDialect is an agent without extensions: generic session-id
// routing for child streams, a generic subagent launch read from
// rawInput, and no receipts, notifies, or polling.
type acpPlainDialect struct{}

func (acpPlainDialect) launch(provider, _ string) (acpLaunchSpec, error) {
	return acpLaunchSpec{}, fmt.Errorf("unsupported ACP provider: %s", provider)
}

func (acpPlainDialect) clientCapabilities(caps map[string]any) map[string]any { return caps }

func (acpPlainDialect) scrubEnv(env []string) []string { return env }

func (acpPlainDialect) skipAuthenticate() bool { return false }

func (acpPlainDialect) childSessionID(params, upd map[string]any, root string) string {
	if params != nil {
		if sid, _ := params["sessionId"].(string); strings.TrimSpace(sid) != "" && strings.TrimSpace(sid) != root {
			return strings.TrimSpace(sid)
		}
	}
	if sid, _ := upd["sessionId"].(string); strings.TrimSpace(sid) != "" && strings.TrimSpace(sid) != root {
		return strings.TrimSpace(sid)
	}
	return ""
}

func (acpPlainDialect) backgroundSession(string) string      { return "" }
func (acpPlainDialect) backgroundReceiptText(string) string  { return "" }
func (acpPlainDialect) subagentEnds(string) []acpSubagentEnd { return nil }
func (acpPlainDialect) pollIdleOutcomes([]string) map[string]string {
	return nil
}
func (acpPlainDialect) hydrateChild(*acpChildRuntime) bool {
	return false
}

// acpDialectFor selects the dialect for a provider id (with or without
// the "-acp" suffix, including agy's "antigravity" alias).
func acpDialectFor(provider string) acpDialect {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "opencode", "opencode-acp":
		return acpOpencodeDialect{}
	case "agy", "agy-acp", "antigravity", "antigravity-acp":
		return acpAgyDialect{}
	case "codex", "codex-acp":
		return acpCodexDialect{}
	default:
		return acpPlainDialect{}
	}
}

// sessionDialect returns the session's dialect, falling back to the
// provider's dialect for sessions built without one (tests).
func (s *agyACPSession) sessionDialect() acpDialect {
	if s != nil && s.dialect != nil {
		return s.dialect
	}
	if s != nil {
		return acpDialectFor(s.provider)
	}
	return acpPlainDialect{}
}

// trackerDialect returns the tracker's dialect. A tracker built without
// one (tests construct it directly, with no provider in hand) keeps the
// OpenCode pattern behaviour it historically had.
func (t *acpToolTracker) trackerDialect() acpDialect {
	if t != nil && t.dialect != nil {
		return t.dialect
	}
	return acpOpencodeDialect{}
}

var acpProviderIDs = []string{"agy-acp", "codex-acp", "opencode-acp"}

func isACPProvider(provider string) bool {
	switch provider {
	case "agy-acp", "codex-acp", "opencode-acp":
		return true
	default:
		return false
	}
}

type acpLaunchSpec struct {
	provider string
	bin      string
	args     []string
	cmdDir   string
	env      []string
	isNPX    bool
}

func acpProviderAvailable(provider string) bool {
	_, err := resolveACPLaunch(provider, "")
	return err == nil
}

// resolveACPLaunch delegates to the provider's dialect.
func resolveACPLaunch(provider, workspaceDir string) (acpLaunchSpec, error) {
	return acpDialectFor(provider).launch(provider, workspaceDir)
}

// acpClientCapabilities advertises only what Cathedral actually serves:
// no fs or terminal delegation, and form elicitation (answered with a
// protocol-correct cancel until an elicitation UI exists). Providers
// extend the shared set through their dialect (OpenCode additionally
// needs the session compaction capability to emit compaction_update
// frames).
func acpClientCapabilities(provider string) map[string]any {
	caps := map[string]any{
		"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
		"terminal": false,
		"elicitation": map[string]any{
			"form": map[string]any{},
		},
	}
	return acpDialectFor(provider).clientCapabilities(caps)
}

// acpSkipAuthenticate covers providers whose login is a browser flow that
// would block stdio; for them an auth failure surfaces unchanged.
func acpSkipAuthenticate(provider string) bool {
	return acpDialectFor(provider).skipAuthenticate()
}

// acpSubagentInput reads the call that starts a subagent: rawInput carries the
// agent name and, for a background one, the background flag.
func acpSubagentInput(upd map[string]any) (string, string, bool) {
	agent, description, _, background := acpPlainDialect{}.subagentInputDetail(upd)
	return agent, description, background
}

// acpSubagentInputDetail is acpSubagentInput plus the prompt the parent
// handed the subagent (rawInput["prompt"]), which the child snapshot
// records alongside the agent type and description.
func acpSubagentInputDetail(upd map[string]any) (string, string, string, bool) {
	return acpPlainDialect{}.subagentInputDetail(upd)
}

func (acpPlainDialect) subagentInputDetail(upd map[string]any) (string, string, string, bool) {
	raw, ok := upd["rawInput"]
	if !ok || raw == nil {
		return "", "", "", false
	}
	var obj map[string]any
	switch v := raw.(type) {
	case map[string]any:
		obj = v
	case string:
		if json.Unmarshal([]byte(v), &obj) != nil {
			return "", "", "", false
		}
	default:
		b, err := json.Marshal(v)
		if err != nil || json.Unmarshal(b, &obj) != nil {
			return "", "", "", false
		}
	}
	agent, _ := obj["agent"].(string)
	agent = strings.TrimSpace(agent)
	if agent == "" {
		// OpenCode's task tool names the field subagent_type.
		agent, _ = obj["subagent_type"].(string)
		agent = strings.TrimSpace(agent)
	}
	if agent == "" {
		return "", "", "", false
	}
	description, _ := obj["description"].(string)
	prompt, _ := obj["prompt"].(string)
	background, _ := obj["background"].(bool)
	return agent, strings.TrimSpace(description), strings.TrimSpace(prompt), background
}


// ffiBroadcastUsageUpdated fans one stored usage report out to the UI. The
// row is written by Flick (Storage.Sessions.save_usage).
func ffiBroadcastUsageUpdated(_ *flickrt.Fiber, daemonVal, sessionVal, modelVal, inputVal, outputVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).hub.broadcast(map[string]any{
		"type":              "usage_updated",
		"session_id":        flickrt.AsString(sessionVal),
		"model":             flickrt.AsString(modelVal),
		"input_tokens":      int(flickrt.AsInt(inputVal)),
		"output_tokens":     int(flickrt.AsInt(outputVal)),
		"cache_read_tokens": 0,
	})
	return flickrt.Unit
}
