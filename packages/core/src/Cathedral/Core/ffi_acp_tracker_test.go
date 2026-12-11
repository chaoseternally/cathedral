package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func newTrackerForTest() *acpToolTracker {
	d := &cathedralDaemon{
		hub:              newWSHub(),
		activeTurns:      map[string]*activeTurn{},
		activeTurnsByID:  map[string]*activeTurn{},
	}
	return newACPToolTracker(d, "ses_1")
}

func toolFrame(callID, kind, title, status, output string, extra map[string]any) map[string]any {
	upd := map[string]any{
		"toolCallId": callID,
		"kind":       kind,
		"title":      title,
		"status":     status,
	}
	for k, v := range extra {
		upd[k] = v
	}
	if output != "" {
		upd["content"] = []any{
			map[string]any{
				"type":    "content",
				"content": map[string]any{"type": "text", "text": output},
			},
		}
	}
	return upd
}

func TestTrackerSubagentTypeCreatesForegroundTaskAndBindsChild(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.handleToolUpdate(toolFrame("call_1", "other", "Task", "in_progress", "", map[string]any{
		"rawInput": map[string]any{"subagent_type": "explore", "description": "look around", "prompt": "scan"},
	}), "")

	task := tracker.taskForCall("call_1")
	if task == nil {
		t.Fatal("subagent_type input must create a task")
	}
	if task.background {
		t.Fatal("no background flag: task must stay foreground")
	}
	if task.title != "look around" {
		t.Fatalf("task title = %q, want description", task.title)
	}

	// Foreground subagents get no receipt: the first child chunk must bind.
	tracker.appendChildText("ses_child", "child finding")
	if task.sessionID != "ses_child" {
		t.Fatalf("child session not bound to task, sessionID=%q", task.sessionID)
	}
	state := tracker.byID["call_1"]
	if state == nil || !strings.Contains(state.log.Output, "child finding") {
		t.Fatalf("child text must land in the task row, state=%+v", state)
	}
	if !tracker.hasOpenWork() {
		t.Fatal("open foreground task must count as open work")
	}
}

func TestTrackerReceiptTextUpgradesOpenTask(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.handleToolUpdate(toolFrame("call_1", "agent", "scout", "in_progress", "", map[string]any{
		"rawInput": map[string]any{"agent": "explore", "description": "scout"},
	}), "")

	if got := acpBackgroundReceiptText(`{"sessionID":"ses_bg","status":"running"}`); got != "ses_bg" {
		t.Fatalf("JSON receipt = %q, want ses_bg", got)
	}
	if got := acpBackgroundReceiptText("the sessionID: ses_bg came from a log line"); got != "" {
		t.Fatalf("bare sessionID prose must not read as receipt, got %q", got)
	}

	tracker.noteBackgroundReceipt("ses_bg")
	task := tracker.taskForCall("call_1")
	if task == nil || !task.background || task.sessionID != "ses_bg" {
		t.Fatalf("receipt must upgrade+bind the open task: %+v", task)
	}
	if !tracker.hasOpenBackground() {
		t.Fatal("receipt-bound task must count as open background")
	}
}

func TestTrackerHasOpenWorkTracksUnfinishedTools(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.handleToolUpdate(toolFrame("call_1", "execute", "bash", "in_progress", "", nil), "")
	if !tracker.hasOpenWork() {
		t.Fatal("running tool must count as open work")
	}
	tracker.handleToolUpdate(toolFrame("call_1", "execute", "bash", "completed", "done", nil), "")
	if tracker.hasOpenWork() {
		t.Fatal("completed tool with no tasks must not count as open work")
	}
}

func TestTrackerNonPrefixOutputAppendsChunks(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.handleToolUpdate(toolFrame("call_1", "execute", "bash", "in_progress", "", nil), "")
	tracker.handleToolUpdate(toolFrame("call_1", "execute", "bash", "in_progress", "line1", nil), "")
	tracker.handleToolUpdate(toolFrame("call_1", "execute", "bash", "in_progress", "line2", nil), "")

	state := tracker.byID["call_1"]
	if state == nil || state.log.Output != "line1line2" {
		t.Fatalf("incremental chunks must append, output=%q", state.log.Output)
	}

	tracker.handleToolUpdate(toolFrame("call_1", "execute", "bash", "completed", "line1line2line3", nil), "")
	if state.log.Output != "line1line2line3" || !state.finished {
		t.Fatalf("terminal cumulative output must win: output=%q finished=%v", state.log.Output, state.finished)
	}
}

func TestTrackerChildWithoutParentTaskGetsSyntheticRow(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.appendChildText("ses_orphan_child", "orphan steps")

	task := tracker.taskBySession["ses_orphan_child"]
	if task == nil {
		t.Fatal("unparented child session must open a synthetic task")
	}
	state := tracker.byID[task.callID]
	if state == nil || !strings.Contains(state.log.Output, "orphan steps") {
		t.Fatalf("child text must land in the synthetic row: %+v", state)
	}
	if !tracker.hasOpenWork() {
		t.Fatal("synthetic open task must count as open work")
	}

	tracker.endTask(task, "ok")
	if tracker.hasOpenWork() {
		t.Fatal("ended synthetic task must clear open work")
	}
}

func TestTrackerTaskTitleBindsBeforeRawInput(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.handleToolUpdate(toolFrame("call_task", "other", "Task", "in_progress", "", nil), "")
	tracker.appendChildText("ses_task_child", "step 1")

	if len(tracker.order) != 1 || tracker.order[0] != "call_task" {
		t.Fatalf("expected child to bind to existing Task tool without synthetic row, order=%v", tracker.order)
	}
	if task := tracker.taskBySession["ses_task_child"]; task == nil || task.callID != "call_task" {
		t.Fatalf("expected ses_task_child bound to call_task, got %+v", task)
	}
}

func TestAwaitBackgroundSettleWaitsFollowUpGraceAfterTaskEnds(t *testing.T) {
	s := &agyACPSession{
		provider: "opencode",
		msgCh:    make(chan agyRPCMessage, 4),
	}
	pending := true
	followUpPending := true
	var got []string

	go func() {
		time.Sleep(25 * time.Millisecond)
		// Task ends first: pending becomes false, followUpPending stays true.
		s.msgCh <- agyRPCMessage{
			Method: "session/update",
			Params: map[string]any{"kind": "task_done"},
		}
		// Parent answer arrives after normal settle (40ms) but before followUpGrace (250ms).
		time.Sleep(80 * time.Millisecond)
		s.msgCh <- agyRPCMessage{
			Method: "session/update",
			Params: map[string]any{"kind": "parent_answer"},
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := s.awaitBackgroundSettle(
		ctx,
		40*time.Millisecond,
		250*time.Millisecond,
		time.Second,
		0,
		func() bool { return pending },
		func() bool { return followUpPending },
		nil,
		nil,
		func(params map[string]any) {
			kind, _ := params["kind"].(string)
			got = append(got, kind)
			if kind == "task_done" {
				pending = false
			}
			if kind == "parent_answer" {
				followUpPending = false
			}
		},
		nil,
	)
	if err != nil {
		t.Fatalf("awaitBackgroundSettle failed: %v", err)
	}
	if len(got) != 2 || got[0] != "task_done" || got[1] != "parent_answer" {
		t.Fatalf("expected both task_done and parent_answer, got %v", got)
	}
}

func TestAwaitBackgroundSettlePollsDuringSilence(t *testing.T) {
	s := &agyACPSession{
		provider: "opencode",
		msgCh:    make(chan agyRPCMessage),
	}
	pending := true
	polls := 0
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	err := s.awaitBackgroundSettle(
		ctx,
		25*time.Millisecond,
		0,
		500*time.Millisecond,
		20*time.Millisecond,
		func() bool { return pending },
		nil,
		func() {
			polls++
			if polls >= 2 {
				pending = false
			}
		},
		func() {
			t.Fatal("onIdle must not fire when onPoll clears pending")
		},
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("awaitBackgroundSettle failed: %v", err)
	}
	if polls < 2 {
		t.Fatalf("expected at least 2 poll ticks, got %d", polls)
	}
}
