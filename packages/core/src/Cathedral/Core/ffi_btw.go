package main

import (
	"context"
	"flick.app/flickrt"
)

// Side chat (`/btw`): a short read-only question answered beside the main
// turn. The registry mirrors activeTurns but is fully separate — a btw
// cancellation can never reach the main turn's context, a btw step never
// checkpoints a draft row, and its deltas travel as `btw_*` events instead
// of the main feed's `token_delta`/`thinking_delta`.

type btwTurn struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// ensureBtwMapsLocked lazily creates the registry maps; unit-test daemons
// are built as struct literals without them. Caller must hold btwMu.
func (d *cathedralDaemon) ensureBtwMapsLocked() {
	if d.btwTurns == nil {
		d.btwTurns = map[string]*btwTurn{}
	}
	if d.btwTurnsByID == nil {
		d.btwTurnsByID = map[string]*btwTurn{}
	}
}

// beginBtw registers a new side-chat run for the session, cancelling the
// previous one (its loop observes the cancelled context and stops), and
// announces `btw_started`.
func (d *cathedralDaemon) beginBtw(sessionID, btwID, question string) {
	ctx, cancel := context.WithCancel(context.Background())
	turn := &btwTurn{id: btwID, ctx: withCodexTurn(ctx), cancel: cancel, done: make(chan struct{})}
	d.btwMu.Lock()
	d.ensureBtwMapsLocked()
	prev := d.btwTurns[sessionID]
	if prev != nil {
		delete(d.btwTurnsByID, prev.id)
	}
	d.btwTurns[sessionID] = turn
	d.btwTurnsByID[btwID] = turn
	d.btwMu.Unlock()
	if prev != nil {
		prev.cancel()
	}
	d.hub.broadcast(map[string]any{
		"type":       "btw_started",
		"session_id": sessionID,
		"btw_id":     btwID,
		"question":   question,
	})
}

// endBtw unregisters the side-chat run and closes its done channel exactly
// once (the loser of a double-end finds nothing registered).
func (d *cathedralDaemon) endBtw(sessionID, btwID string) {
	d.btwMu.Lock()
	turn := d.btwTurnsByID[btwID]
	if turn != nil {
		delete(d.btwTurnsByID, btwID)
		if d.btwTurns[sessionID] == turn {
			delete(d.btwTurns, sessionID)
		}
	}
	d.btwMu.Unlock()
	if turn != nil {
		turn.cancel()
		close(turn.done)
	}
}

// cancelBtw cancels the session's current side-chat run, if any. The
// cancelled `btw_done` is broadcast immediately so the overlay stops even
// when the loop is still unwinding its current step; the loop's own final
// broadcast repeats the same terminal state harmlessly.
func (d *cathedralDaemon) cancelBtw(sessionID string) bool {
	d.btwMu.Lock()
	turn := d.btwTurns[sessionID]
	d.btwMu.Unlock()
	if turn == nil {
		return false
	}
	turn.cancel()
	d.hub.broadcast(map[string]any{
		"type":       "btw_done",
		"session_id": sessionID,
		"btw_id":     turn.id,
		"status":     "cancelled",
		"text":       "",
	})
	return true
}

// btwCancelled reports whether the run identified by btwID has been
// cancelled or superseded (superseded runs leave the registry, which the
// loop reads as cancelled and stops at its next boundary).
func (d *cathedralDaemon) btwCancelled(btwID string) bool {
	d.btwMu.Lock()
	turn := d.btwTurnsByID[btwID]
	d.btwMu.Unlock()
	return turn == nil || turn.ctx.Err() != nil
}

// btwContext returns the run's context for its provider steps.
func (d *cathedralDaemon) btwContext(btwID string) context.Context {
	d.btwMu.Lock()
	turn := d.btwTurnsByID[btwID]
	d.btwMu.Unlock()
	if turn != nil && turn.ctx != nil {
		return turn.ctx
	}
	return context.Background()
}

func ffiBeginBtw(_ *flickrt.Fiber, daemonVal, sessionVal, btwVal, questionVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).beginBtw(
		flickrt.AsString(sessionVal),
		flickrt.AsString(btwVal),
		flickrt.AsString(questionVal),
	)
	return flickrt.Unit
}

func ffiEndBtw(_ *flickrt.Fiber, daemonVal, sessionVal, btwVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).endBtw(flickrt.AsString(sessionVal), flickrt.AsString(btwVal))
	return flickrt.Unit
}

func ffiCancelBtw(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).cancelBtw(flickrt.AsString(sessionVal))
}

func ffiBtwCancelled(_ *flickrt.Fiber, daemonVal, btwVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).btwCancelled(flickrt.AsString(btwVal))
}

// ffiLLMStepBtw is the side-chat provider step: same native step machinery
// as the main turn, addressed by btwID so deltas, usage recording and
// checkpointing stay off the main feed and out of the messages table.
func ffiLLMStepBtw(ctx context.Context, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	btwVal := rec.Get("btw_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	thinkingVal := rec.Get("thinking")
	systemVal := rec.Get("system_prompt")
	toolsVal := rec.Get("use_tools")
	specsVal := rec.Get("tools")
	historyVal := rec.Get("history")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	btwID := flickrt.AsString(btwVal)
	history := []messageRecord{}
	for _, item := range valuesFromList(historyVal) {
		history = append(history, messageFromValue(item))
	}
	// Either the fiber or the btw run's own cancellation stops the step.
	runCtx := d.btwContext(btwID)
	stepCtx, cancel := mergeCallContexts(ctx, runCtx)
	if turn, ok := runCtx.Value(codexTurnKey{}).(*codexTurn); ok {
		stepCtx = context.WithValue(stepCtx, codexTurnKey{}, turn)
	}
	defer cancel()
	step := d.llmStep(
		stepCtx, sessionID, btwID,
		flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsString(thinkingVal),
		flickrt.AsString(systemVal), flickrt.AsBool(toolsVal), history,
		toolSpecsFromValue(specsVal), true, btwID,
	)
	return stepResultValue(step)
}

func ffiBroadcastBtwDone(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	btwVal := rec.Get("btw_id")
	statusVal := rec.Get("status")
	textVal := rec.Get("text")
	takeDaemon(daemonVal).hub.broadcast(map[string]any{
		"type":       "btw_done",
		"session_id": flickrt.AsString(sessionVal),
		"btw_id":     flickrt.AsString(btwVal),
		"status":     flickrt.AsString(statusVal),
		"text":       flickrt.AsString(textVal),
	})
	return flickrt.Unit
}

func ffiBroadcastBtwError(_ *flickrt.Fiber, daemonVal, sessionVal, btwVal, errorVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).hub.broadcast(map[string]any{
		"type":       "btw_error",
		"session_id": flickrt.AsString(sessionVal),
		"btw_id":     flickrt.AsString(btwVal),
		"error":      flickrt.AsString(errorVal),
	})
	return flickrt.Unit
}

func ffiBroadcastBtwTool(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	btwVal := rec.Get("btw_id")
	callVal := rec.Get("call_id")
	toolVal := rec.Get("tool")
	detailVal := rec.Get("detail")
	statusVal := rec.Get("status")
	outputVal := rec.Get("output")
	durationVal := rec.Get("duration_ms")
	takeDaemon(daemonVal).hub.broadcast(map[string]any{
		"type":        "btw_tool",
		"session_id":  flickrt.AsString(sessionVal),
		"btw_id":      flickrt.AsString(btwVal),
		"call_id":     flickrt.AsString(callVal),
		"tool":        flickrt.AsString(toolVal),
		"detail":      flickrt.AsString(detailVal),
		"status":      flickrt.AsString(statusVal),
		"output":      flickrt.AsString(outputVal),
		"duration_ms": int64(flickrt.AsInt(durationVal)),
	})
	return flickrt.Unit
}
