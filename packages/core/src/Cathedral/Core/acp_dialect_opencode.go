package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"path/filepath"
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

// acpChildSessionID tells which child session an ACP update belongs to. OpenCode
// tags child updates in _meta and names child tool calls "<session>:<call>".
func (acpOpencodeDialect) childSessionID(params, upd map[string]any, root string) string {
	return dialectChildSession("opencode", params, upd, root)
}

// acpBackgroundSession reads the receipt of a background subagent: a JSON
// {"sessionID","status":"running"} or the prose "working in the background".
func (acpOpencodeDialect) backgroundSession(output string) string {
	return F_Cathedral_Core_AcpDialectLogic__receipt(flickBridgeFiber(), output, true)
}

// acpBackgroundReceiptText reads a launch receipt from a parent text chunk.
// Narrower than acpBackgroundSession (no bare sessionID line): normal answer
// prose mentioning a session id must not be swallowed as protocol metadata.
func (acpOpencodeDialect) backgroundReceiptText(text string) string {
	return F_Cathedral_Core_AcpDialectLogic__receipt(flickBridgeFiber(), text, false)
}

type acpSubagentEnd struct {
	Session string
	Status  string
}

// acpSubagentEnds reads the later notify that a subagent finished.
func (acpOpencodeDialect) subagentEnds(text string) []acpSubagentEnd {
	raw := F_Cathedral_Core_AcpDialectLogic__subagent_ends(flickBridgeFiber(), text)
	var ends []acpSubagentEnd
	if json.Unmarshal([]byte(raw), &ends) != nil {
		return nil
	}
	return ends
}

// acpOpenCodeIdleOutcomes is the side-channel poll behind the dialect's
// pollIdleOutcomes; a variable so tests can stub the database read.
var acpOpenCodeIdleOutcomes = openCodeIdleOutcomesFromDB

func (acpOpencodeDialect) pollIdleOutcomes(ids []string) map[string]string {
	return acpOpenCodeIdleOutcomes(ids)
}

type openCodeChildTrace struct {
	Prompt string                 `json:"prompt"`
	Text   string                 `json:"text"`
	Tools  []acpChildToolSnapshot `json:"tools"`
	Events []flickChildEventWire  `json:"events"`
}

type openCodePart struct {
	PartType    string `json:"part_type"`
	CallID      string `json:"call_id"`
	Payload     string `json:"payload"`
	MessageType string `json:"message_type"`
	At          string `json:"at"`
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
	if trace.Tools == nil {
		trace.Tools = []acpChildToolSnapshot{}
	}
	if trace.Events == nil {
		trace.Events = []flickChildEventWire{}
	}
	raw := F_Cathedral_Core_AcpDialectLogic__merge_trace(flickBridgeFiber(), marshalBridgeValue(childWireOf(child)), marshalBridgeValue(trace))
	var merged flickChildRuntimeWire
	if raw == "" || json.Unmarshal([]byte(raw), &merged) != nil {
		return false
	}
	child.Prompt, child.Text, child.ToolOrder = merged.Prompt, merged.Text, merged.ToolOrder
	if child.Tools == nil {
		child.Tools = map[string]*acpChildToolState{}
	}
	for _, tool := range merged.Tools {
		existing := child.Tools[tool.CallID]
		if existing == nil {
			existing = &acpChildToolState{CallID: tool.CallID}
			child.Tools[tool.CallID] = existing
		}
		existing.Title, existing.Status = tool.Title, tool.Status
	}
	child.Events = child.Events[:0]
	for _, event := range merged.Events {
		child.Events = append(child.Events, convertChildEvent(event))
	}
	return true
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

	var parts []openCodePart
	for rows.Next() {
		var part openCodePart
		var created int64
		if err := rows.Scan(&part.PartType, &part.CallID, &created, &part.Payload, &part.MessageType); err != nil {
			continue
		}
		if created > 1e12 {
			part.At = time.UnixMilli(created).UTC().Format(time.RFC3339)
		} else if created > 0 {
			part.At = time.Unix(created, 0).UTC().Format(time.RFC3339)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil
	}
	raw := F_Cathedral_Core_AcpDialectLogic__child_trace(flickBridgeFiber(), marshalBridgeValue(parts))
	var trace *openCodeChildTrace
	if json.Unmarshal([]byte(raw), &trace) != nil {
		return nil
	}
	return trace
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
		suspended, _ := idleOutcomeNumber(vals[1])
		status := F_Cathedral_Core_AcpDialectLogic__idle_status(flickBridgeFiber(), hasIdle, idleOutcomeText(vals[1]), suspended > 0)
		if status != "" {
			out[id] = status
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

func ffiCompactOnce(ctx context.Context, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	autoVal := rec.Get("auto")
	customVal := rec.Get("custom_instructions")
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	sess, err := d.store.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, errors.New("session not found")
	}
	ctx, cancel := context.WithTimeout(ffiCallContext(ctx), 2*time.Minute)
	defer cancel()
	_, _, err = d.compactSessionBranch(ctx, sess, flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsBool(autoVal), flickrt.AsString(customVal))
	if err != nil {
		return nil, err
	}
	return flickrt.Unit, nil
}
