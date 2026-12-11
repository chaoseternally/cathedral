package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// childPersistLog returns the snapshotLogs entry for the task call, failing
// the test when the call (or its persisted child) is missing.
func childPersistLog(t *testing.T, tracker *acpToolTracker, callID string) toolCallLog {
	t.Helper()
	for _, log := range tracker.snapshotLogs() {
		if log.CallID == callID {
			if log.Child == nil {
				t.Fatalf("tool log %q must carry a persisted child snapshot", callID)
			}
			return log
		}
	}
	t.Fatalf("snapshotLogs has no entry for %q", callID)
	return toolCallLog{}
}

func TestChildSnapshotPersistedIntoParentToolLog(t *testing.T) {
	tracker, task := childTaskTracker(t)

	tracker.appendChildText("ses_child", "child finding")
	tracker.appendChildThinking("ses_child", "pondering more")
	tracker.handleChildToolUpdate("ses_child", map[string]any{
		"toolCallId": "tool_1",
		"kind":       "read",
		"title":      "read file",
		"status":     "completed",
	})

	log := childPersistLog(t, tracker, "call_1")
	if !strings.Contains(log.Child.Text, "child finding") {
		t.Fatalf("persisted child Text = %q, want it to contain the finding", log.Child.Text)
	}
	if !strings.Contains(log.Child.Thinking, "pondering more") {
		t.Fatalf("persisted child Thinking = %q, want the thinking chunk", log.Child.Thinking)
	}
	if strings.Contains(log.Child.Text, "pondering") {
		t.Fatalf("thinking must stay out of child Text: %q", log.Child.Text)
	}
	foundTool := false
	for _, tool := range log.Child.Tools {
		if tool.CallID == "tool_1" && tool.Title == "read file" && tool.Status == "ok" {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("persisted child Tools = %+v, want tool_1/read file/ok", log.Child.Tools)
	}
	if log.Child.ID != "ses_child" || log.Child.CallID != "call_1" || log.Child.Status != "running" {
		t.Fatalf("persisted child identity = id %q call %q status %q", log.Child.ID, log.Child.CallID, log.Child.Status)
	}

	// The parts copy carries the same snapshot (sync upserts into parts).
	partChild := false
	for _, part := range tracker.parts {
		for _, call := range part.ToolCalls {
			if call.CallID == "call_1" && call.Child != nil && strings.Contains(call.Child.Text, "child finding") {
				partChild = true
			}
		}
	}
	if !partChild {
		t.Fatal("tools part for call_1 must carry the persisted child snapshot")
	}

	// The snapshot survives the DB JSON encoding of the log.
	raw, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"child":{`) {
		t.Fatalf("marshaled log must embed the child snapshot: %s", raw)
	}
	var roundTripped toolCallLog
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatal(err)
	}
	if roundTripped.Child == nil || !strings.Contains(roundTripped.Child.Text, "child finding") || !strings.Contains(roundTripped.Child.Thinking, "pondering") {
		t.Fatalf("round-tripped child = %+v", roundTripped.Child)
	}

	// Terminal state: endTask finishes the child and the persisted snapshot
	// must show completed with an ended_at.
	tracker.endTask(task, "ok")
	log = childPersistLog(t, tracker, "call_1")
	if log.Child.Status != "completed" || log.Child.EndedAt == "" {
		t.Fatalf("terminal child = status %q ended %q, want completed/set", log.Child.Status, log.Child.EndedAt)
	}
	if !strings.Contains(log.Child.Text, "child finding") {
		t.Fatalf("terminal child Text must keep the finding: %q", log.Child.Text)
	}
}

func TestChildSnapshotSyncReplacesPointer(t *testing.T) {
	tracker, _ := childTaskTracker(t)

	tracker.appendChildText("ses_child", "first chunk")
	first := childPersistLog(t, tracker, "call_1").Child
	firstText := first.Text

	tracker.appendChildText("ses_child", " second chunk")
	second := childPersistLog(t, tracker, "call_1").Child

	// Immutability: the previously handed-out snapshot is untouched and the
	// log now points at a fresh copy (never a mutated shared snapshot).
	if first.Text != firstText {
		t.Fatalf("captured snapshot mutated: %q -> %q", firstText, first.Text)
	}
	if second == first {
		t.Fatal("sync must replace the Child pointer, not mutate the shared snapshot")
	}
	if !strings.Contains(second.Text, "second chunk") {
		t.Fatalf("fresh snapshot Text = %q, want the appended chunk", second.Text)
	}
	if !strings.Contains(first.Text, "first chunk") || strings.Contains(first.Text, "second chunk") {
		t.Fatalf("captured snapshot Text = %q must stay at the first chunk", first.Text)
	}
}

func TestFinishAllSyncsInterruptedChildIntoToolLog(t *testing.T) {
	tracker, _ := childTaskTracker(t)

	tracker.appendChildText("ses_child", "still working")
	tracker.finishAll(false)

	log := childPersistLog(t, tracker, "call_1")
	if log.Child.Status != "interrupted" || log.Child.EndedAt == "" {
		t.Fatalf("finishAll child = status %q ended %q, want interrupted/set", log.Child.Status, log.Child.EndedAt)
	}
	if !strings.Contains(log.Child.Text, "still working") {
		t.Fatalf("finishAll child Text = %q, want the chunk", log.Child.Text)
	}
}
