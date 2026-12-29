package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flick.app/flickrt"
)

func queueRef(kind, target string) struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
} {
	return struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}{Kind: kind, Target: target}
}

func TestSessionQueueStoreCRUDOrderAndTake(t *testing.T) {
	store := &cathedralDaemon{}

	first, err := store.enqueueSessionQueueItem(sessionQueueRecord{
		SessionID: "ses_1", Content: "first",
		AttachmentIDs: []string{"att_1"},
		Skills:        []string{"review"},
		References: []struct {
			Kind   string `json:"kind"`
			Target string `json:"target"`
		}{queueRef("file", "a.txt")},
	})
	if err != nil {
		t.Fatalf("enqueue first: %v", err)
	}
	if first.Position != 1 || first.Content != "first" || len(first.AttachmentIDs) != 1 ||
		len(first.Skills) != 1 || len(first.References) != 1 || first.References[0].Kind != "file" {
		t.Fatalf("stored first = %+v", first)
	}
	second, err := store.enqueueSessionQueueItem(sessionQueueRecord{SessionID: "ses_1", Content: "second"})
	if err != nil {
		t.Fatalf("enqueue second: %v", err)
	}
	if second.Position != 2 {
		t.Fatalf("second position = %d, want 2", second.Position)
	}

	items, err := store.listSessionQueueItems("ses_1")
	if err != nil || len(items) != 2 || items[0].ID != first.ID || items[1].ID != second.ID {
		t.Fatalf("list = %+v err=%v", items, err)
	}

	// Take is the drain primitive: head out, exactly once.
	taken, ok, err := store.takeFirstSessionQueueItem("ses_1")
	if err != nil || !ok || taken.ID != first.ID {
		t.Fatalf("take = %+v ok=%v err=%v", taken, ok, err)
	}
	items, _ = store.listSessionQueueItems("ses_1")
	if len(items) != 1 || items[0].ID != second.ID {
		t.Fatalf("after take list = %+v", items)
	}

	deleted, err := store.deleteSessionQueueItem("ses_1", second.ID)
	if err != nil || !deleted {
		t.Fatalf("delete = %v err=%v", deleted, err)
	}
	deleted, err = store.deleteSessionQueueItem("ses_1", second.ID)
	if err != nil || deleted {
		t.Fatalf("second delete = %v err=%v, want false", deleted, err)
	}
}

func TestSessionQueueClearedWithSession(t *testing.T) {
	store := &cathedralDaemon{}
	if _, err := store.enqueueSessionQueueItem(sessionQueueRecord{SessionID: "ses_1", Content: "queued"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	store.clearSessionQueue("ses_1")
	items, err := store.listSessionQueueItems("ses_1")
	if err != nil || len(items) != 0 {
		t.Fatalf("queue after session delete = %+v err=%v, want empty", items, err)
	}
	if err := store.clearSessionQueue("ses_1"); err != nil {
		t.Fatalf("clear on empty queue: %v", err)
	}
}

func TestSteerModesNativeIdleBusyAndACP(t *testing.T) {
	newDaemon := func() (*cathedralDaemon, *activeTurn) {
		d, _ := newCancelTestDaemon(t.TempDir())
		return d, registerLiveTurn(d, "ses_1", "msg_asst")
	}
	req := func(content string) *steerRequest {
		return &steerRequest{Content: content, AttachmentIDs: []string{}, Skills: []string{}}
	}

	// Native, no tool in flight: the generation is interrupted at once so
	// the loop can stop softly with its partial work, and the steer waits
	// in the pending slot for the post-turn drain.
	d, turn := newDaemon()
	if _, active := d.queueSteer("ses_1", req("native idle"), steerCancelIfIdle); !active {
		t.Fatal("native idle steer: no active turn reported")
	}
	select {
	case <-turn.ctx.Done():
	default:
		t.Fatal("native idle steer did not cancel the turn context")
	}
	if !d.steerPending("ses_1") || !turn.steered {
		t.Fatal("native idle steer: payload not pending / turn not marked steered")
	}
	taken, ok := d.takeSteer("ses_1")
	if !ok || taken.Content != "native idle" {
		t.Fatalf("takeSteer = %+v ok=%v", taken, ok)
	}
	if _, ok := d.takeSteer("ses_1"); ok {
		t.Fatal("takeSteer returned the payload twice")
	}

	// Native with a tool running: no cancellation — the tool finishes and
	// the loop notices the pending steer between steps instead.
	d, turn = newDaemon()
	turn.toolsRunning.Add(1)
	if _, active := d.queueSteer("ses_1", req("native busy"), steerCancelIfIdle); !active {
		t.Fatal("native busy steer: no active turn reported")
	}
	select {
	case <-turn.ctx.Done():
		t.Fatal("native busy steer cancelled the turn under a running tool")
	default:
	}
	if !d.steerPending("ses_1") {
		t.Fatal("native busy steer: payload not pending")
	}

	// ACP: cancel always, even with work in flight — the provider-side
	// cancel drain preserves the final tool/thinking frames.
	d, turn = newDaemon()
	turn.toolsRunning.Add(1)
	if _, active := d.queueSteer("ses_1", req("acp steer"), steerCancelAlways); !active {
		t.Fatal("acp steer: no active turn reported")
	}
	select {
	case <-turn.ctx.Done():
	default:
		t.Fatal("acp steer did not cancel the turn context")
	}

	// No active turn: nothing is parked — the caller launches it fresh.
	d, _ = newDaemon()
	d.endTurnByID("ses_1", "msg_asst")
	if _, active := d.queueSteer("ses_1", req("idle"), steerCancelAlways); active {
		t.Fatal("idle steer reported an active turn")
	}
	if d.steerPending("ses_1") {
		t.Fatal("idle steer parked a payload with no turn to drain it")
	}
}

func TestQueueSteerFFIJSONRoundTrip(t *testing.T) {
	d, _ := newCancelTestDaemon(t.TempDir())
	registerLiveTurn(d, "ses_1", "msg_asst")
	handle := putHandle(d)
	payload := `{"content":"via ffi","attachment_ids":["att_1"],"skills":["review"],"references":[{"kind":"file","target":"a.txt"}]}`
	if !flickrt.AsBool(ffiQueueSteer(nil, handle, "ses_1", payload, int32(steerNeverCancel))) {
		t.Fatal("ffiQueueSteer reported no active turn")
	}
	got := ffiTakeSteer(nil, handle, "ses_1")
	if flickrt.IsNone(got) {
		t.Fatal("ffiTakeSteer returned None after queueSteer")
	}
	raw := flickrt.AsString(flickrt.UnwrapSome(got))
	for _, want := range []string{`"content":"via ffi"`, `"att_1"`, `"review"`, `"a.txt"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("takeSteer payload %s missing %s", raw, want)
		}
	}
	if !flickrt.IsNone(ffiTakeSteer(nil, handle, "ses_1")) {
		t.Fatal("ffiTakeSteer second call not None")
	}
	if !flickrt.IsNone(ffiActiveTurnID(nil, handle, "ses_1")) != true {
		t.Fatal("active turn id missing while turn runs")
	}
	if got := flickrt.AsString(flickrt.UnwrapSome(ffiActiveTurnID(nil, handle, "ses_1"))); got != "msg_asst" {
		t.Fatalf("active turn id = %q", got)
	}
}

func TestBroadcastQueueUpdatedCarriesItems(t *testing.T) {
	d, events := newCancelTestDaemon(t.TempDir())
	handle := putHandle(d)
	ffiBroadcastQueueUpdated(nil, handle, "ses_1", `[{"id":"queue_1","content":"hi"}]`)
	ev := collectEvent(t, events, "queue_updated")
	if ev["session_id"] != "ses_1" {
		t.Fatalf("session_id = %v", ev["session_id"])
	}
	items, _ := ev["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v, want one item", ev["items"])
	}
}

func TestCancelTurnWaitBlocksUntilFinalization(t *testing.T) {
	d, _ := newCancelTestDaemon(t.TempDir())
	turn := registerLiveTurn(d, "ses_1", "msg_asst")
	handle := putHandle(d)

	done := make(chan flickrt.Value, 1)
	go func() {
		done <- ffiCancelTurn(nil, handle, "ses_1", trueValue(), trueValue())
	}()

	// The wait must hold until finish_turn unregisters the turn (its
	// `done` closes in endTurnByID after the reply is persisted and the
	// head advanced) — starting the next turn earlier orphaned the
	// cancelled reply off the active branch.
	select {
	case <-done:
		t.Fatal("ffiCancelTurn(wait) returned before the turn finalized")
	case <-time.After(150 * time.Millisecond):
	}
	if !turn.steered {
		t.Fatal("cancel with steer=true did not mark the turn steered")
	}
	d.endTurnByID("ses_1", "msg_asst")
	select {
	case v := <-done:
		if !flickrt.AsBool(v) {
			t.Fatal("ffiCancelTurn reported not cancelled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ffiCancelTurn(wait) never returned after finalization")
	}
}

func trueValue() flickrt.Value { return true }

// TestACPCancelDrainPreservesLateFrames drives the exact mechanism the
// cancel path in streamACP now uses: after the prompt wait is cancelled,
// the drain wait runs with the turn's onUpdate handler, so tool/thinking/
// text frames the agent emits while cancelling land in the tracker and
// the accumulated buffers instead of being dropped with a nil handler.
func TestACPCancelDrainPreservesLateFrames(t *testing.T) {
	d := &cathedralDaemon{
		hub:             newWSHub(),
		activeTurns:     map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
	}
	s := newDispatchTestSession()
	s.acpSessionID = "acp_1"
	s.ensureDispatch()
	defer close(s.msgCh)
	defer close(s.doneCh)

	tracker := newACPToolTracker(d, "ses_1")
	var fullThought, full strings.Builder
	var frameNano atomic.Int64
	frameNano.Store(time.Now().UnixNano())
	onUpdate := d.makeACPUpdateHandler(acpSinkDeps{
		d: d, s: s, sessionID: "ses_1", provider: "opencode-acp", model: "m",
		tracker:     tracker,
		checkpoint:  func(bool) {},
		onUsage:     func(providerUsage) {},
		onThinking:  func(string) {},
		onDelta:     func(string) {},
		fullThought: &fullThought,
		full:        &full,
		unknownSeen: map[string]bool{},
		lastFrame:   &frameNano,
	})

	const promptID = 77
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.msgCh <- agyRPCMessage{Method: "session/update", Params: map[string]any{
			"sessionId": "acp_1",
			"update": map[string]any{
				"sessionUpdate": "agent_thought_chunk",
				"content":       map[string]any{"type": "text", "text": "late thinking"},
			},
		}}
		s.msgCh <- agyRPCMessage{Method: "session/update", Params: map[string]any{
			"sessionId": "acp_1",
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_1",
				"kind":          "execute",
				"title":         "bash",
				"status":        "completed",
				"content": []any{map[string]any{
					"type":    "content",
					"content": map[string]any{"type": "text", "text": "late output"},
				}},
			},
		}}
		s.msgCh <- agyRPCMessage{Method: "session/update", Params: map[string]any{
			"sessionId": "acp_1",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "late text"},
			},
		}}
		s.msgCh <- agyRPCMessage{ID: promptID, Result: map[string]any{"stopReason": "cancelled"}}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := s.waitForResponse(ctx, promptID, onUpdate, func(_ context.Context, msg agyRPCMessage) {
		// No agent requests are expected in this drain; answer unsupported
		// without touching stdin (nil in the fake session would panic on
		// the permission path, which is fine: it never fires here).
		_ = msg
	})
	if err != nil {
		t.Fatalf("drain wait: %v", err)
	}
	if !strings.Contains(fullThought.String(), "late thinking") {
		t.Fatalf("thinking lost in drain: %q", fullThought.String())
	}
	if !strings.Contains(full.String(), "late text") {
		t.Fatalf("content lost in drain: %q", full.String())
	}
	found := false
	for _, log := range tracker.finishAll(true) {
		if log.CallID == "call_1" && strings.Contains(log.Output, "late output") {
			found = true
		}
	}
	if !found {
		t.Fatalf("tool call lost in drain: %+v", tracker.snapshotLogs())
	}
}

func TestSteerIsolationAndConcurrentForce(t *testing.T) {
	var s steerStore
	user := steerKey{"p", "bots", "chat", "user"}
	system := user
	system.source = "system"
	var second string
	for _, text := range []string{"A", "B", "C"} {
		v, _, _ := s.apply(user, "enqueue", "", sessionQueueRecord{Content: text})
		if text == "B" {
			second = v.ID
		}
	}
	s.apply(system, "enqueue", "", sessionQueueRecord{Content: "hidden"})
	for _, other := range []steerKey{system, {"other", "bots", "chat", "user"}, {"p", "other", "chat", "user"}, chatQueue("chat")} {
		if _, _, ok := s.apply(other, "force", second, sessionQueueRecord{}); ok {
			t.Fatal("cross-scope claim")
		}
	}
	done := make(chan bool, 2)
	for range 2 {
		go func() {
			v, _, ok := s.apply(user, "force", second, sessionQueueRecord{})
			done <- ok && v.Content == "B"
		}()
	}
	if <-done == <-done {
		t.Fatal("expected one winner")
	}
	if s.correct(user, nativeLoop{period: 1, rounds: 5}, "original") == "original" {
		t.Fatal("no correction")
	}
	_, q, _ := s.apply(user, "list", "", sessionQueueRecord{})
	if len(q) != 2 || q[0].Content != "A" || q[1].Content != "C" {
		t.Fatal(q)
	}
	s.apply(user, "clear", "", sessionQueueRecord{})
	_, q, _ = s.apply(system, "list", "", sessionQueueRecord{})
	if len(q) != 1 || q[0].Content != "hidden" {
		t.Fatal(q)
	}
}

func TestMCPGuardPerTurn(t *testing.T) {
	var g mcpLoopGuard
	for i := 1; i <= 5; i++ {
		guard := g.after("grep", "{}", "same", nil)
		if (guard.period > 0) != (i == 5) {
			t.Fatal(i)
		}
	}
	if _, ok := g.before("read", "{}"); ok {
		t.Fatal("unrelated action denied")
	}
	if guard, ok := g.before("grep", "{}"); !ok || guard.final {
		t.Fatal("first denial")
	}
	if guard, ok := g.before("grep", "{}"); !ok || !guard.final {
		t.Fatal("persistent loop")
	}
	var fresh mcpLoopGuard
	for i := 0; i < 25; i++ {
		if fresh.after("grep", "{}", string(rune('a'+i)), nil).period > 0 {
			t.Fatal("progress blocked")
		}
	}
}

func TestSteerRestoreClaim(t *testing.T) {
	var s steerStore
	key := steerKey{"p", "bots", "session", "user"}
	var id string
	for _, text := range []string{"A", "B", "C"} {
		item, _, _ := s.apply(key, "enqueue", "", sessionQueueRecord{Content: text})
		if text == "B" {
			id = item.ID
		}
	}
	item, _, ok := s.apply(key, "force", id, sessionQueueRecord{})
	if !ok {
		t.Fatal("claim failed")
	}
	if _, _, ok = s.apply(key, "restore", "", item); !ok {
		t.Fatal("restore failed")
	}
	if _, _, ok = s.apply(key, "restore", "", item); ok {
		t.Fatal("duplicate restore accepted")
	}
	_, q, _ := s.apply(key, "list", "", sessionQueueRecord{})
	if len(q) != 3 || q[0].Content != "A" || q[1].ID != id || q[2].Content != "C" {
		t.Fatal(q)
	}
}
