package main

import (
	"context"
	"database/sql"
	"errors"
	"flick.app/flickrt"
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

func ffiCompactOnce(_ *flickrt.Fiber, daemonVal, sessionVal, providerVal, modelVal, autoVal, customVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	sess, err := d.store.getSession(sessionID)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if sess == nil {
		return flickrt.Err("session not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, _, err = d.compactSessionBranch(ctx, sess, flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsBool(autoVal), flickrt.AsString(customVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}
