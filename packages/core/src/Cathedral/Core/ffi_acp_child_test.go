package main

import (
	"strings"
	"testing"
)

// Broadcast assertions are state-only: wsHub fans out over flickrt.Value
// sockets with no subscriber channel to capture frames from in a hermetic
// test, so these tests assert tracker/session state instead.

func childTaskTracker(t *testing.T) (*acpToolTracker, *acpTaskState) {
	t.Helper()
	tracker := newTrackerForTest()
	tracker.rootACPSessionID = "ses_root"
	tracker.handleToolUpdate(toolFrame("call_1", "agent", "scout", "in_progress", "", map[string]any{
		"rawInput": map[string]any{"agent": "explore", "description": "scout around"},
	}), "")
	task := tracker.taskForCall("call_1")
	if task == nil {
		t.Fatal("agent call must create a task")
	}
	tracker.bindTaskSession(task, "ses_child")
	return tracker, task
}

func TestEnsureChildBindCreatesRuntime(t *testing.T) {
	tracker, task := childTaskTracker(t)

	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("bindTaskSession must create the child runtime")
	}
	if task.sessionID != "ses_child" {
		t.Fatalf("task not bound, sessionID=%q", task.sessionID)
	}
	snap := child.snapshot()
	if snap.ID != "ses_child" || snap.ParentSessionID != "ses_root" {
		t.Fatalf("snapshot ids = %q/%q, want ses_child/ses_root", snap.ID, snap.ParentSessionID)
	}
	if snap.CallID != "call_1" || snap.Title != "scout around" {
		t.Fatalf("snapshot link = call %q title %q, want call_1/scout around", snap.CallID, snap.Title)
	}
	if snap.Status != "running" || snap.StartedAt == "" || snap.EndedAt != "" {
		t.Fatalf("snapshot state = status %q started %q ended %q, want running/started/no end", snap.Status, snap.StartedAt, snap.EndedAt)
	}
	if child.StartedAt.IsZero() {
		t.Fatal("child StartedAt must be set on creation")
	}

	// ensureChild is idempotent and keeps the original start time.
	again := tracker.ensureChild("ses_child", "call_1", "scout around", "", "")
	if again != child {
		t.Fatal("ensureChild must return the existing runtime")
	}
	if len(tracker.childOrder) != 1 {
		t.Fatalf("childOrder = %v, want exactly one entry", tracker.childOrder)
	}
}

func TestAppendChildTextAccumulatesRuntimeAndSummary(t *testing.T) {
	tracker, task := childTaskTracker(t)

	tracker.appendChildText("ses_child", "hello ")
	tracker.appendChildText("ses_child", "world")

	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("child runtime missing after appendChildText")
	}
	if child.Text != "hello world" {
		t.Fatalf("runtime Text = %q, want %q", child.Text, "hello world")
	}
	if got := task.summary.String(); got != "hello world" {
		t.Fatalf("parent summary = %q, want %q", got, "hello world")
	}
	state := tracker.byID["call_1"]
	if state == nil || !strings.Contains(state.log.Output, "hello world") {
		t.Fatalf("child text must still land in the task row: %+v", state)
	}
}

func TestAppendChildThinkingDoesNotTouchSummary(t *testing.T) {
	tracker, task := childTaskTracker(t)
	tracker.appendChildText("ses_child", "finding")

	before := task.summary.String()
	tracker.appendChildThinking("ses_child", "pondering ")
	tracker.appendChildThinking("ses_child", "more")

	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("child runtime missing after appendChildThinking")
	}
	if child.Thinking != "pondering more" {
		t.Fatalf("runtime Thinking = %q, want %q", child.Thinking, "pondering more")
	}
	if child.Text != "finding" {
		t.Fatalf("thinking must not pollute runtime Text, got %q", child.Text)
	}
	if got := task.summary.String(); got != before {
		t.Fatalf("thinking must not touch parent summary: before %q after %q", before, got)
	}
	if state := tracker.byID["call_1"]; state != nil && strings.Contains(state.log.Output, "pondering") {
		t.Fatalf("thinking must not land in the task row output: %q", state.log.Output)
	}
}

func TestHandleChildToolUpdateRecordsRuntimeTool(t *testing.T) {
	tracker, task := childTaskTracker(t)

	tracker.handleChildToolUpdate("ses_child", map[string]any{
		"toolCallId": "tool_1",
		"kind":       "read",
		"title":      "read file",
		"status":     "completed",
	})
	tracker.handleChildToolUpdate("ses_child", map[string]any{
		"toolCallId": "tool_2",
		"kind":       "execute",
		"title":      "run tests",
		"status":     "in_progress",
	})

	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("child runtime missing after handleChildToolUpdate")
	}
	tool := child.Tools["tool_1"]
	if tool == nil {
		t.Fatalf("runtime tool_1 missing, tools=%v", child.Tools)
	}
	if tool.Title != "read file" || tool.Status != "ok" {
		t.Fatalf("tool_1 = title %q status %q, want read file/ok", tool.Title, tool.Status)
	}
	if running := child.Tools["tool_2"]; running == nil || running.Status != "running" {
		t.Fatalf("tool_2 = %+v, want running", running)
	}
	if len(child.ToolOrder) != 2 || child.ToolOrder[0] != "tool_1" || child.ToolOrder[1] != "tool_2" {
		t.Fatalf("ToolOrder = %v, want [tool_1 tool_2]", child.ToolOrder)
	}
	// Existing summary-line behavior is preserved.
	if !strings.Contains(task.summary.String(), "→ read file (completed)") {
		t.Fatalf("summary line missing: %q", task.summary.String())
	}
	snap := child.snapshot()
	if len(snap.Tools) != 2 || snap.Tools[0].CallID != "tool_1" || snap.Tools[0].Status != "ok" {
		t.Fatalf("snapshot tools = %+v", snap.Tools)
	}
}

func TestEndTaskFinishesChildOnce(t *testing.T) {
	tracker, task := childTaskTracker(t)
	tracker.appendChildText("ses_child", "done soon")

	tracker.endTask(task, "ok")
	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("child runtime missing")
	}
	if child.Status != "completed" {
		t.Fatalf("child Status = %q, want completed", child.Status)
	}
	if child.EndedAt.IsZero() {
		t.Fatal("child EndedAt must be set once finished")
	}
	snap := child.snapshot()
	if snap.Status != "completed" || snap.EndedAt == "" {
		t.Fatalf("snapshot = status %q ended %q, want completed/set", snap.Status, snap.EndedAt)
	}

	endedAt := child.EndedAt
	tracker.endTask(task, "error")
	if child.Status != "completed" || !child.EndedAt.Equal(endedAt) {
		t.Fatalf("second endTask must be idempotent: status=%q endedAt changed=%v", child.Status, !child.EndedAt.Equal(endedAt))
	}
	tracker.finishChild(child, "failed")
	if child.Status != "completed" || !child.EndedAt.Equal(endedAt) {
		t.Fatal("finishChild must be idempotent once terminal")
	}
}

func TestFinishAllMarksRunningChildInterrupted(t *testing.T) {
	tracker, task := childTaskTracker(t)
	_ = task
	tracker.appendChildText("ses_child", "still working")

	tracker.finishAll(false)
	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("child runtime missing")
	}
	if child.Status != "interrupted" || child.EndedAt.IsZero() {
		t.Fatalf("child = status %q endedAt zero %v, want interrupted/set", child.Status, child.EndedAt.IsZero())
	}
}

func TestRecordChildUsage(t *testing.T) {
	tracker, _ := childTaskTracker(t)

	tracker.recordChildUsage("ses_child", map[string]any{
		"used": float64(4200),
		"size": float64(200000),
	})
	child := tracker.children["ses_child"]
	if child == nil {
		t.Fatal("child runtime missing")
	}
	if child.UsedTokens != 4200 || child.ContextSize != 200000 {
		t.Fatalf("child usage = used %d size %d, want 4200/200000", child.UsedTokens, child.ContextSize)
	}

	used, size := acpUsageNumbers(map[string]any{
		"usage": map[string]any{"inputTokens": float64(10), "outputTokens": float64(5)},
		"size":  1000,
	})
	if used != 10 || size != 1000 {
		t.Fatalf("acpUsageNumbers nested = %d/%d, want 10/1000", used, size)
	}
}

func TestHandleCompactionUpdateRoot(t *testing.T) {
	tracker := newTrackerForTest()

	if !tracker.handleCompactionUpdate(map[string]any{
		"sessionUpdate": "compaction_update",
		"compactionId":  "c1",
		"status":        "in_progress",
		"summary":       "partial",
	}, "") {
		t.Fatal("root compaction update must be checkpoint-significant")
	}
	state := tracker.byID["acp-compaction:c1"]
	if state == nil {
		t.Fatal("compaction must open the synthetic tool row")
	}
	if state.log.Tool != "think" || state.log.Detail != "Compact context" {
		t.Fatalf("synthetic tool = %q/%q, want think/Compact context", state.log.Tool, state.log.Detail)
	}
	if state.finished || state.log.Output != "partial" || state.log.Status != "running" {
		t.Fatalf("running compaction = finished %v output %q status %q", state.finished, state.log.Output, state.log.Status)
	}

	tracker.handleCompactionSummaryChunk(map[string]any{
		"compactionId": "c1",
		"content":      map[string]any{"type": "text", "text": "more"},
	}, "")
	if state.log.Output != "partialmore" {
		t.Fatalf("summary chunk must append, output = %q", state.log.Output)
	}

	if !tracker.handleCompactionUpdate(map[string]any{
		"compactionId": "c1",
		"status":       "completed",
		"summary": []any{
			map[string]any{"type": "text", "text": "final"},
			map[string]any{"content": map[string]any{"type": "text", "text": "summary"}},
		},
	}, "") {
		t.Fatal("completed compaction must be checkpoint-significant")
	}
	if !state.finished || state.log.Status != "ok" {
		t.Fatalf("completed compaction = finished %v status %q, want true/ok", state.finished, state.log.Status)
	}
	if state.log.Output != "final\nsummary" {
		t.Fatalf("completed output = %q, want block-joined summary", state.log.Output)
	}
}

func TestHandleCompactionUpdateChildIsBroadcastOnly(t *testing.T) {
	tracker := newTrackerForTest()
	if tracker.handleCompactionUpdate(map[string]any{
		"compactionId": "c9",
		"status":       "completed",
		"summary":      "child summary",
	}, "ses_child") {
		t.Fatal("child compaction must not checkpoint the parent turn")
	}
	if _, exists := tracker.byID["acp-compaction:c9"]; exists {
		t.Fatal("child compaction must not open a parent synthetic tool row")
	}
}

func TestACPCompactionTextShapes(t *testing.T) {
	cases := map[string]any{
		"plain":         "text",
		"textField":     map[string]any{"text": "a"},
		"contentText":   map[string]any{"content": map[string]any{"type": "text", "text": "b"}},
		"contentString": map[string]any{"content": "c"},
		"blocks": []any{
			map[string]any{"text": "x"},
			"y",
			map[string]any{"content": map[string]any{"text": "z"}},
		},
		"other": float64(3),
	}
	want := map[string]string{
		"plain":         "text",
		"textField":     "a",
		"contentText":   "b",
		"contentString": "c",
		"blocks":        "x\ny\nz",
		"other":         "",
	}
	for name, in := range cases {
		if got := acpCompactionText(in); got != want[name] {
			t.Fatalf("%s: acpCompactionText = %q, want %q", name, got, want[name])
		}
	}
}

func TestParseACPAvailableCommands(t *testing.T) {
	cmds := parseACPAvailableCommands([]any{
		map[string]any{
			"name":        " compact ",
			"description": "Compact the context",
			"input":       map[string]any{"hint": "$ADDITIONAL_CONTEXT"},
		},
		map[string]any{
			"name":        "help",
			"description": "Show help",
			"hint":        "[command]",
		},
		map[string]any{
			"name":        "run",
			"description": "Run things",
			"input":       "args",
		},
		// Duplicates and nameless items are dropped.
		map[string]any{"name": "compact", "description": "duplicate"},
		map[string]any{"name": "  ", "description": "no name"},
		map[string]any{"description": "missing name"},
	})
	if len(cmds) != 3 {
		t.Fatalf("commands = %+v, want 3 de-duplicated", cmds)
	}
	if cmds[0].Name != "compact" || cmds[0].InputHint != "$ADDITIONAL_CONTEXT" {
		t.Fatalf("v2 command = %+v, want compact with input hint", cmds[0])
	}
	if cmds[1].Name != "help" || cmds[1].InputHint != "[command]" {
		t.Fatalf("legacy command = %+v, want help with top-level hint", cmds[1])
	}
	if cmds[2].Name != "run" || cmds[2].InputHint != "args" || cmds[2].Description != "Run things" {
		t.Fatalf("string-input command = %+v", cmds[2])
	}

	for _, empty := range []any{nil, "  ", []any{}} {
		if got := parseACPAvailableCommands(empty); len(got) != 0 {
			t.Fatalf("empty input %v must parse to no commands, got %+v", empty, got)
		}
	}
}

func TestApplySetupParsesAvailableCommands(t *testing.T) {
	s := &agyACPSession{}
	s.applySetup(acpSessionSetup{
		AvailableCommands: []byte(`[{"name":"clear","description":"Clear","input":{"hint":"all"}}]`),
	})
	if len(s.availableCommands) != 1 || s.availableCommands[0].Name != "clear" || s.availableCommands[0].InputHint != "all" {
		t.Fatalf("setup commands = %+v", s.availableCommands)
	}
}
