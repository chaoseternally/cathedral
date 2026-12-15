package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// acpOpencodeDialect is OpenCode's ACP dialect: child sessions tagged in
// `_meta["opencode/child-session"]` (and named "<session>:<call>" in tool
// call ids), `ses_…` background receipts (JSON or prose), `<subagent
// state="…">` completion notifies, the session.compaction client
// capability, and an idle_outcome poll against OpenCode's own database
// (see pollIdleOutcomes). Everything else is the plain dialect.
type acpOpencodeDialect struct{ acpPlainDialect }

func (acpOpencodeDialect) launch(provider, workspaceDir string) (acpLaunchSpec, error) {
	bin, err := exec.LookPath("opencode2")
	if err != nil {
		bin, err = exec.LookPath("opencode")
	}
	if err != nil {
		return acpLaunchSpec{}, errors.New("opencode CLI not found in PATH for opencode-acp provider")
	}
	return acpLaunchSpec{
		provider: provider,
		bin:      bin,
		args:     []string{"acp"},
		cmdDir:   workspaceDir,
		env:      os.Environ(),
	}, nil
}

// clientCapabilities adds the session compaction capability OpenCode needs
// to emit compaction_update frames.
func (acpOpencodeDialect) clientCapabilities(caps map[string]any) map[string]any {
	caps["session"] = map[string]any{"compaction": map[string]any{}}
	return caps
}

// Free-function wrappers keep the historical names (and their OpenCode
// behaviour) for callers and tests that hold no dialect/session.
func acpChildSessionID(params, upd map[string]any, root string) string {
	return acpOpencodeDialect{}.childSessionID(params, upd, root)
}

func acpBackgroundSession(output string) string {
	return acpOpencodeDialect{}.backgroundSession(output)
}

func acpBackgroundReceiptText(text string) string {
	return acpOpencodeDialect{}.backgroundReceiptText(text)
}

func acpSubagentEnds(text string) []acpSubagentEnd {
	return acpOpencodeDialect{}.subagentEnds(text)
}

var acpReceiptJSONPattern = regexp.MustCompile(`\{[^{}]*"sessionID"\s*:\s*"ses_[^"]+"[^{}]*\}`)

var (
	acpSessionIDPattern  = regexp.MustCompile(`"sessionID"\s*:\s*"(ses_[^"]+)"`)
	acpBackgroundProse   = regexp.MustCompile(`working in the background\s*\(\s*sessionID:\s*(ses_[^\s)]+)`)
	acpBackgroundLine    = regexp.MustCompile(`(?:^|\n)\s*sessionID:\s*(ses_\S+)`)
	acpSubagentNotify    = regexp.MustCompile(`<subagent\b[^>]*\bsessionID="(ses_[^"]+)"[^>]*\bstate="(completed|failed|error|cancelled)"`)
	acpSubagentFailed    = regexp.MustCompile(`Subagent failed \(sessionID:\s*(ses_[^)]+)\)`)
	acpSubagentCancelled = regexp.MustCompile(`Subagent cancelled \(sessionID:\s*(ses_[^)]+)\)`)
)

// acpChildSessionID tells which child session an ACP update belongs to. OpenCode
// tags child updates in _meta and names child tool calls "<session>:<call>".
func (acpOpencodeDialect) childSessionID(params, upd map[string]any, root string) string {
	if params != nil {
		if sid, _ := params["sessionId"].(string); strings.TrimSpace(sid) != "" && strings.TrimSpace(sid) != root {
			return strings.TrimSpace(sid)
		}
	}
	if meta, ok := upd["_meta"].(map[string]any); ok {
		switch child := meta["opencode/child-session"].(type) {
		case map[string]any:
			for _, key := range []string{"id", "sessionId", "session_id"} {
				if id, _ := child[key].(string); strings.TrimSpace(id) != "" {
					return strings.TrimSpace(id)
				}
			}
		case string:
			if strings.TrimSpace(child) != "" {
				return strings.TrimSpace(child)
			}
		}
	}
	if sid, _ := upd["sessionId"].(string); strings.TrimSpace(sid) != "" && strings.TrimSpace(sid) != root {
		return strings.TrimSpace(sid)
	}
	if callID, _ := upd["toolCallId"].(string); strings.HasPrefix(callID, "ses_") {
		if i := strings.Index(callID, ":"); i > 0 {
			return callID[:i]
		}
	}
	return ""
}

// acpBackgroundSession reads the receipt of a background subagent: a JSON
// {"sessionID","status":"running"} or the prose "working in the background".
func (acpOpencodeDialect) backgroundSession(output string) string {
	if output == "" {
		return ""
	}
	if m := acpSessionIDPattern.FindStringSubmatch(output); m != nil &&
		strings.Contains(output, `"status"`) && strings.Contains(output, `"running"`) {
		return m[1]
	}
	if m := acpBackgroundProse.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	if m := acpBackgroundLine.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// acpBackgroundReceiptText reads a launch receipt from a parent text chunk.
// Narrower than acpBackgroundSession (no bare sessionID line): normal answer
// prose mentioning a session id must not be swallowed as protocol metadata.
func (acpOpencodeDialect) backgroundReceiptText(text string) string {
	if m := acpSessionIDPattern.FindStringSubmatch(text); m != nil &&
		strings.Contains(text, `"status"`) && strings.Contains(text, `"running"`) {
		return m[1]
	}
	if m := acpBackgroundProse.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

type acpSubagentEnd struct {
	Session string
	Status  string
}

// acpSubagentEnds reads the later notify that a subagent finished.
func (acpOpencodeDialect) subagentEnds(text string) []acpSubagentEnd {
	if !strings.Contains(text, "subagent") && !strings.Contains(text, "Subagent") {
		return nil
	}
	seen := map[string]bool{}
	out := []acpSubagentEnd{}
	push := func(session, status string) {
		if seen[session] {
			return
		}
		seen[session] = true
		out = append(out, acpSubagentEnd{Session: session, Status: status})
	}
	for _, m := range acpSubagentNotify.FindAllStringSubmatch(text, -1) {
		status := "ok"
		if m[2] != "completed" {
			status = "error"
		}
		push(m[1], status)
	}
	for _, m := range acpSubagentFailed.FindAllStringSubmatch(text, -1) {
		push(m[1], "error")
	}
	for _, m := range acpSubagentCancelled.FindAllStringSubmatch(text, -1) {
		push(m[1], "error")
	}
	return out
}

// acpOpenCodeIdleOutcomes is the side-channel poll behind the dialect's
// pollIdleOutcomes; a variable so tests can stub the database read.
var acpOpenCodeIdleOutcomes = openCodeIdleOutcomesFromDB

func (acpOpencodeDialect) pollIdleOutcomes(ids []string) map[string]string {
	return acpOpenCodeIdleOutcomes(ids)
}

type openCodeChildTrace struct {
	Prompt string
	Text   string
	Tools  []acpChildToolSnapshot
	Events []acpChildEvent
}

// acpOpenCodeChildTrace is the side-channel trace reader behind
// hydrateChild; a variable so tests can stub the database read.
var acpOpenCodeChildTrace = openCodeChildTraceFromDB

func (acpOpencodeDialect) hydrateChild(child *acpChildRuntime) bool {
	if child == nil || strings.TrimSpace(child.SessionID) == "" {
		return false
	}
	trace := acpOpenCodeChildTrace(child.SessionID)
	if trace == nil {
		return false
	}
	changed := false
	if strings.TrimSpace(child.Prompt) == "" && strings.TrimSpace(trace.Prompt) != "" {
		child.Prompt = strings.TrimSpace(trace.Prompt)
		changed = true
	}
	if child.Tools == nil {
		child.Tools = map[string]*acpChildToolState{}
	}
	for _, tool := range trace.Tools {
		callID := strings.TrimSpace(tool.CallID)
		if callID == "" {
			continue
		}
		if existing, ok := child.Tools[callID]; ok {
			if tool.Title != "" && existing.Title != tool.Title {
				existing.Title = tool.Title
				changed = true
			}
			if tool.Status != "" && existing.Status != tool.Status {
				existing.Status = tool.Status
				changed = true
			}
			continue
		}
		child.Tools[callID] = &acpChildToolState{
			CallID: callID,
			Title:  tool.Title,
			Status: tool.Status,
		}
		child.ToolOrder = append(child.ToolOrder, callID)
		changed = true
	}
	if len(trace.Events) > 0 && !childHasToolEvents(child) {
		for _, ev := range trace.Events {
			child.Events = append(child.Events, ev)
		}
		if len(child.Events) > acpChildEventCap {
			excess := len(child.Events) - acpChildEventCap
			copy(child.Events, child.Events[excess:])
			child.Events = child.Events[:acpChildEventCap]
		}
		changed = true
	}
	if cleaned := strings.TrimSpace(trace.Text); cleaned != "" {
		if len(cleaned) > len(strings.TrimSpace(child.Text)) {
			child.Text = cleaned
			changed = true
		}
	}
	return changed
}

func childHasToolEvents(child *acpChildRuntime) bool {
	for _, ev := range child.Events {
		if ev.Kind == "tool" || ev.Kind == "error" {
			return true
		}
	}
	return false
}

// openCodeChildTraceFromDB reads a child session's tool calls and assistant
// text from OpenCode's SQLite database (`session_part` + `session_message`).
// OpenCode ACP frequently omits child session_update frames on the parent
// connection, leaving AcpChildPane blank unless hydrated from this store.
func openCodeChildTraceFromDB(sessionID string) *openCodeChildTrace {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	path := openCodeDatabasePath()
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(500)")
	if err != nil {
		return nil
	}
	defer func() { _ = db.Close() }()

	var hasPart int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'session_part'",
	).Scan(&hasPart); err != nil || hasPart == 0 {
		return nil
	}
	var hasMsg int
	_ = db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'session_message'",
	).Scan(&hasMsg)

	var query string
	if hasMsg > 0 {
		query = `
			SELECT p.type, COALESCE(p.call_id, ''), COALESCE(p.time_created, 0), p.data, COALESCE(m.type, '')
			FROM session_part p
			LEFT JOIN session_message m ON m.id = p.message_id
			WHERE p.session_id = ?
			ORDER BY COALESCE(m.seq, 0) ASC, p.time_created ASC, p.ordinal ASC
		`
	} else {
		query = `
			SELECT p.type, COALESCE(p.call_id, ''), COALESCE(p.time_created, 0), p.data, ''
			FROM session_part p
			WHERE p.session_id = ?
			ORDER BY p.time_created ASC, p.ordinal ASC
		`
	}
	rows, err := db.QueryContext(ctx, query, sessionID)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	trace := &openCodeChildTrace{}
	var assistantTexts []string
	toolIndex := 0
	for rows.Next() {
		var partType, callID, rawData, msgType string
		var timeCreated int64
		if err := rows.Scan(&partType, &callID, &timeCreated, &rawData, &msgType); err != nil {
			continue
		}
		if strings.TrimSpace(rawData) == "" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(rawData), &payload); err != nil {
			continue
		}
		switch partType {
		case "text":
			text, _ := payload["text"].(string)
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			if msgType == "user" {
				if trace.Prompt == "" {
					trace.Prompt = text
				}
				continue
			}
			assistantTexts = append(assistantTexts, text)
		case "tool":
			toolIndex++
			id := strings.TrimSpace(callID)
			if id == "" {
				if pid, _ := payload["id"].(string); strings.TrimSpace(pid) != "" {
					id = strings.TrimSpace(pid)
				} else {
					id = fmt.Sprintf("oc_tool_%d", toolIndex)
				}
			}
			title, status := formatOpenCodeToolPart(payload)
			trace.Tools = append(trace.Tools, acpChildToolSnapshot{
				CallID: id,
				Title:  title,
				Status: status,
			})
			evAt := ""
			if timeCreated > 0 {
				if timeCreated > 1e12 {
					evAt = time.UnixMilli(timeCreated).UTC().Format(time.RFC3339)
				} else {
					evAt = time.Unix(timeCreated, 0).UTC().Format(time.RFC3339)
				}
			}
			trace.Events = append(trace.Events, acpChildEvent{
				Kind:   acpChildEventKind(status),
				Title:  title,
				Status: status,
				At:     evAt,
			})
		}
	}
	if len(assistantTexts) > 0 {
		trace.Text = strings.Join(assistantTexts, "\n\n")
	}
	if trace.Prompt == "" && trace.Text == "" && len(trace.Tools) == 0 {
		return nil
	}
	return trace
}

func formatOpenCodeToolPart(payload map[string]any) (string, string) {
	name, _ := payload["name"].(string)
	name = strings.TrimSpace(name)
	state, _ := payload["state"].(map[string]any)
	rawStatus := ""
	title := ""
	var input map[string]any
	if state != nil {
		rawStatus, _ = state["status"].(string)
		title, _ = state["title"].(string)
		input, _ = state["input"].(map[string]any)
	}
	status, _ := normalizeACPToolStatus(rawStatus)
	title = strings.TrimSpace(title)
	if title == "" && input != nil {
		for _, key := range []string{"command", "cmd", "filePath", "file_path", "path", "pattern", "query", "description", "url"} {
			if v, ok := input[key].(string); ok && strings.TrimSpace(v) != "" {
				val := strings.TrimSpace(strings.ReplaceAll(v, "\n", " "))
				if len(val) > 100 {
					val = val[:97] + "..."
				}
				if name != "" {
					title = name + ": " + val
				} else {
					title = val
				}
				break
			}
		}
	}
	if title == "" {
		title = firstNonEmpty(name, "tool")
	}
	return title, status
}

// openCodeDatabasePath is where OpenCode keeps its database under XDG
// paths on every OS: $XDG_DATA_HOME/opencode/opencode.db, else
// ~/.local/share/opencode/opencode.db.
func openCodeDatabasePath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.db")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

// openCodeIdleOutcomesFromDB reads which of the given child sessions
// OpenCode has already parked, from `idle_outcome` in its session table
// (`session_v2` in OpenCode 2, `session` in the older schema). ACP does
// not push the background `<subagent state=…>` notify onto the live
// prompt wire — only into the next model turn — so the background hold
// polls this to clear tasks that already finished. Only `idle_outcome`
// says the turn is over; `time_suspended` is a queue claim of the
// execution lifecycle and settles nothing when an outcome column exists.
// Any failure (missing DB, locked file, changed schema) returns an empty
// map: the hold simply keeps waiting for a notify. Statuses use the
// dialect vocabulary: "ok" | "error" | "stopped".
func openCodeIdleOutcomesFromDB(ids []string) map[string]string {
	out := map[string]string{}
	if len(ids) == 0 {
		return out
	}
	path := openCodeDatabasePath()
	if path == "" {
		return out
	}
	if _, err := os.Stat(path); err != nil {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(500)")
	if err != nil {
		return out
	}
	defer func() { _ = db.Close() }()

	var table string
	// table names are internal constants below, never user input.
	err = db.QueryRowContext(ctx,
		"SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('session_v2', 'session') ORDER BY name = 'session_v2' DESC LIMIT 1",
	).Scan(&table)
	if err != nil || table == "" {
		return out
	}
	var hasIdle, hasSuspended bool
	colRows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return out
	}
	for colRows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt any
		var pk int
		if err := colRows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			continue
		}
		if name == "idle_outcome" {
			hasIdle = true
		}
		if name == "time_suspended" {
			hasSuspended = true
		}
	}
	_ = colRows.Close()
	if !hasIdle && !hasSuspended {
		return out
	}
	columns := []string{"id"}
	if hasIdle {
		columns = append(columns, "idle_outcome")
	}
	if hasSuspended {
		columns = append(columns, "time_suspended")
	}
	placeholders := strings.Repeat("?,", len(ids))
	query := "SELECT " + strings.Join(columns, ", ") + " FROM " + table +
		" WHERE id IN (" + placeholders[:len(placeholders)-1] + ")"
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		vals := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		id, _ := vals[0].(string)
		if id == "" {
			continue
		}
		idx := 1
		if hasIdle {
			switch idleOutcomeText(vals[idx]) {
			case "succeeded":
				out[id] = "ok"
			case "failed":
				out[id] = "error"
			case "interrupted", "cancelled":
				out[id] = "stopped"
			}
			idx++
		}
		if hasSuspended && !hasIdle {
			if n, ok := idleOutcomeNumber(vals[idx]); ok && n > 0 {
				out[id] = "stopped"
			}
		}
	}
	return out
}

func idleOutcomeText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return ""
	}
}

func idleOutcomeNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

func ffiCompactOnce(ctx context.Context, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	autoVal := rec.Get("auto")
	customVal := rec.Get("custom_instructions")
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	sess, err := d.store.getSession(sessionID)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if sess == nil {
		return flickrt.Err("session not found")
	}
	ctx, cancel := context.WithTimeout(ffiCallContext(ctx), 2*time.Minute)
	defer cancel()
	_, _, err = d.compactSessionBranch(ctx, sess, flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsBool(autoVal), flickrt.AsString(customVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}
