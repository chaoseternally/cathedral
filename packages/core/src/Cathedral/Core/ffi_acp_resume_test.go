package main

import (
	"strings"
	"testing"
)

func TestACPForceNewAllowsResumeAfterInterruptedFirstTurn(t *testing.T) {
	history := []messageRecord{
		{ID: "msg_u1", Author: "user", Content: "first request"},
		{ID: "msg_a1", Author: "assistant", Content: "partial work", Status: "interrupted"},
		{ID: "msg_u2", Author: "user", Content: "continue"},
	}

	// Interrupted first turn: acp_session_id is persisted, watermark is still empty.
	// Must NOT force a brand-new ACP session so session/load can resume it.
	if acpForceNew(history, "", "acp_ses_1") {
		t.Fatal("expected acpForceNew=false when savedACPID is present and watermark is empty")
	}

	// Fork or prior non-ACP history: no saved ACP session id -> must open a new session.
	if !acpForceNew(history, "", "") {
		t.Fatal("expected acpForceNew=true when prior history exists and savedACPID is empty")
	}

	// Watermark present in active branch -> keep session.
	if acpForceNew(history, "msg_a1", "acp_ses_1") {
		t.Fatal("expected acpForceNew=false when watermark is in history")
	}

	// Watermark compacted away or on another branch -> must open a new session.
	if !acpForceNew(history, "msg_compacted", "acp_ses_1") {
		t.Fatal("expected acpForceNew=true when watermark is missing from history")
	}

	// First turn of a fresh session -> never forceNew.
	if acpForceNew(history[:1], "", "") {
		t.Fatal("expected acpForceNew=false for the first turn with no prior history")
	}
}

func TestBuildACPContextPromptHandlesFallbackAndResume(t *testing.T) {
	d := &cathedralDaemon{}
	history := []messageRecord{
		{ID: "msg_u1", Author: "user", Content: "first question"},
		{ID: "msg_a1", Author: "assistant", Content: "first answer"},
		{ID: "msg_u2", Author: "user", Content: "second question"},
		{ID: "msg_a2", Author: "assistant", Content: "second answer"},
		{ID: "msg_u3", Author: "user", Content: "third question"},
	}

	// Fallback from failed session/load to session/new (reused=false) despite
	// having a valid watermark: the brand-new ACP session must receive the full
	// active context, not just a delta.
	fallback := d.buildACPContextPrompt("", "sys instructions", history, "msg_a2", false)
	if !fallback.HasSystem {
		t.Fatal("expected HasSystem=true when falling back to a new ACP session")
	}
	if !strings.Contains(fallback.Text, "first question") || !strings.Contains(fallback.Text, "second answer") {
		t.Fatalf("expected full history in fallback prefix, got: %q", fallback.Text)
	}
	if !strings.Contains(fallback.Text, "Активный контекст Cathedral") {
		t.Fatalf("expected active context header in fallback prefix, got: %q", fallback.Text)
	}

	// Resumed session with valid watermark and a middle turn after it: delta only.
	delta := d.buildACPContextPrompt("", "sys instructions", history, "msg_a1", true)
	if delta.HasSystem {
		t.Fatal("expected HasSystem=false for a watermark delta")
	}
	if !strings.Contains(delta.Text, "second question") || !strings.Contains(delta.Text, "second answer") {
		t.Fatalf("expected delta turns in prefix, got: %q", delta.Text)
	}
	if strings.Contains(delta.Text, "first question") {
		t.Fatalf("delta must not repeat history before watermark, got: %q", delta.Text)
	}

	// Resumed session via session/load after an interrupted first turn
	// (reused=true, watermark=""): ACP already holds the prior turn, so no
	// duplicated prefix is sent.
	resumedFirst := d.buildACPContextPrompt("", "sys instructions", history[:3], "", true)
	if resumedFirst.Text != "" || resumedFirst.HasSystem {
		t.Fatalf("expected empty prefix when resuming interrupted first turn via session/load, got: %+v", resumedFirst)
	}

	// Brand-new session on its very first message: only system prompt.
	first := d.buildACPContextPrompt("", "sys instructions", history[:1], "", false)
	if !first.HasSystem || first.Text != "sys instructions" {
		t.Fatalf("unexpected first-turn prefix: %+v", first)
	}
}
