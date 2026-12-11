package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestChildToolStartAndFinishProduceEvents(t *testing.T) {
	tracker, task := childTaskTracker(t)

	tracker.handleChildToolUpdate("ses_child", map[string]any{
		"toolCallId": "tool_1",
		"kind":       "read",
		"title":      "read file",
		"status":     "in_progress",
	})

	log := childPersistLog(t, tracker, "call_1")
	if len(log.Child.Events) != 1 {
		t.Fatalf("after tool start events = %+v, want 1 running tool event", log.Child.Events)
	}
	first := log.Child.Events[0]
	if first.Kind != "tool" || first.Title != "read file" || first.Status != "running" || first.At == "" {
		t.Fatalf("first event = %+v, want tool/read file/running/at set", first)
	}

	tracker.handleChildToolUpdate("ses_child", map[string]any{
		"toolCallId": "tool_1",
		"kind":       "read",
		"title":      "read file",
		"status":     "completed",
	})
	tracker.handleChildToolUpdate("ses_child", map[string]any{
		"toolCallId": "tool_2",
		"kind":       "shell",
		"title":      "run tests",
		"status":     "failed",
	})

	log = childPersistLog(t, tracker, "call_1")
	toolEvents := 0
	for _, event := range log.Child.Events {
		if event.Kind == "tool" || event.Kind == "error" {
			toolEvents++
		}
	}
	if toolEvents != 3 {
		t.Fatalf("tool events = %+v, want start + ok finish + error finish (3)", log.Child.Events)
	}
	if last := log.Child.Events[len(log.Child.Events)-1]; last.Kind != "error" || last.Status != "error" || last.Title != "run tests" {
		t.Fatalf("last tool event = %+v, want error/run tests/error", last)
	}

	// finishChild adds a status event once (idempotent afterwards).
	tracker.endTask(task, "ok")
	log = childPersistLog(t, tracker, "call_1")
	statusEvents := 0
	for _, event := range log.Child.Events {
		if event.Kind == "status" {
			statusEvents++
			if event.Status != "completed" {
				t.Fatalf("status event = %+v, want completed", event)
			}
		}
	}
	if statusEvents != 1 {
		t.Fatalf("status events = %d (%+v), want exactly 1", statusEvents, log.Child.Events)
	}

	raw, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"events":[`) || !strings.Contains(string(raw), `"kind":"tool"`) {
		t.Fatalf("marshaled log must embed child events: %s", raw)
	}
	var roundTripped toolCallLog
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatal(err)
	}
	if roundTripped.Child == nil || len(roundTripped.Child.Events) != len(log.Child.Events) {
		t.Fatalf("round-tripped events = %+v", roundTripped.Child)
	}
}

func TestChildEventCapDropsOldest(t *testing.T) {
	child := &acpChildRuntime{SessionID: "ses_child", Status: "running"}
	for i := 0; i < 55; i++ {
		addChildEvent(child, "tool", fmt.Sprintf("tool_%d", i), "running")
	}
	if len(child.Events) != acpChildEventCap {
		t.Fatalf("events len = %d, want cap %d", len(child.Events), acpChildEventCap)
	}
	if child.Events[0].Title != "tool_5" {
		t.Fatalf("oldest surviving event = %q, want tool_5", child.Events[0].Title)
	}
	if child.Events[len(child.Events)-1].Title != "tool_54" {
		t.Fatalf("newest event = %q, want tool_54", child.Events[len(child.Events)-1].Title)
	}

	snap := child.snapshot()
	if snap.Events == nil || len(snap.Events) != acpChildEventCap {
		t.Fatalf("snapshot events = %d (nil=%v), want %d", len(snap.Events), snap.Events == nil, acpChildEventCap)
	}
	// Snapshot copies: later appends must not mutate a handed-out snapshot.
	addChildEvent(child, "tool", "late", "running")
	if len(snap.Events) != acpChildEventCap || snap.Events[len(snap.Events)-1].Title != "tool_54" {
		t.Fatalf("snapshot mutated after later append: %+v", snap.Events[len(snap.Events)-1])
	}
}

func TestChildSnapshotEventsNonNilWhenEmpty(t *testing.T) {
	child := &acpChildRuntime{SessionID: "ses_child", Status: "running"}
	snap := child.snapshot()
	if snap.Events == nil {
		t.Fatal("snapshot Events must be a non-nil empty slice")
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"events":[]`) {
		t.Fatalf("empty events must marshal as []: %s", raw)
	}
}
