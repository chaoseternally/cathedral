package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"flick.app/flickrt"
)

// Regression tests for the cancel/steer hang: ffiRequestApproval and
// ffiExecuteTool used context.Background(), so cancelling a turn never
// unblocked a pending approval or a long-running native tool.

// captureHub returns a daemon hub with one fake client whose channel
// collects every broadcast payload (no writeLoop, so the test reads it).
func captureHub() (*wsHub, chan string) {
	hub := newWSHub()
	ch := make(chan string, 128)
	client := &wsClient{sock: "capture", ch: ch, done: make(chan struct{})}
	hub.clients["capture"] = client
	return hub, ch
}

func newCancelTestDaemon(wsDir string) (*cathedralDaemon, chan string) {
	hub, ch := captureHub()
	d := &cathedralDaemon{
		hub:             hub,
		approvals:       map[string]*pendingApproval{},
		activeTurns:     map[string]*activeTurn{},
		activeTurnsByID: map[string]*activeTurn{},
		workspaceDir:    wsDir,
	}
	return d, ch
}

// collectEvent reads broadcast payloads until one matches typeName or the
// timeout fires, returning the decoded event.
func collectEvent(t *testing.T, ch chan string, typeName string) map[string]any {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case payload := <-ch:
			var ev map[string]any
			if json.Unmarshal([]byte(payload), &ev) != nil {
				continue
			}
			if ev["type"] == typeName {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for broadcast %q", typeName)
			return nil
		}
	}
}

func resultTag(t *testing.T, v flickrt.Value) (*flickrt.Data, []flickrt.Value) {
	t.Helper()
	data, ok := v.(*flickrt.Data)
	if !ok {
		t.Fatalf("result is %T, want *flickrt.Data", v)
	}
	return data, data.Fields()
}

func TestActiveTurnContextFallsBackToBackground(t *testing.T) {
	d, _ := newCancelTestDaemon(t.TempDir())

	// No active turn: a live background context (Done() == nil).
	ctx := d.activeTurnContext("ses_none")
	if ctx == nil || ctx.Done() != nil {
		t.Fatalf("no-turn context = %v, want context.Background()", ctx)
	}

	turn := registerLiveTurn(d, "ses_1", "msg_asst")
	ctx = d.activeTurnContext("ses_1")
	if ctx != turn.ctx {
		t.Fatalf("active-turn context = %v, want the turn's ctx", ctx)
	}
	if _, cancelled := d.cancelActiveTurn("ses_1", false); !cancelled {
		t.Fatal("cancelActiveTurn reported no cancellation")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("turn context not done after cancelActiveTurn")
	}
}

func TestCancelTurnUnblocksPendingApproval(t *testing.T) {
	d, events := newCancelTestDaemon(t.TempDir())
	registerLiveTurn(d, "ses_1", "msg_asst")
	handle := putHandle(d)

	done := make(chan flickrt.Value, 1)
	go func() {
		done <- ffiRequestApproval(nil, handle, flatRecord([]string{"session_id", "tool", "effect", "detail"}, []flickrt.Value{"ses_1", "shell", "shell", "rm -rf /"}))
	}()

	// Wait until the request is actually pending.
	deadline := time.Now().Add(2 * time.Second)
	for {
		d.approvalMu.Lock()
		pending := len(d.approvals)
		d.approvalMu.Unlock()
		if pending == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval never became pending")
		}
		time.Sleep(5 * time.Millisecond)
	}

	started := time.Now()
	if _, cancelled := d.cancelActiveTurn("ses_1", false); !cancelled {
		t.Fatal("cancelActiveTurn reported no cancellation")
	}
	select {
	case res := <-done:
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("approval unblocked after %v, want <1s", elapsed)
		}
		data, fields := resultTag(t, res)
		if data.Tag != "Failure" {
			t.Fatalf("approval result tag = %q, want Failure (cancelled)", data.Tag)
		}
		if msg := flickrt.AsString(fields[0]); !strings.Contains(msg, "context canceled") {
			t.Fatalf("approval error = %q, want context canceled", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ffiRequestApproval stayed blocked after turn cancel")
	}

	// The pending approval must be cleaned up...
	d.approvalMu.Lock()
	pending := len(d.approvals)
	d.approvalMu.Unlock()
	if pending != 0 {
		t.Fatalf("%d approvals still pending after cancel, want 0", pending)
	}

	// ...and the resolution broadcast exactly once as cancelled.
	ev := collectEvent(t, events, "approval_resolved")
	if ev["allow"] != false || ev["reason"] != "cancelled" {
		t.Fatalf("approval_resolved = %v, want allow=false reason=cancelled", ev)
	}
	if id, _ := ev["id"].(string); id == "" {
		t.Fatalf("approval_resolved has no id: %v", ev)
	}
}

func TestCancelTurnKillsRunningShell(t *testing.T) {
	wsDir := t.TempDir()
	d, _ := newCancelTestDaemon(wsDir)
	registerLiveTurn(d, "ses_1", "msg_asst")
	handle := putHandle(d)

	// Background grandchild proves the whole process group is killed, not
	// just the shell. timeout=0 disables the per-command timeout, so only
	// turn cancellation can stop it.
	cmdStr := "sleep 30 & echo $! > sleep.pid; wait"
	args := []flickrt.Value{"command", cmdStr, "timeout", "0", "no_bwrap", "1"}
	done := make(chan flickrt.Value, 1)
	go func() {
		done <- ffiExecuteTool(nil, handle, flatRecord([]string{"session_id", "call_id", "tool", "args", "effect", "detail"}, []flickrt.Value{"ses_1", "call_sleep", "shell", args, "shell", cmdStr}))
	}()

	// Wait until the background sleep is running and has recorded its pid.
	pidFile := filepath.Join(wsDir, "sleep.pid")
	var sleepPID int
	deadline := time.Now().Add(2 * time.Second)
	for sleepPID == 0 {
		raw, err := os.ReadFile(pidFile)
		if err == nil {
			if pid, pErr := strconv.Atoi(strings.TrimSpace(string(raw))); pErr == nil && pid > 0 {
				sleepPID = pid
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("shell command never started its background sleep")
		}
		time.Sleep(5 * time.Millisecond)
	}

	started := time.Now()
	if _, cancelled := d.cancelActiveTurn("ses_1", false); !cancelled {
		t.Fatal("cancelActiveTurn reported no cancellation")
	}
	select {
	case res := <-done:
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("shell unblocked after %v, want <1s", elapsed)
		}
		rec := flickrt.AsRecord(res)
		if flickrt.AsBool(rec.Get("ok")) {
			t.Fatalf("cancelled shell reported ok, output=%q", flickrt.AsString(rec.Get("output")))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ffiExecuteTool stayed blocked after turn cancel")
	}

	// No leaked grandchild: the background sleep must be gone (or a zombie
	// awaiting reaping, which also means it terminated).
	deadline = time.Now().Add(time.Second)
	for !processTerminated(sleepPID) {
		if time.Now().After(deadline) {
			t.Fatalf("background sleep pid %d still running after cancel", sleepPID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func processTerminated(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return true // ESRCH: gone
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "State:") {
			return strings.Contains(line, "Z") // zombie: terminated, unreaped
		}
	}
	return false
}
