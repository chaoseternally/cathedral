package main

import (
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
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

// acpDialectFor resolves the built-in dialect first, then any plugin-registered
// ACP provider dialect, falling back to `acpPlainDialect`.
func (d *cathedralDaemon) acpDialectFor(provider string) acpDialect {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "opencode", "opencode-acp":
		return acpOpencodeDialect{}
	case "agy", "agy-acp", "antigravity", "antigravity-acp":
		return acpAgyDialect{}
	case "codex", "codex-acp":
		return acpCodexDialect{}
	}
	if d != nil {
		if spec, ok := d.pluginACPProvider(provider); ok {
			return acpPluginDialect{spec: spec}
		}
	}
	return acpPlainDialect{}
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
	trimmed := strings.TrimSpace(provider)
	switch trimmed {
	case "agy-acp", "codex-acp", "opencode-acp":
		return true
	default:
		return len(trimmed) > 4 && strings.HasSuffix(trimmed, "-acp")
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

// acpLaunchOverride is a user-configured ACP launch override, persisted as
// plain-text settings (one argument / env entry per line). An empty command
// keeps the stock binary; hasArgs distinguishes "no args override" (keep the
// stock args, e.g. opencode's "acp") from an explicit replacement.
type acpLaunchOverride struct {
	command string
	args    []string
	hasArgs bool
	env     map[string]string
}

// acpLaunchShort maps a provider id to its short launch key: the "-acp"
// suffix is trimmed, and agy's "antigravity" alias folds to "agy".
func acpLaunchShort(provider string) string {
	p := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(provider)), "-acp")
	if p == "antigravity" {
		return "agy"
	}
	return p
}

// acpProviderFullID maps a short launch key (or alias) back to the full
// provider id used across the daemon; unknown ids pass through trimmed.
func acpProviderFullID(provider string) string {
	switch acpLaunchShort(provider) {
	case "agy":
		return "agy-acp"
	case "codex":
		return "codex-acp"
	case "opencode":
		return "opencode-acp"
	default:
		return strings.TrimSpace(provider)
	}
}

// acpLaunchSettingKeys returns the settings keys holding one provider's
// launch override texts.
func acpLaunchSettingKeys(provider string) (command, args, env string) {
	short := acpLaunchShort(provider)
	return "acp_launch_" + short + "_command",
		"acp_launch_" + short + "_args_text",
		"acp_launch_" + short + "_env_text"
}

// acpLaunchOverride reads the persisted launch override for a provider.
// Malformed env lines are skipped here; the setter validates on write.
func (d *cathedralDaemon) acpLaunchOverride(provider string) acpLaunchOverride {
	if d == nil || d.store == nil {
		return acpLaunchOverride{}
	}
	settings, _ := d.store.getSettings()
	cmdKey, argsKey, envKey := acpLaunchSettingKeys(provider)
	ov := acpLaunchOverride{command: strings.TrimSpace(settings[cmdKey])}
	// Args: one per line, trimmed, blanks dropped. The line is a single
	// argv entry as-is (internal spaces kept), never shell-split.
	args := []string{}
	for _, line := range strings.Split(settings[argsKey], "\n") {
		if arg := strings.TrimSpace(line); arg != "" {
			args = append(args, arg)
		}
	}
	if len(args) > 0 {
		ov.args = args
		ov.hasArgs = true
	}
	// Env: one KEY=VALUE per line; blanks and comments dropped, the key
	// trimmed, the value kept as-is apart from a trailing CR.
	env := map[string]string{}
	for _, line := range strings.Split(settings[envKey], "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		idx := strings.Index(line, "=")
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if key == "" {
			continue
		}
		env[key] = line[idx+1:]
	}
	if len(env) > 0 {
		ov.env = env
	}
	return ov
}

// resolveACPLaunchWithOverride merges a launch override over the stock
// launch spec: an override command replaces the binary (and its directory
// becomes the workspace), override args replace the stock args only when
// present, and override env entries merge over the stock environment —
// then the provider's scrubEnv runs last so, e.g., agy never inherits a
// GEMINI_API_KEY from the override either.
func resolveACPLaunchWithOverride(provider, workspaceDir string, ov acpLaunchOverride) (acpLaunchSpec, error) {
	return resolveACPLaunchWithDialectAndOverride(acpDialectFor(provider), provider, workspaceDir, ov)
}

func resolveACPLaunchWithDialectAndOverride(dialect acpDialect, provider, workspaceDir string, ov acpLaunchOverride) (acpLaunchSpec, error) {
	if dialect == nil {
		dialect = acpDialectFor(provider)
	}
	if _, unknown := dialect.(acpPlainDialect); unknown {
		return acpLaunchSpec{}, fmt.Errorf("unknown ACP provider %q", provider)
	}
	stock, err := dialect.launch(provider, workspaceDir)
	if err != nil && ov.command == "" {
		return acpLaunchSpec{}, err
	}
	if ov.command != "" {
		if strings.ContainsAny(ov.command, " \t\r\n") {
			return acpLaunchSpec{}, errors.New("launch command must be a single executable path/name")
		}
		bin, lookErr := exec.LookPath(ov.command)
		if lookErr != nil {
			return acpLaunchSpec{}, fmt.Errorf("launch override command %q not found: %w", ov.command, lookErr)
		}
		stock.bin = bin
		stock.cmdDir = workspaceDir
	}
	if ov.hasArgs {
		stock.args = ov.args
	}
	// Env merge: stock entries first (first "=" splits key/value), then the
	// override wins per key.
	merged := map[string]string{}
	order := []string{}
	apply := func(key, value string) {
		if _, seen := merged[key]; !seen {
			order = append(order, key)
		}
		merged[key] = value
	}
	for _, kv := range stock.env {
		if idx := strings.Index(kv, "="); idx > 0 {
			apply(kv[:idx], kv[idx+1:])
		}
	}
	overrideKeys := make([]string, 0, len(ov.env))
	for key := range ov.env {
		if strings.TrimSpace(key) != "" {
			overrideKeys = append(overrideKeys, key)
		}
	}
	sort.Strings(overrideKeys)
	for _, key := range overrideKeys {
		apply(key, ov.env[key])
	}
	env := make([]string, 0, len(order))
	for _, key := range order {
		env = append(env, key+"="+merged[key])
	}
	stock.env = dialect.scrubEnv(env)
	stock.isNPX = filepath.Base(stock.bin) == "npx"
	stock.provider = provider
	return stock, nil
}

// resolveACPLaunchFor resolves a launch spec with the daemon's persisted
// override applied; a nil daemon resolves the stock spec.
func (d *cathedralDaemon) resolveACPLaunchFor(provider, workspaceDir string) (acpLaunchSpec, error) {
	return resolveACPLaunchWithDialectAndOverride(d.acpDialectFor(provider), provider, workspaceDir, d.acpLaunchOverride(provider))
}

// acpProviderAvailableFor reports whether a launch spec resolves for the
// provider, override included.
func (d *cathedralDaemon) acpProviderAvailableFor(provider string) bool {
	_, err := d.resolveACPLaunchFor(provider, "")
	return err == nil
}

// acpAuthCacheEntry is one provider's last known auth conclusion. State is
// "ok", "auth_required", "unavailable" or "unknown" (never probed, or the
// probe failed for a non-auth reason).
type acpAuthCacheEntry struct {
	State string
	Hint  string
	At    time.Time
}

// acpAuthFreshWindow bounds how long a recorded conclusion is reused.
const acpAuthFreshWindow = 5 * time.Minute

// acpAuthHintFor is the terminal login instruction for a provider whose ACP
// session cannot authenticate.
func acpAuthHintFor(provider string) string {
	switch acpLaunchShort(provider) {
	case "agy":
		return "Войдите в Antigravity/agy в терминале (браузерный логин: agy acp) — через ACP вход не пройти"
	case "codex":
		return "Войдите в Codex в терминале (codex login) и повторите"
	case "opencode":
		return "Войдите в OpenCode в терминале (opencode auth login) и повторите"
	default:
		return ""
	}
}

// acpAuthHintFor returns the built-in auth hint or the plugin-supplied hint
// for a plugin-registered ACP provider.
func (d *cathedralDaemon) acpAuthHintFor(provider string) string {
	if hint := acpAuthHintFor(provider); hint != "" {
		return hint
	}
	if d != nil {
		if spec, ok := d.pluginACPProvider(provider); ok {
			return strings.TrimSpace(spec.AuthHint)
		}
	}
	return ""
}

// recordACPAuth stores an auth conclusion: nil error is "ok", an auth error
// is "auth_required" with its hint, and any other error stores nothing (it
// is not an auth conclusion).
func (d *cathedralDaemon) recordACPAuth(provider string, err error) {
	if d == nil {
		return
	}
	entry := acpAuthCacheEntry{At: time.Now()}
	if err == nil {
		entry.State = "ok"
	} else if isACPAuthError(err) {
		entry.State = "auth_required"
		entry.Hint = d.acpAuthHintFor(provider)
	} else {
		return
	}
	d.acpAuthMu.Lock()
	defer d.acpAuthMu.Unlock()
	if d.acpAuth == nil {
		d.acpAuth = map[string]acpAuthCacheEntry{}
	}
	d.acpAuth[acpProviderFullID(provider)] = entry
}

// clearACPAuth drops any recorded conclusion for a provider.
func (d *cathedralDaemon) clearACPAuth(provider string) {
	if d == nil {
		return
	}
	d.acpAuthMu.Lock()
	defer d.acpAuthMu.Unlock()
	delete(d.acpAuth, acpProviderFullID(provider))
}

// acpAuthCached returns the recorded conclusion when it is still fresh.
func (d *cathedralDaemon) acpAuthCached(provider string) (acpAuthCacheEntry, bool) {
	if d == nil {
		return acpAuthCacheEntry{}, false
	}
	d.acpAuthMu.Lock()
	defer d.acpAuthMu.Unlock()
	entry, ok := d.acpAuth[acpProviderFullID(provider)]
	if !ok || time.Since(entry.At) > acpAuthFreshWindow {
		return acpAuthCacheEntry{}, false
	}
	return entry, true
}

// acpAuthUsesCheapProbe reports whether a provider can answer auth without an
// ACP handshake.
func acpAuthUsesCheapProbe(provider string) bool {
	return acpLaunchShort(provider) == "agy"
}

const agySignInMessage = "Войдите в Antigravity через agy, чтобы видеть лимиты"

type agyUsageSnapshot struct {
	Provider string
	Status   string
	Message  string
}

var (
	agyUsageMu     sync.Mutex
	agyLastAttempt time.Time
	agyUsageCache  *agyUsageSnapshot
)

func antigravityUsageSnapshot() (agyUsageSnapshot, bool) {
	agyUsageMu.Lock()
	defer agyUsageMu.Unlock()
	if agyUsageCache == nil || time.Since(agyLastAttempt) >= 5*time.Minute {
		return agyUsageSnapshot{}, false
	}
	return *agyUsageCache, true
}

// acpAuthFromCheapProbe reaches an auth conclusion without opening an ACP
// session. `agy` is judged from its own `agy usage --json` snapshot (cached,
// refreshed in the background): a missing sign-in shows up there as the
// definitive auth message, and opening `agy acp` just to learn it would pay
// for a full ACP handshake and a throwaway session. Providers without such a
// side channel return ok=false and fall back to the ACP probe.
func (d *cathedralDaemon) acpAuthFromCheapProbe(provider string) (acpAuthCacheEntry, bool) {
	if !acpAuthUsesCheapProbe(provider) {
		return acpAuthCacheEntry{}, false
	}
	usage, ok := antigravityUsageSnapshot()
	if !ok {
		return acpAuthCacheEntry{}, false
	}
	switch {
	case usage.Message == agySignInMessage:
		return acpAuthCacheEntry{State: "auth_required", Hint: acpAuthHintFor(provider), At: time.Now()}, true
	case usage.Status == "ready":
		return acpAuthCacheEntry{State: "ok", At: time.Now()}, true
	}
	return acpAuthCacheEntry{}, false
}

// recordACPAuthEntry stores a conclusion reached outside a session start.
func (d *cathedralDaemon) recordACPAuthEntry(provider string, entry acpAuthCacheEntry) {
	if d == nil {
		return
	}
	d.acpAuthMu.Lock()
	defer d.acpAuthMu.Unlock()
	if d.acpAuth == nil {
		d.acpAuth = map[string]acpAuthCacheEntry{}
	}
	d.acpAuth[acpProviderFullID(provider)] = entry
}

// checkACPAuth returns the provider's auth conclusion, probing only when
// forced (a fresh conclusion is reused otherwise; with no fresh conclusion and
// no force the state stays "unknown" and nothing launches). A provider with a
// cheap side channel (agy) answers from it; the remaining ones fall back to
// fetchACPModels, which records its own conclusion and never calls back here,
// so the cache lock is never held across the probe.
func (d *cathedralDaemon) checkACPAuth(ctx context.Context, provider string, force bool) acpAuthCacheEntry {
	if d == nil {
		return acpAuthCacheEntry{State: "unknown"}
	}
	if entry, ok := d.acpAuthCached(provider); ok && !force {
		return entry
	}
	if !force {
		return acpAuthCacheEntry{State: "unknown"}
	}
	if !d.acpProviderAvailableFor(provider) {
		return acpAuthCacheEntry{State: "unavailable"}
	}
	if entry, ok := d.acpAuthFromCheapProbe(provider); ok {
		d.recordACPAuthEntry(provider, entry)
		return entry
	}
	if acpAuthUsesCheapProbe(provider) {
		// The usage snapshot is still loading (or said nothing definitive):
		// report unknown and let the next check answer, never fall back to
		// opening an ACP session for an auth hint.
		return acpAuthCacheEntry{State: "unknown"}
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err := d.fetchACPModels(cctx, provider)
	cancel()
	if err == nil {
		d.recordACPAuth(provider, nil)
	} else if isACPAuthError(err) {
		d.recordACPAuth(provider, err)
	} else {
		// A non-auth probe failure is not an auth conclusion.
		return acpAuthCacheEntry{State: "unknown"}
	}
	if entry, ok := d.acpAuthCached(provider); ok {
		return entry
	}
	if err == nil {
		return acpAuthCacheEntry{State: "ok", At: time.Now()}
	}
	return acpAuthCacheEntry{State: "auth_required", Hint: acpAuthHintFor(provider), At: time.Now()}
}

// withACPAuthHint appends the provider's terminal-login hint to an auth
// error (once), so a failed first turn tells the user how to sign in.
func withACPAuthHint(provider string, err error) error {
	if err == nil || !isACPAuthError(err) {
		return err
	}
	hint := acpAuthHintFor(provider)
	if hint == "" || strings.Contains(err.Error(), hint) {
		return err
	}
	return errors.New(err.Error() + ". Подсказка: " + hint)
}

// ffiAcpAuthCheck reports a provider's auth conclusion (probing only when
// forced) as a flat record for Ffi.AcpAuthInfo.
func ffiAcpAuthCheck(ctx context.Context, daemonVal, providerVal, forceVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	provider := strings.TrimSpace(flickrt.AsString(providerVal))
	entry := d.checkACPAuth(ffiCallContext(ctx), provider, flickrt.AsBool(forceVal))
	state := entry.State
	if state == "" {
		state = "unknown"
	}
	checkedAt := ""
	if !entry.At.IsZero() {
		checkedAt = entry.At.Format(time.RFC3339)
	}
	return flatRecord(
		[]string{"provider", "auth_state", "auth_hint", "checked_at"},
		[]flickrt.Value{provider, state, entry.Hint, checkedAt},
	)
}

// ffiAcpLaunchOverride returns the persisted launch override texts for a
// provider as a flat record for Ffi.AcpLaunchData.
func ffiAcpLaunchOverride(_ *flickrt.Fiber, daemonVal, providerVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	provider := strings.TrimSpace(flickrt.AsString(providerVal))
	command, argsText, envText := "", "", ""
	if d != nil && d.store != nil {
		settings, _ := d.store.getSettings()
		cmdKey, argsKey, envKey := acpLaunchSettingKeys(provider)
		command, argsText, envText = settings[cmdKey], settings[argsKey], settings[envKey]
	}
	return flatRecord(
		[]string{"provider", "command", "args_text", "env_text"},
		[]flickrt.Value{provider, command, argsText, envText},
	)
}

// ffiSetAcpLaunchOverride validates and persists one provider's launch
// override texts (empty clears a piece). Saving clears the provider's auth
// conclusion and invalidates the model catalog, since the next launch may
// resolve entirely different models.
func ffiSetAcpLaunchOverride(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	providerVal := rec.Get("provider")
	commandVal := rec.Get("command")
	argsVal := rec.Get("args_text")
	envVal := rec.Get("env_text")
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	provider := strings.ToLower(strings.TrimSpace(flickrt.AsString(providerVal)))
	switch provider {
	case "agy-acp", "codex-acp", "opencode-acp", "agy", "codex", "opencode":
	default:
		if _, ok := d.pluginACPProvider(provider); !ok {
			return nil, errors.New("unknown ACP provider")
		}
	}
	command := strings.TrimSpace(flickrt.AsString(commandVal))
	if strings.ContainsAny(command, " \t\r\n") {
		return nil, errors.New("команда запуска должна быть одним путём без пробелов")
	}
	argsText := flickrt.AsString(argsVal)
	envText := flickrt.AsString(envVal)
	for _, line := range strings.Split(envText, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		idx := strings.Index(trimmed, "=")
		key := ""
		if idx >= 0 {
			key = strings.TrimSpace(trimmed[:idx])
		}
		if idx < 0 || key == "" || strings.ContainsAny(key, " \t") {
			return nil, errors.New("строка env должна быть KEY=VALUE: " + trimmed)
		}
	}
	if d == nil || d.store == nil {
		return nil, errors.New("store unavailable")
	}
	cmdKey, argsKey, envKey := acpLaunchSettingKeys(provider)
	for key, value := range map[string]string{cmdKey: command, argsKey: argsText, envKey: envText} {
		if err := d.store.setSetting(key, value); err != nil {
			return nil, err
		}
	}
	d.clearACPAuth(acpProviderFullID(provider))
	d.invalidateModelCache()
	return flickrt.Unit, nil
}

// acpClientCapabilities advertises only what Cathedral actually serves:
// no fs or terminal delegation, and form elicitation (answered with a
// protocol-correct cancel until an elicitation UI exists). Providers
// extend the shared set through their dialect (OpenCode additionally
// needs the session compaction capability to emit compaction_update
// frames).
func acpClientCapabilities(provider string) map[string]any {
	return acpCapabilitiesFor(acpDialectFor(provider))
}

func acpCapabilitiesFor(dialect acpDialect) map[string]any {
	caps := map[string]any{
		"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
		"terminal": false,
		"elicitation": map[string]any{
			"form": map[string]any{},
		},
	}
	return dialect.clientCapabilities(caps)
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
func ffiBroadcastUsageUpdated(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	modelVal := rec.Get("model")
	inputVal := rec.Get("input_tokens")
	outputVal := rec.Get("output_tokens")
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
