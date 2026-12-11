package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func newDispatchTestSession() *agyACPSession {
	return &agyACPSession{
		provider: "opencode-acp",
		msgCh:    make(chan agyRPCMessage, 32),
		doneCh:   make(chan struct{}),
	}
}

func TestDispatchRoutesResponsesAndBaseUpdates(t *testing.T) {
	s := newDispatchTestSession()
	s.ensureDispatch()
	defer close(s.msgCh)
	defer close(s.doneCh)

	var mu sync.Mutex
	var updates []map[string]any
	restore := s.setBaseHandlers(func(params map[string]any) {
		mu.Lock()
		updates = append(updates, params)
		mu.Unlock()
	}, nil)
	defer restore()

	s.msgCh <- agyRPCMessage{Method: "session/update", Params: map[string]any{
		"update": map[string]any{"sessionUpdate": "usage_update"},
	}}
	// Let the dispatch loop consume the update under the base handler
	// before waitForResponse installs its nil override.
	time.Sleep(50 * time.Millisecond)
	go func() {
		time.Sleep(30 * time.Millisecond)
		s.msgCh <- agyRPCMessage{ID: float64(7), Result: map[string]any{"stopReason": "end_turn"}}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := s.waitForResponse(ctx, 7, nil, nil)
	if err != nil {
		t.Fatalf("waitForResponse: %v", err)
	}
	if res["stopReason"] != "end_turn" {
		t.Fatalf("unexpected response: %v", res)
	}
	// A response that lands before its waiter registers is buffered.
	s.msgCh <- agyRPCMessage{ID: float64(9), Result: map[string]any{"ok": true}}
	time.Sleep(30 * time.Millisecond)
	res, err = s.waitForResponse(ctx, 9, nil, nil)
	if err != nil {
		t.Fatalf("waitForResponse pending: %v", err)
	}
	if res["ok"] != true {
		t.Fatalf("unexpected pending response: %v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(updates) != 1 {
		t.Fatalf("expected 1 base-handler update, got %d", len(updates))
	}
}

func seedSyntheticSession(t *testing.T, store *sqliteStore) {
	t.Helper()
	seedCheckpointSession(t, store, "msg_asst")
	if _, err := store.db.Exec("UPDATE sessions SET provider='opencode-acp', model='m1' WHERE id='ses_1'"); err != nil {
		t.Fatalf("provider update: %v", err)
	}
	if err := store.insertMessage(messageRecord{
		ID: "msg_asst", SessionID: "ses_1", ParentID: "msg_user", Author: "assistant",
		Model: "m1", Content: "first answer", CreatedAt: "2026-01-01T00:00:03Z", Status: "done",
	}); err != nil {
		t.Fatalf("insert assistant: %v", err)
	}
}

func newSyntheticTestDaemon(store *sqliteStore) *cathedralDaemon {
	return &cathedralDaemon{
		store:           store,
		hub:             newWSHub(),
		activeTurns:     map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
		acpSessions:     map[string]*agyACPSession{},
	}
}

func wakeFrame(text string) agyRPCMessage {
	return agyRPCMessage{Method: "session/update", Params: map[string]any{
		"sessionId": "acp_root",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": text},
		},
	}}
}

func waitForSyntheticMessage(t *testing.T, store *sqliteStore, wantStatus string) messageRecord {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		msgs, err := store.listMessages("ses_1")
		if err == nil {
			for _, m := range msgs {
				if m.Author == "assistant" && m.ID != "msg_asst" && m.Status == wantStatus {
					return m
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("synthetic message with status %q never landed", wantStatus)
	return messageRecord{}
}

func TestSyntheticTurnCreatedFromWakeFrame(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedSyntheticSession(t, store)
	d := newSyntheticTestDaemon(store)
	s := newDispatchTestSession()
	s.acpSessionID = "acp_root"
	d.bindIdleSession(s, "ses_1")
	s.syntheticQuiet = 150 * time.Millisecond
	s.syntheticMaxTurn = 5 * time.Second
	defer close(s.msgCh)
	defer close(s.doneCh)

	s.msgCh <- wakeFrame("wake text")

	final := waitForSyntheticMessage(t, store, "done")
	if !strings.Contains(final.Content, "wake text") {
		t.Fatalf("synthetic content = %q, want wake text", final.Content)
	}
	if final.ParentID != "msg_asst" {
		t.Fatalf("synthetic parent = %q, want previous assistant", final.ParentID)
	}
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil || sess.ActiveHeadID != final.ID {
		t.Fatalf("head = %+v, want synthetic id %q", sess, final.ID)
	}
	if _, synced := store.getSessionACPState("ses_1"); synced != final.ID {
		t.Fatalf("acp watermark = %q, want synthetic id %q", synced, final.ID)
	}
	// The hook is enqueued right after the final upsert; poll briefly.
	var hooks []pendingHook
	hookDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(hookDeadline) {
		got, herr := store.takePendingHooks()
		if herr == nil && len(got) > 0 {
			hooks = got
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(hooks) != 1 {
		t.Fatalf("pending hooks = %v, want exactly 1", hooks)
	}
	if !strings.Contains(hooks[0].Payload, "wake text") || !strings.Contains(hooks[0].Payload, `"session_id":"ses_1"`) {
		t.Fatalf("hook payload = %q", hooks[0].Payload)
	}
}

func TestSyntheticQuarantineAfterUserCancel(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedSyntheticSession(t, store)
	d := newSyntheticTestDaemon(store)
	s := newDispatchTestSession()
	s.acpSessionID = "acp_root"
	d.bindIdleSession(s, "ses_1")
	s.syntheticQuiet = 150 * time.Millisecond
	s.syntheticMaxTurn = 5 * time.Second
	defer close(s.msgCh)
	defer close(s.doneCh)

	s.msgCh <- wakeFrame("first wake")
	// Let the synthetic turn materialize, then cancel it like the UI stop.
	deadline := time.Now().Add(2 * time.Second)
	for {
		msgs, err := store.listMessages("ses_1")
		if err == nil {
			for _, m := range msgs {
				if m.Author == "assistant" && m.ID != "msg_asst" && strings.Contains(m.Content, "first wake") {
					goto materialized
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("synthetic turn never materialized")
		}
		time.Sleep(20 * time.Millisecond)
	}
materialized:
	if _, ok := d.cancelActiveTurn("ses_1", false); !ok {
		t.Fatal("expected an active synthetic turn to cancel")
	}
	cancelled := waitForSyntheticMessage(t, store, "cancelled")
	if !strings.Contains(cancelled.Content, "[остановлено]") {
		t.Fatalf("cancelled content = %q, want stopped marker", cancelled.Content)
	}

	// Further provider frames are quarantined until the next user prompt:
	// no second synthetic message may appear.
	s.msgCh <- wakeFrame("second wake")
	time.Sleep(400 * time.Millisecond)
	msgs, err := store.listMessages("ses_1")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, "second wake") {
			t.Fatalf("quarantined wake frame leaked into a message: %+v", m)
		}
	}
}

func TestPendingHookQueueRoundtrip(t *testing.T) {
	store := newCheckpointTestStore(t)
	if err := store.enqueuePendingHook("ses_1", `{"session_id":"ses_1"}`); err != nil {
		t.Fatalf("enqueue 1: %v", err)
	}
	if err := store.enqueuePendingHook("ses_2", `{"session_id":"ses_2"}`); err != nil {
		t.Fatalf("enqueue 2: %v", err)
	}
	hooks, err := store.takePendingHooks()
	if err != nil || len(hooks) != 2 {
		t.Fatalf("take = %v, err=%v", hooks, err)
	}
	if hooks[0].SessionID != "ses_1" || hooks[1].SessionID != "ses_2" {
		t.Fatalf("order broken: %+v", hooks)
	}
	again, err := store.takePendingHooks()
	if err != nil || len(again) != 0 {
		t.Fatalf("second take = %v, err=%v (want empty)", again, err)
	}
}
