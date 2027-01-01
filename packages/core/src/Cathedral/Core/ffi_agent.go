package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"time"
)

// Resolve once so headers, credentials and endpoint belong to one generation.
func (d *cathedralDaemon) resolveNativeProvider(provider string) (pluginLLMProviderSpec, error) {
	spec, ok := d.pluginLLMProvider(provider)
	if !ok {
		return pluginLLMProviderSpec{}, errors.New("unsupported provider: " + provider)
	}
	spec = d.withCredentials(spec)
	if !spec.Configured {
		return pluginLLMProviderSpec{}, errors.New(provider + " provider is not configured")
	}
	return spec, nil
}

// Resolve vault and environment references only for trusted built-in contributions.
func (d *cathedralDaemon) withCredentials(spec pluginLLMProviderSpec) pluginLLMProviderSpec {
	b := spec.builtin
	if b == nil {
		return spec
	}
	var settings map[string]string
	if d.store != nil {
		settings, _ = d.store.getSettings()
	}
	if b.KeySetting == "codex_access_token" && strings.TrimSpace(os.Getenv(b.KeyEnv)) == "" && settings[codexVaultKey] != "" {
		spec.BaseURL = codexResource
		spec.Configured = true
		spec.chatGPT = true
		return spec
	}
	spec.BaseURL = firstNonEmpty(os.Getenv(b.BaseEnv), settings[b.BaseSetting], b.BaseURL)
	if spec.BaseURL == "https://api.opencode.ai/v1" && b.KeyEnv == "OPENCODE_GO_API_KEY" {
		spec.BaseURL = b.BaseURL
	}
	spec.APIKey = firstNonEmpty(os.Getenv(b.KeyEnv), settings[b.KeySetting])
	spec.Configured = spec.APIKey != ""
	return spec
}

func (d *cathedralDaemon) nativeStep(ctx context.Context, sessionID, provider, model, thinking, prompt string, history []messageRecord, tools []map[string]any, withTools bool, onUsage func(providerUsage), onThinking, onDelta, onArgs func(string)) (string, string, []openAIToolCall, error) {
	spec, err := d.resolveNativeProvider(provider)
	if err != nil {
		return "", "", nil, err
	}
	msgs := d.buildOpenAIMessages(prompt, history)
	if spec.Transport == "rpc" {
		return d.runPluginLLMCompleteStep(ctx, spec, model, thinking, prompt, msgs, tools, withTools, onUsage, onThinking, onDelta)
	}
	return d.streamOpenAICompatStepWith(ctx, sessionID, &spec, model, thinking, msgs, tools, withTools, onUsage, onThinking, onDelta, onArgs)
}

type llmStepData struct {
	Acquisition  acpAcquisition
	Thinking     string
	Content      string
	Calls        []openAIToolCall
	ToolLogs     []toolCallLog
	Parts        []messagePartRecord
	Usage        providerUsage
	UsageSeen    bool
	Cancelled    bool
	ErrorMessage string
	// Step wall-clock timings: TtftMs is request-start to the first streamed
	// delta (thinking, text or tool args), DurationMs is the whole step.
	TtftMs     int64
	DurationMs int64
}

func (d *cathedralDaemon) recordSessionUsage(sessionID, model string, usage providerUsage) error {
	if sessionID == "" || (usage.InputTokens <= 0 && usage.OutputTokens <= 0) {
		return nil
	}
	err := d.store.saveSessionUsage(sessionUsage{
		SessionID:       sessionID,
		InputTokens:     usage.InputTokens,
		OutputTokens:    usage.OutputTokens,
		CacheReadTokens: usage.CacheReadTokens,
		Model:           model,
		MeasuredAt:      time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	d.hub.broadcast(map[string]any{
		"type":              "usage_updated",
		"session_id":        sessionID,
		"model":             model,
		"input_tokens":      usage.InputTokens,
		"output_tokens":     usage.OutputTokens,
		"cache_read_tokens": usage.CacheReadTokens,
	})
	return nil
}

// turnCheckpointInterval throttles the streaming checkpoints written while a
// provider step is still generating: frequent enough that a crash loses at
// most a couple of seconds of text, sparse enough that SQLite stays idle.
const turnCheckpointInterval = 1500 * time.Millisecond

// appendTurnText mirrors AgentRun.append_text: the same newline join Flick
// applies when it accumulates a step into the turn totals.
func appendTurnText(current, next string) string {
	if strings.TrimSpace(next) == "" {
		return current
	}
	if strings.TrimSpace(current) == "" {
		return next
	}
	return current + "\n" + next
}

// stepPartRecords mirrors AgentRun.step_parts for a native step that carried
// no parts of its own.
func stepPartRecords(thinking, content string) []messagePartRecord {
	parts := []messagePartRecord{}
	if strings.TrimSpace(thinking) != "" {
		parts = append(parts, messagePartRecord{PartType: "thinking", Text: thinking})
	}
	if strings.TrimSpace(content) != "" {
		parts = append(parts, messagePartRecord{PartType: "text", Text: content})
	}
	return parts
}

// streamingBase snapshots the live draft row a turn started with. Checkpoint
// merges always build on this snapshot (taken once per step), never on the
// row a previous throttled checkpoint just wrote, so step text is never
// counted twice and earlier steps are never overwritten.
func (d *cathedralDaemon) streamingBase(assistantID string) *messageRecord {
	if d == nil || d.store == nil || assistantID == "" {
		return nil
	}
	rec, ok, err := d.store.getMessage(assistantID)
	if err != nil || !ok || strings.TrimSpace(rec.Status) != "streaming" {
		return nil
	}
	return &rec
}

// mergedStreamingDraft builds the draft as base plus one step's progress so
// far: prior thinking/content/parts/logs survive, the new text appends.
func mergedStreamingDraft(base *messageRecord, stepThinking, stepContent string, stepParts []messagePartRecord, stepLogs []toolCallLog) messageRecord {
	rec := *base
	rec.Thinking = appendTurnText(base.Thinking, stepThinking)
	rec.Content = appendTurnText(base.Content, stepContent)
	parts := make([]messagePartRecord, 0, len(base.Parts)+len(stepParts))
	parts = append(parts, base.Parts...)
	parts = append(parts, stepParts...)
	rec.Parts = parts
	logs := make([]toolCallLog, 0, len(base.ToolCalls)+len(stepLogs))
	logs = append(logs, base.ToolCalls...)
	logs = append(logs, stepLogs...)
	rec.ToolCalls = logs
	rec.Status = "streaming"
	return rec
}

// cloneChildSnapshot deep-copies one persisted child snapshot (struct +
// Tools slice) so a handed-out clone can never alias producer state.
func cloneChildSnapshot(child *acpChildSnapshot) *acpChildSnapshot {
	if child == nil {
		return nil
	}
	cloned := *child
	if child.Tools != nil {
		cloned.Tools = append([]acpChildToolSnapshot(nil), child.Tools...)
	}
	if child.Events != nil {
		cloned.Events = append([]acpChildEvent(nil), child.Events...)
	}
	return &cloned
}

func cloneToolCallLogs(calls []toolCallLog) []toolCallLog {
	if calls == nil {
		return nil
	}
	out := append([]toolCallLog(nil), calls...)
	for i := range out {
		out[i].Child = cloneChildSnapshot(out[i].Child)
	}
	return out
}

// cloneMessageRecord deep-copies the slices a live snapshot shares with the
// producer (tracker parts, DB base snapshot), so later producer mutations
// cannot rewrite a snapshot a reconnecting client is reading. Child
// snapshots are deep-copied too; the tracker additionally only ever
// replaces the Child pointer, never mutates a handed-out snapshot.
func cloneMessageRecord(rec messageRecord) messageRecord {
	out := rec
	out.ToolCalls = cloneToolCallLogs(rec.ToolCalls)
	if rec.Attachments != nil {
		out.Attachments = append([]attachmentRecord(nil), rec.Attachments...)
	}
	if rec.Parts != nil {
		out.Parts = make([]messagePartRecord, len(rec.Parts))
		for i, part := range rec.Parts {
			out.Parts[i] = part
			out.Parts[i].ToolCalls = cloneToolCallLogs(part.ToolCalls)
		}
	}
	return out
}

func (d *cathedralDaemon) turnByID(messageID string) *activeTurn {
	if d == nil || messageID == "" {
		return nil
	}
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	return d.activeTurnsByID[messageID]
}

// publishLiveDraft stores a deep copy of the draft on its live turn, ahead
// of any DB checkpoint. No-op when no turn is registered for the message
// (subagent steps, compaction drafts, unit-test daemons).
func (d *cathedralDaemon) publishLiveDraft(rec *messageRecord) {
	if rec == nil || rec.ID == "" {
		return
	}
	turn := d.turnByID(rec.ID)
	if turn == nil {
		return
	}
	cloned := cloneMessageRecord(*rec)
	turn.liveMu.Lock()
	turn.live = &cloned
	turn.liveMu.Unlock()
}

// publishStreaming merges base + step progress and publishes it as the live
// snapshot without touching the DB. Called on every delta so the snapshot
// served on reconnect never lags the last broadcast delta.
func (d *cathedralDaemon) publishStreaming(base *messageRecord, stepThinking, stepContent string, stepParts []messagePartRecord, stepLogs []toolCallLog) {
	if d == nil || base == nil || base.ID == "" {
		return
	}
	rec := mergedStreamingDraft(base, stepThinking, stepContent, stepParts, stepLogs)
	d.publishLiveDraft(&rec)
}

// checkpointStreaming upserts the draft as base plus one step's progress so
// far: prior thinking/content/parts/logs survive, the new text appends. The
// merged draft is also published live, so the checkpoint doubles as the
// freshest snapshot point.
func (d *cathedralDaemon) checkpointStreaming(base *messageRecord, stepThinking, stepContent string, stepParts []messagePartRecord, stepLogs []toolCallLog) {
	if d == nil || d.store == nil || base == nil || base.ID == "" {
		return
	}
	rec := mergedStreamingDraft(base, stepThinking, stepContent, stepParts, stepLogs)
	d.publishLiveDraft(&rec)
	_ = d.store.upsertMessage(rec)
}

// llmStep performs exactly one provider step and streams its deltas to WS.
type toolSpec struct {
	Name           string
	Description    string
	ParametersJSON string
}

func (d *cathedralDaemon) llmStep(ctx context.Context, sessionID, assistantID, provider, model, thinking, systemPrompt string, withTools bool, history []messageRecord, tools []toolSpec, resolved bool, btwID string) llmStepData {
	// Last line of defence: the immutable base prompt leads every native
	// and ACP step prompt, whatever the caller or a hook assembled.
	systemPrompt = withCathedralBasePrompt(systemPrompt)
	// A side-chat (/btw) step runs only against a native (or fake) provider:
	// ACP would own the session's child process and checkpoint onto it.
	isBtw := btwID != ""
	// A headless cron run steps under the run id as an ephemeral session:
	// its deltas must not broadcast as chat token/thinking frames and its
	// usage must not rewrite a (nonexistent) session's measured context —
	// the caller owns both (cron_run_updated + the run row).
	isCron := cronRuntimeOf(ctx) != nil
	if isBtw && isACPProvider(provider) && !d.fakeLLM && provider != "fake" {
		return llmStepData{Cancelled: ctx.Err() != nil, ErrorMessage: "btw requires a native provider, not ACP"}
	}
	var out llmStepData
	startedAt := time.Now()
	var firstDeltaAt time.Time
	// stampFirst records the first non-empty delta of any kind; TTFT counts
	// thinking and tool-argument deltas too, not just visible text.
	stampFirst := func(delta string) int64 {
		if delta == "" {
			return 0
		}
		if firstDeltaAt.IsZero() {
			firstDeltaAt = time.Now()
		}
		return max(int64(1), firstDeltaAt.Sub(startedAt).Milliseconds())
	}
	// Native/fake steps checkpoint their own deltas onto the draft; ACP steps
	// checkpoint from inside streamACP, where the tool parts live, so the two
	// never write competing shapes over the same row.
	var streamBase *messageRecord
	if !isACPProvider(provider) && !isBtw {
		streamBase = d.streamingBase(assistantID)
	}
	var stepThinkingBuf, stepContentBuf strings.Builder
	var lastCheckpoint time.Time
	maybeCheckpoint := func() {
		if streamBase == nil {
			return
		}
		now := time.Now()
		if !lastCheckpoint.IsZero() && now.Sub(lastCheckpoint) < turnCheckpointInterval {
			return
		}
		lastCheckpoint = now
		d.checkpointStreaming(streamBase, stepThinkingBuf.String(), stepContentBuf.String(), stepPartRecords(stepThinkingBuf.String(), stepContentBuf.String()), nil)
	}
	onThinking := func(delta string) {
		if delta != "" {
			stepThinkingBuf.WriteString(delta)
			d.publishStreaming(streamBase, stepThinkingBuf.String(), stepContentBuf.String(), stepPartRecords(stepThinkingBuf.String(), stepContentBuf.String()), nil)
			maybeCheckpoint()
		}
		if isBtw {
			// Thinking is activity only: flagged so the overlay never
			// appends it to the visible answer text.
			d.hub.broadcast(map[string]any{
				"type": "btw_delta", "session_id": sessionID, "btw_id": btwID, "delta": delta, "thinking": true, "model": model, "ttft_ms": stampFirst(delta),
			})
			return
		}
		if isCron {
			return
		}
		d.hub.broadcast(map[string]any{
			"type": "thinking_delta", "session_id": sessionID, "message_id": assistantID, "delta": delta, "model": model, "ttft_ms": stampFirst(delta),
		})
	}
	onDelta := func(delta string) {
		if delta != "" {
			stepContentBuf.WriteString(delta)
			d.publishStreaming(streamBase, stepThinkingBuf.String(), stepContentBuf.String(), stepPartRecords(stepThinkingBuf.String(), stepContentBuf.String()), nil)
			maybeCheckpoint()
		}
		if isBtw {
			d.hub.broadcast(map[string]any{
				"type": "btw_delta", "session_id": sessionID, "btw_id": btwID, "delta": delta, "model": model, "ttft_ms": stampFirst(delta),
			})
			return
		}
		if isCron {
			return
		}
		d.hub.broadcast(map[string]any{
			"type": "token_delta", "session_id": sessionID, "message_id": assistantID, "delta": delta, "model": model, "ttft_ms": stampFirst(delta),
		})
	}
	// Tool-call arguments are generated output too: they stamp TTFT and feed
	// the live TPS estimate, but never render as message text.
	onToolArgs := func(delta string) {
		if delta == "" || isBtw || isCron {
			return
		}
		d.hub.broadcast(map[string]any{
			"type": "tool_args_delta", "session_id": sessionID, "message_id": assistantID, "delta": delta, "model": model, "ttft_ms": stampFirst(delta),
		})
	}
	onUsage := func(usage providerUsage) {
		if usage.InputTokens > 0 || usage.OutputTokens > 0 {
			out.Usage = usage
			out.UsageSeen = true
			// A btw run's usage must not rewrite the main session's
			// measured context (it may even use a different model); a cron
			// run's session is ephemeral and has no usage row at all.
			if !isBtw && !isCron {
				_ = d.recordSessionUsage(sessionID, model, usage)
			}
		}
	}
	var err error
	if d.fakeLLM || provider == "fake" || provider == "" {
		out.Thinking, out.Content, err = d.streamFake(ctx, model, thinking, history, onThinking, onDelta)
		onUsage(providerUsage{InputTokens: estimateHistoryTokens(history), OutputTokens: estimateTextTokens(out.Content)})
	} else if isACPProvider(provider) {
		var res acpStreamResult
		res, err = d.streamACP(ctx, provider, sessionID, assistantID, model, thinking, systemPrompt, history, onUsage, onThinking, onDelta)
		out.Acquisition = res.Acquisition
		out.Thinking = res.Thinking
		out.Content = res.Content
		out.ToolLogs = res.ToolLogs
		out.Parts = res.Parts
	} else {
		var toolPayload []map[string]any
		if withTools {
			if resolved {
				toolPayload = openAIToolsFromSpecs(ctx, tools)
			} else {
				toolPayload = builtInOpenAIToolsForPolicy(ctx, d.activePolicyProfile())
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
		}
		var guard nativeLoop
		if withTools {
			guard = detectNativeLoop(history)
			systemPrompt = d.steerQueues.correct(chatQueue(sessionID), guard, systemPrompt)
			if guard.final {
				toolPayload = nil
				withTools = false
			}
		}
		out.Thinking, out.Content, out.Calls, err = d.nativeStep(ctx, sessionID, provider, model, thinking, systemPrompt, history, toolPayload, withTools, onUsage, onThinking, onDelta, onToolArgs)
		if guard.final {
			out.Calls = nil
			if err == nil && strings.TrimSpace(out.Content) == "" {
				err = errors.New("TOOL_LOOP_DETECTED")
			}
		}
	}
	if err != nil {
		out.ErrorMessage = err.Error()
	}
	if ctx.Err() != nil {
		out.Cancelled = true
	}
	out.DurationMs = time.Since(startedAt).Milliseconds()
	if !firstDeltaAt.IsZero() {
		// A sub-millisecond first delta (local/fake providers) still counts as measured.
		out.TtftMs = max(int64(1), firstDeltaAt.Sub(startedAt).Milliseconds())
	}
	// No final checkpoint here: Flick accumulates the step and checkpoints
	// the totals (with ttft/duration metrics) immediately on return.
	return out
}

func ffiBeginTurn(_ *flickrt.Fiber, daemonVal, sessionVal, messageVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	ctx, cancel := context.WithCancel(context.Background())
	turn := &activeTurn{id: flickrt.AsString(messageVal), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	d.turnsMu.Lock()
	d.activeTurns[sessionID] = turn
	d.activeTurnsByID[turn.id] = turn
	d.turnsMu.Unlock()
	return flickrt.Unit
}

// endTurnByID unregisters the turn that produced messageID and closes its
// done channel exactly once; later calls for the same turn are no-ops, so
// finish_turn and the detached-turn supervisor may both run it.
func (d *cathedralDaemon) endTurnByID(sessionID, messageID string) {
	d.turnsMu.Lock()
	turn := d.activeTurnsByID[messageID]
	if turn != nil {
		d.shells.finished(sessionID, time.Now())
		delete(d.activeTurnsByID, messageID)
	}
	if current := d.activeTurns[sessionID]; current != nil && current.id == messageID {
		delete(d.activeTurns, sessionID)
	}
	d.turnsMu.Unlock()
	if turn != nil {
		turn.cancel()
		close(turn.done)
		d.maybePrepareBackgroundCompaction(sessionID)
	}
}

func ffiEndTurn(_ *flickrt.Fiber, daemonVal, sessionVal, messageVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).endTurnByID(flickrt.AsString(sessionVal), flickrt.AsString(messageVal))
	return flickrt.Unit
}

// settleFailedTurn is the supervisor's guarantee for a detached turn that
// ended without finish_turn (panic, defect, or interruption by a closing
// daemon scope): the turn is unregistered so `done` closes for any waiter,
// and a still-streaming draft is settled as interrupted instead of being
// left behind forever. A row finish_turn already settled is untouched.
func (d *cathedralDaemon) settleFailedTurn(sessionID, assistantID string) {
	d.endTurnByID(sessionID, assistantID)
	if d.store != nil {
		_ = d.store.recoverStreamingMessage(assistantID)
	}
}

// ffiSpawnDetachedTurn runs the Flick turn callback as a child of the
// daemon-lived server scope (the owner evidence the request fiber carries
// from `HttpServer.serve`), never of the request fiber: cancelling the HTTP
// request cannot interrupt it, while a closing server scope still does, and
// then the supervisor settles the turn. Without such an owner (direct calls
// in tests) it falls back to running inline in the caller's fiber. Returns
// whether the turn was detached.
func ffiSpawnDetachedTurn(fb *flickrt.Fiber, daemonVal, sessionVal, messageVal, callbackVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	assistantID := flickrt.AsString(messageVal)
	task := flickrt.Eff(func(child *flickrt.Fiber) flickrt.Value {
		applied := flickrt.Apply2(child, callbackVal, sessionID, assistantID)
		result := applied
		if _, isTask := applied.(flickrt.Eff); isTask {
			result = flickrt.Run(child, applied)
		}
		// The registered Flick drain (pending steer first, then the
		// persistent queue after a completed turn) launches the next turn
		// now that this one has finalized — inside this same detached
		// fiber, whose environment just ran the turn. (The supervisor
		// above only fires on failure, so it cannot drive the drain.)
		// Running it here keeps SessionTurn free of a static call cycle:
		// drain -> send_turn -> ... -> launch_turn -> drain.
		if cb := d.turnDrainCallbackValue(); cb != nil {
			drained := flickrt.Apply2(child, cb, sessionID, assistantID)
			if _, isTask := drained.(flickrt.Eff); isTask {
				return flickrt.Run(child, drained)
			}
			return drained
		}
		return result
	})
	detached := false
	func() {
		defer func() { _ = recover() }()
		owner := flickrt.ReadOwnerEvidence(fb)
		if _, noOwner := owner.(flickrt.UnitType); noOwner {
			return
		}
		supervisor := flickrt.Fn(func(_ *flickrt.Fiber, _ flickrt.Value) flickrt.Value {
			d.settleFailedTurn(sessionID, assistantID)
			return flickrt.Unit
		})
		_ = flickrt.FiberSpawn(fb, owner, supervisor, task)
		detached = true
	}()
	if detached {
		return true
	}
	_ = flickrt.Run(fb, task)
	return false
}

func (d *cathedralDaemon) turnDrainCallbackValue() flickrt.Value {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	return d.turnDrainCallback
}

// ffiRegisterTurnDrain stores the Flick post-turn drain callback
// (session id, assistant id) -> Unit; see turnDrainCallback.
func ffiRegisterTurnDrain(_ *flickrt.Fiber, daemonVal, callbackVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.turnsMu.Lock()
	d.turnDrainCallback = callbackVal
	d.turnsMu.Unlock()
	return flickrt.Unit
}

// waitTurnSlice waits up to ms milliseconds for the turn producing
// assistantID to end and reports whether it has; a turn that is not
// registered (already ended, or never began) counts as done.
func (d *cathedralDaemon) waitTurnSlice(assistantID string, ms int) bool {
	return d.waitTurnSliceContext(context.Background(), assistantID, ms)
}

// waitTurnSliceContext is waitTurnSlice with a caller context: when it is
// cancelled the slice ends early (reported as not done) so an interrupted
// fiber stops looping instead of waiting out the slice.
func (d *cathedralDaemon) waitTurnSliceContext(ctx context.Context, assistantID string, ms int) bool {
	if ms <= 0 {
		ms = 250
	}
	d.turnsMu.Lock()
	turn := d.activeTurnsByID[assistantID]
	d.turnsMu.Unlock()
	if turn == nil {
		return true
	}
	ctx = ffiCallContext(ctx)
	select {
	case <-turn.done:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return false
	}
}

// ffiWaitTurnSlice waits up to ms milliseconds for the turn producing
// assistantID to end and reports whether it has. The Flick caller loops on
// it, so an interrupted request fiber notices at the next slice boundary
// while the detached turn itself keeps running.
func ffiWaitTurnSlice(ctx context.Context, daemonVal, sessionVal, messageVal, msVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	_ = flickrt.AsString(sessionVal)
	return d.waitTurnSliceContext(ctx, flickrt.AsString(messageVal), int(flickrt.AsInt(msVal)))
}

// liveSnapshot returns the turn's latest published draft copy, if any.
func (t *activeTurn) liveSnapshot() (messageRecord, bool) {
	t.liveMu.Lock()
	defer t.liveMu.Unlock()
	if t.live == nil {
		return messageRecord{}, false
	}
	return *t.live, true
}

// activeTurnMessage returns the session's live streaming draft, when the
// active turn's row is still streaming. The in-memory snapshot published on
// the last delta wins over the throttled DB checkpoint (a reload must not
// lag behind what was already broadcast); identity fields stay with the DB
// row, which checkpoints never reparent.
func (d *cathedralDaemon) activeTurnMessage(sessionID string) (messageRecord, bool) {
	d.turnsMu.Lock()
	turn := d.activeTurns[sessionID]
	d.turnsMu.Unlock()
	if turn == nil || d.store == nil {
		return messageRecord{}, false
	}
	rec, ok, err := d.store.getMessage(turn.id)
	if err != nil || !ok || normalizeMessageStatus(rec.Status) != "streaming" {
		return messageRecord{}, false
	}
	if live, ok := turn.liveSnapshot(); ok && normalizeMessageStatus(live.Status) == "streaming" {
		live.SessionID = rec.SessionID
		live.ParentID = rec.ParentID
		live.Author = rec.Author
		live.Attachments = rec.Attachments
		live.Context = rec.Context
		live.CreatedAt = rec.CreatedAt
		return live, true
	}
	return rec, true
}

// ffiActiveTurnMessage returns the live streaming draft of the session's
// active turn, or None when no turn is running or its draft has settled.
func ffiActiveTurnMessage(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	rec, ok := takeDaemon(daemonVal).activeTurnMessage(flickrt.AsString(sessionVal))
	if !ok {
		return flickrt.None
	}
	return flickrt.Some(messageValue(rec))
}

// repairOrphanStreaming settles streaming drafts of the session whose turn
// is no longer live (the detached runner died without its supervisor
// running, or an older bug orphaned the row) with the same rules as crash
// recovery, so a draft can never stay invisible-but-streaming forever. A
// live turn's draft is never touched.
func (d *cathedralDaemon) repairOrphanStreaming(sessionID string) {
	if d.store == nil {
		return
	}
	d.turnsMu.Lock()
	liveID := ""
	if turn := d.activeTurns[sessionID]; turn != nil {
		liveID = turn.id
	}
	d.turnsMu.Unlock()
	msgs, err := d.store.listMessages(sessionID)
	if err != nil {
		return
	}
	for _, m := range msgs {
		if normalizeMessageStatus(m.Status) == "streaming" && m.ID != liveID {
			_ = d.store.recoverStreamingMessage(m.ID)
		}
	}
}

func ffiRepairOrphanStreaming(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).repairOrphanStreaming(flickrt.AsString(sessionVal))
	return flickrt.Unit
}

// ffiArmTurnCancelFinalizer registers graceful-shutdown cancellation of every
// active turn on the caller's (the server scope's) owner: when that scope
// closes, detached turns are cancelled through their Go contexts and given a
// short window to flush their final checkpoint before the store closes.
func ffiArmTurnCancelFinalizer(fb *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	finalizer := flickrt.Eff(func(_ *flickrt.Fiber) flickrt.Value {
		d.cancelAllActiveTurns(2 * time.Second)
		return flickrt.Unit
	})
	flickrt.AddFinalizer(fb, finalizer)
	return flickrt.Unit
}

func ffiTurnCancelled(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.turnsMu.Lock()
	turn := d.activeTurns[flickrt.AsString(sessionVal)]
	d.turnsMu.Unlock()
	return turn != nil && turn.ctx != nil && turn.ctx.Err() != nil
}

// ffiTurnSteered reports whether the turn that produced assistantID was
// cancelled because the user steered a new message in, rather than by the stop
// button. It is keyed by the turn's own message so a newer turn on the same
// session cannot answer for it.
func ffiTurnSteered(_ *flickrt.Fiber, daemonVal, messageVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.turnsMu.Lock()
	turn := d.activeTurnsByID[flickrt.AsString(messageVal)]
	steered := turn != nil && turn.steered
	d.turnsMu.Unlock()
	return steered
}

func stepResultValue(step llmStepData) flickrt.Value {
	calls := make([]flickrt.Value, 0, len(step.Calls))
	for _, call := range step.Calls {
		calls = append(calls, flatRecord(
			[]string{"id", "name", "arguments"},
			[]flickrt.Value{call.ID, call.Function.Name, call.Function.Arguments},
		))
	}
	toolLogs := make([]flickrt.Value, 0, len(step.ToolLogs))
	for _, log := range step.ToolLogs {
		toolLogs = append(toolLogs, toolCallValue(log))
	}
	parts := make([]flickrt.Value, 0, len(step.Parts))
	for _, part := range step.Parts {
		parts = append(parts, messagePartValue(part))
	}
	message := step.ErrorMessage
	if step.Cancelled && message == "" {
		message = "context canceled"
	}
	var cached flickrt.Value = flickrt.None
	if step.Usage.CacheReported || step.Usage.CacheReadTokens > 0 {
		cached = flickrt.Some(int32(step.Usage.CacheReadTokens))
	}
	return flatRecord(
		[]string{"cache_read_tokens", "acp_process", "acp_resumed", "thinking", "content", "tool_calls", "tool_logs", "parts", "input_tokens", "output_tokens", "cancelled", "message", "ttft_ms", "duration_ms"},
		[]flickrt.Value{cached, step.Acquisition.process, step.Acquisition.resumed, step.Thinking, step.Content, calls, toolLogs, parts, int32(step.Usage.InputTokens), int32(step.Usage.OutputTokens), step.Cancelled, message, int32(step.TtftMs), int32(step.DurationMs)},
	)
}

func toolSpecsFromValue(value flickrt.Value) []toolSpec {
	specs := []toolSpec{}
	for _, item := range valuesFromList(value) {
		rec := flickrt.AsRecord(item)
		specs = append(specs, toolSpec{
			Name:           flickrt.FieldString(rec.Get("name")),
			Description:    flickrt.FieldString(rec.Get("description")),
			ParametersJSON: flickrt.FieldString(rec.Get("parameters_json")),
		})
	}
	return specs
}

// ffiPluginBroadcastToolFinished emits the finished half of the same pair, so
// plugin tools share the UI, duration and log rules with built-ins.
func ffiPluginBroadcastToolFinished(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	callVal := rec.Get("call_id")
	toolVal := rec.Get("tool")
	detailVal := rec.Get("detail")
	statusVal := rec.Get("status")
	outputVal := rec.Get("output")
	argumentsVal := rec.Get("arguments")
	durationVal := rec.Get("duration_ms")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	callID := flickrt.AsString(callVal)
	tool := flickrt.AsString(toolVal)
	detail := flickrt.AsString(detailVal)
	status := flickrt.AsString(statusVal)
	output := flickrt.AsString(outputVal)
	arguments := flickrt.AsString(argumentsVal)
	durationMs := int64(flickrt.AsInt(durationVal))
	d.hub.broadcast(map[string]any{
		"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": tool, "detail": detail, "status": status, "output": output, "arguments": arguments, "duration_ms": durationMs,
	})
	return flickrt.Unit
}

// ffiPublishLiveDraft stores a streaming checkpoint as the live snapshot
// of its turn. The DB row is written by Flick (Storage.Messages); this is
// the in-memory half of the old ffiUpsertMessage.
func ffiPublishLiveDraft(_ *flickrt.Fiber, daemonVal, messageVal flickrt.Value) flickrt.Value {
	rec := messageFromValue(messageVal)
	takeDaemon(daemonVal).publishLiveDraft(&rec)
	return flickrt.Unit
}

// ffiBroadcastMessageCreated fans a persisted message out to the UI. The
// insert and the head move are Flick's (Storage.Messages.append_message).
func ffiBroadcastMessageCreated(_ *flickrt.Fiber, daemonVal, messageVal flickrt.Value) flickrt.Value {
	message := messageFromValue(messageVal)
	takeDaemon(daemonVal).hub.broadcast(map[string]any{
		"type":       "message_created",
		"session_id": message.SessionID,
		"message":    message,
	})
	return flickrt.Unit
}

func ffiBroadcastTurnDone(_ *flickrt.Fiber, daemonVal, sessionVal, cancelledVal, messageVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.hub.broadcast(map[string]any{
		"type":       "turn_done",
		"session_id": flickrt.AsString(sessionVal),
		"cancelled":  flickrt.AsBool(cancelledVal),
		"message":    messageFromValue(messageVal),
	})
	return flickrt.Unit
}

func ffiBroadcastToken(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	messageVal := rec.Get("message_id")
	deltaVal := rec.Get("delta")
	modelVal := rec.Get("model")
	d := takeDaemon(daemonVal)
	d.hub.broadcast(map[string]any{
		"type":       "token_delta",
		"session_id": flickrt.AsString(sessionVal),
		"message_id": flickrt.AsString(messageVal),
		"delta":      flickrt.AsString(deltaVal),
		"model":      flickrt.AsString(modelVal),
	})
	return flickrt.Unit
}

func ffiScheduleSubagentDelivery(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	time.AfterFunc(250*time.Millisecond, func() { d.maybeDeliverSubagentResults(sessionID) })
	return flickrt.Unit
}

func ffiBroadcastToolError(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	callVal := rec.Get("call_id")
	toolVal := rec.Get("tool")
	detailVal := rec.Get("detail")
	outputVal := rec.Get("output")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	callID := flickrt.AsString(callVal)
	tool := flickrt.AsString(toolVal)
	detail := flickrt.AsString(detailVal)
	output := flickrt.AsString(outputVal)
	d.hub.broadcast(map[string]any{
		"type": "tool_started", "session_id": sessionID, "call_id": callID, "tool": tool, "detail": detail,
	})
	d.hub.broadcast(map[string]any{
		"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": tool, "detail": detail, "status": "error", "output": output,
	})
	return flickrt.Unit
}

func ffiLLMStep(ctx context.Context, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	messageVal := rec.Get("message_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	thinkingVal := rec.Get("thinking")
	systemVal := rec.Get("system_prompt")
	toolsVal := rec.Get("use_tools")
	historyVal := rec.Get("history")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	messageID := flickrt.AsString(messageVal)
	history := []messageRecord{}
	for _, item := range valuesFromList(historyVal) {
		history = append(history, messageFromValue(item))
	}
	// The fiber context and the live turn's context both cancel the step:
	// either the detached turn is stopped or the calling fiber is cut.
	stepCtx := ffiCallContext(ctx)
	d.turnsMu.Lock()
	if turn := d.activeTurns[sessionID]; turn != nil && turn.id == messageID && turn.ctx != nil {
		var cancel context.CancelFunc
		stepCtx, cancel = mergeCallContexts(stepCtx, turn.ctx)
		stepCtx = context.WithValue(stepCtx, codexTurnKey{}, &turn.codex)
		defer cancel()
	}
	d.turnsMu.Unlock()
	step := d.llmStep(
		stepCtx, sessionID, messageID,
		flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsString(thinkingVal),
		flickrt.AsString(systemVal), flickrt.AsBool(toolsVal), history, nil, false, "",
	)
	return stepResultValue(step)
}

// ffiLLMStepSilent moved verbatim to ffi_plugin_llm.go (with the plugin
// `llm/complete` host service built on the same silent-step machinery);
// the `llm_step_silent` foreign declaration in Ffi.fl points there.

// nativeLoop is derived only from the current transcript tail. No state is
// shared between sessions, bots or runs. Never elevate tool output to a prompt.
type nativeLoop struct {
	period, rounds int
	blocked        map[string]bool
	final          bool
}

func loopCallKey(name, raw string) string {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var args any
	if dec.Decode(&args) == nil {
		if canonical, err := json.Marshal(args); err == nil {
			raw = string(canonical)
		}
	}
	return name + "\x00" + raw
}

type loopResult struct {
	call, status string
	output       [32]byte
}

func loopBatch(row messageRecord) map[loopResult]int {
	if row.Author != "assistant" || len(row.ToolCalls) == 0 {
		return nil
	}
	batch := make(map[loopResult]int, len(row.ToolCalls))
	for _, tc := range row.ToolCalls {
		switch tc.Tool {
		case "subagent_wait", "subagent_status", "wait", "ask_choice":
			return nil
		}
		key := loopResult{loopCallKey(tc.Tool, tc.Arguments), tc.Status, sha256.Sum256([]byte(tc.Output))}
		batch[key]++
	}
	return batch
}

func (g nativeLoop) denies(name, args string) bool {
	return g.blocked != nil && g.blocked[loopCallKey(name, args)]
}

func fullyLoopBlocked(row messageRecord) bool {
	if row.Author != "assistant" || len(row.ToolCalls) == 0 {
		return false
	}
	for _, tc := range row.ToolCalls {
		if tc.Status != "loop_blocked" {
			return false
		}
	}
	return true
}

func detectNativeLoop(history []messageRecord) nativeLoop {
	n := len(history)
	if n == 0 {
		return nativeLoop{}
	}
	// Plugin runs return a real tool result for a denied repeat. Give the
	// model another chance to choose a different call after the denial.
	if fullyLoopBlocked(history[n-1]) {
		if n > 1 && fullyLoopBlocked(history[n-2]) {
			return nativeLoop{final: true}
		}
		// Keep the entire pattern blocked even if the model retries only A of A/B.
		n--
	}
	if n < 5 {
		return nativeLoop{}
	}
	// Newest first. Compare multisets, preserving duplicate calls and the
	// association between each call and its result. Bound work to 14 batches.
	var tail []map[loopResult]int
	for i := n - 1; i >= 0 && len(tail) < 14; i-- {
		batch := loopBatch(history[i])
		if batch == nil {
			break
		}
		tail = append(tail, batch)
	}
	for period := 1; period <= 4; period++ {
		threshold := 3 * period
		if period == 1 {
			threshold = 5
		}
		matched := period
		for matched < len(tail) && maps.Equal(tail[matched], tail[matched-period]) {
			matched++
		}
		if matched < threshold {
			continue
		}
		g := nativeLoop{period: period, rounds: matched, blocked: map[string]bool{}, final: matched >= threshold+2}
		for _, batch := range tail[:period] {
			for key := range batch {
				g.blocked[key.call] = true
			}
		}
		return g
	}
	return nativeLoop{}
}

func (g nativeLoop) steer(prompt string) string {
	if g.final {
		return prompt + "\nRepeated actions continued after a loop warning. Answer now from the evidence, explain any gaps and do not request tools."
	}
	if g.period == 0 {
		return prompt
	}
	return prompt + fmt.Sprintf("\nThe last %d tool batches repeated a %d-batch pattern with unchanged results. Review the arguments and results already in the transcript. Do not repeat that pattern. Choose a different approach or answer from the evidence.", g.rounds, g.period)
}

// One window per active turn, including when an ACP transport is reused.
// MCP can issue concurrent calls. Never hold the mutex across tool execution.
type mcpLoopGuard struct {
	mu   sync.Mutex
	rows []messageRecord
}

func (g *mcpLoopGuard) record(tc toolCallLog) nativeLoop {
	if len(g.rows) == 14 {
		copy(g.rows, g.rows[1:])
		g.rows = g.rows[:13]
	}
	g.rows = append(g.rows, messageRecord{Author: "assistant", ToolCalls: []toolCallLog{tc}})
	return detectNativeLoop(g.rows)
}
func (g *mcpLoopGuard) before(name, args string) (nativeLoop, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	guard := detectNativeLoop(g.rows)
	if guard.final {
		return guard, true
	}
	if !guard.denies(name, args) {
		return guard, false
	}
	return g.record(toolCallLog{Tool: name, Status: "loop_blocked"}), true
}
func (g *mcpLoopGuard) after(name, args, out string, extra any) nativeLoop {
	raw, _ := json.Marshal(extra)
	digest := sha256.Sum256([]byte(out))
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.record(toolCallLog{Tool: name, Arguments: args, Output: fmt.Sprintf("%x%x", digest, sha256.Sum256(raw))})
}
