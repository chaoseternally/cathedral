package main

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The checkpoint/recovery tests run against a real SQLite file with the same
// columns the Go store touches (the production DDL is Flick's Schema.fl).
func newCheckpointTestStore(t *testing.T) *sqliteStore {
	t.Helper()
	store, err := newSQLiteStore(filepath.Join(t.TempDir(), "checkpoint.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.close() })
	ddl := []string{
		"CREATE TABLE sessions ( id TEXT PRIMARY KEY, workspace TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', role_snapshot_json TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', thinking_by_model_json TEXT NOT NULL DEFAULT '{}', acp_session_id TEXT NOT NULL DEFAULT '', acp_synced_head_id TEXT NOT NULL DEFAULT '', active_head_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '' )",
		"CREATE TABLE messages ( id TEXT PRIMARY KEY, session_id TEXT NOT NULL, parent_id TEXT NOT NULL DEFAULT '', author TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', content TEXT NOT NULL DEFAULT '', tool_calls_json TEXT NOT NULL DEFAULT '', attachments_json TEXT NOT NULL DEFAULT '', context_json TEXT NOT NULL DEFAULT '', parts_json TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '', ttft_ms INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'done' )",
	}
	for _, stmt := range ddl {
		if _, err := store.db.Exec(stmt); err != nil {
			t.Fatalf("create schema: %v", err)
		}
	}
	return store
}

func seedCheckpointSession(t *testing.T, store *sqliteStore, headID string) {
	t.Helper()
	if _, err := store.db.Exec(
		"INSERT INTO sessions(id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at) VALUES(?,?,?,?,?,?,?,?)",
		"ses_1", "ws", "t", "fake", "fake-default", "{}", headID, "2026-01-01T00:00:00Z",
	); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := store.insertMessage(messageRecord{
		ID: "msg_user", SessionID: "ses_1", ParentID: "", Author: "user",
		Content: "hello", CreatedAt: "2026-01-01T00:00:01Z", Status: "done",
	}); err != nil {
		t.Fatalf("insert user message: %v", err)
	}
}

func draftMessage(status, content string) messageRecord {
	return messageRecord{
		ID: "msg_asst", SessionID: "ses_1", ParentID: "msg_user", Author: "assistant",
		Model: "fake-default", Content: content, CreatedAt: "2026-01-01T00:00:02Z", Status: status,
	}
}

func findMessage(t *testing.T, store *sqliteStore, id string) (messageRecord, bool) {
	t.Helper()
	m, ok, err := store.getMessage(id)
	if err != nil {
		t.Fatalf("get message %s: %v", id, err)
	}
	return m, ok
}

func TestSynchronousFullPragma(t *testing.T) {
	store := newCheckpointTestStore(t)
	var mode int
	if err := store.db.QueryRow("PRAGMA synchronous").Scan(&mode); err != nil {
		t.Fatalf("pragma synchronous: %v", err)
	}
	if mode != 2 {
		t.Fatalf("synchronous = %d, want 2 (FULL)", mode)
	}
}

func TestUpsertMessageCheckpointsWithoutDuplicating(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")

	draft := draftMessage("streaming", "")
	if err := store.upsertMessage(draft); err != nil {
		t.Fatalf("insert draft: %v", err)
	}
	checkpoint := draft
	checkpoint.Content = "partial answer"
	checkpoint.Thinking = "thinking so far"
	checkpoint.CreatedAt = "2026-01-01T00:09:09Z"
	checkpoint.ToolCalls = []toolCallLog{{CallID: "call_1", Tool: "shell", Status: "ok", Output: "done output"}}
	if err := store.upsertMessage(checkpoint); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	msgs, err := store.listMessages("ses_1")
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("want user + one assistant row, got %d messages", len(msgs))
	}
	got, _ := findMessage(t, store, "msg_asst")
	if got.Status != "streaming" || got.Content != "partial answer" || got.Thinking != "thinking so far" {
		t.Fatalf("checkpoint not applied: %+v", got)
	}
	if got.ParentID != "msg_user" || got.CreatedAt != draft.CreatedAt {
		t.Fatalf("identity fields must survive checkpoints: parent=%q created=%q", got.ParentID, got.CreatedAt)
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].Status != "ok" {
		t.Fatalf("tool calls not checkpointed: %+v", got.ToolCalls)
	}
	// The head stays on the user message while streaming.
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil || sess.ActiveHeadID != "msg_user" {
		t.Fatalf("head must stay on user while streaming: %+v err=%v", sess, err)
	}

	final := checkpoint
	final.Status = "done"
	final.Content = "final answer"
	if err := store.upsertMessage(final); err != nil {
		t.Fatalf("final upsert: %v", err)
	}
	msgs, _ = store.listMessages("ses_1")
	if len(msgs) != 2 {
		t.Fatalf("final upsert duplicated the row: %d messages", len(msgs))
	}
	got, _ = findMessage(t, store, "msg_asst")
	if got.Status != "done" || got.Content != "final answer" {
		t.Fatalf("final upsert not applied: %+v", got)
	}
}

func TestCheckpointStreamingMergesPriorSteps(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	d := &cathedralDaemon{store: store}

	prior := draftMessage("streaming", "step one")
	prior.Parts = []messagePartRecord{{PartType: "text", Text: "step one"}}
	prior.ToolCalls = []toolCallLog{{CallID: "call_1", Tool: "read", Status: "ok", Output: "ok"}}
	if err := store.upsertMessage(prior); err != nil {
		t.Fatalf("seed prior checkpoint: %v", err)
	}

	base := d.streamingBase("msg_asst")
	if base == nil {
		t.Fatal("streaming base snapshot missing")
	}
	d.checkpointStreaming(base, "thought two", "step two", stepPartRecords("thought two", "step two"), nil)

	got, _ := findMessage(t, store, "msg_asst")
	if got.Content != "step one\nstep two" {
		t.Fatalf("content merge = %q, want prior step preserved", got.Content)
	}
	if got.Thinking != "thought two" {
		t.Fatalf("thinking merge = %q", got.Thinking)
	}
	if len(got.Parts) != 3 {
		t.Fatalf("parts merge = %d parts, want prior part plus step parts: %+v", len(got.Parts), got.Parts)
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].CallID != "call_1" {
		t.Fatalf("prior tool logs must survive a streaming checkpoint: %+v", got.ToolCalls)
	}
	if got.Status != "streaming" {
		t.Fatalf("status = %q, want streaming", got.Status)
	}
}

func TestRecoverInterruptedTurnsNonEmpty(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")

	draft := draftMessage("streaming", "partial answer")
	draft.Thinking = "hmm"
	draft.ToolCalls = []toolCallLog{
		{CallID: "call_ok", Tool: "read", Status: "ok", Output: "fine"},
		{CallID: "call_run", Tool: "shell", Detail: "sleep 60", Status: "running"},
		{CallID: "call_blank", Tool: "grep", Status: ""},
		{CallID: "call_partial", Tool: "shell", Status: "running", Output: "half output"},
	}
	draft.Parts = []messagePartRecord{
		{PartType: "text", Text: "partial answer"},
		{PartType: "tools", ToolCalls: draft.ToolCalls},
	}
	if err := store.upsertMessage(draft); err != nil {
		t.Fatalf("seed streaming draft: %v", err)
	}

	if err := store.recoverInterruptedTurns(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	got, ok := findMessage(t, store, "msg_asst")
	if !ok {
		t.Fatal("recovered draft was deleted")
	}
	if got.Status != "interrupted" {
		t.Fatalf("status = %q, want interrupted", got.Status)
	}
	if got.Content != "partial answer" || got.Thinking != "hmm" {
		t.Fatalf("progress lost in recovery: %+v", got)
	}
	byCall := map[string]toolCallLog{}
	for _, call := range got.ToolCalls {
		byCall[call.CallID] = call
	}
	if byCall["call_ok"].Status != "ok" || byCall["call_ok"].Output != "fine" {
		t.Fatalf("finished call changed: %+v", byCall["call_ok"])
	}
	for _, id := range []string{"call_run", "call_blank"} {
		if byCall[id].Status != "error" || byCall[id].Output != "interrupted: daemon restarted" {
			t.Fatalf("unfinished call %s not closed: %+v", id, byCall[id])
		}
	}
	if byCall["call_partial"].Status != "error" || byCall["call_partial"].Output != "half output" {
		t.Fatalf("running call with output must close as error keeping output: %+v", byCall["call_partial"])
	}
	for _, part := range got.Parts {
		if part.PartType != "tools" {
			continue
		}
		for _, call := range part.ToolCalls {
			if call.CallID == "call_run" && (call.Status != "error" || call.Output != "interrupted: daemon restarted") {
				t.Fatalf("parts tool call not closed: %+v", call)
			}
		}
	}
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil {
		t.Fatalf("load session: %v", err)
	}
	if sess.ActiveHeadID != "msg_asst" {
		t.Fatalf("head = %q, want recovered draft to take over from its parent", sess.ActiveHeadID)
	}
	// The interrupted message rejoins the active branch (next turn context).
	d := &cathedralDaemon{store: store}
	branch := d.activeBranchMessages("ses_1", sess.ActiveHeadID)
	ids := make([]string, 0, len(branch))
	for _, m := range branch {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "msg_user,msg_asst" {
		t.Fatalf("active branch after recovery = %v, want [msg_user msg_asst]", ids)
	}
}

func TestRecoverInterruptedTurnsProgressOnlyInToolCalls(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	draft := draftMessage("streaming", "")
	draft.ToolCalls = []toolCallLog{{CallID: "call_1", Tool: "shell", Status: "running"}}
	if err := store.upsertMessage(draft); err != nil {
		t.Fatalf("seed draft: %v", err)
	}
	if err := store.recoverInterruptedTurns(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	got, ok := findMessage(t, store, "msg_asst")
	if !ok || got.Status != "interrupted" {
		t.Fatalf("tool-only progress must recover as interrupted, got ok=%v status=%q", ok, got.Status)
	}
}

func TestRecoverInterruptedTurnsDeletesEmptyDraft(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	if err := store.upsertMessage(draftMessage("streaming", "")); err != nil {
		t.Fatalf("seed empty draft: %v", err)
	}
	if err := store.recoverInterruptedTurns(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if _, ok := findMessage(t, store, "msg_asst"); ok {
		t.Fatal("empty streaming draft must be deleted")
	}
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil || sess.ActiveHeadID != "msg_user" {
		t.Fatalf("head must stay on user for an empty draft: %+v err=%v", sess, err)
	}
}

func TestRecoverInterruptedTurnsHeadElsewhereStays(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_elsewhere")
	draft := draftMessage("streaming", "partial")
	if err := store.upsertMessage(draft); err != nil {
		t.Fatalf("seed draft: %v", err)
	}
	if err := store.recoverInterruptedTurns(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	got, ok := findMessage(t, store, "msg_asst")
	if !ok || got.Status != "interrupted" {
		t.Fatalf("draft must become interrupted, got ok=%v status=%q", ok, got.Status)
	}
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil || sess.ActiveHeadID != "msg_elsewhere" {
		t.Fatalf("head elsewhere must not move: %+v err=%v", sess, err)
	}
}

func TestRecoverInterruptedTurnsLeavesSettledRowsAlone(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	done := draftMessage("done", "finished")
	if err := store.upsertMessage(done); err != nil {
		t.Fatalf("seed done: %v", err)
	}
	cancelled := draftMessage("cancelled", "stopped")
	cancelled.ID = "msg_cancelled"
	cancelled.ParentID = "msg_user"
	if err := store.upsertMessage(cancelled); err != nil {
		t.Fatalf("seed cancelled: %v", err)
	}
	if err := store.recoverInterruptedTurns(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if got, _ := findMessage(t, store, "msg_asst"); got.Status != "done" || got.Content != "finished" {
		t.Fatalf("done row changed: %+v", got)
	}
	if got, _ := findMessage(t, store, "msg_cancelled"); got.Status != "cancelled" {
		t.Fatalf("cancelled row changed: %+v", got)
	}
}

func TestMessageStatusDefaultsToDone(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")

	legacy := draftMessage("", "legacy")
	legacy.ID = "msg_legacy"
	if err := store.insertMessage(legacy); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	if got, _ := findMessage(t, store, "msg_legacy"); got.Status != "done" {
		t.Fatalf("empty status reads as %q, want done", got.Status)
	}

	// A row written before the column existed: insert without the column.
	if _, err := store.db.Exec(
		"INSERT INTO messages(id, session_id, parent_id, author, content, created_at) VALUES('msg_old', 'ses_1', 'msg_user', 'assistant', 'old', '2026-01-01T00:00:03Z')",
	); err != nil {
		t.Fatalf("insert pre-column row: %v", err)
	}
	if got, _ := findMessage(t, store, "msg_old"); got.Status != "done" {
		t.Fatalf("pre-column row reads as %q, want done", got.Status)
	}

	// Empty string stored by hand still normalizes on read.
	if _, err := store.db.Exec("UPDATE messages SET status = '' WHERE id = 'msg_old'"); err != nil {
		t.Fatalf("blank status: %v", err)
	}
	if got, _ := findMessage(t, store, "msg_old"); got.Status != "done" {
		t.Fatalf("blank status reads as %q, want done", got.Status)
	}
}

// --- Detached turn lifecycle: active-turn hydration, orphan repair and the
// supervisor settle that guarantees `end_turn` for background turns. ---

func newTurnTestDaemon(store *sqliteStore) *cathedralDaemon {
	return &cathedralDaemon{
		store:           store,
		activeTurns:     map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
	}
}

func registerLiveTurn(d *cathedralDaemon, sessionID, assistantID string) *activeTurn {
	ctx, cancel := context.WithCancel(context.Background())
	turn := &activeTurn{id: assistantID, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	d.turnsMu.Lock()
	d.activeTurns[sessionID] = turn
	d.activeTurnsByID[assistantID] = turn
	d.turnsMu.Unlock()
	return turn
}

func TestActiveTurnMessageReturnsLiveDraft(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	if err := store.upsertMessage(draftMessage("streaming", "half-way")); err != nil {
		t.Fatalf("seed draft: %v", err)
	}
	d := newTurnTestDaemon(store)

	if _, ok := d.activeTurnMessage("ses_1"); ok {
		t.Fatal("no live turn must report no active turn")
	}
	registerLiveTurn(d, "ses_1", "msg_asst")
	rec, ok := d.activeTurnMessage("ses_1")
	if !ok || rec.ID != "msg_asst" || rec.Content != "half-way" || rec.Status != "streaming" {
		t.Fatalf("live draft not returned: ok=%v rec=%+v", ok, rec)
	}

	// Once the draft settles, it is ordinary history, not an active turn.
	settled := draftMessage("done", "finished")
	if err := store.upsertMessage(settled); err != nil {
		t.Fatalf("settle draft: %v", err)
	}
	if _, ok := d.activeTurnMessage("ses_1"); ok {
		t.Fatal("settled draft must not report as an active turn")
	}
}

func TestPublishStreamingOverlaysLiveSnapshotWithoutDBWrite(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	d := newTurnTestDaemon(store)
	registerLiveTurn(d, "ses_1", "msg_asst")

	prior := draftMessage("streaming", "step one")
	prior.Parts = []messagePartRecord{{PartType: "text", Text: "step one"}}
	prior.ToolCalls = []toolCallLog{{CallID: "call_1", Tool: "read", Status: "ok", Output: "ok"}}
	if err := store.upsertMessage(prior); err != nil {
		t.Fatalf("seed prior checkpoint: %v", err)
	}

	base := d.streamingBase("msg_asst")
	if base == nil {
		t.Fatal("streaming base snapshot missing")
	}
	// Publish the next step's progress without a DB checkpoint: a reload
	// snapshot must already contain it, while the row stays untouched.
	d.publishStreaming(base, "thought two", "step two", stepPartRecords("thought two", "step two"), nil)

	row, _, err := store.getMessage("msg_asst")
	if err != nil {
		t.Fatalf("get row: %v", err)
	}
	if row.Content != "step one" {
		t.Fatalf("publish must not write the DB, row content = %q", row.Content)
	}

	got, ok := d.activeTurnMessage("ses_1")
	if !ok {
		t.Fatal("live snapshot must be returned as the active turn")
	}
	if got.Content != "step one\nstep two" || got.Thinking != "thought two" {
		t.Fatalf("snapshot merge lost progress: content=%q thinking=%q", got.Content, got.Thinking)
	}
	if len(got.Parts) != 3 {
		t.Fatalf("snapshot parts = %d, want prior part plus step parts: %+v", len(got.Parts), got.Parts)
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].CallID != "call_1" {
		t.Fatalf("prior tool logs must survive the snapshot: %+v", got.ToolCalls)
	}
	if got.ParentID != prior.ParentID || got.CreatedAt != prior.CreatedAt || got.SessionID != prior.SessionID {
		t.Fatalf("identity fields must stay with the DB row: %+v", got)
	}
}

func TestPublishLiveDraftCloneIsolation(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	d := newTurnTestDaemon(store)
	turn := registerLiveTurn(d, "ses_1", "msg_asst")

	rec := draftMessage("streaming", "original")
	rec.ToolCalls = []toolCallLog{{CallID: "call_1", Tool: "read", Status: "ok", Output: "orig"}}
	rec.Parts = []messagePartRecord{{PartType: "tools", ToolCalls: []toolCallLog{{CallID: "call_1", Tool: "read", Status: "ok", Output: "orig"}}}}
	d.publishLiveDraft(&rec)

	// Producer-side mutation after publication must not rewrite the snapshot.
	rec.Content = "mutated"
	rec.ToolCalls[0].Output = "mutated"
	rec.Parts[0].ToolCalls[0].Output = "mutated"

	snap, ok := turn.liveSnapshot()
	if !ok {
		t.Fatal("snapshot missing")
	}
	if snap.Content != "original" || snap.ToolCalls[0].Output != "orig" || snap.Parts[0].ToolCalls[0].Output != "orig" {
		t.Fatalf("published snapshot mutated through shared slices: %+v", snap)
	}
}

func TestPublishLiveDraftConcurrentPublishAndRead(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	d := newTurnTestDaemon(store)
	turn := registerLiveTurn(d, "ses_1", "msg_asst")
	if err := store.upsertMessage(draftMessage("streaming", "seed")); err != nil {
		t.Fatalf("seed draft: %v", err)
	}

	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				rec := draftMessage("streaming", "progress")
				rec.Parts = []messagePartRecord{{PartType: "text", Text: "progress"}}
				d.publishLiveDraft(&rec)
				_, _ = turn.liveSnapshot()
				_, _ = d.activeTurnMessage("ses_1")
			}
		}()
	}
	wg.Wait()

	final := draftMessage("streaming", "final")
	d.publishLiveDraft(&final)
	snap, ok := turn.liveSnapshot()
	if !ok || snap.Content != "final" {
		t.Fatalf("final snapshot = %+v ok=%v, want final publish", snap, ok)
	}
}

func TestRepairOrphanStreamingSettlesOrphanOnly(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	d := newTurnTestDaemon(store)

	orphan := draftMessage("streaming", "orphaned progress")
	orphan.ID = "msg_orphan"
	if err := store.upsertMessage(orphan); err != nil {
		t.Fatalf("seed orphan: %v", err)
	}
	live := draftMessage("streaming", "still running")
	if err := store.upsertMessage(live); err != nil {
		t.Fatalf("seed live draft: %v", err)
	}
	registerLiveTurn(d, "ses_1", "msg_asst")

	d.repairOrphanStreaming("ses_1")

	gotOrphan, ok := findMessage(t, store, "msg_orphan")
	if !ok || gotOrphan.Status != "interrupted" {
		t.Fatalf("orphan must settle as interrupted, got ok=%v status=%q", ok, gotOrphan.Status)
	}
	if gotLive, _ := findMessage(t, store, "msg_asst"); gotLive.Status != "streaming" {
		t.Fatalf("live draft must stay streaming, got %q", gotLive.Status)
	}
}

func TestWaitTurnSliceReportsCompletion(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	d := newTurnTestDaemon(store)

	if !d.waitTurnSlice("msg_missing", 10) {
		t.Fatal("an unregistered turn counts as done")
	}
	turn := registerLiveTurn(d, "ses_1", "msg_asst")
	if d.waitTurnSlice("msg_asst", 20) {
		t.Fatal("a running turn must not report done")
	}
	d.endTurnByID("ses_1", "msg_asst")
	select {
	case <-turn.done:
	default:
		t.Fatal("endTurnByID must close the turn's done channel")
	}
	if !d.waitTurnSlice("msg_asst", 10) {
		t.Fatal("an ended turn must report done")
	}
	// Idempotent: a second end (supervisor after finish_turn) must not panic.
	d.endTurnByID("ses_1", "msg_asst")
}

func TestSettleFailedTurnInterruptsDraftAndUnregisters(t *testing.T) {
	store := newCheckpointTestStore(t)
	seedCheckpointSession(t, store, "msg_user")
	draft := draftMessage("streaming", "partial")
	draft.ToolCalls = []toolCallLog{{CallID: "call_run", Tool: "shell", Status: "running"}}
	if err := store.upsertMessage(draft); err != nil {
		t.Fatalf("seed draft: %v", err)
	}
	d := newTurnTestDaemon(store)
	registerLiveTurn(d, "ses_1", "msg_asst")

	d.settleFailedTurn("ses_1", "msg_asst")

	got, ok := findMessage(t, store, "msg_asst")
	if !ok || got.Status != "interrupted" {
		t.Fatalf("failed detached turn must settle interrupted, got ok=%v status=%q", ok, got.Status)
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].Status != "error" {
		t.Fatalf("running call must close as error: %+v", got.ToolCalls)
	}
	sess, err := store.getSession("ses_1")
	if err != nil || sess == nil || sess.ActiveHeadID != "msg_asst" {
		t.Fatalf("settled draft must take over the head from its parent: %+v err=%v", sess, err)
	}
	if !d.waitTurnSlice("msg_asst", 10) {
		t.Fatal("settled turn must report done to waiters")
	}

	// Settling twice (supervisor + a late finish path) stays harmless.
	d.settleFailedTurn("ses_1", "msg_asst")
	if got, _ := findMessage(t, store, "msg_asst"); got.Status != "interrupted" {
		t.Fatalf("second settle changed the row: %q", got.Status)
	}
}

func TestWaitTurnSliceTimesOutPromptly(t *testing.T) {
	d := newTurnTestDaemon(newCheckpointTestStore(t))
	registerLiveTurn(d, "ses_1", "msg_asst")
	started := time.Now()
	if d.waitTurnSlice("msg_asst", 30) {
		t.Fatal("running turn reported done")
	}
	if elapsed := time.Since(started); elapsed < 25*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("slice wait out of bounds: %v", elapsed)
	}
}
