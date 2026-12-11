package main

import (
	"strings"
	"testing"
)

// TestChildCaptureOpencodeSequence reproduces the live opencode-acp
// sequence from slice G: a foreground Task launches a child, the child
// streams preamble + its own tools, and its final answer surfaces only in
// the parent Task tool's terminal output. The child snapshot must capture
// agent/prompt, its tools/events, thinking, and the seeded final answer.
func TestChildCaptureOpencodeSequence(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.rootACPSessionID = "ses_root"

	// 1) Parent Task launch carries subagent_type/description/prompt.
	tracker.handleToolUpdate(toolFrame("call_1", "other", "Task", "in_progress", "", map[string]any{
		"rawInput": map[string]any{
			"subagent_type": "explore",
			"description":   "Read justfile count lines",
			"prompt":        "Read exactly one file: justfile and report its line count",
		},
	}), "")
	task := tracker.taskForCall("call_1")
	if task == nil {
		t.Fatal("Task call with subagent_type must create a task")
	}
	if task.agent != "explore" {
		t.Fatalf("task.agent = %q, want explore", task.agent)
	}
	if !strings.Contains(task.prompt, "justfile") {
		t.Fatalf("task.prompt = %q, want it to mention justfile", task.prompt)
	}

	// First child chunk binds the session (latest open unbound task).
	tracker.appendChildText("ses_child1", "Reading justfile\n")
	if task.sessionID != "ses_child1" {
		t.Fatalf("task.sessionID = %q, want ses_child1", task.sessionID)
	}
	child := tracker.children["ses_child1"]
	if child == nil {
		t.Fatal("binding must create the child runtime")
	}
	snap := child.snapshot()
	if snap.Agent != "explore" {
		t.Fatalf("child snapshot Agent = %q, want explore", snap.Agent)
	}
	if !strings.Contains(snap.Prompt, "justfile") {
		t.Fatalf("child snapshot Prompt = %q, want it to mention justfile", snap.Prompt)
	}
	if snap.Title != "Read justfile count lines" {
		t.Fatalf("child snapshot Title = %q, want the description", snap.Title)
	}

	// 2) Child tool frames land in the runtime with tool events.
	tracker.handleToolUpdate(toolFrame("ses_child1:call_9", "read", "Read justfile: read", "in_progress", "", nil), "ses_child1")
	tool := child.Tools["ses_child1:call_9"]
	if tool == nil {
		t.Fatalf("child tool ses_child1:call_9 missing, tools=%v", child.Tools)
	}
	if tool.Title != "Read justfile: read" || tool.Status != "running" {
		t.Fatalf("child tool = title %q status %q, want running read", tool.Title, tool.Status)
	}
	hasToolStart := false
	for _, event := range child.Events {
		if event.Kind == "tool" && event.Status == "running" {
			hasToolStart = true
		}
	}
	if !hasToolStart {
		t.Fatalf("child events = %+v, want a running tool event", child.Events)
	}

	tracker.handleToolUpdate(toolFrame("ses_child1:call_9", "read", "Read justfile: read", "completed", "76 lines", nil), "ses_child1")
	if tool.Status != "ok" {
		t.Fatalf("terminal child tool status = %q, want ok", tool.Status)
	}
	hasToolFinish := false
	for _, event := range child.Events {
		if event.Kind == "tool" && event.Status == "ok" {
			hasToolFinish = true
		}
	}
	if !hasToolFinish {
		t.Fatalf("child events = %+v, want an ok tool-finish event", child.Events)
	}

	// 3) Child thinking accumulates separately from Text.
	textBeforeThinking := child.Text
	tracker.appendChildThinking("ses_child1", "thinkingtext")
	if !strings.Contains(child.Thinking, "thinkingtext") {
		t.Fatalf("child Thinking = %q, want thinkingtext", child.Thinking)
	}
	if child.Text != textBeforeThinking {
		t.Fatalf("thinking must not change Text: before %q after %q", textBeforeThinking, child.Text)
	}

	// 4) Parent terminal output carries the child's final answer: it must
	// be seeded into the child (line-deduped) before the child finishes.
	tracker.handleToolUpdate(toolFrame("call_1", "other", "Task", "completed", "Reading justfile\nFILE_OK lines=76 first=set shell", nil), "")
	if child.Status != "completed" {
		t.Fatalf("child Status = %q, want completed", child.Status)
	}
	if !strings.Contains(child.Text, "FILE_OK lines=76") {
		t.Fatalf("child Text = %q, want the seeded final answer", child.Text)
	}
	if strings.Contains(child.Text, "[no completion notify") {
		t.Fatalf("child Text must never carry the synthetic release note: %q", child.Text)
	}
	hasStatusEvent := false
	hasToolEvents := false
	for _, event := range child.Events {
		if event.Kind == "status" && event.Status == "completed" {
			hasStatusEvent = true
		}
		if event.Kind == "tool" {
			hasToolEvents = true
		}
	}
	if !hasStatusEvent || !hasToolEvents {
		t.Fatalf("child events = %+v, want tool + status events", child.Events)
	}
	// The persisted snapshot (parent tool log) carries the seeded text.
	log := childPersistLog(t, tracker, "call_1")
	if !strings.Contains(log.Child.Text, "FILE_OK lines=76") || log.Child.Status != "completed" {
		t.Fatalf("persisted child = status %q text %q, want completed with seeded answer", log.Child.Status, log.Child.Text)
	}

	// 5) Late chunks after the task ended still land in the runtime (only),
	// without reopening the status or touching the frozen parent output.
	tracker.appendChildText("ses_child1", "LATE LINE")
	if !strings.Contains(child.Text, "LATE LINE") {
		t.Fatalf("late chunk must reach child Text: %q", child.Text)
	}
	if child.Status != "completed" {
		t.Fatalf("late chunk must not reopen status: %q", child.Status)
	}
	tracker.appendChildThinking("ses_child1", "LATE THINK")
	if !strings.Contains(child.Thinking, "LATE THINK") {
		t.Fatalf("late thinking must reach child Thinking: %q", child.Thinking)
	}
	if state := tracker.byID["call_1"]; state == nil || strings.Contains(state.log.Output, "LATE LINE") {
		t.Fatalf("parent task output must stay frozen after end: %+v", state)
	}
}

// TestChildCaptureEmptyChildSeededFromTerminal covers a child that streamed
// nothing of its own: the terminal parent output becomes its whole Text.
func TestChildCaptureEmptyChildSeededFromTerminal(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.rootACPSessionID = "ses_root"
	tracker.handleToolUpdate(toolFrame("call_1", "other", "Task", "in_progress", "", map[string]any{
		"rawInput": map[string]any{"subagent_type": "explore", "description": "d", "prompt": "p"},
	}), "")
	task := tracker.taskForCall("call_1")
	if task == nil {
		t.Fatal("task must exist")
	}
	tracker.bindTaskSession(task, "ses_child1")
	child := tracker.children["ses_child1"]
	if child == nil || child.Text != "" {
		t.Fatalf("fresh bound child = %+v, want empty Text", child)
	}

	tracker.handleToolUpdate(toolFrame("call_1", "other", "Task", "completed", "only final answer", nil), "")
	if child.Text != "only final answer" {
		t.Fatalf("seeded child Text = %q, want the terminal output", child.Text)
	}
	if child.Status != "completed" || child.Agent != "explore" || child.Prompt != "p" {
		t.Fatalf("child = status %q agent %q prompt %q", child.Status, child.Agent, child.Prompt)
	}
}

// TestSeedChildTextStripsBookkeeping covers the H2 cleaning rules directly.
func TestSeedChildTextStripsBookkeeping(t *testing.T) {
	child := &acpChildRuntime{SessionID: "ses_c", Status: "running"}
	seedChildTextFromOutput(child, "\n[no completion notify; released after inactivity]")
	if child.Text != "" {
		t.Fatalf("release-note-only output must seed nothing, Text=%q", child.Text)
	}
	seedChildTextFromOutput(child, "final answer\n[no completion notify; released after inactivity]")
	if child.Text != "final answer" {
		t.Fatalf("note suffix must be stripped: Text=%q", child.Text)
	}

	receiptChild := &acpChildRuntime{SessionID: "ses_c", Status: "running"}
	seedChildTextFromOutput(receiptChild, `{"sessionID":"ses_c","status":"running"}`+"\nreal answer")
	if receiptChild.Text != "real answer" {
		t.Fatalf("receipt JSON must be stripped: Text=%q", receiptChild.Text)
	}

	dedup := &acpChildRuntime{SessionID: "ses_c", Status: "running", Text: "a\nb"}
	seedChildTextFromOutput(dedup, "a\nb\nc")
	if dedup.Text != "a\nb\nc" {
		t.Fatalf("line-deduped seed Text=%q, want a/b/c", dedup.Text)
	}
}

// TestReleaseBackgroundNoteStaysOutOfChildText covers H5: the synthetic
// release note lands in the parent task summary/output, never in child Text,
// and release "ok" finishes the child as completed.
func TestReleaseBackgroundNoteStaysOutOfChildText(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.rootACPSessionID = "ses_root"
	tracker.handleToolUpdate(toolFrame("call_1", "agent", "scout", "in_progress", "", map[string]any{
		"rawInput": map[string]any{"agent": "explore", "description": "scout", "prompt": "look", "background": true},
	}), "")
	task := tracker.taskForCall("call_1")
	if task == nil || !task.background {
		t.Fatalf("background task missing: %+v", task)
	}
	tracker.appendChildText("ses_child1", "preamble\n")
	child := tracker.children["ses_child1"]
	if child == nil {
		t.Fatal("child runtime missing")
	}

	tracker.releaseBackground("ok", "no completion notify; released after inactivity")
	if child.Status != "completed" {
		t.Fatalf("release ok must finish child completed, got %q", child.Status)
	}
	if strings.Contains(child.Text, "[no completion notify") {
		t.Fatalf("release note leaked into child Text: %q", child.Text)
	}
	state := tracker.byID["call_1"]
	if state == nil || !strings.Contains(state.log.Output, "[no completion notify; released after inactivity]") {
		t.Fatalf("release note belongs in the parent output: %+v", state)
	}
}

// TestACPChildSessionIDShapes covers the H4 routing signals: params session
// id, _meta child-session (map and string), the "<session>:<call>" tool id
// prefix, and a sessionId on the update itself.
func TestACPChildSessionIDShapes(t *testing.T) {
	root := "ses_root"
	cases := []struct {
		name   string
		params map[string]any
		upd    map[string]any
		want   string
	}{
		{"params child", map[string]any{"sessionId": "ses_child1"}, map[string]any{}, "ses_child1"},
		{"params root", map[string]any{"sessionId": root}, map[string]any{"toolCallId": "call_1"}, ""},
		{"meta map id", map[string]any{"sessionId": root}, map[string]any{"_meta": map[string]any{"opencode/child-session": map[string]any{"id": "ses_child1"}}}, "ses_child1"},
		{"meta string", map[string]any{"sessionId": root}, map[string]any{"_meta": map[string]any{"opencode/child-session": "ses_child1"}}, "ses_child1"},
		{"tool id prefix", map[string]any{"sessionId": root}, map[string]any{"toolCallId": "ses_child1:call_9"}, "ses_child1"},
		{"upd sessionId", map[string]any{"sessionId": root}, map[string]any{"sessionId": "ses_child1"}, "ses_child1"},
		{"root upd sessionId", map[string]any{"sessionId": root}, map[string]any{"sessionId": root, "toolCallId": "call_1"}, ""},
	}
	for _, tc := range cases {
		if got := acpChildSessionID(tc.params, tc.upd, root); got != tc.want {
			t.Fatalf("%s: acpChildSessionID = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestChildCaptureSyntheticOrphanHasEmptyAgentPrompt: the synthetic-task
// path (no parent Task frame) keeps empty agent/prompt and still works.
func TestChildCaptureSyntheticOrphanHasEmptyAgentPrompt(t *testing.T) {
	tracker := newTrackerForTest()
	tracker.appendChildText("ses_orphan_child", "orphan steps")

	child := tracker.children["ses_orphan_child"]
	if child == nil {
		t.Fatal("orphan child runtime missing")
	}
	if child.Agent != "" || child.Prompt != "" {
		t.Fatalf("synthetic orphan agent/prompt = %q/%q, want both empty", child.Agent, child.Prompt)
	}
	if !strings.Contains(child.Text, "orphan steps") {
		t.Fatalf("orphan child Text = %q", child.Text)
	}
}
