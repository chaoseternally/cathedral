package main

import (
	"bytes"
	"context"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Hook rows live in Flick (`Storage.Hooks`); this file only runs one command
// with the event payload, a hard timeout and capped output streams.

// limitedBuffer keeps at most max bytes of a hook's output.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	remaining := w.max - w.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = w.buf.Write(p[:remaining])
		} else {
			_, _ = w.buf.Write(p)
		}
	}
	return len(p), nil
}

func (w *limitedBuffer) String() string { return w.buf.String() }

func hookCommandResult(stdout, stderr string, exitCode int, timedOut bool, durationMS int) flickrt.Value {
	return flatRecord(
		[]string{"stdout", "stderr", "exit_code", "timed_out", "duration_ms"},
		[]flickrt.Value{stdout, stderr, int32(exitCode), timedOut, int32(durationMS)},
	)
}

// ffiRunHookCommand runs one hook command with the event JSON on stdin, the
// workspace as cwd, a hard timeout and 64 KiB caps on both streams.
func ffiRunHookCommand(
	_ *flickrt.Fiber,
	dataVal flickrt.Value,
) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	workspaceVal := rec.Get("workspace")
	commandVal := rec.Get("command")
	eventVal := rec.Get("event")
	toolVal := rec.Get("tool")
	sessionVal := rec.Get("session_id")
	payloadVal := rec.Get("payload")
	timeoutVal := rec.Get("timeout_ms")
	command := stringsFromList(commandVal)
	timeout := int(flickrt.AsInt(timeoutVal))
	if timeout <= 0 {
		timeout = 5000
	}
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return hookCommandResult("", "empty hook command", -1, false, 0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	if workspace := flickrt.AsString(workspaceVal); strings.TrimSpace(workspace) != "" {
		cmd.Dir = workspace
	}
	cmd.Env = append(
		os.Environ(),
		"CATHEDRAL_EVENT="+flickrt.AsString(eventVal),
		"CATHEDRAL_TOOL="+flickrt.AsString(toolVal),
		"CATHEDRAL_WORKSPACE="+flickrt.AsString(workspaceVal),
		"CATHEDRAL_SESSION_ID="+flickrt.AsString(sessionVal),
	)
	cmd.Stdin = strings.NewReader(flickrt.AsString(payloadVal))
	stdout := &limitedBuffer{max: 64 * 1024}
	stderr := &limitedBuffer{max: 64 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	started := time.Now()
	err := cmd.Run()
	duration := int(time.Since(started).Milliseconds())
	timedOut := ctx.Err() == context.DeadlineExceeded
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if !timedOut {
			exitCode = -1
		}
	}
	if timedOut {
		exitCode = -1
	}
	return hookCommandResult(stdout.String(), stderr.String(), exitCode, timedOut, duration)
}
