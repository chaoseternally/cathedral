package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newBoundedBuffer(maxBytes int) *boundedBuffer {
	return &boundedBuffer{max: maxBytes}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf.Reset()
		b.buf.Write(p[len(p)-b.max:])
		return len(p), nil
	}
	if overflow := b.buf.Len() + len(p) - b.max; overflow > 0 {
		b.buf.Next(overflow)
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

func (b *boundedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type agyRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *agyRPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Data != nil {
		if b, err := json.Marshal(e.Data); err == nil && len(b) > 0 && string(b) != "null" {
			return fmt.Sprintf("ACP RPC error %d: %s (%s)", e.Code, e.Message, string(b))
		}
	}
	return fmt.Sprintf("ACP RPC error %d: %s", e.Code, e.Message)
}

type agyRPCMessage struct {
	ID     any            `json:"id,omitempty"`
	Method string         `json:"method,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	Result map[string]any `json:"result,omitempty"`
	Error  *agyRPCError   `json:"error,omitempty"`
}

func rpcIDMatches(id any, want int) bool {
	switch v := id.(type) {
	case float64:
		return int(v) == want
	case int:
		return v == want
	case int64:
		return int(v) == want
	case json.Number:
		n, err := v.Int64()
		return err == nil && int(n) == want
	default:
		return false
	}
}

// acpAgentReplyForRequest decides the reply to an agent-to-client request
// Cathedral does not serve. Elicitation gets a protocol-correct cancel
// result (decline silently) instead of a JSON-RPC error; everything else
// (fs/*, terminal/*, ...) keeps -32601 because those capabilities are
// advertised as false.
func acpAgentReplyForRequest(method string) (result map[string]any, isError bool, code int) {
	if method == "elicitation/create" {
		return map[string]any{"action": "cancel"}, false, 0
	}
	return nil, true, -32601
}

// replyUnsupportedAgentRequest answers an agent-to-client request that no
// handler claimed, identically at every dispatch site.
func (s *agyACPSession) replyUnsupportedAgentRequest(msg agyRPCMessage) {
	result, isError, code := acpAgentReplyForRequest(msg.Method)
	reply := map[string]any{
		"jsonrpc": "2.0",
		"id":      msg.ID,
	}
	if isError {
		reply["error"] = map[string]any{"code": code, "message": "method not supported: " + msg.Method}
	} else {
		reply["result"] = result
	}
	_ = s.writeRPC(reply)
}

type agyACPSession struct {
	mu              sync.Mutex
	provider        string
	workspaceDir    string
	cmd             *exec.Cmd
	stdin           io.WriteCloser
	stderr          *boundedBuffer
	msgCh           chan agyRPCMessage
	doneCh          chan struct{}
	closed          bool
	nextID          int
	acpSessionID    string
	currentModel    string
	modelConfigID   string
	currentThought  string
	thoughtConfigID string
	canLoad         bool
	canList         bool
	canDelete       bool
	canResume       bool
	canClose        bool
	mcpHTTP         bool
	mcpSSE          bool
	mcpRevoke       func()
	authMethods     []string
	protocolVersion int
	loaded          bool
	prompted        bool
	supportsImages  *bool
	lastUsageSize   int
	// lastActive is the Unix-nano time of the last turn start/end, read by the
	// idle reaper. It is atomic so the reaper never waits on s.mu.
	lastActive atomic.Int64
	// availableCommands mirrors the agent's latest
	// available_commands_update (or session/new|load setup), for the UI's
	// slash-command palette. lastSentCommands dedupes broadcasts.
	metaMu            sync.Mutex
	modes             []acpModeInfo
	currentModeID     string
	configOptions     []acpConfigOption
	lastPlan          []acpPlanEntry
	availableCommands []acpAvailableCommand
	lastSentCommands  string
	// compacted is set after the ACP agent compacts its own context (via
	// /compact or an autonomous compaction_update) so the next turn re-sends
	// Cathedral's system instructions without discarding the ACP session.
	compacted bool
	dialect   acpDialect
	// setupRaw is the verbatim session/new|load result, retained so a
	// catalog probe can parse models without a second handshake.
	setupRaw json.RawMessage

	// Dispatcher state (see ensureDispatch): one permanent loop owns msgCh
	// for the session's whole life, routing responses to waiters and
	// session/update frames to the effective handler (wait override, then
	// the active turn's base handler, then the idle/synthetic handler).
	// This replaces the old per-turn consumers plus drainIdle, which
	// silently discarded frames that arrived between turns.
	dispMu      sync.Mutex
	dispStarted bool
	dispDone    chan struct{}
	respWaiters map[int]chan agyRPCMessage
	pendingResp map[int]agyRPCMessage
	overrideSet bool
	overrideUpd func(map[string]any)
	overrideReq func(agyRPCMessage)
	baseUpd     func(map[string]any)
	baseReq     func(agyRPCMessage)
	idleUpd     func(map[string]any)
	idleReq     func(agyRPCMessage)
	closingFlag bool

	// Idle/synthetic-turn state, owned by the daemon's idle handler (see
	// acp_stream.go). idleMu serializes synthetic creation, frame
	// processing while idle, quarantine transitions and finalization.
	idleMu           sync.Mutex
	synthetic        *acpSyntheticTurn
	quarantine       bool
	idleUnknownSeen  map[string]bool
	idleLogSeen      map[string]bool
	syntheticQuiet   time.Duration
	syntheticMaxTurn time.Duration
}

// acpAvailableCommand is one slash command an ACP agent advertised via
// available_commands_update.
type acpAvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputHint   string `json:"input_hint,omitempty"`
}

func (s *agyACPSession) markCompacted() {
	if s == nil {
		return
	}
	s.metaMu.Lock()
	s.compacted = true
	s.metaMu.Unlock()
}

func (s *agyACPSession) consumeCompacted() bool {
	if s == nil {
		return false
	}
	s.metaMu.Lock()
	was := s.compacted
	s.compacted = false
	s.metaMu.Unlock()
	return was
}

// advertisedCompactCommand reports whether the agent has advertised its
// slash-command list (`known`) and whether `compact` is included (`supported`).
func (s *agyACPSession) advertisedCompactCommand() (known bool, supported bool) {
	if s == nil {
		return false, false
	}
	s.metaMu.Lock()
	cmds := append([]acpAvailableCommand(nil), s.availableCommands...)
	s.metaMu.Unlock()
	if len(cmds) == 0 {
		return false, false
	}
	for _, cmd := range cmds {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/"), "compact") {
			return true, true
		}
	}
	return true, false
}

// parseACPAvailableCommands reads the wire shapes agents send: v2 carries
// input:{hint}, a bare input string, or the legacy top-level hint. Names are
// trimmed, de-duplicated (first wins), and empty names dropped.
func parseACPAvailableCommands(raw any) []acpAvailableCommand {
	out := []acpAvailableCommand{}
	seen := map[string]bool{}
	add := func(cmd acpAvailableCommand) {
		cmd.Name = strings.TrimSpace(cmd.Name)
		if cmd.Name == "" || seen[cmd.Name] {
			return
		}
		seen[cmd.Name] = true
		cmd.Description = strings.TrimSpace(cmd.Description)
		cmd.InputHint = strings.TrimSpace(cmd.InputHint)
		out = append(out, cmd)
	}
	var items []any
	switch v := raw.(type) {
	case nil:
		return out
	case []acpAvailableCommand:
		for _, cmd := range v {
			add(cmd)
		}
		return out
	case []any:
		items = v
	case []map[string]any:
		for _, m := range v {
			items = append(items, m)
		}
	case json.RawMessage:
		if len(v) == 0 {
			return out
		}
		var decoded any
		if json.Unmarshal(v, &decoded) != nil {
			return out
		}
		return parseACPAvailableCommands(decoded)
	case string:
		if strings.TrimSpace(v) == "" {
			return out
		}
		var decoded any
		if json.Unmarshal([]byte(v), &decoded) != nil {
			return out
		}
		return parseACPAvailableCommands(decoded)
	default:
		// One command object, or an unexpected shape we cannot read.
		if m, ok := raw.(map[string]any); ok {
			items = []any{m}
		} else {
			return out
		}
	}
	for _, item := range items {
		switch it := item.(type) {
		case string:
			add(acpAvailableCommand{Name: it})
		case map[string]any:
			cmd := acpAvailableCommand{}
			cmd.Name, _ = it["name"].(string)
			cmd.Description, _ = it["description"].(string)
			switch inp := it["input"].(type) {
			case map[string]any:
				if hint, ok := inp["hint"].(string); ok {
					cmd.InputHint = hint
				}
			case string:
				cmd.InputHint = inp
			}
			if cmd.InputHint == "" {
				if hint, ok := it["hint"].(string); ok {
					cmd.InputHint = hint
				}
			}
			add(cmd)
		}
	}
	return out
}

// broadcastACPAvailableCommands publishes the session's slash commands to
// the UI, skipping a payload identical to the last one sent. Callers run on
// the stream goroutine while s.mu is held (or before the session is shared),
// matching the existing locking for session fields.
func (d *cathedralDaemon) broadcastACPAvailableCommands(s *agyACPSession, cathedralSessionID string) {
	if d == nil || s == nil || cathedralSessionID == "" || d.hub == nil {
		return
	}
	cmds := s.availableCommands
	if cmds == nil {
		cmds = []acpAvailableCommand{}
	}
	b, err := json.Marshal(cmds)
	if err != nil {
		return
	}
	if encoded := string(b); encoded == s.lastSentCommands {
		return
	} else {
		s.lastSentCommands = encoded
	}
	d.hub.broadcast(map[string]any{
		"type":       "acp_commands_updated",
		"session_id": cathedralSessionID,
		"commands":   cmds,
	})
}
func (s *agyACPSession) isAlive() bool {
	if s == nil {
		return false
	}
	select {
	case <-s.doneCh:
		return false
	default:
		return !s.closed
	}
}

// touch records activity for the idle reaper (turn start, turn end, reuse).
func (s *agyACPSession) touch() {
	if s == nil {
		return
	}
	s.lastActive.Store(time.Now().UnixNano())
}

// lastActiveAt is the zero time until the session has been touched once.
func (s *agyACPSession) lastActiveAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	if n := s.lastActive.Load(); n > 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

func (s *agyACPSession) allocID() int {
	s.nextID++
	return s.nextID
}

func (s *agyACPSession) writeRPC(obj any) error {
	b, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = s.stdin.Write(append(b, '\n'))
	return err
}

func (s *agyACPSession) formatError(prefix string, err error) error {
	stderrText := ""
	if s.stderr != nil {
		stderrText = s.stderr.String()
	}
	msg := prefix
	if err != nil {
		if msg != "" {
			msg = msg + ": " + err.Error()
		} else {
			msg = err.Error()
		}
	}
	if stderrText != "" {
		msg += " (stderr: " + truncateRunes(stderrText, 600) + ")"
	}
	return errors.New(msg)
}

func (s *agyACPSession) close() {
	if s == nil {
		return
	}
	// Between-turns synthetic turns must not spawn (or keep streaming into
	// the UI) while the session is being torn down; a live synthetic is
	// finalized by its watcher when doneCh closes with the process.
	s.markClosing()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	stdin := s.stdin
	cmd := s.cmd
	doneCh := s.doneCh
	revoke := s.mcpRevoke
	s.mcpRevoke = nil
	s.mu.Unlock()

	if revoke != nil {
		revoke()
	}

	if stdin != nil {
		_ = stdin.Close()
	}
	select {
	case <-doneCh:
		return
	case <-time.After(1 * time.Second):
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
	}
}

// canDeleteNativeSession reports whether a best-effort native
// session/delete may be sent: the agent advertised the capability, a
// session id was established, and the process is still usable.
func (s *agyACPSession) canDeleteNativeSession() bool {
	if s == nil || !s.canDelete || s.acpSessionID == "" || s.stdin == nil {
		return false
	}
	return s.isAlive()
}

// acpDeleteNativeRequest builds the session/delete RPC payload.
func acpDeleteNativeRequest(sessionID string, id int) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/delete",
		"params":  map[string]any{"sessionId": sessionID},
	}
}

// deleteNativeSession asks the agent to drop its state for this session
// (best effort): the result and any error are ignored, so a slow or
// unimplemented delete cannot block teardown beyond the wait. It must run
// before close() while the process is still alive, and never holds s.mu —
// closeACPSession already released d.acpMu, mirroring writeRPC/allocID.
func (s *agyACPSession) deleteNativeSession() {
	if !s.canDeleteNativeSession() {
		return
	}
	s.markClosing()
	reqID := s.allocID()
	if err := s.writeRPC(acpDeleteNativeRequest(s.acpSessionID, reqID)); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.waitForResponse(ctx, reqID, nil, nil)
}

// --- permanent dispatch loop ---------------------------------------------
//
// ensureDispatch starts the single consumer of s.msgCh for the session's
// whole life (lazily, on first wait or idle-handler binding). The loop
// routes RPC responses to registered waiters (buffering early responses
// that arrive before their waiter registers) and notifications/requests
// to the effective handler: the wait override while a waitForResponse is
// in flight, else the active turn's base handler, else the idle handler
// (synthetic-turn creation and between-turn metering). Handler swaps are
// serialized by dispMu; handlers run on the dispatch goroutine, exactly as
// they ran on the old per-turn wait loops.

func (s *agyACPSession) ensureDispatch() {
	s.dispMu.Lock()
	if s.dispStarted {
		s.dispMu.Unlock()
		return
	}
	s.dispStarted = true
	s.dispDone = make(chan struct{})
	s.respWaiters = map[int]chan agyRPCMessage{}
	s.pendingResp = map[int]agyRPCMessage{}
	s.dispMu.Unlock()
	go s.dispatchLoop()
}

func acpResponseID(id any) (int, bool) {
	switch v := id.(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n), true
		}
	}
	return 0, false
}

func (s *agyACPSession) dispatchLoop() {
	defer close(s.dispDone)
	defer func() {
		// Process death closes msgCh: fail every waiter so no caller can
		// block on a response that will never arrive.
		s.dispMu.Lock()
		waiters := s.respWaiters
		s.respWaiters = map[int]chan agyRPCMessage{}
		s.dispMu.Unlock()
		for _, ch := range waiters {
			close(ch)
		}
	}()
	for msg := range s.msgCh {
		s.routeDispatched(msg)
	}
}

func (s *agyACPSession) routeDispatched(msg agyRPCMessage) {
	// Agent-to-client request: always reply so the agent never hangs
	// waiting for a response.
	if msg.ID != nil && msg.Method != "" {
		if req := s.effectiveReqHandler(); req != nil {
			req(msg)
		} else {
			s.replyUnsupportedAgentRequest(msg)
		}
		return
	}
	if msg.ID != nil {
		if id, ok := acpResponseID(msg.ID); ok {
			s.dispMu.Lock()
			if ch, waiting := s.respWaiters[id]; waiting {
				select {
				case ch <- msg:
				default:
					// Buffer is 1 and one response exists per id; a full
					// buffer means a duplicate response — drop it.
				}
			} else {
				if len(s.pendingResp) >= 128 {
					// A response nobody waits for (timed-out drain) must
					// not accumulate without bound for the session's life.
					s.pendingResp = map[int]agyRPCMessage{}
				}
				s.pendingResp[id] = msg
			}
			s.dispMu.Unlock()
		}
		return
	}
	if msg.Method == "session/update" {
		if upd := s.effectiveUpdHandler(); upd != nil {
			upd(msg.Params)
		}
	}
}

func (s *agyACPSession) effectiveUpdHandler() func(map[string]any) {
	s.dispMu.Lock()
	defer s.dispMu.Unlock()
	if s.overrideSet {
		return s.overrideUpd
	}
	if s.baseUpd != nil {
		return s.baseUpd
	}
	return s.idleUpd
}

func (s *agyACPSession) effectiveReqHandler() func(agyRPCMessage) {
	s.dispMu.Lock()
	defer s.dispMu.Unlock()
	if s.overrideSet {
		return s.overrideReq
	}
	if s.baseReq != nil {
		return s.baseReq
	}
	return s.idleReq
}

// setOverride installs the handlers for one waitForResponse/drainUpdates
// duration and returns the restore closure. A nil handler is meaningful:
// updates drop and agent requests get the unsupported reply, preserving
// the pre-dispatcher wait semantics exactly.
func (s *agyACPSession) setOverride(upd func(map[string]any), req func(agyRPCMessage)) func() {
	s.dispMu.Lock()
	prevSet, prevUpd, prevReq := s.overrideSet, s.overrideUpd, s.overrideReq
	s.overrideSet, s.overrideUpd, s.overrideReq = true, upd, req
	s.dispMu.Unlock()
	return func() {
		s.dispMu.Lock()
		s.overrideSet, s.overrideUpd, s.overrideReq = prevSet, prevUpd, prevReq
		s.dispMu.Unlock()
	}
}

// setBaseHandlers installs the active turn's handlers (used between waits)
// and returns the restore closure that reinstates the previous base pair.
func (s *agyACPSession) setBaseHandlers(upd func(map[string]any), req func(agyRPCMessage)) func() {
	s.dispMu.Lock()
	prevUpd, prevReq := s.baseUpd, s.baseReq
	s.baseUpd, s.baseReq = upd, req
	s.dispMu.Unlock()
	return func() {
		s.dispMu.Lock()
		s.baseUpd, s.baseReq = prevUpd, prevReq
		s.dispMu.Unlock()
	}
}

// bindIdleHandlers registers the between-turns handlers for a persistent
// session and starts the dispatch loop. Called by getOrCreateACPSession
// for stored sessions only; ephemeral sessions keep the drop default.
func (s *agyACPSession) bindIdleHandlers(upd func(map[string]any), req func(agyRPCMessage)) {
	s.ensureDispatch()
	s.dispMu.Lock()
	s.idleUpd, s.idleReq = upd, req
	s.dispMu.Unlock()
}

func (s *agyACPSession) markClosing() {
	s.dispMu.Lock()
	s.closingFlag = true
	s.dispMu.Unlock()
}

func (s *agyACPSession) isClosing() bool {
	s.dispMu.Lock()
	defer s.dispMu.Unlock()
	return s.closingFlag
}

func (s *agyACPSession) waitForResponse(
	ctx context.Context,
	reqID int,
	onUpdate func(map[string]any),
	onAgentReq func(context.Context, agyRPCMessage),
) (map[string]any, error) {
	s.ensureDispatch()
	var reqHandler func(agyRPCMessage)
	if onAgentReq != nil {
		reqHandler = func(msg agyRPCMessage) { onAgentReq(ctx, msg) }
	}
	restore := s.setOverride(onUpdate, reqHandler)
	defer restore()

	if reqID < 0 {
		// Collect-only wait (legacy drainUpdates shape): block until ctx ends.
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ch := make(chan agyRPCMessage, 1)
	s.dispMu.Lock()
	if pend, ok := s.pendingResp[reqID]; ok {
		delete(s.pendingResp, reqID)
		ch <- pend
	} else {
		s.respWaiters[reqID] = ch
	}
	s.dispMu.Unlock()
	defer func() {
		s.dispMu.Lock()
		if cur, ok := s.respWaiters[reqID]; ok && cur == ch {
			delete(s.respWaiters, reqID)
		}
		s.dispMu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.doneCh:
		return nil, s.formatError(firstNonEmpty(s.provider, "acp")+" exited unexpectedly", nil)
	case msg, ok := <-ch:
		if !ok {
			return nil, s.formatError(firstNonEmpty(s.provider, "acp")+" exited unexpectedly", nil)
		}
		if msg.Error != nil {
			return nil, s.formatError("", msg.Error)
		}
		return msg.Result, nil
	}
}
func extractACPUsage(m map[string]any) (providerUsage, int, bool) {
	if m == nil {
		return providerUsage{}, 0, false
	}
	intFrom := func(obj map[string]any, keys ...string) int {
		for _, k := range keys {
			if v, ok := obj[k]; ok {
				switch n := v.(type) {
				case float64:
					if int(n) > 0 {
						return int(n)
					}
				case int:
					if n > 0 {
						return n
					}
				}
			}
		}
		return 0
	}
	cacheFrom := func(obj map[string]any) (int, bool) {
		keys := []string{"cachedReadTokens", "cachedTokens", "cached_tokens", "cacheReadTokens", "cache_read_tokens", "cacheReadInputTokens", "cache_read_input_tokens"}
		if n := intFrom(obj, keys...); n > 0 {
			return n, true
		}
		for _, key := range keys {
			if obj[key] == 0 || obj[key] == float64(0) {
				return 0, true
			}
		}
		return 0, false
	}
	contextSize := intFrom(m, "size", "contextWindow", "contextLimit", "context_window", "context_limit", "maxTokens", "max_tokens")
	if uObj, ok := m["usage"].(map[string]any); ok {
		in := intFrom(uObj, "inputTokens", "input_tokens", "promptTokens", "prompt_tokens")
		out := intFrom(uObj, "outputTokens", "output_tokens", "completionTokens", "completion_tokens")
		cached, reported := cacheFrom(uObj)
		if contextSize == 0 {
			contextSize = intFrom(uObj, "size", "contextWindow", "contextLimit", "context_window", "context_limit")
		}
		if in > 0 || out > 0 || contextSize > 0 {
			return providerUsage{InputTokens: in, OutputTokens: out, CacheReadTokens: cached, CacheReported: reported}, contextSize, in > 0 || out > 0
		}
	}
	in := intFrom(m, "inputTokens", "input_tokens", "used")
	out := intFrom(m, "outputTokens", "output_tokens")
	cached, reported := cacheFrom(m)
	if in > 0 || out > 0 || contextSize > 0 {
		return providerUsage{InputTokens: in, OutputTokens: out, CacheReadTokens: cached, CacheReported: reported}, contextSize, in > 0 || out > 0
	}
	return providerUsage{}, 0, false
}

// acpIntValue reads a token count sent as float64 (JSON), int, or
// json.Number; anything else (or a non-positive value) is 0.
func acpIntValue(v any) int {
	switch n := v.(type) {
	case float64:
		if int(n) > 0 {
			return int(n)
		}
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 {
			return int(n)
		}
	case json.Number:
		if parsed, err := n.Int64(); err == nil && parsed > 0 {
			return int(parsed)
		}
	}
	return 0
}

// acpUsageNumbers extracts (used, size) from a usage_update frame's inner
// update map (a params map wrapping one is also accepted). The ACP-standard
// top-level used/size keys win; otherwise the shared usage extraction
// (nested usage.inputTokens, size/contextWindow aliases) supplies them.
func acpUsageNumbers(upd map[string]any) (int, int) {
	if upd == nil {
		return 0, 0
	}
	if inner, ok := upd["update"].(map[string]any); ok {
		if _, hasKind := upd["sessionUpdate"]; !hasKind {
			upd = inner
		}
	}
	used := 0
	for _, key := range []string{"used", "usedTokens", "used_tokens"} {
		if used = acpIntValue(upd[key]); used > 0 {
			break
		}
	}
	usage, size, _ := extractACPUsage(upd)
	if used == 0 {
		used = usage.InputTokens
	}
	if used == 0 {
		used = usage.OutputTokens
	}
	if size == 0 {
		for _, key := range []string{"size", "contextSize", "context_size", "contextWindow", "contextLimit"} {
			if size = acpIntValue(upd[key]); size > 0 {
				break
			}
		}
	}
	return used, size
}

// acpCompactionText flattens a compaction summary (or summary chunk content)
// to plain text: a bare string, a {text} / {content:{text}} block, or a list
// of such blocks joined with newlines.
func acpCompactionText(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []any:
		parts := []string{}
		for _, item := range val {
			if txt := acpCompactionText(item); txt != "" {
				parts = append(parts, txt)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		if txt, ok := val["text"].(string); ok && txt != "" {
			return txt
		}
		if txt := acpCompactionText(val["content"]); txt != "" {
			return txt
		}
		if txt, ok := val["message"].(string); ok {
			return txt
		}
		return ""
	default:
		return ""
	}
}

// normalizeACPCompactionStatus maps a compaction_update status onto the
// values the UI broadcast carries: started|completed|failed|cancelled.
func normalizeACPCompactionStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "complete", "done", "finished", "success":
		return "completed"
	case "failed", "error", "failure":
		return "failed"
	case "cancelled", "canceled", "cancel":
		return "cancelled"
	default:
		// started, in_progress, pending, running, unknown.
		return "started"
	}
}

// acpContentText flattens ACP chunk content to plain text: a bare string, a
// list of blocks joined in order, or a map whose text (when non-empty) wins
// over its nested content block.
func acpContentText(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []any:
		var b strings.Builder
		for _, item := range val {
			b.WriteString(acpContentText(item))
		}
		return b.String()
	case map[string]any:
		if txt, ok := val["text"].(string); ok && txt != "" {
			return txt
		}
		return acpContentText(val["content"])
	default:
		return ""
	}
}

// acpChunkThinking reports whether an ACP content block is a thinking block:
// a map typed "thinking", or a non-empty list in which every element that
// yields text is itself a thinking block. An empty (or textless) value is
// never thinking.
func acpChunkThinking(v any) bool {
	switch val := v.(type) {
	case map[string]any:
		t, _ := val["type"].(string)
		return t == "thinking"
	case []any:
		if len(val) == 0 {
			return false
		}
		sawText := false
		for _, item := range val {
			if acpContentText(item) == "" {
				continue
			}
			sawText = true
			if !acpChunkThinking(item) {
				return false
			}
		}
		return sawText
	default:
		return false
	}
}

// acpStopReasonError maps a prompt response's stopReason (camelCase or
// snake_case) onto a user-facing turn error. Normal endings (empty, end_turn,
// cancelled) are not errors.
func acpStopReasonError(res map[string]any) (string, bool) {
	if res == nil {
		return "", false
	}
	reason := ""
	for _, key := range []string{"stopReason", "stop_reason"} {
		if s, ok := res[key].(string); ok {
			if trimmed := strings.ToLower(strings.TrimSpace(s)); trimmed != "" {
				reason = trimmed
				break
			}
		}
	}
	switch reason {
	case "", "end_turn", "cancelled":
		return "", false
	case "max_tokens":
		return "Достигнут лимит ответа агента (max_tokens)", true
	case "max_turn_requests":
		return "Достигнут лимит шагов агента (max_turn_requests)", true
	case "refusal":
		return "Агент отказался выполнять запрос (refusal)", true
	default:
		return "Агент завершился с ошибкой (" + reason + ")", true
	}
}

// acpNumericInt truncates a JSON number (float64, int, int64, json.Number) to
// an int, reporting whether the value was numeric at all.
func acpNumericInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n != n { // NaN
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return int(parsed), true
		}
		if parsed, err := n.Float64(); err == nil && parsed == parsed {
			return int(parsed), true
		}
	}
	return 0, false
}

// acpNumericFloat reads a JSON number as a float64.
func acpNumericFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		if parsed, err := n.Float64(); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

// acpRetryInfo parses a retry notice from a session/update frame: the
// OpenCode `_meta["opencode/retry"]` object (null means the pending retry was
// cleared) with direct top-level fields as fallback. A retry is only
// recognized when a numeric attempt is present (meta first, then direct, like
// the projector); the displayed attempt is max(1, attempt-1). Delay comes
// from nextRetryAt (RFC3339) relative to now, clamped at zero, and the
// message from error (map's message, or a bare string) or message.
func acpRetryInfo(upd map[string]any) (attempt int, delayMs int64, message string, cleared bool, ok bool) {
	if upd == nil {
		return 0, 0, "", false, false
	}
	retryDelay := func(src map[string]any) (int64, bool) {
		s, isStr := src["nextRetryAt"].(string)
		if !isStr || strings.TrimSpace(s) == "" {
			return 0, false
		}
		at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
		if err != nil {
			at, err = time.Parse(time.RFC3339, strings.TrimSpace(s))
		}
		if err != nil {
			return 0, false
		}
		d := time.Until(at).Milliseconds()
		if d < 0 {
			d = 0
		}
		return d, true
	}
	retryMessage := func(src map[string]any) string {
		if e, present := src["error"]; present {
			switch ev := e.(type) {
			case string:
				if strings.TrimSpace(ev) != "" {
					return ev
				}
			case map[string]any:
				if m, isStr := ev["message"].(string); isStr && strings.TrimSpace(m) != "" {
					return m
				}
			}
		}
		if m, isStr := src["message"].(string); isStr {
			return m
		}
		return ""
	}

	var metaRetry map[string]any
	if meta, isMeta := upd["_meta"].(map[string]any); isMeta {
		if rv, present := meta["opencode/retry"]; present {
			if rv == nil {
				return 0, 0, "", true, true
			}
			if rm, isMap := rv.(map[string]any); isMap {
				metaRetry = rm
			}
		}
	}

	attemptRaw, hasAttempt := acpNumericInt(metaRetry["attempt"])
	if !hasAttempt {
		attemptRaw, hasAttempt = acpNumericInt(upd["attempt"])
	}
	if !hasAttempt {
		return 0, 0, "", false, false
	}
	attempt = attemptRaw - 1
	if attempt < 1 {
		attempt = 1
	}
	if d, found := retryDelay(metaRetry); found {
		delayMs = d
	} else if d, found := retryDelay(upd); found {
		delayMs = d
	}
	message = retryMessage(metaRetry)
	if message == "" {
		message = retryMessage(upd)
	}
	return attempt, delayMs, message, false, true
}

// acpCostNumbers reads a usage frame's cost: the nested "cost" object's
// amount/currency, with direct cost_amount/cost_currency (or amount/
// currency) keys as fallback per field.
func acpCostNumbers(upd map[string]any) (amount float64, currency string, ok bool) {
	if upd == nil {
		return 0, "", false
	}
	amountFound, currencyFound := false, false
	if cost, isCost := upd["cost"].(map[string]any); isCost {
		if a, isNum := acpNumericFloat(cost["amount"]); isNum {
			amount, amountFound = a, true
		}
		if c, isStr := cost["currency"].(string); isStr && strings.TrimSpace(c) != "" {
			currency, currencyFound = strings.TrimSpace(c), true
		}
	}
	if !amountFound {
		if a, isNum := acpNumericFloat(upd["cost_amount"]); isNum {
			amount, amountFound = a, true
		} else if a, isNum := acpNumericFloat(upd["amount"]); isNum {
			amount, amountFound = a, true
		}
	}
	if !currencyFound {
		if c, isStr := upd["cost_currency"].(string); isStr && strings.TrimSpace(c) != "" {
			currency, currencyFound = strings.TrimSpace(c), true
		} else if c, isStr := upd["currency"].(string); isStr && strings.TrimSpace(c) != "" {
			currency, currencyFound = strings.TrimSpace(c), true
		}
	}
	return amount, currency, amountFound || currencyFound
}

// acpUsageUpdate returns the model window carried by a session/update frame
// and forwards any token counters to the caller's usage callback. When a
// Cathedral session id is given and both used and window size are known, it
// also broadcasts an acp_context event (cost fields zero when absent) so the
// UI's context meter follows ACP usage frames.
func (d *cathedralDaemon) acpUsageUpdate(cathedralSessionID, provider, model string, params map[string]any, onUsage func(providerUsage)) int {
	upd, ok := params["update"].(map[string]any)
	if !ok {
		return 0
	}
	if kind, _ := upd["sessionUpdate"].(string); kind != "usage_update" {
		return 0
	}
	usage, size, hasUsage := extractACPUsage(upd)
	if size > 0 {
		d.recordModelContextLimit(provider, model, size)
	}
	if hasUsage && onUsage != nil {
		onUsage(usage)
	}
	if d != nil && cathedralSessionID != "" && d.hub != nil {
		used, broadcastSize := acpUsageNumbers(upd)
		if used > 0 && broadcastSize > 0 {
			amount, currency, _ := acpCostNumbers(upd)
			d.hub.broadcast(map[string]any{
				"type":          "acp_context",
				"session_id":    cathedralSessionID,
				"used_tokens":   used,
				"context_size":  broadcastSize,
				"cost_amount":   amount,
				"cost_currency": currency,
				"provider":      provider,
				"model":         model,
			})
		}
	}
	return size
}

// drainUpdates routes trailing session/update frames to onUpdate for up to
// timeout. Some ACP agents (agy acp) emit usage_update just after the RPC
// reply, so the caller waits briefly to learn the window before the first
// turn. With the permanent dispatch loop this is a timed handler override;
// frames are never discarded unread between turns (see acpIdleUpdate).
func (s *agyACPSession) drainUpdates(timeout time.Duration, onUpdate func(map[string]any)) {
	if s == nil || onUpdate == nil {
		return
	}
	s.ensureDispatch()
	restore := s.setOverride(onUpdate, nil)
	defer restore()
	<-time.After(timeout)
}

// awaitBackgroundSettle waits after the prompt response while
// provider-native subagents still run. Session frames are consumed by the
// dispatch loop into the active turn's handler (the caller installs it as
// the base handler); this loop only polls the open-work predicates and the
// last-frame clock. It ends when pending reports nothing open and the wire
// has been quiet for settle (or followUpGrace when a background subagent
// just finished and the parent has not yet started its follow-up answer),
// when plain tool work (never tasks) has been silent for idleCap, or when
// ctx ends. Subagents are exempt from idleCap: their completion is proven
// by a notify or the dialect poll, not by wire silence, and the caller's
// overall hold deadline bounds the wait.
func (s *agyACPSession) awaitBackgroundSettle(
	ctx context.Context,
	settle time.Duration,
	followUpGrace time.Duration,
	idleCap time.Duration,
	pollInterval time.Duration,
	pending func() bool,
	tasksPending func() bool,
	followUpPending func() bool,
	lastFrameAt func() time.Time,
	onPoll func(),
	onIdle func(),
) error {
	if pending == nil || !pending() {
		return nil
	}
	if pollInterval <= 0 {
		pollInterval = time.Second
	}
	tick := pollInterval / 2
	if tick < 5*time.Millisecond {
		tick = 5 * time.Millisecond
	}
	if tick > 100*time.Millisecond {
		tick = 100 * time.Millisecond
	}
	frameAt := func() time.Time {
		if lastFrameAt == nil {
			return time.Time{}
		}
		return lastFrameAt()
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var lastPoll time.Time
	var clearedAt time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.doneCh:
			return s.formatError(firstNonEmpty(s.provider, "acp")+" exited while waiting for background subagents", nil)
		case now := <-ticker.C:
			if pending() {
				clearedAt = time.Time{}
				if onPoll != nil && (lastPoll.IsZero() || now.Sub(lastPoll) >= pollInterval) {
					lastPoll = now
					onPoll()
					if !pending() {
						clearedAt = now
						continue
					}
				}
				// Silence release applies to plain unfinished tools only;
				// an open subagent task is never released by quiet.
				if idleCap > 0 && (tasksPending == nil || !tasksPending()) {
					if last := frameAt(); !last.IsZero() && now.Sub(last) >= idleCap {
						if onIdle != nil {
							onIdle()
						}
						return nil
					}
				}
				continue
			}
			if clearedAt.IsZero() {
				clearedAt = now
			}
			quietSince := clearedAt
			if last := frameAt(); last.After(quietSince) {
				quietSince = last
			}
			need := settle
			if followUpPending != nil && followUpPending() && followUpGrace > settle {
				need = followUpGrace
			}
			if now.Sub(quietSince) >= need {
				return nil
			}
		}
	}
}

func (s *agyACPSession) noteUsageSize(params map[string]any) int {
	upd, ok := params["update"].(map[string]any)
	if !ok {
		return 0
	}
	if kind, _ := upd["sessionUpdate"].(string); kind != "usage_update" {
		return 0
	}
	_, size, _ := extractACPUsage(upd)
	if size > s.lastUsageSize {
		s.lastUsageSize = size
	}
	return size
}

func ffiCloseACPSession(ctx context.Context, daemonVal, idVal, clearVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	if err := ffiCallContext(ctx).Err(); err != nil {
		return nil, err
	}
	d.closeACPSession(flickrt.AsString(idVal), flickrt.AsBool(clearVal))
	return flickrt.Unit, nil
}

// OpenCode's usage_update.used includes cache reads and reasoning. The
// final prompt response splits them out, so its input+output can be smaller.
func preferACPPromptUsage(u providerUsage, previous int) bool {
	return u.CacheReadTokens > 0 || u.InputTokens+u.OutputTokens >= previous
}
