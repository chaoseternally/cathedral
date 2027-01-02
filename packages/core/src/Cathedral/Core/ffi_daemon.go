package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ============================================================================
// Providers: Fake, OpenCode Go (OpenAI-compat), OpenAI Codex (OAuth), agy ACP
// ============================================================================

type activeTurn struct {
	codex   codexTurn
	mcpLoop mcpLoopGuard
	id      string
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	// live is the latest merged streaming draft, published on every delta
	// ahead of the throttled DB checkpoint, so a reload/reconnect snapshot
	// has no gap behind the last broadcast delta. Guarded by liveMu; the
	// stored record is never mutated after publication.
	liveMu sync.Mutex
	live   *messageRecord
	// steered marks a cancellation the user caused by sending a new message
	// instead of pressing stop, so the persisted reply carries no marker.
	steered bool
	// toolsRunning counts Go-executed tools (ffiExecuteTool) currently in
	// flight on this turn. A native steer must not cancel the turn context
	// while a tool is running — the running tool finishes, then the loop
	// stops between steps instead of aborting it mid-flight.
	toolsRunning atomic.Int32
}

// steerRequest is one not-yet-launched steer payload: a user message that
// must become its own turn as soon as the steered turn finalizes. It rides
// the pending-steer slot on the daemon (pendingSteers, keyed by session)
// between the /steer request and the post-turn drain in Flick, which takes
// it and starts the new turn. References keep the turn-request wire shape
// (`kind`/`target`).
type steerRequest struct {
	next          *steerRequest
	Content       string   `json:"content"`
	AttachmentIDs []string `json:"attachment_ids"`
	Skills        []string `json:"skills"`
	References    []struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	} `json:"references"`
}

// Steer cancellation modes for queueSteer.
const (
	// steerNeverCancel stores the payload only; the running loop notices
	// between steps and stops softly. Used when a new steer must be put
	// back after a failed launch attempt.
	steerNeverCancel = 0
	// steerCancelAlways cancels the active turn immediately (ACP: the
	// provider-side work stops and the cancel drain preserves the final
	// tool/thinking frames).
	steerCancelAlways = 1
	// steerCancelIfIdle cancels immediately only while no Go-executed tool
	// is in flight on the turn, so a pure LLM generation is interrupted
	// (its partial text/thinking survive in the step result) without
	// aborting a running tool mid-flight. Native providers use this.
	steerCancelIfIdle = 2
)

type subagentContextKey struct{}

type subagentRuntime struct {
	parentSession string
	taskID        string
	overrides     map[string]string
	pluginScope   *pluginScopeRuntime
}

// queuedSubagent is one admitted-but-not-started run. The context is created
// at enqueue time so a queued cancellation can stop it before the goroutine
// exists.
type queuedSubagent struct {
	task   subagentTaskRecord
	ctx    context.Context
	cancel context.CancelFunc
}

func subagentRuntimeOf(ctx context.Context) *subagentRuntime {
	if ctx == nil {
		return nil
	}
	runtime, _ := ctx.Value(subagentContextKey{}).(*subagentRuntime)
	return runtime
}

type cathedralDaemon struct {
	shells       shellSessions
	codexAuth    codexAuth
	pluginAgents pluginAgentRegistry

	store *sqliteStore
	hub   *wsHub
	// attachmentCache caches decoded text attachment bodies and base64-encoded
	// image data (keyed by path + mtime + size) across model steps.
	attachmentCache attachmentCache
	// runtimeCache backs the Flick discovery caches (plugins, skills, prompts,
	// instructions) keyed by mtime/size/state fingerprints.
	runtimeCache runtimeStringCache
	cronSched    *cron.Cron
	cronMu       sync.Mutex
	cronEntries  map[string]cron.EntryID
	// Active cron runs by run id (see ffi_cron.go). The run id doubles as
	// the ephemeral "session" of a headless run, so workspace resolution
	// for its tool calls goes through this registry.
	cronRunMu       sync.Mutex
	activeCronRuns  map[string]*activeCronRun
	approvalMu      sync.Mutex
	approvals       map[string]*pendingApproval
	approvalGrants  map[string]approvalGrant
	elicitationMu   sync.Mutex
	elicitations    map[string]*pendingElicitation
	turnsMu         sync.Mutex
	activeTurns     map[string]*activeTurn
	activeTurnsByID map[string]*activeTurn
	// Side-chat (/btw) runs live apart from the session's main turn: a btw
	// never shares the activeTurn slot, so it cannot cancel, checkpoint or
	// settle the turn streaming beside it (and vice versa).
	btwMu        sync.Mutex
	btwTurns     map[string]*btwTurn
	btwTurnsByID map[string]*btwTurn
	// pendingSteers holds the first forced payload per
	// session (keyed by session, not by turn, so it survives the steered
	// turn's unregistration in endTurnByID until the post-turn drain in
	// Flick takes and launches it). Guarded by turnsMu.
	pendingSteers map[string]*steerRequest
	steerQueues   steerStore
	// turnDrainCallback is the Flick post-turn drain (steer/queue launch)
	// registered at startup; the detached-turn supervisor runs it after a
	// turn settles. Guarded by turnsMu; nil until registered.
	turnDrainCallback flickrt.Value
	acpMu             sync.Mutex
	acpSessions       map[string]*agyACPSession
	acpStartMu        sync.Mutex
	acpStartLocks     map[string]chan struct{}
	acpLifecycleMu    sync.Mutex
	acpLifecycle      *acpLifecycle
	acpAuthMu         sync.Mutex
	acpAuth           map[string]acpAuthCacheEntry
	mcpMu             sync.Mutex
	mcpServer         *acpMcpServer
	modelsMu          sync.Mutex
	modelsFetchMu     sync.Mutex
	cachedModels      []modelInfo
	cachedModErrs     map[string]string
	acpModelLimits    map[string]int
	modelsFetched     time.Time
	modelsGeneration  uint64
	// modelsLoaded is true once a catalog (persisted or freshly probed) is in
	// memory. Read paths must not probe an ACP agent just because the snapshot
	// is old; only a cache miss or an explicit refresh does.
	modelsLoaded        bool
	pluginProvidersMu   sync.RWMutex
	pluginProvidersJSON string
	pluginLLMProviders  map[string]pluginLLMProviderSpec
	pluginLLMOrder      []string
	pluginACPProviders  map[string]pluginACPProviderSpec
	// Background (precomputed) compaction cache and warm idle compaction loop.
	compactionMu         sync.Mutex
	preparedCompactions  map[string]*preparedCompaction
	preparingCompactions map[string]bool
	idleCompactStop      chan struct{}
	idleCompactOnce      sync.Once
	pluginACPOrder       []string
	staticDir            string
	workspaceDir         string
	fakeLLM              bool
	terminalsMu          sync.Mutex
	terminals            map[string]*ptyTerminal
	terminalsClosed      bool
	terminalWSMu         sync.Mutex
	terminalWS           map[flickrt.Value]*terminalSub
	subagentMu           sync.Mutex
	subagentCancels      map[string]context.CancelFunc
	subagentQueue        []queuedSubagent
	subagentActive       int
	subagentLimit        int
	notifyMu             sync.Mutex
	subagentWaits        map[string]int
	compactMu            sync.Mutex
	compacting           map[string]bool
	plugins              *pluginPool
	wasmMu               sync.Mutex
	wasmPlugins          *wasmPool
	watcher              *workspaceWatcher
	// Plugin background jobs and pending ui/ask requests, keyed by job/ask
	// id (see ffi_plugin_jobs.go). Maps are lazily created so test daemons
	// built by hand behave the same as ffiCreateDaemon ones.
	pluginJobsMu      sync.Mutex
	pluginJobs        map[string]*pluginJobRecord
	pluginJobsLoaded  bool
	pluginAsksMu      sync.Mutex
	pluginAsks        map[string]*pendingPluginAsk
	pluginGrantReqsMu sync.Mutex
	pluginGrantReqs   map[string]*pendingPluginGrantRequest
}

func (d *cathedralDaemon) cancelActiveTurn(sessionID string, steer bool) (*activeTurn, bool) {
	d.turnsMu.Lock()
	turn, ok := d.activeTurns[sessionID]
	if ok && turn != nil {
		turn.steered = steer
	}
	d.turnsMu.Unlock()
	if !ok || turn == nil {
		return nil, false
	}
	turn.cancel()
	d.hub.broadcast(map[string]any{
		"type":       "turn_cancelled",
		"session_id": sessionID,
		"message_id": turn.id,
	})
	return turn, true
}

// activeTurnContext returns the live turn's context for sessionID, or
// context.Background() when no turn is active for the session. Turn-scoped
// FFI helpers (approvals, tool execution) must use it instead of
// Background so cancelling or steering a turn promptly unblocks them.
func (d *cathedralDaemon) activeTurnContext(sessionID string) context.Context {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	if turn := d.activeTurns[sessionID]; turn != nil && turn.ctx != nil {
		return turn.ctx
	}
	return context.Background()
}

// ffiCallContext normalizes the context a `cancel context` foreign binding
// receives from flickrt: nil (direct Go test calls) becomes Background.
func ffiCallContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// mergeCallContexts returns a context cancelled when either parent is:
// the calling fiber's context (cancel context binding) and a daemon-owned
// context (live turn / btw run) may each be the one that fires first.
func mergeCallContexts(primary, other context.Context) (context.Context, context.CancelFunc) {
	primary = ffiCallContext(primary)
	other = ffiCallContext(other)
	if primary.Done() == nil {
		return other, func() {}
	}
	if other.Done() == nil {
		return primary, func() {}
	}
	merged, cancel := context.WithCancel(primary)
	go func() {
		select {
		case <-other.Done():
			cancel()
		case <-merged.Done():
		}
	}()
	return merged, cancel
}

// fiberTurnContext merges a call's fiber context with the live turn's
// context for the session, so either fiber interruption or a turn
// stop/steer cancellation unblocks the underlying operation.
func (d *cathedralDaemon) fiberTurnContext(ctx context.Context, sessionID string) (context.Context, context.CancelFunc) {
	if d == nil {
		return ffiCallContext(ctx), func() {}
	}
	return mergeCallContexts(ctx, d.activeTurnContext(sessionID))
}

// cancelAllActiveTurns cancels every live turn for graceful shutdown and
// waits up to timeout in total for their finish_turn flush to land, so the
// final checkpoint of each turn is persisted before the store closes.
func (d *cathedralDaemon) cancelAllActiveTurns(timeout time.Duration) {
	d.turnsMu.Lock()
	sessionIDs := make([]string, 0, len(d.activeTurns))
	for id := range d.activeTurns {
		sessionIDs = append(sessionIDs, id)
	}
	d.turnsMu.Unlock()
	var turns []*activeTurn
	for _, id := range sessionIDs {
		if turn, ok := d.cancelActiveTurn(id, false); ok && turn != nil {
			turns = append(turns, turn)
		}
	}
	if len(turns) == 0 || timeout <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for _, turn := range turns {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		select {
		case <-turn.done:
		case <-time.After(remaining):
			return
		}
	}
}

// ffiCancelAllTurns is the shutdown FFI: cancel all active turns and give
// them a short window (~2s) to flush their final checkpoint. An unknown
// handle is logged and treated as a no-op: shutdown must never crash here.
// The handle is deliberately NOT deleted — Flick still uses the daemon for
// the remaining teardown steps (close_acp, stop_terminals, ...).
func ffiCancelAllTurns(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		fmt.Fprintf(os.Stderr, "cathedral: cancel_all_turns with unknown daemon handle\n")
		return flickrt.Unit
	}
	d.cancelAllActiveTurns(2 * time.Second)
	return flickrt.Unit
}

func newID(prefix string) string {
	id, err := uuid.NewV7()
	if err != nil {
		return prefix + "_" + uuid.NewString()
	}
	return prefix + "_" + id.String()
}

// ============================================================================
// HTTP API Handlers
// ============================================================================

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// firstRawNonEmpty returns the first non-empty string verbatim (preserving
// leading/trailing spaces and newlines for streamed token deltas).
func firstRawNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ============================================================================
// v0.2: Built-in Tools, Policy Enforcement, Approval Gate & bwrap Sandbox
// ============================================================================

func (d *cathedralDaemon) resolveSafePath(rel string) (string, error) {
	return resolveSafePathIn(d.workspaceDir, rel)
}

// resolveSafePathIn resolves a relative or workspace-contained absolute path
// against an explicit root and rejects traversal or symlink escapes outside it.
func resolveSafePathIn(root, rel string) (string, error) {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("path escapes workspace")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errors.New("path escapes workspace")
	}
	var candidate string
	if filepath.IsAbs(trimmed) {
		candidate = filepath.Clean(trimmed)
	} else {
		candidate = filepath.Clean(filepath.Join(absRoot, trimmed))
	}
	relToRoot, err := filepath.Rel(absRoot, candidate)
	if err != nil || relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) || filepath.IsAbs(relToRoot) {
		return "", errors.New("path escapes workspace")
	}
	canonRoot, err := canonicalizePathWithAncestor(absRoot)
	if err != nil {
		return "", errors.New("path escapes workspace")
	}
	canonCandidate, err := canonicalizePathWithAncestor(candidate)
	if err != nil || !pathWithinRoot(canonCandidate, canonRoot) {
		return "", errors.New("path escapes workspace")
	}
	return candidate, nil
}

// claimApproval removes one waiting request only if it is still the same row.
// The caller then owns the outcome and can broadcast it exactly once.
func (d *cathedralDaemon) claimApproval(id string, ap *pendingApproval) bool {
	d.approvalMu.Lock()
	defer d.approvalMu.Unlock()
	if d.approvals[id] != ap {
		return false
	}
	delete(d.approvals, id)
	return true
}

// awaitApproval publishes one request and waits for the user's answer, a
// cancellation or the five-minute deadline. Resolution, timeout and cancel
// race on one lock, so a decision is never delivered twice and a late click
// cannot revive an expired request.
func (d *cathedralDaemon) awaitApproval(ctx context.Context, ap *pendingApproval) (bool, error) {
	d.approvalMu.Lock()
	d.approvals[ap.ID] = ap
	d.approvalMu.Unlock()
	defer func() {
		d.approvalMu.Lock()
		if d.approvals[ap.ID] == ap {
			delete(d.approvals, ap.ID)
		}
		d.approvalMu.Unlock()
	}()
	d.hub.broadcast(map[string]any{"type": "approval_requested", "approval": ap})
	timer := time.NewTimer(5 * time.Minute)
	defer timer.Stop()
	select {
	case allow := <-ap.ch:
		return allow, nil
	case <-ctx.Done():
		if d.claimApproval(ap.ID, ap) {
			d.hub.broadcast(map[string]any{"type": "approval_resolved", "id": ap.ID, "allow": false, "reason": "cancelled"})
			return false, ctx.Err()
		}
		return <-ap.ch, nil
	case <-timer.C:
		if d.claimApproval(ap.ID, ap) {
			d.hub.broadcast(map[string]any{"type": "approval_resolved", "id": ap.ID, "allow": false, "reason": "timeout"})
			return false, errors.New("approval timed out")
		}
		return <-ap.ch, nil
	}
}

func (d *cathedralDaemon) activePolicyProfile() policyProfile {
	pol := defaultPolicyProfile()
	if d.store == nil {
		return pol
	}
	settings, err := d.store.getSettings()
	if err != nil {
		return pol
	}
	raw := strings.TrimSpace(settings["policy_profile"])
	if raw == "" {
		return pol
	}
	var parsed struct {
		FsRead   string `json:"fs_read"`
		FsWrite  string `json:"fs_write"`
		Shell    string `json:"shell"`
		Net      string `json:"net"`
		Mcp      string `json:"mcp"`
		Subagent string `json:"subagent"`
		UseBwrap *bool  `json:"use_bwrap"`
		BwrapNet *bool  `json:"bwrap_net"`
	}
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		return pol
	}
	useBwrap := pol.UseBwrap
	if parsed.UseBwrap != nil {
		useBwrap = *parsed.UseBwrap
	}
	bwrapNet := pol.BwrapNet
	if parsed.BwrapNet != nil {
		bwrapNet = *parsed.BwrapNet
	}
	validLevel := func(v, fallback string) string {
		switch v {
		case "allow", "ask", "deny":
			return v
		default:
			return fallback
		}
	}
	return policyProfile{
		FsRead:   validLevel(parsed.FsRead, pol.FsRead),
		FsWrite:  validLevel(parsed.FsWrite, pol.FsWrite),
		Shell:    validLevel(parsed.Shell, pol.Shell),
		Net:      validLevel(parsed.Net, pol.Net),
		Mcp:      validLevel(parsed.Mcp, pol.Mcp),
		Subagent: validLevel(parsed.Subagent, pol.Subagent),
		UseBwrap: useBwrap,
		BwrapNet: bwrapNet,
	}
}

func (d *cathedralDaemon) enforcePolicy(ctx context.Context, sessionID, tool, effect, detail string) error {
	pol := d.activePolicyProfile()
	rule := "deny"
	switch effect {
	case "fs_read":
		rule = pol.FsRead
	case "fs_write":
		rule = pol.FsWrite
	case "shell":
		rule = pol.Shell
	case "net":
		rule = pol.Net
	case "mcp":
		rule = pol.Mcp
	case "subagent":
		rule = pol.Subagent
	}
	if runtime := subagentRuntimeOf(ctx); runtime != nil && runtime.pluginScope != nil {
		// Child subagent launched under a plugin scope inherits the narrowed
		// scope (never widens to daemon workspace). Role overrides may only
		// tighten further; subagent and ask are always denied.
		if effect == "subagent" {
			d.logScopedTool(*runtime.pluginScope, tool, effect, detail, "SUBAGENT_DEPTH_EXCEEDED", "denied")
			return errors.New("SUBAGENT_DEPTH_EXCEEDED: subagents cannot spawn or control other subagents")
		}
		if level, ok := runtime.overrides[effect]; ok && level == "deny" {
			d.logScopedTool(*runtime.pluginScope, tool, effect, detail, "denied by role override", "denied")
			return fmt.Errorf("denied by role policy (%s): %s", effect, detail)
		}
		narrowed := *runtime.pluginScope
		narrowed.ApprovalMode = "deny_ask"
		_, err := d.enforceScopedPolicy(ctx, narrowed, tool, effect, detail)
		return err
	}
	if runtime := subagentRuntimeOf(ctx); runtime != nil {
		if level, ok := runtime.overrides[effect]; ok {
			rule = level
		}
		if effect == "subagent" {
			rule = "deny"
		}
		if rule == "ask" {
			rule = "deny"
		}
	}
	runtime := cronRuntimeOf(ctx)
	if runtime == nil {
		runtime = d.cronRuntimeForSession(sessionID)
	}
	if runtime != nil {
		// Headless cron runs have no interactive approver: a decision must
		// never park on the approval channel. Role policy overrides apply
		// first (an explicit deny stays denied); then the cron's
		// permission mode decides what remains:
		// - read_only: fs_read allowed, every other effect denied.
		// - workspace_auto: any remaining ask becomes allow (tools already
		//   resolve inside the cron workspace).
		if level, ok := runtime.overrides[effect]; ok {
			rule = level
		}
		if runtime.permissionMode == "workspace_auto" {
			if rule == "ask" {
				rule = "allow"
			}
		} else if effect == "fs_read" {
			if rule != "deny" {
				rule = "allow"
			}
		} else {
			rule = "deny"
		}
	}
	if rule == "allow" {
		return nil
	}
	if rule != "ask" {
		d.store.logTool(sessionID, tool, effect, detail, "denied by policy", "denied")
		return fmt.Errorf("denied by policy (%s): %s", effect, detail)
	}

	ap := &pendingApproval{
		ID:        newID("apr"),
		SessionID: sessionID,
		Tool:      tool,
		Effect:    effect,
		Detail:    detail,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ch:        make(chan bool, 1),
	}
	allowed, err := d.awaitApproval(ctx, ap)
	if err != nil {
		return err
	}
	if !allowed {
		d.store.logTool(sessionID, tool, effect, detail, "rejected by user", "denied")
		return fmt.Errorf("rejected by user: %s", detail)
	}
	return nil
}

func toolEffectAndDetail(name string, args map[string]string) (string, string) {
	switch name {
	case "read":
		return "fs_read", args["path"]
	case "read_session":
		return "fs_read", args["session_id"]
	case "glob":
		return "fs_read", args["pattern"]
	case "grep":
		return "fs_read", args["query"]
	case "write", "edit":
		return "fs_write", args["path"]
	case "shell":
		return "shell", args["command"]
	case "web_fetch":
		return "net", args["url"]
	case "use_skill":
		return "fs_read", args["name"]
	case "subagent_spawn":
		return "subagent", args["role"]
	case "subagent_wait", "subagent_status":
		return "subagent", args["task_ids"]
	case "subagent_cancel":
		return "subagent", args["task_id"]
	default:
		return "", ""
	}
}

func (d *cathedralDaemon) executeTool(ctx context.Context, sessionID, name string, args map[string]string) (string, error) {
	return d.executeToolWithCallID(ctx, sessionID, "", name, args)
}

func (d *cathedralDaemon) executeToolWithCallID(ctx context.Context, sessionID, callID, name string, args map[string]string) (string, error) {
	effect, detail := toolEffectAndDetail(name, args)
	if effect == "" {
		return "", fmt.Errorf("unknown tool: %s", name)
	}
	if isCoreTool(name) && !d.coreToolsPluginEnabled() {
		return "", fmt.Errorf("unknown tool: %s (cathedral-core-tools is disabled)", name)
	}
	if isSubagentTool(name) && !d.subagentsPluginEnabled() {
		return "", fmt.Errorf("unknown tool: %s (cathedral-subagents is disabled)", name)
	}
	if subagentRuntimeOf(ctx) != nil && strings.HasPrefix(name, "subagent_") {
		out := "subagents cannot spawn or control other subagents"
		d.hub.broadcast(map[string]any{
			"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": "error", "output": out,
		})
		return out, errors.New(out)
	}

	if rt := subagentRuntimeOf(ctx); rt != nil && rt.pluginScope != nil {
		rawArgs := make(map[string]any, len(args))
		for k, v := range args {
			rawArgs[k] = v
		}
		narrowed := *rt.pluginScope
		narrowed.ApprovalMode = "deny_ask"
		out, sErr := d.executeScopedHostTool(ctx, narrowed, name, rawArgs)
		status := "ok"
		if sErr != nil {
			out = sErr.Error()
			status = "error"
		}
		if d.hub != nil {
			d.hub.broadcast(map[string]any{
				"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": status, "output": out,
			})
		}
		return out, sErr
	}

	if err := d.enforcePolicy(ctx, sessionID, name, effect, detail); err != nil {
		d.hub.broadcast(map[string]any{
			"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": "error", "output": err.Error(),
		})
		return err.Error(), err
	}

	return d.executeToolRaw(ctx, sessionID, callID, name, args, effect, detail)
}

func toolArgsJSON(args map[string]string) string {
	if len(args) == 0 {
		return "{}"
	}
	if b, err := json.Marshal(args); err == nil {
		return string(b)
	}
	return "{}"
}

func (d *cathedralDaemon) workspaceForSession(sessionID string) string {
	// A cron run's id is its ephemeral session: its tools (including the
	// MCP-routed ones, whose call context carries no cron runtime) resolve
	// against the cron's workspace while the run is registered.
	if ws := d.cronWorkspace(sessionID); ws != "" {
		return ws
	}
	if d.store != nil && strings.TrimSpace(sessionID) != "" {
		if sess, err := d.store.getSession(sessionID); err == nil && sess != nil {
			if ws := strings.TrimSpace(sess.Workspace); ws != "" {
				if st, sErr := os.Stat(ws); sErr == nil && st.IsDir() {
					return ws
				}
			}
		}
	}
	return d.workspaceDir
}

// ----------------------------------------------------------------------------
// shell: stream stdout/stderr live over the WS hub and enforce a per-command
// timeout so long builds cannot make a turn look hung forever.
// ----------------------------------------------------------------------------

const (
	defaultShellTimeoutSeconds = 300
	maxShellStreamBytes        = 8 * 1024 * 1024
	shellStreamFlushInterval   = 100 * time.Millisecond
	shellStreamFlushBytes      = 16 * 1024
)

// shellStreamWriter buffers combined stdout/stderr, broadcasts chunks as they
// arrive (throttled) and caps the retained output to avoid unbounded memory.
type shellStreamWriter struct {
	daemon    *cathedralDaemon
	sessionID string
	callID    string
	mu        sync.Mutex
	buf       bytes.Buffer
	pending   []byte
	last      time.Time
	dropped   bool
}

func (w *shellStreamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	remaining := maxShellStreamBytes - w.buf.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:remaining])
			w.dropped = true
		}
	} else if len(p) > 0 {
		w.dropped = true
	}
	w.pending = append(w.pending, p...)
	var chunk string
	if len(w.pending) >= shellStreamFlushBytes || time.Since(w.last) >= shellStreamFlushInterval {
		chunk = string(w.pending)
		w.pending = w.pending[:0]
		w.last = time.Now()
	}
	w.mu.Unlock()
	w.broadcast(chunk)
	return len(p), nil
}

// flush delivers any throttled tail so the UI sees the final output promptly.
func (w *shellStreamWriter) flush() {
	w.mu.Lock()
	var chunk string
	if len(w.pending) > 0 {
		chunk = string(w.pending)
		w.pending = w.pending[:0]
	}
	w.mu.Unlock()
	w.broadcast(chunk)
}

func (w *shellStreamWriter) broadcast(chunk string) {
	if chunk == "" || w.daemon == nil || w.daemon.hub == nil {
		return
	}
	w.daemon.hub.broadcast(map[string]any{
		"type": "tool_output", "session_id": w.sessionID, "call_id": w.callID, "tool": "shell", "chunk": chunk,
	})
}

func (w *shellStreamWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.buf.String()
	if w.dropped {
		s += fmt.Sprintf("\n[output truncated at %d bytes]", maxShellStreamBytes)
	}
	return s
}

func shellTimeoutSeconds(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultShellTimeoutSeconds
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return defaultShellTimeoutSeconds
	}
	if n < 0 {
		return defaultShellTimeoutSeconds
	}
	return n // 0 disables the timeout
}

// daemonShellBwrapArgs builds the runtime-only bwrap mount set for the daemon
// shell tool. Never bind the host root: only runtime directories, minimal /etc
// plumbing and the session workspace are mounted.
func daemonShellBwrapArgs(wsRoot string, pol policyProfile, cmdStr, sessionDir string) []string {
	bwrapArgs := []string{
		"--die-with-parent",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--dev", "/dev",
		"--proc", "/proc",
		"--bind", filepath.Join(sessionDir, "tmp"), "/tmp",
		"--bind", filepath.Join(sessionDir, "home"), shellSandboxHome,
	}
	if pol.Net != "allow" && !pol.BwrapNet {
		bwrapArgs = append(bwrapArgs, "--unshare-net")
	}
	for _, p := range []string{"/nix/store", "/usr", "/bin", "/sbin", "/lib", "/lib64"} {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			bwrapArgs = append(bwrapArgs, "--ro-bind", p, p)
		}
	}
	for _, p := range []string{
		"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/passwd",
		"/etc/group", "/etc/ssl", "/etc/ca-certificates", "/etc/ld.so.cache",
		"/etc/ld.so.conf", "/etc/ld.so.conf.d",
	} {
		if _, err := os.Stat(p); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", p, p)
		}
	}
	selectedCwd := "/tmp"
	if pol.FsWrite != "deny" {
		bwrapArgs = append(bwrapArgs, "--bind", wsRoot, wsRoot)
		selectedCwd = wsRoot
	} else if pol.FsRead != "deny" {
		bwrapArgs = append(bwrapArgs, "--ro-bind", wsRoot, wsRoot)
		selectedCwd = wsRoot
	}
	return append(bwrapArgs, "--chdir", selectedCwd, "--", "bash", "-c", cmdStr)
}

// daemonShellEnv scrubs ambient daemon secrets while keeping basic shell and
// locale plumbing available to the sandboxed command.
func daemonShellEnv(wsRoot string) []string {
	home := strings.TrimSpace(wsRoot)
	if home == "" {
		home = "/tmp"
	}
	return []string{
		"PATH=" + scopedShellPATH(),
		"HOME=" + home,
		"TMPDIR=/tmp",
		"LANG=C.UTF-8",
		"LC_ALL=C.UTF-8",
	}
}

func (d *cathedralDaemon) runShellTool(ctx context.Context, sessionID, callID, wsRoot string, args map[string]string) (string, error) {
	cmdStr := args["command"]
	if strings.TrimSpace(cmdStr) == "" {
		return "", errors.New("command is required")
	}
	timeout := shellTimeoutSeconds(args["timeout"])
	runCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		defer cancel()
	}

	pol := d.activePolicyProfile()
	var cmd *exec.Cmd
	home := wsRoot
	if pol.UseBwrap {
		bwrapBin, bErr := exec.LookPath("bwrap")
		if bErr != nil {
			return "", &scopedPathError{Code: "SANDBOX_UNAVAILABLE", Message: "bwrap is required for shell sandbox"}
		}
		resolved, err := filepath.EvalSymlinks(wsRoot)
		if err != nil {
			return "", err
		}
		if shellWorkspaceOverlaps(d.shells.root, resolved) || shellWorkspaceOverlaps(shellSandboxHome, resolved) {
			return "", errors.New("workspace overlaps private shell storage")
		}
		dir, release, err := d.shells.acquire(sessionID)
		if err != nil {
			return "", err
		}
		defer release()
		home = shellSandboxHome
		cmd = exec.CommandContext(runCtx, bwrapBin, daemonShellBwrapArgs(resolved, pol, cmdStr, dir)...)
	} else {
		cmd = exec.CommandContext(runCtx, "bash", "-c", cmdStr)
		cmd.Dir = wsRoot
	}
	cmd.Env = daemonShellEnv(home)

	stream := &shellStreamWriter{daemon: d, sessionID: sessionID, callID: callID}
	// Kill the whole process group on timeout/cancel; otherwise a background
	// grandchild (e.g. `sleep`) keeps the pipe open and Run blocks past the
	// deadline. WaitDelay bounds how long we wait for those pipes to drain.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if kErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); kErr != nil && kErr != syscall.ESRCH {
			return kErr
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = stream
	cmd.Stderr = stream
	cErr := cmd.Run()
	stream.flush()
	out := stream.String()

	if runCtx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("command timed out after %ds\n%s", timeout, out)
	}
	if cErr != nil {
		if pol.UseBwrap && pol.Net != "allow" && !pol.BwrapNet {
			out += sandboxNoNetHint(out, false)
		}
		return out, fmt.Errorf("%w\n%s", cErr, out)
	}
	return out, nil
}

// sandboxNoNetHint returns a concise diagnostic note when a sandboxed shell
// command fails with a classic DNS/network-unreachable error while
// --unshare-net is active.
func sandboxNoNetHint(out string, scoped bool) string {
	lower := strings.ToLower(out)
	matched := false
	for _, needle := range []string{
		"could not resolve host",
		"temporary failure in name resolution",
		"name or service not known",
		"network is unreachable",
		"network unreachable",
		"getaddrinfo",
		"enotfound",
		"eai_again",
		"enetunreach",
	} {
		if strings.Contains(lower, needle) {
			matched = true
			break
		}
	}
	if !matched {
		return ""
	}
	if scoped {
		return "\n[sandbox] Shell ran with --unshare-net (network disabled). Enable \"Network access in shell\" for this scope in Settings -> Plugins if network access is needed."
	}
	return "\n[sandbox] Shell ran with --unshare-net (network disabled). Enable \"Network access in bwrap shell\" in Settings -> Policy if network access is needed."
}

func (d *cathedralDaemon) executeToolRaw(ctx context.Context, sessionID, callID, name string, args map[string]string, effect, detail string) (string, error) {
	started := time.Now()
	argsJSON := toolArgsJSON(args)
	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type": "tool_started", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "arguments": argsJSON,
		})
	}

	wsRoot := d.workspaceForSession(sessionID)
	var out string
	var err error

	// The six builtin file/net tools execute in Go here so every caller of
	// the Go dispatcher (MCP for ACP agents, the legacy Go LLM loop) gets
	// the same semantics as the Flick BuiltinTools path; see
	// acp_mcp_builtins.go. Anything else unknown is an error, never an
	// empty-but-ok result.
	if isCoreTool(name) && !d.coreToolsPluginEnabled() {
		err = fmt.Errorf("unknown tool: %s (cathedral-core-tools is disabled)", name)
	} else if isSubagentTool(name) && !d.subagentsPluginEnabled() {
		err = fmt.Errorf("unknown tool: %s (cathedral-subagents is disabled)", name)
	} else if builtinOut, builtinErr, handled := d.runBuiltinToolGoForSession(ctx, sessionID, wsRoot, name, args); handled {
		out, err = builtinOut, builtinErr
	} else {
		switch name {
		case "shell":
			out, err = d.runShellTool(ctx, sessionID, callID, wsRoot, args)

		case "subagent_spawn":
			task, sErr := d.spawnSubagentFromTool(ctx, sessionID, args["role"], args["prompt"])
			if sErr != nil {
				err = sErr
			} else {
				payload, _ := json.Marshal(map[string]any{
					"task_id": task.ID,
					"status":  task.Status,
					"role":    task.RoleSnapshot.Name,
				})
				out = string(payload)
			}

		case "subagent_wait":
			out, err = d.waitSubagentTasks(ctx, sessionID, splitCSV(args["task_ids"]), 10*time.Minute)

		case "subagent_cancel":
			out, err = d.cancelSubagentByID(ctx, sessionID, args["task_id"])

		case "subagent_status":
			out, err = d.subagentStatus(sessionID, splitCSV(args["task_ids"]))

		default:
			err = fmt.Errorf("unknown tool: %s", name)
		}
	}

	status := "ok"
	if err != nil {
		status = "error"
		out = err.Error()
	}
	if d.store != nil {
		d.store.logTool(sessionID, name, effect, detail, out, status)
	}
	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": status, "output": out, "arguments": argsJSON, "duration_ms": time.Since(started).Milliseconds(),
		})
	}
	return out, err
}

// ============================================================================
// v0.2: Branching, Context Inspector & Compaction
// ============================================================================

// Only send branch metadata across the bridge. The selected indices retain
// the original records, including fields that aren't part of the forecast.
func (d *cathedralDaemon) activeBranchMessages(sessionID, headID string) []messageRecord {
	all, err := d.store.listMessages(sessionID)
	if err != nil || len(all) == 0 {
		return []messageRecord{}
	}
	type node struct {
		ID       string `json:"id"`
		ParentID string `json:"parent_id"`
		Status   string `json:"status"`
	}
	nodes := make([]node, len(all))
	for i, m := range all {
		nodes[i] = node{m.ID, m.ParentID, m.Status}
	}
	raw, _ := json.Marshal(nodes)
	selected := F_Cathedral_Core_CompactionLogic__branch(flickBridgeFiber(), headID, string(raw))
	var indices []int
	if json.Unmarshal([]byte(selected), &indices) != nil {
		return []messageRecord{}
	}
	chain := make([]messageRecord, len(indices))
	for i, index := range indices {
		chain[i] = all[index]
	}
	return chain
}

func (d *cathedralDaemon) contextLimit() int {
	raw, _, _ := d.store.getSetting("context_limit_tokens")
	return int(F_Cathedral_Core_CompactionLogic__limit_tokens(flickBridgeFiber(), raw, os.Getenv("CATHEDRAL_CONTEXT_LIMIT")))
}

func (d *cathedralDaemon) autoCompactRatio() float64 {
	raw, _, _ := d.store.getSetting("autocompact_ratio")
	return F_Cathedral_Core_CompactionLogic__ratio(flickBridgeFiber(), raw, os.Getenv("CATHEDRAL_AUTOCOMPACT_RATIO"))
}

func (d *cathedralDaemon) autoCompactEnabled() bool {
	raw, ok, _ := d.store.getSetting("autocompact_enabled")
	return F_Cathedral_Core_CompactionLogic__enabled(flickBridgeFiber(), raw, ok, os.Getenv("CATHEDRAL_AUTOCOMPACT_ENABLED"))
}

func (d *cathedralDaemon) compactKeepMessages() int {
	raw, _, _ := d.store.getSetting("compaction_keep_messages")
	return int(F_Cathedral_Core_CompactionLogic__keep(flickBridgeFiber(), raw, os.Getenv("CATHEDRAL_COMPACT_KEEP_MESSAGES")))
}

func envIntRange(key string, fallback, minVal, maxVal int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= minVal && n <= maxVal {
			return n
		}
	}
	return fallback
}

func (d *cathedralDaemon) compactReserveTokens() int {
	raw, _, _ := d.store.getSetting("compaction_reserve_tokens")
	return int(F_Cathedral_Core_CompactionLogic__reserve(flickBridgeFiber(), raw, os.Getenv("CATHEDRAL_COMPACTION_RESERVE")))
}

func (d *cathedralDaemon) latestCompactionForChain(sessionID string, chain []messageRecord) (compactionRecord, int) {
	records, err := d.store.listCompactions(sessionID)
	if err != nil || len(records) == 0 || len(chain) == 0 {
		return compactionRecord{}, 0
	}
	ids, covered := make([]string, len(chain)), make([]string, len(records))
	for i, m := range chain {
		ids[i] = m.ID
	}
	for i, r := range records {
		covered[i] = r.CoveredThroughID
	}
	branchJSON, _ := json.Marshal(ids)
	coveredJSON, _ := json.Marshal(covered)
	raw := F_Cathedral_Core_CompactionLogic__latest(flickBridgeFiber(), string(branchJSON), string(coveredJSON))
	var pick []int
	if json.Unmarshal([]byte(raw), &pick) != nil || len(pick) != 2 {
		return compactionRecord{}, 0
	}
	return records[pick[0]], pick[1]
}

func (d *cathedralDaemon) compactionView(sessionID string, chain []messageRecord) (compactionRecord, []messageRecord) {
	rec, count := d.latestCompactionForChain(sessionID, chain)
	return rec, chain[count:]
}

func systemPromptWithSummary(base, summary string) string {
	return F_Cathedral_Core_CompactionLogic__system_prompt(flickBridgeFiber(), base, summary)
}

// withCathedralBasePrompt delegates to Cathedral.Core.AgentContext.with_base
// via GoBridge.fl. Idempotent, so Flick-assembled prompts pass through unchanged.
func withCathedralBasePrompt(prompt string) string {
	return callWithBasePromptFlick(prompt)
}

// joinPromptLayers delegates to Cathedral.Core.AgentContext.join_layers +
// with_base via GoBridge.fl.
func joinPromptLayers(layers ...string) string {
	return callJoinPromptLayersFlick(layers)
}

// discoveredSkill is one skill as the Go paths see it: name, short
// description, SKILL.md location, and whether model invocation is disabled.
// The body is loaded only on demand (`use_skill`), never into a prompt.
type discoveredSkill struct {
	Name                   string
	Description            string
	Location               string
	DisableModelInvocation bool
}

func validSkillName(name string) bool {
	return callValidSkillNameFlick(name)
}

func parseSkillFrontmatter(fallback, content string) (string, string, bool) {
	return callParseSkillFrontmatterFlick(fallback, content)
}

// discoverSkills mirrors Cathedral.Core.Skills.discover over the same
// roots (global Cathedral harness, ~/.agents compatibility, then the
// project directory), first name wins.
func discoverSkills(workspace string) []discoveredSkill {
	roots, key := skillRootsAndKey(workspace)
	if cached, ok := skillsFromCache(key); ok {
		return cached
	}
	seen := map[string]bool{}
	out := []discoveredSkill{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || !validSkillName(entry.Name()) {
				continue
			}
			location := filepath.Join(root, entry.Name(), "SKILL.md")
			raw, err := os.ReadFile(location)
			if err != nil {
				continue
			}
			name, description, disableModelInvocation := parseSkillFrontmatter(entry.Name(), string(raw))
			if !validSkillName(name) || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, discoveredSkill{
				Name:                   name,
				Description:            description,
				Location:               location,
				DisableModelInvocation: disableModelInvocation,
			})
		}
	}
	storeSkillsCache(key, out)
	return cloneDiscoveredSkills(out)
}

// skillCatalogSection delegates to Cathedral.Core.AgentContext.skill_catalog_section
// via GoBridge.fl.
func skillCatalogSection(skills []discoveredSkill) string {
	return callSkillCatalogSectionFlick(skills)
}

// skillsPluginEnabled reports whether the `cathedral-skills` built-in
// plugin is effectively enabled (explicit plugin_states row wins, built-in
// default is enabled). The Go-side skill surfaces — the subagent prompt
// catalog, the ACP/MCP `use_skill` tool and the legacy built-in tool list —
// honor it so disabling the plugin removes skills there too; the native
// Flick loop gets the same answer from plugin discovery.
func (d *cathedralDaemon) skillsPluginEnabled() bool {
	if d == nil || d.store == nil {
		return true
	}
	enabled, err := d.store.builtinPluginEnabled("cathedral-skills")
	if err != nil {
		return true
	}
	return enabled
}

// coreToolsPluginEnabled reports whether the `cathedral-core-tools`
// built-in plugin is effectively enabled (explicit plugin_states row
// wins, built-in default is enabled). The Go-side surfaces — the legacy
// OpenAI tool list, the ACP/MCP builtin catalog and execution, and the
// Go tool dispatcher — honor it so disabling the plugin removes all
// seven tools there too; the native Flick loop gets the same answer
// from plugin discovery.
func (d *cathedralDaemon) coreToolsPluginEnabled() bool {
	if d == nil || d.store == nil {
		return true
	}
	enabled, err := d.store.builtinPluginEnabled("cathedral-core-tools")
	if err != nil {
		return true
	}
	return enabled
}

// subagentsPluginEnabled reports whether the `cathedral-subagents`
// built-in plugin is effectively enabled (explicit plugin_states row
// wins, built-in default is enabled). The Go-side surfaces — the legacy
// OpenAI tool list, the ACP/MCP catalog and execution, the Go tool
// dispatcher and the roles prompt listing (via ffiPluginSubagentsEnabled)
// — honor it so disabling the plugin removes the four `subagent_*` tools
// there too; the native Flick loop gets the same answer from plugin
// discovery. Session-delete cleanup of existing tasks does not consult
// it, so a disabled plugin never orphans task rows.
func (d *cathedralDaemon) subagentsPluginEnabled() bool {
	if d == nil || d.store == nil {
		return true
	}
	enabled, err := d.store.builtinPluginEnabled("cathedral-subagents")
	if err != nil {
		return true
	}
	return enabled
}

// terminalPluginEnabled reports whether the `cathedral-terminal` built-in
// plugin is effectively enabled (explicit plugin_states row wins, built-in
// default is enabled). The HTTP gate in Api/Plugins, the WebSocket PTY gate
// in HttpTransport and the Go PTY layer below all honor it so disabling the
// plugin refuses terminal creation and `/ws/terminals/<id>` upgrades alike.
func (d *cathedralDaemon) terminalPluginEnabled() bool {
	if d == nil || d.store == nil {
		return true
	}
	enabled, err := d.store.builtinPluginEnabled("cathedral-terminal")
	if err != nil {
		return true
	}
	return enabled
}

// mcpPluginEnabled reports whether the `cathedral-mcp` built-in plugin
// is effectively enabled (explicit plugin_states row wins, built-in
// default is enabled). The Go MCP surfaces — ACP session issuance of the
// loopback MCP endpoint and the MCP server's tools/list + tools/call —
// honor it so disabling the plugin bridges no MCP tools at all; the
// native Flick loop gets the same answer from plugin discovery (the
// `tools:wrap:0` port leaves the wrap chain when disabled).
func (d *cathedralDaemon) mcpPluginEnabled() bool {
	if d == nil || d.store == nil {
		return true
	}
	enabled, err := d.store.builtinPluginEnabled("cathedral-mcp")
	if err != nil {
		return true
	}
	return enabled
}

// coreToolNames is the tool set owned by the `cathedral-core-tools`
// built-in plugin.
var coreToolNames = map[string]bool{
	"read":         true,
	"read_session": true,
	"write":        true,
	"edit":         true,
	"glob":         true,
	"grep":         true,
	"shell":        true,
	"web_fetch":    true,
}

func isCoreTool(name string) bool { return coreToolNames[name] }

// subagentToolNames is the tool set owned by the `cathedral-subagents`
// built-in plugin.
var subagentToolNames = map[string]bool{
	"subagent_spawn":  true,
	"subagent_wait":   true,
	"subagent_cancel": true,
	"subagent_status": true,
}

func isSubagentTool(name string) bool { return subagentToolNames[name] }

// loadSkillContent returns the complete SKILL.md of one discovered skill
// for the `use_skill` tool, delegating discovery/resolution to the Flick
// `Cathedral.Core.Skills` rules over the explicit workspace root.
func loadSkillContent(workspace, name string) (string, error) {
	home := ""
	if h, err := os.UserHomeDir(); err == nil {
		home = h
	}
	return callLoadSkillContentDups(home, workspace, name)
}

func (d *cathedralDaemon) estimateRequestTokens(summary string, tail []messageRecord) int {
	settings, _ := d.store.getSettings()
	base := firstNonEmpty(settings["system_prompt"], settings["default_system_prompt"])
	return int(F_Cathedral_Core_CompactionLogic__forecast(flickBridgeFiber(), base, summary, int32(estimateHistoryTokens(tail)), int32(d.compactReserveTokens())))
}

func compactionMessagesJSON(messages []messageRecord) string {
	raw, _ := json.Marshal(messages)
	return string(raw)
}

func estimateHistoryTokens(history []messageRecord) int {
	return int(F_Cathedral_Core_CompactionLogic__history_tokens(flickBridgeFiber(), compactionMessagesJSON(history)))
}

func estimateTextTokens(text string) int {
	return int(F_Cathedral_Core_CompactionLogic__text_tokens(flickBridgeFiber(), text))
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

func truncateRunes(text string, limit int) string {
	return F_Cathedral_Core_CompactionLogic__truncate_runes(flickBridgeFiber(), text, int32(limit))
}

// summarizeWithProvider asks a real LLM for a compact summary (no tools).
func (d *cathedralDaemon) summarizeWithProvider(ctx context.Context, provider, model, prompt, custom string) (string, error) {
	return d.summarizeWithProviderForSession(ctx, "", provider, model, "", prompt, custom)
}

func (d *cathedralDaemon) summarizeWithProviderForSession(ctx context.Context, sessionID, provider, model, thinking, prompt, custom string) (string, error) {
	compactionInstructions := F_Cathedral_Core_CompactionLogic__prompt(flickBridgeFiber(), true, "", "")
	if strings.TrimSpace(custom) != "" {
		prompt = "Дополнительные инструкции пользователя:\n" + strings.TrimSpace(custom) + "\n\n" + prompt
	}
	sumCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	if isACPProvider(provider) {
		fullPrompt := compactionInstructions + "\n\n" + prompt
		history := []messageRecord{{ID: "summary", Author: "user", Content: fullPrompt}}
		res, err := d.streamACP(sumCtx, provider, "", "", model, "", "", history, nil, func(string) {}, func(string) {})
		if err != nil {
			return "", err
		}
		summary := strings.TrimSpace(res.Content)
		if summary == "" {
			return "", errors.New("summarizer returned empty summary")
		}
		return summary, nil
	}
	spec, err := d.resolveNativeProvider(provider)
	if err != nil {
		return "", err
	}
	msgs := []openAIChatMsg{
		{Role: "system", Content: compactionInstructions},
		{Role: "user", Content: prompt},
	}
	if spec.Transport == "rpc" {
		_, content, _, err := d.runPluginLLMCompleteStep(sumCtx, spec, model, thinking, compactionInstructions, msgs, nil, false, nil, nil, nil)
		if err != nil {
			return "", err
		}
		summary := strings.TrimSpace(content)
		if summary == "" {
			return "", errors.New("summarizer returned empty summary")
		}
		return summary, nil
	}

	routeID := firstNonEmpty(strings.TrimSpace(sessionID), newID("ses"))
	if spec.chatGPT || d.modelUsesResponsesAPI(sumCtx, provider, model) {
		_, reply, _, rErr := d.streamOpenAIResponsesStepWith(sumCtx, routeID, &spec, model, thinking, msgs, nil, false, nil, nil, nil, nil)
		if rErr != nil {
			return "", rErr
		}
		summary := strings.TrimSpace(reply)
		if summary == "" {
			return "", errors.New("summarizer returned empty summary")
		}
		return summary, nil
	}
	if provider == "opencode-go" {
		_, reply, _, sErr := d.streamOpenAICompatStepWith(sumCtx, routeID, &spec, model, thinking, msgs, nil, false, nil, nil, nil, nil)
		if sErr != nil {
			return "", sErr
		}
		summary := strings.TrimSpace(reply)
		if summary == "" {
			return "", errors.New("summarizer returned empty summary")
		}
		return summary, nil
	}
	payload := map[string]any{
		"model":  model,
		"stream": false,
		"messages": []map[string]any{
			{"role": "system", "content": compactionInstructions},
			{"role": "user", "content": prompt},
		},
	}
	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(sumCtx, http.MethodPost, strings.TrimRight(spec.BaseURL, "/")+"/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	spec.applyHeaders(req)
	req.Header.Set("User-Agent", "cathedral/0.2.0")
	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("summarizer HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("summarizer returned no choices")
	}
	summary := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if summary == "" {
		return "", errors.New("summarizer returned empty summary")
	}
	return summary, nil
}

// compactionTarget resolves the native provider/model/thinking tuple used to
// summarize history. When the user configured a dedicated compaction model in
// Settings, native sessions use it; ACP and fake sessions keep their own target.
func (d *cathedralDaemon) compactionTarget(fallbackProvider, fallbackModel string) (string, string, string) {
	if d == nil || d.store == nil || d.fakeLLM || fallbackProvider == "" || fallbackProvider == "fake" || isACPProvider(fallbackProvider) {
		return fallbackProvider, fallbackModel, ""
	}
	cp, _, _ := d.store.getSetting("compaction_provider")
	cm, _, _ := d.store.getSetting("compaction_model")
	ct, _, _ := d.store.getSetting("compaction_thinking")
	cp = strings.TrimSpace(cp)
	cm = strings.TrimSpace(cm)
	ct = strings.TrimSpace(ct)
	if cp != "" && cm != "" && !isACPProvider(cp) {
		return cp, cm, ct
	}
	return fallbackProvider, fallbackModel, ""
}

// compactSessionBranch folds the older part of the active branch into a
// persisted summary. It does not insert a message, move the head, or touch any
// message id: the feed and fork points stay exactly as they were.
func (d *cathedralDaemon) compactSessionBranch(ctx context.Context, sess *sessionRecord, provider, model string, auto bool, custom string) (compactionRecord, int, error) {
	if isACPProvider(provider) {
		return d.compactACPSession(ctx, sess, provider, model, auto, custom)
	}
	chain := d.activeBranchMessages(sess.ID, sess.ActiveHeadID)
	if len(chain) == 0 {
		return compactionRecord{}, 0, errors.New("nothing to compact")
	}
	previous, previousCount := d.latestCompactionForChain(sess.ID, chain)
	cutoff := int(F_Cathedral_Core_CompactionLogic__cutoff(flickBridgeFiber(), int32(len(chain)), int32(previousCount), int32(d.compactKeepMessages())))
	if cutoff == previousCount {
		return previous, previousCount, nil
	}
	chunk := compactionMessagesJSON(chain[previousCount:cutoff])
	baseSummary := strings.TrimSpace(previous.Summary)
	summaryText := ""
	// Fast path: if background compaction already precomputed a valid summary
	// for this exact cutoff, consume it instantaneously without an extra LLM call.
	if strings.TrimSpace(custom) == "" {
		if pre, ok := d.takePreparedCompaction(sess.ID, sess.ActiveHeadID, cutoff, chain[cutoff-1].ID); ok {
			summaryText = pre.summary
		}
	}
	if summaryText == "" && !d.fakeLLM && provider != "" && provider != "fake" {
		sumProvider, sumModel, sumThinking := d.compactionTarget(provider, model)
		prompt := F_Cathedral_Core_CompactionLogic__prompt(flickBridgeFiber(), false, baseSummary, chunk)
		out, err := d.summarizeWithProviderForSession(ctx, sess.ID, sumProvider, sumModel, sumThinking, prompt, custom)
		if err != nil {
			return previous, previousCount, fmt.Errorf("compaction summarizer failed: %w", err)
		}
		summaryText = strings.TrimSpace(out)
	}
	summaryText = F_Cathedral_Core_CompactionLogic__choose(flickBridgeFiber(), int32(previousCount), baseSummary, chunk, summaryText)
	if summaryText == "" {
		return previous, previousCount, errors.New("compaction did not reduce context; keeping the previous summary")
	}

	rec := compactionRecord{
		ID:               newID("cmp"),
		SessionID:        sess.ID,
		CoveredThroughID: chain[cutoff-1].ID,
		Summary:          summaryText,
		CreatedAt:        time.Now().UTC().Format(time.RFC3339),
	}
	if err := d.store.insertCompaction(rec); err != nil {
		return compactionRecord{}, 0, err
	}
	// The last measured request described the pre-compaction context; the next
	// turn will replace it with a fresh measurement.
	_ = d.store.clearSessionUsage(sess.ID)
	d.broadcastCompacted(sess.ID, cutoff, auto, summaryText, rec.CoveredThroughID)
	return rec, cutoff, nil
}

// Manual and idle compactions can finish outside a Flick turn. Use the same
// pending lifecycle drain as synthetic ACP completions, without the summary.
func (d *cathedralDaemon) broadcastCompacted(session string, count int, auto bool, summary, covered string) {
	payload, err := json.Marshal(map[string]any{"event": "session/compacted", "session_id": session, "auto": auto, "compacted_count": count, "covered_through_id": covered, "at_ms": time.Now().UnixMilli()})
	if err == nil && d.store != nil {
		_ = d.store.enqueuePendingHook(session, string(payload))
	}
	d.hub.broadcast(map[string]any{
		"type": "context_compacted", "session_id": session, "compacted_count": count, "auto": auto, "summary": summary, "covered_through_id": covered,
	})
}

// ============================================================================
// v0.2: SKILL.md Loader, MCP Client, Subagents, Crons & Settings
// ============================================================================

func (d *cathedralDaemon) loadAndStartCrons() {
	crons, _ := d.store.listCrons()
	for _, c := range crons {
		if c.Enabled && !c.Paused {
			d.scheduleCron(c)
		}
	}
	d.cronSched.Start()
	d.catchUpMissedCrons(time.Now().UTC())
}

func (d *cathedralDaemon) scheduleCron(c cronRecord) {
	d.cronMu.Lock()
	defer d.cronMu.Unlock()
	if oldID, ok := d.cronEntries[c.ID]; ok {
		if d.cronSched != nil {
			d.cronSched.Remove(oldID)
		}
		delete(d.cronEntries, c.ID)
	}
	if !c.Enabled || c.Paused {
		return
	}
	if strings.TrimSpace(c.Kind) == "once" {
		runAt, err := time.Parse(time.RFC3339, strings.TrimSpace(c.RunAt))
		if err != nil {
			return
		}
		delay := time.Until(runAt)
		if delay < 0 {
			return
		}
		snapshot := c
		time.AfterFunc(delay, func() {
			_, _ = d.startScheduledCronRun(snapshot)
		})
		return
	}
	if d.cronSched == nil {
		return
	}
	entryID, err := d.cronSched.AddFunc(c.Schedule, func() {
		_, _ = d.startScheduledCronRun(c)
	})
	if err == nil {
		d.cronEntries[c.ID] = entryID
	}
}

func splitCSV(raw string) []string {
	out := []string{}
	for _, part := range strings.Split(raw, ",") {
		if text := strings.TrimSpace(part); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func (d *cathedralDaemon) findRoleByIDOrName(key string) (*roleRecord, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("role is required for a subagent")
	}
	roles, err := d.store.listRoles()
	if err != nil {
		return nil, err
	}
	for i := range roles {
		if roles[i].ID == key {
			return &roles[i], nil
		}
	}
	for i := range roles {
		if strings.EqualFold(roles[i].Name, key) {
			return &roles[i], nil
		}
	}
	return nil, fmt.Errorf("role not found: %s", key)
}

func (d *cathedralDaemon) resolvedRoleThinking(ctx context.Context, role roleRecord) (string, error) {
	info, ok := d.findCatalogModel(ctx, role.Provider, role.Model)
	if !ok {
		return "", fmt.Errorf("model %s/%s is not available", role.Provider, role.Model)
	}
	mode := strings.TrimSpace(role.Thinking)
	if mode != "" {
		if !containsString(info.ThinkingModes, mode) {
			return "", fmt.Errorf("thinking mode %q is not supported by %s/%s", mode, role.Provider, role.Model)
		}
		return mode, nil
	}
	if info.DefaultThinking != "" && containsString(info.ThinkingModes, info.DefaultThinking) {
		return info.DefaultThinking, nil
	}
	if len(info.ThinkingModes) > 0 {
		return info.ThinkingModes[0], nil
	}
	return "", nil
}

func (d *cathedralDaemon) spawnSubagentFromTool(ctx context.Context, sessionID, roleKey, prompt string) (subagentTaskRecord, error) {
	return d.spawnSubagentFromToolWithScope(ctx, sessionID, roleKey, prompt, nil)
}

func (d *cathedralDaemon) spawnSubagentFromToolWithScope(ctx context.Context, sessionID, roleKey, prompt string, scopeRT *pluginScopeRuntime) (subagentTaskRecord, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return subagentTaskRecord{}, errors.New("subagent prompt is required")
	}
	role, err := d.findRoleByIDOrName(roleKey)
	if err != nil {
		return subagentTaskRecord{}, err
	}
	if err := d.validateSessionModel(ctx, role.Provider, role.Model); err != nil {
		return subagentTaskRecord{}, fmt.Errorf("role %q has an invalid model: %v", role.Name, err)
	}
	thinking, err := d.resolvedRoleThinking(ctx, *role)
	if err != nil {
		return subagentTaskRecord{}, err
	}
	snapshot := *role
	snapshot.Thinking = thinking
	if snapshot.PolicyOverrides == nil {
		snapshot.PolicyOverrides = []roleOverride{}
	}
	task := subagentTaskRecord{
		ID:           newID("sub"),
		SessionID:    sessionID,
		RoleSnapshot: snapshot,
		Prompt:       prompt,
		Status:       "running",
		ResultText:   "",
		ErrorText:    "",
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	launched, err := d.launchSubagentWithScope(task, scopeRT)
	if err != nil {
		return task, err
	}
	return launched, nil
}

func (d *cathedralDaemon) runSubagentTask(ctx context.Context, cancel context.CancelFunc, task subagentTaskRecord) {
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			if task.StartedAt == "" {
				task.StartedAt = task.CreatedAt
			}
			task.Status = "failed"
			task.ErrorText = fmt.Sprintf("subagent crashed: %v", recovered)
			task.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			task.NotificationPending = !task.Delivered
			d.completeSubagentTask(task)
		}
	}()
	settings, _ := d.store.getSettings()
	role := task.RoleSnapshot
	ws := d.workspaceForSession(task.SessionID)
	projSysPrompt := d.projectRootForSession(task.SessionID)
	if rt := subagentRuntimeOf(ctx); rt != nil && rt.pluginScope != nil {
		if scope, err := d.store.getPluginScope(rt.pluginScope.ScopeID); err == nil && scope != nil {
			ws = scope.PrivateRoot
		} else {
			ws = ""
		}
		projSysPrompt = ""
	}
	// Spec layer order: base prompt, the role's own prompt, the configured
	// global prompt, project context, then the skill catalog (names and
	// descriptions only; bodies load through `use_skill`). ACP providers
	// discover project instructions and skills natively, so both layers are
	// omitted for ACP roles.
	instructions := ""
	skillCatalog := ""
	if !isACPProvider(role.Provider) && ws != "" {
		instructions = d.projectInstructionsSection(ws)
		if d.skillsPluginEnabled() && (subagentRuntimeOf(ctx) == nil || subagentRuntimeOf(ctx).pluginScope == nil) {
			skillCatalog = skillCatalogSection(discoverSkills(ws))
		}
	}
	sysPrompt := joinPromptLayers(
		role.Prompt,
		d.configuredSystemPrompt(settings, projSysPrompt),
		instructions,
		skillCatalog,
	)
	_, reply, _, streamErr := d.streamProvider(
		ctx, task.ID, "", role.Provider, role.Model, role.Thinking, sysPrompt,
		[]messageRecord{{Author: "user", Content: task.Prompt}},
		nil, nil, nil,
	)
	now := time.Now().UTC().Format(time.RFC3339)
	status := "done"
	errorText := ""
	result := reply
	if streamErr != nil {
		if errors.Is(streamErr, context.Canceled) || ctx.Err() != nil {
			status = "cancelled"
			errorText = "cancelled by user"
		} else {
			status = "failed"
			errorText = streamErr.Error()
		}
	} else if strings.TrimSpace(result) == "" {
		result = "(сабагент завершился без текстового ответа)"
	}
	if task.StartedAt == "" {
		task.StartedAt = task.CreatedAt
	}
	task.Status = status
	task.ResultText = result
	task.ErrorText = errorText
	task.FinishedAt = now
	task.NotificationPending = !task.Delivered
	d.completeSubagentTask(task)
}

// completeSubagentTask releases the admission slot and broadcasts the final
// row exactly once, whether the provider returned, was cancelled, or panicked.
func (d *cathedralDaemon) completeSubagentTask(task subagentTaskRecord) {
	_ = d.store.updateSubagentTask(task)
	d.subagentMu.Lock()
	delete(d.subagentCancels, task.ID)
	if d.subagentActive > 0 {
		d.subagentActive--
	}
	d.subagentMu.Unlock()
	d.hub.broadcast(map[string]any{"type": "subagent_updated", "task": task})
	d.hub.broadcast(map[string]any{"type": "subagent_finished", "task": task})
	if strings.HasPrefix(task.SessionID, "scope:") && d.store != nil {
		scopeID := strings.TrimPrefix(task.SessionID, "scope:")
		if scope, err := d.store.getPluginScope(scopeID); err == nil && scope != nil && scope.OwnerPluginID != "" {
			payload, _ := json.Marshal(map[string]any{
				"scope_id":             scopeID,
				"task_id":              task.ID,
				"role":                 task.RoleSnapshot.Name,
				"status":               task.Status,
				"result_text":          truncateRunes(task.ResultText, 8000),
				"error_text":           task.ErrorText,
				"finished_at":          task.FinishedAt,
				"delivered":            task.Delivered,
				"notification_pending": task.NotificationPending,
			})
			d.emitPluginEvent(scope.OwnerPluginID, "", "subagent_finished", payload)
		}
	}
	d.startQueuedSubagents()
	d.maybeDeliverSubagentResults(task.SessionID)
}

func subagentTaskSummary(task subagentTaskRecord) string {
	var b strings.Builder
	b.WriteString("subagent " + task.ID + " [" + task.Status + "] role=" + task.RoleSnapshot.Name)
	if task.ResultText != "" {
		b.WriteString("\nresult: " + truncateRunes(task.ResultText, 8000))
	}
	if task.ErrorText != "" {
		b.WriteString("\nerror: " + task.ErrorText)
	}
	return b.String()
}

func (d *cathedralDaemon) waitSubagentTasks(ctx context.Context, sessionID string, ids []string, timeout time.Duration) (string, error) {
	d.notifyMu.Lock()
	d.subagentWaits[sessionID]++
	d.notifyMu.Unlock()
	defer func() {
		d.notifyMu.Lock()
		if d.subagentWaits[sessionID] > 0 {
			d.subagentWaits[sessionID]--
		}
		d.notifyMu.Unlock()
	}()
	deadline := time.Now().Add(timeout)
	for {
		tasks, err := d.store.listSubagentTasks(sessionID)
		if err != nil {
			return "", err
		}
		selected := []subagentTaskRecord{}
		wanted := map[string]bool{}
		for _, id := range ids {
			wanted[id] = true
		}
		for _, task := range tasks {
			if len(ids) > 0 {
				if wanted[task.ID] {
					selected = append(selected, task)
				}
				continue
			}
			if task.Status == "running" || task.Status == "queued" || task.NotificationPending {
				selected = append(selected, task)
			}
		}
		allDone := len(selected) > 0
		for _, task := range selected {
			if task.Status == "running" || task.Status == "queued" {
				allDone = false
				break
			}
		}
		if allDone {
			parts := []string{}
			for _, task := range selected {
				parts = append(parts, subagentTaskSummary(task))
				if task.Status != "running" && task.Status != "queued" {
					_ = d.store.markSubagentDelivered(task.ID)
				}
			}
			return strings.Join(parts, "\n\n"), nil
		}
		if len(selected) == 0 {
			return "no pending subagent tasks", nil
		}
		if time.Now().After(deadline) {
			return "", errors.New("timed out waiting for subagent tasks")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (d *cathedralDaemon) subagentStatus(sessionID string, ids []string) (string, error) {
	tasks, err := d.store.listSubagentTasks(sessionID)
	if err != nil {
		return "", err
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	parts := []string{}
	for _, task := range tasks {
		if len(ids) > 0 && !wanted[task.ID] {
			continue
		}
		parts = append(parts, subagentTaskSummary(task))
		if task.Status != "running" && task.Status != "queued" {
			_ = d.store.markSubagentDelivered(task.ID)
		}
	}
	if len(parts) == 0 {
		return "no subagent tasks", nil
	}
	return strings.Join(parts, "\n\n"), nil
}

func (d *cathedralDaemon) cancelSubagentByID(ctx context.Context, sessionID, taskID string) (string, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", errors.New("task_id is required")
	}
	task, err := d.store.getSubagentTask(taskID)
	if err != nil || task == nil || task.SessionID != sessionID {
		return "", fmt.Errorf("subagent task not found: %s", taskID)
	}
	message, err := d.requestSubagentCancel(taskID)
	if err != nil {
		return "", err
	}
	return message, nil
}

// maybeDeliverSubagentResults opens one combined turn with every pending
// result, but only when the chat has no active turn. A wait/status call already
// marks results delivered, so no duplicate turn is started for them.
func (d *cathedralDaemon) maybeDeliverSubagentResults(sessionID string) {
	if strings.HasPrefix(sessionID, "scope:") {
		// Scope-owned subagents are pushed to their plugin process via event/notify.
		return
	}
	d.notifyMu.Lock()
	defer d.notifyMu.Unlock()
	if d.subagentWaits[sessionID] > 0 {
		return
	}
	d.turnsMu.Lock()
	_, active := d.activeTurns[sessionID]
	d.turnsMu.Unlock()
	if active {
		return
	}
	tasks, err := d.store.listPendingSubagentTasks(sessionID)
	if err != nil || len(tasks) == 0 {
		return
	}
	turnCtx, cancel := context.WithCancel(context.Background())
	turn := &activeTurn{id: newID("msg"), cancel: cancel, done: make(chan struct{})}
	d.turnsMu.Lock()
	if _, active := d.activeTurns[sessionID]; active {
		d.turnsMu.Unlock()
		cancel()
		return
	}
	d.activeTurns[sessionID] = turn
	d.activeTurnsByID[turn.id] = turn
	d.turnsMu.Unlock()
	for _, task := range tasks {
		_ = d.store.markSubagentDelivered(task.ID)
		task.Delivered = true
		task.NotificationPending = false
	}
	go d.runSubagentNotificationTurn(turnCtx, turn, sessionID, tasks)
}

func (d *cathedralDaemon) runSubagentNotificationTurn(ctx context.Context, turn *activeTurn, sessionID string, tasks []subagentTaskRecord) {
	defer func() {
		turn.cancel()
		d.turnsMu.Lock()
		d.shells.finished(sessionID, time.Now())
		if d.activeTurns[sessionID] == turn {
			delete(d.activeTurns, sessionID)
		}
		if d.activeTurnsByID[turn.id] == turn {
			delete(d.activeTurnsByID, turn.id)
		}
		d.turnsMu.Unlock()
		close(turn.done)
	}()
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil {
		return
	}
	if err := d.validateSessionModel(ctx, sess.Provider, sess.Model); err != nil {
		_ = d.store.insertMessage(messageRecord{
			ID: newID("msg"), SessionID: sessionID, ParentID: sess.ActiveHeadID,
			Author: "error", Content: "Не удалось доставить результаты сабагентов: " + err.Error(),
			CreatedAt: time.Now().UTC().Format(time.RFC3339), Status: "error",
		})
		return
	}
	var content strings.Builder
	content.WriteString("Результаты сабагентов (забери их и продолжи работу):\n")
	for _, task := range tasks {
		content.WriteString("\n— " + subagentTaskSummary(task) + "\n")
	}
	settings, _ := d.store.getSettings()
	sysPrompt := d.configuredSystemPrompt(settings, d.projectRootForSession(sessionID))
	if !isACPProvider(sess.Provider) {
		sysPrompt += d.projectInstructionsSection(d.workspaceForSession(sessionID))
	}
	sysPrompt = withCathedralBasePrompt(sysPrompt)
	thinking := d.sessionThinking(ctx, sess, sess.Provider, sess.Model)
	parentID := sess.ActiveHeadID
	userMsg := messageRecord{
		ID: newID("msg"), SessionID: sessionID, ParentID: parentID,
		Author: "user", Content: content.String(), CreatedAt: time.Now().UTC().Format(time.RFC3339), Status: "done",
	}
	if userMsg, err = d.store.appendMessageAtHead(userMsg); err != nil {
		return
	}
	d.hub.broadcast(map[string]any{
		"type":       "message_created",
		"session_id": sessionID,
		"message":    userMsg,
	})
	// Live draft, checkpointed as the summary turn streams (inside streamACP
	// for ACP providers, throttled below for native ones) so a crash keeps
	// the partial delivery instead of losing it with the process.
	draft := messageRecord{
		ID: turn.id, SessionID: sessionID, ParentID: userMsg.ID, Author: "assistant",
		Model: sess.Model, CreatedAt: time.Now().UTC().Format(time.RFC3339), Status: "streaming",
	}
	_ = d.store.upsertMessage(draft)
	chain := d.activeBranchMessages(sessionID, userMsg.ID)
	compaction, history := d.compactionView(sessionID, chain)
	sysPrompt = systemPromptWithSummary(sysPrompt, compaction.Summary)
	var notifyThinking, notifyContent strings.Builder
	var lastNotifyCheckpoint time.Time
	notifyCheckpoint := func() {
		if isACPProvider(sess.Provider) {
			return
		}
		now := time.Now()
		if !lastNotifyCheckpoint.IsZero() && now.Sub(lastNotifyCheckpoint) < turnCheckpointInterval {
			return
		}
		lastNotifyCheckpoint = now
		d.checkpointStreaming(&draft, notifyThinking.String(), notifyContent.String(), stepPartRecords(notifyThinking.String(), notifyContent.String()), nil)
	}
	thinkingText, reply, _, streamErr := d.streamProvider(
		ctx, sessionID, turn.id, sess.Provider, sess.Model, thinking, sysPrompt, history,
		nil,
		func(delta string) {
			d.hub.broadcast(map[string]any{"type": "thinking_delta", "session_id": sessionID, "message_id": turn.id, "delta": delta})
			if delta != "" {
				notifyThinking.WriteString(delta)
				notifyCheckpoint()
			}
		},
		func(delta string) {
			d.hub.broadcast(map[string]any{"type": "token_delta", "session_id": sessionID, "message_id": turn.id, "delta": delta})
			if delta != "" {
				notifyContent.WriteString(delta)
				notifyCheckpoint()
			}
		},
	)
	author := "assistant"
	text := reply
	finalStatus := "done"
	cancelled := false
	if streamErr != nil {
		if errors.Is(streamErr, context.Canceled) || errors.Is(streamErr, context.DeadlineExceeded) || ctx.Err() != nil {
			// A cancelled delivery (stop button or graceful shutdown) keeps
			// the accumulated reply as a cancelled assistant message, like a
			// regular turn, instead of discarding it behind an error row.
			finalStatus = "cancelled"
			cancelled = true
			d.turnsMu.Lock()
			steered := turn.steered
			d.turnsMu.Unlock()
			if !steered {
				if strings.TrimSpace(text) == "" {
					text = "[остановлено пользователем]"
				} else {
					text = text + "\n\n[остановлено]"
				}
			}
		} else {
			author = "error"
			finalStatus = "error"
			text = "Ошибка доставки результатов сабагентов: " + streamErr.Error()
		}
	}
	assistant := messageRecord{
		ID: turn.id, SessionID: sessionID, ParentID: userMsg.ID, Author: author,
		Model: sess.Model, Content: text, CreatedAt: time.Now().UTC().Format(time.RFC3339), Status: finalStatus,
	}
	if saved, ok, saveErr := d.store.getMessage(turn.id); saveErr == nil && ok {
		// The final write must not wipe what streaming checkpoints already
		// persisted (ACP tool parts/logs, streamed thinking).
		assistant.Parts = saved.Parts
		assistant.ToolCalls = saved.ToolCalls
		assistant.Thinking = saved.Thinking
	}
	if thinkingText != "" {
		assistant.Thinking = thinkingText
	}
	_ = d.store.upsertMessage(assistant)
	if author == "assistant" {
		_, _ = d.store.advanceSessionHead(sessionID, userMsg.ID, assistant.ID)
	}
	d.hub.broadcast(map[string]any{"type": "turn_done", "session_id": sessionID, "cancelled": cancelled, "message": assistant})
}

func (d *cathedralDaemon) cancelSubagentsForSession(sessionID string) {
	tasks, _ := d.store.listSubagentTasks(sessionID)
	for _, task := range tasks {
		if task.Status != "running" && task.Status != "queued" {
			continue
		}
		d.subagentMu.Lock()
		if task.Status == "queued" {
			d.removeQueuedLocked(task.ID)
		}
		cancel := d.subagentCancels[task.ID]
		delete(d.subagentCancels, task.ID)
		d.subagentMu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

func (d *cathedralDaemon) spawnBackgroundJob(kind, title, prompt, roleID string) jobRecord {
	now := time.Now().UTC().Format(time.RFC3339)
	job := jobRecord{
		ID:        newID("job"),
		Kind:      kind,
		Title:     title,
		Status:    "running",
		CreatedAt: now,
		UpdatedAt: now,
	}
	_ = d.store.upsertJob(job)
	d.hub.broadcast(map[string]any{"type": "job_updated", "job": job})

	go func() {
		provider, model, thinking := "fake", "fake-default", ""
		settings, _ := d.store.getSettings()
		rolePrompt := ""
		if roleID != "" {
			if r, _ := d.store.getRole(roleID); r != nil {
				provider, model, thinking = r.Provider, r.Model, r.Thinking
				rolePrompt = r.Prompt
			}
		}
		sys := d.configuredSystemPrompt(settings, d.workspaceDir)
		if !isACPProvider(provider) {
			sys += d.projectInstructionsSection(d.workspaceDir)
		}
		if rolePrompt != "" {
			sys = joinPromptLayers(rolePrompt, sys)
		}
		sys = withCathedralBasePrompt(sys)
		_, out, _, err := d.streamProvider(context.Background(), job.ID, "", provider, model, thinking, sys, []messageRecord{{Author: "user", Content: prompt}}, nil, nil, nil)
		if err != nil {
			job.Status = "failed"
			job.Output = err.Error()
		} else {
			job.Status = "done"
			job.Output = out
		}
		job.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = d.store.upsertJob(job)
		d.hub.broadcast(map[string]any{"type": "job_updated", "job": job})
	}()
	return job
}

// ffiCreateDaemon is the FFI entry point: it builds the in-memory daemon
// around an open store. Flick owns the startup order; this only wires state.
func ffiCreateDaemon(_ *flickrt.Fiber, storeVal, staticVal, workspaceVal, fakeVal flickrt.Value) flickrt.Value {
	store, ok := lookupStore(storeVal)
	if !ok {
		// No Result channel on this binding (see `create_daemon` in Ffi.fl):
		// log and hand back an empty handle, which every Result-returning
		// entrypoint now rejects cleanly via lookupDaemon.
		fmt.Fprintf(os.Stderr, "cathedral: create_daemon with unknown store handle\n")
		return ""
	}
	_ = store.failRunningSubagents("daemon restarted")
	_ = store.failRunningCronRuns("daemon restarted")
	_ = store.recoverInterruptedTurns()

	workspace := flickrt.AsString(workspaceVal)
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		absWorkspace = workspace
	}
	d := &cathedralDaemon{
		store:                store,
		hub:                  newWSHub(),
		cronSched:            cron.New(),
		cronEntries:          map[string]cron.EntryID{},
		activeCronRuns:       map[string]*activeCronRun{},
		approvals:            map[string]*pendingApproval{},
		elicitations:         map[string]*pendingElicitation{},
		activeTurns:          map[string]*activeTurn{},
		activeTurnsByID:      map[string]*activeTurn{},
		btwTurns:             map[string]*btwTurn{},
		btwTurnsByID:         map[string]*btwTurn{},
		acpSessions:          map[string]*agyACPSession{},
		acpModelLimits:       store.loadModelContextLimits(),
		terminals:            map[string]*ptyTerminal{},
		terminalWS:           map[flickrt.Value]*terminalSub{},
		subagentCancels:      map[string]context.CancelFunc{},
		subagentLimit:        envIntRange("CATHEDRAL_SUBAGENT_LIMIT", 4, 1, 32),
		subagentWaits:        map[string]int{},
		staticDir:            flickrt.AsString(staticVal),
		workspaceDir:         absWorkspace,
		fakeLLM:              flickrt.AsBool(fakeVal),
		pluginJobs:           map[string]*pluginJobRecord{},
		pluginAsks:           map[string]*pendingPluginAsk{},
		pluginGrantReqs:      map[string]*pendingPluginGrantRequest{},
		preparedCompactions:  map[string]*preparedCompaction{},
		preparingCompactions: map[string]bool{},
		compacting:           map[string]bool{},
		idleCompactStop:      make(chan struct{}),
	}
	if err := d.loadLegacyQueue(); err != nil {
		fmt.Fprintf(os.Stderr, "cathedral: legacy queue remains on disk: %v\n", err)
	}
	d.plugins = newPluginPool(d)
	d.watcher = newWorkspaceWatcher(d)
	// A persisted catalog is served as-is (probe-free); only a machine that
	// never cached one pays for the first probe.
	d.installPersistedModelCatalog()
	d.startShellSessions(store.dbPath)
	d.startACPLifecycle()
	d.startIdleCompactionLoop()
	return putHandle(d)
}

// ffiIsFake is the FFI entry point for the health route: the fake provider
// switch, without exposing the whole daemon to Flick.
func ffiIsFake(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return false
	}
	return d.fakeLLM
}

// FFI handles: Flick carries opaque strings, Go owns the objects.
var handleRegistry sync.Map

func putHandle(value any) string {
	id := newID("h")
	handleRegistry.Store(id, value)
	return id
}

// lookupStore/lookupDaemon are the safe handle lookups: they return
// (_, false) for an unknown or wrong-kind handle instead of panicking.
// Every FFI entrypoint that can report a failure (Result-returning
// bindings, and the shutdown entrypoints above) must use these and turn a
// miss into an Err / logged no-op. takeStore/takeDaemon remain only for
// legacy infallible callers whose handle Flick itself produced via
// open_store/create_daemon in this process; a miss there is a programmer
// error (defect), not host input.
func lookupStore(value flickrt.Value) (*sqliteStore, bool) {
	raw, ok := handleRegistry.Load(flickrt.AsString(value))
	if !ok {
		return nil, false
	}
	store, ok := raw.(*sqliteStore)
	return store, ok
}

func lookupDaemon(value flickrt.Value) (*cathedralDaemon, bool) {
	raw, ok := handleRegistry.Load(flickrt.AsString(value))
	if !ok {
		return nil, false
	}
	daemon, ok := raw.(*cathedralDaemon)
	return daemon, ok
}

func takeStore(value flickrt.Value) *sqliteStore {
	store, ok := lookupStore(value)
	if !ok {
		panic("cathedral: unknown store handle")
	}
	return store
}

func takeDaemon(value flickrt.Value) *cathedralDaemon {
	daemon, ok := lookupDaemon(value)
	if !ok {
		panic("cathedral: unknown daemon handle")
	}
	return daemon
}

// ffiSessionContextData returns the raw context inputs; the forecast and
// budget arithmetic live in Cathedral.Core.Context.
func ffiSessionContextData(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	sess, err := d.store.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, errors.New("session not found")
	}
	all, err := d.store.listMessages(sessionID)
	if err != nil {
		return nil, err
	}
	compactions, err := d.store.listCompactions(sessionID)
	if err != nil {
		return nil, err
	}
	usage, _, err := d.store.getSessionUsage(sessionID)
	if err != nil {
		return nil, err
	}
	settings, _ := d.store.getSettings()
	systemPrompt := d.configuredSystemPrompt(settings, d.projectRootForSession(sessionID))
	if !isACPProvider(sess.Provider) {
		systemPrompt += d.projectInstructionsSection(d.workspaceForSession(sessionID))
	}
	// The inspector's raw prompt leads with the immutable base layer, like
	// every prompt the daemon actually sends (catalog and dynamic blocks
	// are layered on in Flick's SessionContext forecast).
	systemPrompt = withCathedralBasePrompt(systemPrompt)

	messages := make([]flickrt.Value, 0, len(all))
	for _, message := range all {
		if normalizeMessageStatus(message.Status) == "streaming" {
			continue
		}
		calls := make([]flickrt.Value, 0, len(message.ToolCalls))
		for _, call := range message.ToolCalls {
			calls = append(calls, flatRecord(
				[]string{"arguments", "output"},
				[]flickrt.Value{call.Arguments, call.Output},
			))
		}
		attachments := make([]flickrt.Value, 0, len(message.Attachments))
		for _, item := range message.Attachments {
			attachments = append(attachments, flatRecord(
				[]string{"mime", "width", "height", "size", "attachment_kind"},
				[]flickrt.Value{item.Mime, int32(item.Width), int32(item.Height), int32(item.Size), item.Kind},
			))
		}
		messages = append(messages, flatRecord(
			[]string{"message_id", "parent_id", "author", "content", "model", "tool_calls", "attachments", "context"},
			[]flickrt.Value{message.ID, message.ParentID, message.Author, message.Content, message.Model, calls, attachments, messageContextValue(message.Context)},
		))
	}
	compactRecords := make([]flickrt.Value, 0, len(compactions))
	for _, record := range compactions {
		compactRecords = append(compactRecords, flatRecord(
			[]string{"covered_through_id", "summary"},
			[]flickrt.Value{record.CoveredThroughID, record.Summary},
		))
	}
	usageRecord := flatRecord(
		[]string{"input_tokens", "output_tokens", "cache_read_tokens", "measured_at"},
		[]flickrt.Value{int32(usage.InputTokens), int32(usage.OutputTokens), int32(usage.CacheReadTokens), usage.MeasuredAt},
	)
	data := flatRecord(
		[]string{"session_id", "active_head_id", "provider", "model", "system_prompt", "messages", "compactions", "usage"},
		[]flickrt.Value{sess.ID, sess.ActiveHeadID, sess.Provider, sess.Model, systemPrompt, messages, compactRecords, usageRecord},
	)
	return data, nil
}

// ffiStartCompaction validates the session, starts the compaction goroutine and
// returns immediately; the HTTP response is 202 and progress streams over WS.
func ffiStartCompaction(ctx context.Context, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	customVal := rec.Get("custom_instructions")
	custom := flickrt.AsString(customVal)
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	// The compaction goroutine below is detached and outlives this call
	// (the fiber context is cancelled when the call returns), so it keeps
	// its own timeout context; the fiber context only gates the launch.
	if err := ffiCallContext(ctx).Err(); err != nil {
		return nil, err
	}
	sess, err := d.store.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, errors.New("session not found")
	}
	provider := firstNonEmpty(strings.TrimSpace(flickrt.AsString(providerVal)), sess.Provider)
	model := firstNonEmpty(strings.TrimSpace(flickrt.AsString(modelVal)), sess.Model)

	d.compactMu.Lock()
	if d.compacting == nil {
		d.compacting = map[string]bool{}
	}
	if d.compacting[sessionID] {
		d.compactMu.Unlock()
		return nil, errors.New("compaction already running")
	}
	d.compacting[sessionID] = true
	d.compactMu.Unlock()

	d.hub.broadcast(map[string]any{"type": "context_compact_started", "session_id": sessionID})
	go func() {
		defer func() {
			d.compactMu.Lock()
			delete(d.compacting, sessionID)
			d.compactMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, _, err := d.compactSessionBranch(ctx, sess, provider, model, false, custom); err != nil {
			d.hub.broadcast(map[string]any{
				"type":       "context_compact_failed",
				"session_id": sessionID,
				"error":      err.Error(),
			})
		}
	}()
	return flickrt.Unit, nil
}

// ---------------------------------------------------------------------------
// Background (precomputed) compaction & warm idle compaction
//
// Scheduling policy lives in CompactionLogic and SmartCompaction.
// - Background compaction prepares a summary once the branch crosses 65% of
//   the auto-compact threshold, so the next compaction applies in 0 ms.
// - Idle compaction compacts warm idle sessions shortly before their prompt
//   cache TTL expires so compaction pays cached input rates.
// ---------------------------------------------------------------------------

type preparedCompaction struct {
	headID           string
	cutoff           int
	coveredThroughID string
	summary          string
	createdAt        time.Time
}

func (d *cathedralDaemon) takePreparedCompaction(sessionID, headID string, cutoff int, coveredThroughID string) (*preparedCompaction, bool) {
	if d == nil {
		return nil, false
	}
	d.compactionMu.Lock()
	defer d.compactionMu.Unlock()
	pre := d.preparedCompactions[sessionID]
	if pre == nil {
		return nil, false
	}
	if pre.coveredThroughID == coveredThroughID && pre.cutoff == cutoff && strings.TrimSpace(pre.summary) != "" {
		delete(d.preparedCompactions, sessionID)
		return pre, true
	}
	if pre.headID != headID {
		delete(d.preparedCompactions, sessionID)
	}
	return nil, false
}

func (d *cathedralDaemon) maybePrepareBackgroundCompaction(sessionID string) {
	if d == nil || d.fakeLLM || d.store == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if !F_Cathedral_Core_CompactionLogic__prepare_enabled(flickBridgeFiber(), os.Getenv("CATHEDRAL_BACKGROUND_COMPACTION"), d.autoCompactEnabled()) {
		return
	}
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil || !F_Cathedral_Core_CompactionLogic__eligible(flickBridgeFiber(), sess.Provider) {
		return
	}
	chain := d.activeBranchMessages(sess.ID, sess.ActiveHeadID)
	keep := d.compactKeepMessages()
	previous, previousCount := d.latestCompactionForChain(sess.ID, chain)
	if !F_Cathedral_Core_CompactionLogic__enough(flickBridgeFiber(), int32(len(chain)-previousCount), int32(keep)) {
		return
	}
	used := d.estimateRequestTokens(previous.Summary, chain[previousCount:])
	if !F_Cathedral_Core_CompactionLogic__background(flickBridgeFiber(), int32(used), int32(d.contextLimit()), d.autoCompactRatio()) {
		return
	}
	cutoff := len(chain) - keep
	coveredID := chain[cutoff-1].ID

	d.compactionMu.Lock()
	if pre := d.preparedCompactions[sessionID]; pre != nil && pre.coveredThroughID == coveredID && pre.cutoff == cutoff {
		d.compactionMu.Unlock()
		return
	}
	if d.preparingCompactions[sessionID] {
		d.compactionMu.Unlock()
		return
	}
	if d.preparingCompactions == nil {
		d.preparingCompactions = map[string]bool{}
	}
	d.preparingCompactions[sessionID] = true
	d.compactionMu.Unlock()

	chunk := append([]messageRecord(nil), chain[previousCount:cutoff]...)
	baseSummary := strings.TrimSpace(previous.Summary)
	headID := sess.ActiveHeadID
	provider := sess.Provider
	model := sess.Model

	go func() {
		defer func() {
			d.compactionMu.Lock()
			delete(d.preparingCompactions, sessionID)
			d.compactionMu.Unlock()
		}()
		// Wait briefly so rapid back-to-back turns do not waste a background
		// compaction call or race with an active turn on the same session.
		settle := time.NewTimer(3 * time.Second)
		select {
		case <-d.idleCompactStop:
			settle.Stop()
			return
		case <-settle.C:
		}
		d.turnsMu.Lock()
		busy := d.activeTurns[sessionID] != nil
		d.turnsMu.Unlock()
		if busy {
			return
		}
		if cur, err := d.store.getSession(sessionID); err != nil || cur == nil || cur.ActiveHeadID != headID {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		sumProvider, sumModel, sumThinking := d.compactionTarget(provider, model)
		prompt := F_Cathedral_Core_CompactionLogic__prompt(flickBridgeFiber(), false, baseSummary, compactionMessagesJSON(chunk))
		out, err := d.summarizeWithProviderForSession(ctx, sessionID, sumProvider, sumModel, sumThinking, prompt, "")
		summary := strings.TrimSpace(out)
		if err != nil || !F_Cathedral_Core_CompactionLogic__accept(flickBridgeFiber(), int32(previousCount), baseSummary, int32(estimateHistoryTokens(chunk)), summary) {
			return
		}
		d.compactionMu.Lock()
		if d.preparedCompactions == nil {
			d.preparedCompactions = map[string]*preparedCompaction{}
		}
		d.preparedCompactions[sessionID] = &preparedCompaction{
			headID:           headID,
			cutoff:           cutoff,
			coveredThroughID: coveredID,
			summary:          summary,
			createdAt:        time.Now(),
		}
		d.compactionMu.Unlock()
	}()
}

func (d *cathedralDaemon) startIdleCompactionLoop() {
	if d == nil || d.fakeLLM || strings.TrimSpace(os.Getenv("CATHEDRAL_IDLE_COMPACTION")) == "0" {
		return
	}
	stop := d.idleCompactStop
	if stop == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				d.runIdleCompactionSweep()
			}
		}
	}()
}

func (d *cathedralDaemon) stopIdleCompactionLoop() {
	if d == nil || d.idleCompactStop == nil {
		return
	}
	d.idleCompactOnce.Do(func() {
		close(d.idleCompactStop)
	})
}

func (d *cathedralDaemon) runIdleCompactionSweep() {
	if d == nil || d.store == nil || d.store.db == nil || !d.autoCompactEnabled() {
		return
	}
	ttlSec := F_Cathedral_Core_CompactionLogic__idle_seconds(flickBridgeFiber(), os.Getenv("CATHEDRAL_IDLE_COMPACT_TTL_SEC"))
	minTokens := F_Cathedral_Core_CompactionLogic__idle_minimum(flickBridgeFiber(), os.Getenv("CATHEDRAL_IDLE_COMPACT_MIN_TOKENS"))

	rows, err := d.store.reader().Query(
		"SELECT session_id, measured_at FROM session_usage WHERE input_tokens >= ? AND measured_at != ''",
		minTokens,
	)
	if err != nil {
		return
	}
	type candidate struct {
		sessionID  string
		measuredAt string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.sessionID, &c.measuredAt); err == nil {
			candidates = append(candidates, c)
		}
	}
	rows.Close()

	now := time.Now().UTC()
	keep := d.compactKeepMessages()
	for _, c := range candidates {
		ts, err := time.Parse(time.RFC3339, c.measuredAt)
		if err != nil {
			continue
		}
		elapsed := now.Sub(ts)
		if !F_Cathedral_Core_CompactionLogic__idle(flickBridgeFiber(), float64(elapsed), ttlSec) {
			continue
		}
		d.turnsMu.Lock()
		streaming := d.activeTurns[c.sessionID] != nil
		d.turnsMu.Unlock()
		if streaming {
			continue
		}
		sess, err := d.store.getSession(c.sessionID)
		if err != nil || sess == nil || !F_Cathedral_Core_CompactionLogic__eligible(flickBridgeFiber(), sess.Provider) {
			continue
		}
		chain := d.activeBranchMessages(sess.ID, sess.ActiveHeadID)
		_, previousCount := d.latestCompactionForChain(sess.ID, chain)
		if !F_Cathedral_Core_CompactionLogic__enough(flickBridgeFiber(), int32(len(chain)-previousCount), int32(keep)) {
			continue
		}
		d.compactMu.Lock()
		if d.compacting == nil {
			d.compacting = map[string]bool{}
		}
		if d.compacting[sess.ID] {
			d.compactMu.Unlock()
			continue
		}
		d.compacting[sess.ID] = true
		d.compactMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		_, _, _ = d.compactSessionBranch(ctx, sess, sess.Provider, sess.Model, true, "")
		cancel()

		d.compactMu.Lock()
		delete(d.compacting, sess.ID)
		d.compactMu.Unlock()
	}
}
