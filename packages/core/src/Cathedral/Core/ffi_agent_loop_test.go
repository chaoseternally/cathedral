package main

import (
	"fmt"
	"strings"
	"testing"
)

func loopRow(calls ...toolCallLog) messageRecord {
	return messageRecord{Author: "assistant", ToolCalls: calls}
}
func loopRows(n int, pattern ...messageRecord) []messageRecord {
	rows := make([]messageRecord, n)
	for i := range rows {
		rows[i] = pattern[i%len(pattern)]
	}
	return rows
}
func TestNativeLoopCanonicalBatch(t *testing.T) {
	a := toolCallLog{Tool: "grep", Arguments: `{"q":"a","opts":{"b":1,"c":2}}`, Output: "private result"}
	b := toolCallLog{Tool: "read", Arguments: `{"path":"file1.go"}`, Output: "other"}
	c := a
	c.CallID = "new"
	c.Arguments = `{ "opts":{"c":2,"b":1}, "q":"a"}`
	rows := loopRows(5, loopRow(a, b), loopRow(b, c))
	if detectNativeLoop(rows[:4]).period != 0 {
		t.Fatal("early warning")
	}
	g := detectNativeLoop(rows)
	if g.period != 1 || g.final || !g.denies(c.Tool, c.Arguments) || g.denies("read", `{"path":"file2.go"}`) {
		t.Fatal("selective block")
	}
	if p := g.steer("base"); p == "base" || strings.Contains(p, a.Output) {
		t.Fatal("steering leaked output or missing")
	}
	a.Output, b.Output = b.Output, a.Output
	rows[4] = loopRow(a, b)
	if detectNativeLoop(rows).period != 0 {
		t.Fatal("changed results")
	}
	rows[4] = loopRow(c, c, b)
	if detectNativeLoop(rows).period != 0 {
		t.Fatal("duplicate count")
	}
	if loopCallKey("x", "9007199254740992") == loopCallKey("x", "9007199254740993") {
		t.Fatal("lost precision")
	}
}
func TestNativeLoopCycles(t *testing.T) {
	var pattern []messageRecord
	for i := 0; i < 4; i++ {
		pattern = append(pattern, loopRow(toolCallLog{Tool: "grep", Arguments: fmt.Sprintf(`{"q":%d}`, i)}))
		n := 3 * len(pattern)
		if i == 0 {
			n = 5
		}
		rows := loopRows(n+2, pattern...)
		if detectNativeLoop(rows[:n-1]).period != 0 || detectNativeLoop(rows[:n]).period != i+1 || detectNativeLoop(rows[:n+1]).final || !detectNativeLoop(rows).final {
			t.Fatalf("period %d", i+1)
		}
	}
}
func TestNativeLoopRecovery(t *testing.T) {
	a := toolCallLog{Tool: "grep", Arguments: "{}"}
	b := toolCallLog{Tool: "read", Arguments: "{}"}
	rows := loopRows(6, loopRow(a), loopRow(b))
	a.Status = "loop_blocked"
	rows = append(rows, loopRow(a))
	if g := detectNativeLoop(rows); g.final || !g.denies("read", "{}") {
		t.Fatal("lost alternating call")
	}
	b.Status = "loop_blocked"
	if !detectNativeLoop(append(rows, loopRow(b))).final {
		t.Fatal("endless denial")
	}
	if detectNativeLoop(append(rows, loopRow(b, toolCallLog{Tool: "edit"}))).final {
		t.Fatal("blocked new work")
	}
}
func TestNativeLoopProgress(t *testing.T) {
	for _, tool := range []string{"subagent_wait", "subagent_status", "ask_choice", "wait"} {
		if detectNativeLoop(loopRows(20, loopRow(toolCallLog{Tool: tool}))).period != 0 {
			t.Fatal(tool)
		}
	}
	var rows []messageRecord
	for i := 0; i < 120; i++ {
		rows = append(rows, loopRow(toolCallLog{Tool: "read", Arguments: fmt.Sprintf(`{"offset":%d}`, i)}))
		if detectNativeLoop(rows).period != 0 {
			t.Fatal("pagination")
		}
	}
	rows = loopRows(9, loopRow(toolCallLog{Tool: "grep"}))
	rows[4] = messageRecord{Author: "user"}
	if detectNativeLoop(rows).period != 0 {
		t.Fatal("crossed user message")
	}
}
