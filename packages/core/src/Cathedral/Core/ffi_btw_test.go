package main

import (
	"context"
	"strings"
	"testing"
)

// --- Side chat (/btw) registry: supersede, cancel isolation from the main
// turn, and the native-only guard in the shared llmStep machinery. ---

func newBtwTestDaemon() *cathedralDaemon {
	return &cathedralDaemon{
		hub:            newWSHub(),
		activeTurns:    map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
	}
}

func TestBtwBeginSupersedesPreviousRun(t *testing.T) {
	d := newBtwTestDaemon()
	d.beginBtw("ses_1", "btw_1", "first question")
	if d.btwCancelled("btw_1") {
		t.Fatal("fresh btw must not read as cancelled")
	}
	d.beginBtw("ses_1", "btw_2", "second question")
	if !d.btwCancelled("btw_1") {
		t.Fatal("superseded btw must read as cancelled so its loop stops")
	}
	if d.btwCancelled("btw_2") {
		t.Fatal("current btw must not read as cancelled")
	}
	d.endBtw("ses_1", "btw_2")
	// A second end is a no-op (the done channel closes exactly once).
	d.endBtw("ses_1", "btw_2")
	if d.cancelBtw("ses_1") {
		t.Fatal("cancel after end must report nothing running")
	}
}

func TestBtwCancelLeavesMainTurnAlone(t *testing.T) {
	d := newBtwTestDaemon()
	turn := registerLiveTurn(d, "ses_1", "msg_asst")
	d.beginBtw("ses_1", "btw_1", "side question")
	if !d.cancelBtw("ses_1") {
		t.Fatal("cancelBtw must report the running btw")
	}
	if !d.btwCancelled("btw_1") {
		t.Fatal("cancelled btw must read as cancelled")
	}
	if turn.ctx.Err() != nil {
		t.Fatal("btw cancel must never cancel the main turn context")
	}
	// The main turn is still the registered active turn for the session.
	if got := d.activeTurns["ses_1"]; got != turn {
		t.Fatal("btw lifecycle must not disturb the active turn slot")
	}
}

func TestLLMStepBtwFakeReturnsContent(t *testing.T) {
	d := newBtwTestDaemon()
	d.fakeLLM = true
	step := d.llmStep(
		context.Background(), "ses_1", "btw_1",
		"fake", "fake-default", "", "system", false,
		[]messageRecord{{Author: "user", Content: "side question"}},
		nil, true, "btw_1",
	)
	if step.ErrorMessage != "" {
		t.Fatalf("btw fake step errored: %s", step.ErrorMessage)
	}
	if step.Cancelled {
		t.Fatal("btw fake step must not read as cancelled")
	}
	if !strings.Contains(step.Content, "side question") {
		t.Fatalf("btw fake step content %q must echo the question", step.Content)
	}
}

func TestLLMStepBtwRefusesACPProvider(t *testing.T) {
	d := newBtwTestDaemon()
	step := d.llmStep(
		context.Background(), "ses_1", "btw_1",
		"agy-acp", "composer", "", "system", false,
		[]messageRecord{{Author: "user", Content: "side question"}},
		nil, true, "btw_1",
	)
	if !strings.Contains(step.ErrorMessage, "native provider") {
		t.Fatalf("btw ACP step must refuse, got content=%q error=%q", step.Content, step.ErrorMessage)
	}
}
