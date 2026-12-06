package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// hookRecord is one global rule row. Project rules are read from
// <workspace>/.cathedral/hooks.json and never persisted here.
type hookRecord struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Event      string   `json:"event"`
	MatchTool  []string `json:"match_tool"`
	Command    []string `json:"command"`
	TimeoutMS  int      `json:"timeout_ms"`
	FailPolicy string   `json:"fail_policy"`
	Enabled    bool     `json:"enabled"`
	Priority   int      `json:"priority"`
	Source     string   `json:"source"`
	CreatedAt  string   `json:"created_at"`
}

type hookLogRecord struct {
	ID         string `json:"id"`
	HookID     string `json:"hook_id"`
	HookName   string `json:"hook_name"`
	Event      string `json:"event"`
	Tool       string `json:"tool"`
	Action     string `json:"action"`
	DurationMS int    `json:"duration_ms"`
	ExitCode   int    `json:"exit_code"`
	ErrorText  string `json:"error_text"`
	CreatedAt  string `json:"created_at"`
}

func (s *sqliteStore) listHooks() ([]hookRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, name, event, match_tool_json, command_json, timeout_ms,
		        fail_policy, enabled, priority, created_at
		   FROM hooks ORDER BY priority DESC, name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []hookRecord{}
	for rows.Next() {
		var rec hookRecord
		var matchJSON, commandJSON string
		var enabled int
		if err := rows.Scan(
			&rec.ID, &rec.Name, &rec.Event, &matchJSON, &commandJSON,
			&rec.TimeoutMS, &rec.FailPolicy, &enabled, &rec.Priority, &rec.CreatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(matchJSON), &rec.MatchTool)
		_ = json.Unmarshal([]byte(commandJSON), &rec.Command)
		if rec.MatchTool == nil {
			rec.MatchTool = []string{}
		}
		if rec.Command == nil {
			rec.Command = []string{}
		}
		rec.Enabled = enabled != 0
		rec.Source = "global"
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *sqliteStore) upsertHook(rec hookRecord) error {
	matchJSON, _ := json.Marshal(rec.MatchTool)
	commandJSON, _ := json.Marshal(rec.Command)
	now := time.Now().UTC().Format(time.RFC3339)
	enabled := 0
	if rec.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO hooks(id, name, event, match_tool_json, command_json, timeout_ms,
		                   fail_policy, enabled, priority, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   name=excluded.name, event=excluded.event, match_tool_json=excluded.match_tool_json,
		   command_json=excluded.command_json, timeout_ms=excluded.timeout_ms,
		   fail_policy=excluded.fail_policy, enabled=excluded.enabled, priority=excluded.priority`,
		rec.ID, rec.Name, rec.Event, string(matchJSON), string(commandJSON), rec.TimeoutMS,
		rec.FailPolicy, enabled, rec.Priority, now,
	)
	return err
}

func (s *sqliteStore) deleteHook(id string) error {
	_, err := s.db.Exec("DELETE FROM hooks WHERE id = ?", id)
	return err
}

func (s *sqliteStore) insertHookLog(rec hookLogRecord) error {
	_, err := s.db.Exec(
		`INSERT INTO hook_logs(id, hook_id, hook_name, event, tool, action,
		                       duration_ms, exit_code, error_text, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.HookID, rec.HookName, rec.Event, rec.Tool, rec.Action,
		rec.DurationMS, rec.ExitCode, rec.ErrorText, rec.CreatedAt,
	)
	if err != nil {
		return err
	}
	// The journal is a rolling window; the UI never needs more than 200 rows.
	_, _ = s.db.Exec(
		`DELETE FROM hook_logs WHERE id NOT IN (
		   SELECT id FROM hook_logs ORDER BY created_at DESC, rowid DESC LIMIT 200
		 )`,
	)
	return nil
}

func (s *sqliteStore) listHookLogs(limit int) ([]hookLogRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.Query(
		`SELECT id, hook_id, hook_name, event, tool, action, duration_ms,
		        exit_code, error_text, created_at
		   FROM hook_logs ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []hookLogRecord{}
	for rows.Next() {
		var rec hookLogRecord
		if err := rows.Scan(
			&rec.ID, &rec.HookID, &rec.HookName, &rec.Event, &rec.Tool,
			&rec.Action, &rec.DurationMS, &rec.ExitCode, &rec.ErrorText, &rec.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func flickStrings(list []string) []flickrt.Value {
	out := make([]flickrt.Value, 0, len(list))
	for _, item := range list {
		out = append(out, item)
	}
	return out
}

func hookValue(rec hookRecord) flickrt.Value {
	if rec.Source == "" {
		rec.Source = "global"
	}
	return flatRecord(
		[]string{
			"id", "name", "event", "match_tool", "command", "timeout_ms",
			"fail_policy", "enabled", "priority", "source",
		},
		[]flickrt.Value{
			rec.ID, rec.Name, rec.Event, flickStrings(rec.MatchTool), flickStrings(rec.Command),
			int32(rec.TimeoutMS), rec.FailPolicy, rec.Enabled, int32(rec.Priority), rec.Source,
		},
	)
}

func hookFromValue(value flickrt.Value) hookRecord {
	rec := flickrt.AsRecord(value)
	return hookRecord{
		ID:         flickrt.FieldString(rec.Get("id")),
		Name:       flickrt.FieldString(rec.Get("name")),
		Event:      flickrt.FieldString(rec.Get("event")),
		MatchTool:  stringsFromList(rec.Get("match_tool")),
		Command:    stringsFromList(rec.Get("command")),
		TimeoutMS:  int(flickrt.FieldInt(rec.Get("timeout_ms"))),
		FailPolicy: flickrt.FieldString(rec.Get("fail_policy")),
		Enabled:    flickrt.AsBool(rec.Get("enabled")),
		Priority:   int(flickrt.FieldInt(rec.Get("priority"))),
		Source:     flickrt.FieldString(rec.Get("source")),
	}
}

func hookLogValue(rec hookLogRecord) flickrt.Value {
	return flatRecord(
		[]string{
			"id", "hook_id", "hook_name", "event", "tool", "action",
			"duration_ms", "exit_code", "error_text", "created_at",
		},
		[]flickrt.Value{
			rec.ID, rec.HookID, rec.HookName, rec.Event, rec.Tool, rec.Action,
			int32(rec.DurationMS), int32(rec.ExitCode), rec.ErrorText, rec.CreatedAt,
		},
	)
}

func hookLogFromValue(value flickrt.Value) hookLogRecord {
	rec := flickrt.AsRecord(value)
	return hookLogRecord{
		ID:         flickrt.FieldString(rec.Get("id")),
		HookID:     flickrt.FieldString(rec.Get("hook_id")),
		HookName:   flickrt.FieldString(rec.Get("hook_name")),
		Event:      flickrt.FieldString(rec.Get("event")),
		Tool:       flickrt.FieldString(rec.Get("tool")),
		Action:     flickrt.FieldString(rec.Get("action")),
		DurationMS: int(flickrt.FieldInt(rec.Get("duration_ms"))),
		ExitCode:   int(flickrt.FieldInt(rec.Get("exit_code"))),
		ErrorText:  flickrt.FieldString(rec.Get("error_text")),
		CreatedAt:  flickrt.FieldString(rec.Get("created_at")),
	}
}

func ffiListHooks(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	list, err := takeDaemon(daemonVal).store.listHooks()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(list))
	for _, rec := range list {
		out = append(out, hookValue(rec))
	}
	return flickrt.Ok(out)
}

func ffiUpsertHook(_ *flickrt.Fiber, daemonVal, recordVal flickrt.Value) flickrt.Value {
	rec := hookFromValue(recordVal)
	if rec.ID == "" {
		rec.ID = newID("hook")
	}
	if err := takeDaemon(daemonVal).store.upsertHook(rec); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteHook(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	if err := takeDaemon(daemonVal).store.deleteHook(flickrt.AsString(idVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

// ffiReadProjectHooks reads <workspace>/.cathedral/hooks.json and applies the
// documented file defaults before validation in Flick. A missing file is an
// empty list, not an error.
func ffiReadProjectHooks(_ *flickrt.Fiber, workspaceVal flickrt.Value) flickrt.Value {
	workspace := flickrt.AsString(workspaceVal)
	path := filepath.Join(workspace, ".cathedral", "hooks.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return flickrt.Ok([]flickrt.Value{})
		}
		return flickrt.Err(err.Error())
	}
	var file struct {
		Hooks []struct {
			ID         *string  `json:"id"`
			Name       string   `json:"name"`
			Event      string   `json:"event"`
			MatchTool  []string `json:"match_tool"`
			Command    []string `json:"command"`
			TimeoutMS  *int     `json:"timeout_ms"`
			FailPolicy *string  `json:"fail_policy"`
			Enabled    *bool    `json:"enabled"`
			Priority   *int     `json:"priority"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return flickrt.Err("invalid .cathedral/hooks.json: " + err.Error())
	}
	out := make([]flickrt.Value, 0, len(file.Hooks))
	for _, item := range file.Hooks {
		rec := hookRecord{
			Name:      item.Name,
			Event:     item.Event,
			MatchTool: item.MatchTool,
			Command:   item.Command,
			Enabled:   true,
			Source:    "project",
		}
		if rec.MatchTool == nil {
			rec.MatchTool = []string{}
		}
		if rec.Command == nil {
			rec.Command = []string{}
		}
		if item.ID != nil && strings.TrimSpace(*item.ID) != "" {
			rec.ID = strings.TrimSpace(*item.ID)
		} else {
			rec.ID = "proj:" + strings.TrimSpace(item.Name)
		}
		rec.TimeoutMS = 5000
		if item.TimeoutMS != nil {
			rec.TimeoutMS = *item.TimeoutMS
		}
		if item.Enabled != nil {
			rec.Enabled = *item.Enabled
		}
		if item.Priority != nil {
			rec.Priority = *item.Priority
		}
		if item.FailPolicy != nil {
			rec.FailPolicy = strings.TrimSpace(*item.FailPolicy)
		} else if rec.Event == "tool_call" {
			rec.FailPolicy = "closed"
		} else {
			rec.FailPolicy = "open"
		}
		out = append(out, hookValue(rec))
	}
	return flickrt.Ok(out)
}

func ffiListHookLogs(_ *flickrt.Fiber, daemonVal, limitVal flickrt.Value) flickrt.Value {
	list, err := takeDaemon(daemonVal).store.listHookLogs(int(flickrt.AsInt(limitVal)))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(list))
	for _, rec := range list {
		out = append(out, hookLogValue(rec))
	}
	return flickrt.Ok(out)
}

func ffiInsertHookLog(_ *flickrt.Fiber, daemonVal, logVal flickrt.Value) flickrt.Value {
	rec := hookLogFromValue(logVal)
	if rec.ID == "" {
		rec.ID = newID("hlog")
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := takeDaemon(daemonVal).store.insertHookLog(rec); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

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
	workspaceVal, commandVal, eventVal, toolVal, sessionVal, payloadVal, timeoutVal flickrt.Value,
) flickrt.Value {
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
