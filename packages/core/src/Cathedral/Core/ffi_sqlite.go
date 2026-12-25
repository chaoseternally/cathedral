package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Data Models (aligned with packages/contract/src/Cathedral/Contract.fl)
// ============================================================================

type roleOverride struct {
	Effect string `json:"effect"`
	Level  string `json:"level"`
}

type roleRecord struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Provider        string         `json:"provider"`
	Model           string         `json:"model"`
	Thinking        string         `json:"thinking"`
	PolicyOverrides []roleOverride `json:"policy_overrides"`
	Prompt          string         `json:"prompt"`
	CreatedAt       string         `json:"created_at"`
}

type thinkingChoice struct {
	Model string `json:"model"`
	Mode  string `json:"mode"`
}

type sessionRecord struct {
	ID              string           `json:"id"`
	Workspace       string           `json:"workspace"`
	Title           string           `json:"title"`
	Provider        string           `json:"provider"`
	Model           string           `json:"model"`
	ThinkingByModel []thinkingChoice `json:"thinking_by_model"`
	ActiveHeadID    string           `json:"active_head_id"`
	CreatedAt       string           `json:"created_at"`
	// ACP bookkeeping stays server-side; the UI never needs the opaque ids.
	ACPSessionID  string      `json:"-"`
	ACPSyncedHead string      `json:"-"`
	RoleSnapshot  *roleRecord `json:"-"`
}

type toolCallLog struct {
	CallID     string `json:"call_id"`
	Tool       string `json:"tool"`
	Detail     string `json:"detail"`
	Arguments  string `json:"arguments,omitempty"`
	Status     string `json:"status"`
	Output     string `json:"output"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// Child is the persisted snapshot of the ACP child session this call
	// launched (subagent calls only). It rides the same JSON columns as the
	// rest of the log, so child cards survive a reload/restart; nil on every
	// non-subagent call, hence omitempty.
	Child *acpChildSnapshot `json:"child,omitempty"`
}

type messagePartRecord struct {
	PartType  string        `json:"part_type"`
	Text      string        `json:"text"`
	ToolCalls []toolCallLog `json:"tool_calls"`
}

type messageRecord struct {
	ID           string              `json:"id"`
	SessionID    string              `json:"session_id"`
	ParentID     string              `json:"parent_id"`
	Author       string              `json:"author"`
	Model        string              `json:"model"`
	Thinking     string              `json:"thinking"`
	Content      string              `json:"content"`
	ToolCalls    []toolCallLog       `json:"tool_calls,omitempty"`
	Attachments  []attachmentRecord  `json:"attachments,omitempty"`
	Context      *messageContext     `json:"context,omitempty"`
	Parts        []messagePartRecord `json:"parts,omitempty"`
	CreatedAt    string              `json:"created_at"`
	TtftMs       int                 `json:"ttft_ms,omitempty"`
	DurationMs   int                 `json:"duration_ms,omitempty"`
	OutputTokens int                 `json:"output_tokens,omitempty"`
	// Status is the turn lifecycle: streaming (a live draft checkpointed into
	// the DB), done, interrupted (recovered after a crash), cancelled or error.
	// Rows written before the column existed read as "done".
	Status string `json:"status"`
}

// normalizeMessageStatus maps legacy/empty statuses to "done" and passes the
// known lifecycle values through untouched.
func normalizeMessageStatus(status string) string {
	switch strings.TrimSpace(status) {
	case "streaming", "done", "interrupted", "cancelled", "error":
		return strings.TrimSpace(status)
	default:
		return "done"
	}
}

// skillSnapshot is one SKILL.md exactly as the turn that activated it saw it.
// The body is complete: skills are never truncated, so a snapshot is the same
// text the provider received, even after the file on disk changed or vanished.
type skillSnapshot struct {
	Name     string `json:"name"`
	Source   string `json:"source"`
	Location string `json:"location"`
	Bytes    int64  `json:"bytes"`
	Content  string `json:"content"`
}

// referenceSnapshot is one resolved `@` reference exactly as the turn that
// used it saw it. `Content` is the rendered block the provider received, so a
// retry or a fork replays the same text after the target changed on disk.
type referenceSnapshot struct {
	Kind    string `json:"reference_kind"`
	Target  string `json:"target"`
	Status  string `json:"status"`
	Bytes   int64  `json:"bytes"`
	Content string `json:"content"`
}

// messageContext is the structured context of a user message, persisted as
// `messages.context_json`. Empty skill and reference lists mean the turn used
// neither.
type messageContext struct {
	Skills     []skillSnapshot     `json:"skills,omitempty"`
	References []referenceSnapshot `json:"references,omitempty"`
}

// isEmpty reports whether a snapshot carries nothing worth persisting.
func (c *messageContext) isEmpty() bool {
	return c == nil || (len(c.Skills) == 0 && len(c.References) == 0)
}

// attachmentRecord is the public metadata stored on a message. Filesystem
// paths stay in the attachments table and never reach the wire contract.
type attachmentRecord struct {
	ID           string `json:"id"`
	SessionID    string `json:"session_id"`
	Name         string `json:"name"`
	Mime         string `json:"mime"`
	Size         int64  `json:"size"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	HasThumbnail bool   `json:"has_thumbnail"`
	CreatedAt    string `json:"created_at"`
	inlinePath   string
	// Kind is "image" or "text"; snapshots written before the split carry an
	// empty kind and read as images. The JSON key matches the contract field
	// (`kind` alone is a reserved Flick word).
	Kind      string `json:"attachment_kind,omitempty"`
	LineCount int    `json:"line_count,omitempty"`
}

type attachmentRow struct {
	Attachment    attachmentRecord
	StoragePath   string
	ThumbnailPath string
}

// attachmentKindText mirrors Contract.AttachmentKind.Text. Normalizing and
// validating the kind stays in Flick (Contract.attachment_kind_of); Go only
// needs the literal to decide how a turn serializes.
const attachmentKindText = "text"

// isTextAttachment reports whether the stored attachment is a pasted text file
// rather than a vision part.
func (a attachmentRecord) isTextAttachment() bool { return a.Kind == attachmentKindText }

// compactionRecord is a persisted summary of a prefix of one session branch.
// It never changes the message tree: the live feed and fork points stay intact.
type compactionRecord struct {
	ID               string `json:"id"`
	SessionID        string `json:"session_id"`
	CoveredThroughID string `json:"covered_through_id"`
	Summary          string `json:"summary"`
	CreatedAt        string `json:"created_at"`
}

// sessionUsage is the provider-reported usage of the last model request.
type sessionUsage struct {
	SessionID       string `json:"session_id"`
	InputTokens     int    `json:"input_tokens"`
	OutputTokens    int    `json:"output_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
	Model           string `json:"model"`
	MeasuredAt      string `json:"measured_at"`
}

// providerUsage is one model request as the provider reported it.
type providerUsage struct {
	InputTokens     int
	OutputTokens    int
	CacheReadTokens int
}

type policyProfile struct {
	FsRead   string `json:"fs_read"`
	FsWrite  string `json:"fs_write"`
	Shell    string `json:"shell"`
	Net      string `json:"net"`
	Mcp      string `json:"mcp"`
	Subagent string `json:"subagent"`
	UseBwrap bool   `json:"use_bwrap"`
}

func defaultPolicyProfile() policyProfile {
	return policyProfile{
		FsRead: "allow", FsWrite: "ask", Shell: "ask",
		Net: "deny", Mcp: "ask", Subagent: "allow", UseBwrap: true,
	}
}

// sessionQueueRecord is one message queued while a turn streams. It is
// persisted on the daemon so the queue drains after the HTTP client that
// enqueued it is long gone. `references` rides the same JSON shape as the
// turn request (`kind`/`target`); the Flick storage layer encodes it.
type sessionQueueRecord struct {
	ID            string   `json:"id"`
	SessionID     string   `json:"session_id"`
	Position      int      `json:"position"`
	Content       string   `json:"content"`
	AttachmentIDs []string `json:"attachment_ids"`
	Skills        []string `json:"skills"`
	References    []struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	} `json:"references"`
	CreatedAt string `json:"created_at"`
}

// sessionQueueDDL is the queue table. The Flick schema
// (Storage.Schema) carries the identical statement; it is also executed
// here so Go-side queue users (tests, drain helpers) never race startup
// ordering. IF NOT EXISTS keeps both paths idempotent.
const sessionQueueDDL = `CREATE TABLE IF NOT EXISTS session_queue (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	position INTEGER NOT NULL DEFAULT 0,
	content TEXT NOT NULL DEFAULT '',
	attachment_ids_json TEXT NOT NULL DEFAULT '[]',
	skills_json TEXT NOT NULL DEFAULT '[]',
	references_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
)`

const sessionQueueIndexDDL = `CREATE INDEX IF NOT EXISTS idx_session_queue_session ON session_queue(session_id, position, created_at)`

type cronRecord struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	Schedule              string `json:"schedule"`
	Prompt                string `json:"prompt"`
	RoleID                string `json:"role_id"`
	Workspace             string `json:"workspace"`
	Provider              string `json:"provider"`
	Model                 string `json:"model"`
	Thinking              string `json:"thinking"`
	PermissionMode        string `json:"permission_mode"`
	Enabled               bool   `json:"enabled"`
	LastRunAt             string `json:"last_run_at"`
	CreatedAt             string `json:"created_at"`
	OwnerPluginID         string `json:"owner_plugin_id,omitempty"`
	ScopeID               string `json:"scope_id,omitempty"`
	Kind                  string `json:"kind,omitempty"`
	RunAt                 string `json:"run_at,omitempty"`
	Paused                bool   `json:"paused"`
	LastClaimedOccurrence string `json:"last_claimed_occurrence,omitempty"`
	DeliveryTarget        string `json:"delivery_target,omitempty"`
}

// cronRunRecord is one recorded cron execution. ToolCalls/Parts are the
// parsed shapes (the same JSON the messages table carries, so the WS
// broadcast and the HTTP `run` body agree field for field); the JSON
// columns are derived from them only at the SQL edge.
type cronRunRecord struct {
	ID             string              `json:"id"`
	CronID         string              `json:"cron_id"`
	Status         string              `json:"status"`
	Trigger        string              `json:"trigger"`
	Workspace      string              `json:"workspace"`
	Provider       string              `json:"provider"`
	Model          string              `json:"model"`
	Thinking       string              `json:"thinking"`
	PermissionMode string              `json:"permission_mode"`
	Prompt         string              `json:"prompt"`
	ThinkingText   string              `json:"thinking_text"`
	Content        string              `json:"content"`
	ToolCalls      []toolCallLog       `json:"tool_calls"`
	Parts          []messagePartRecord `json:"parts"`
	ErrorText      string              `json:"error_text"`
	DurationMs     int64               `json:"duration_ms"`
	InputTokens    int                 `json:"input_tokens"`
	OutputTokens   int                 `json:"output_tokens"`
	StartedAt      string              `json:"started_at"`
	FinishedAt     string              `json:"finished_at"`
}

type subagentTaskRecord struct {
	ID                  string     `json:"id"`
	SessionID           string     `json:"session_id"`
	RoleSnapshot        roleRecord `json:"role_snapshot"`
	Prompt              string     `json:"prompt"`
	Status              string     `json:"status"`
	ResultText          string     `json:"result_text"`
	ErrorText           string     `json:"error_text"`
	CreatedAt           string     `json:"created_at"`
	StartedAt           string     `json:"started_at"`
	FinishedAt          string     `json:"finished_at"`
	Delivered           bool       `json:"-"`
	NotificationPending bool       `json:"-"`
}

type jobRecord struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	SessionID string `json:"session_id"`
	Output    string `json:"output"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type pendingApproval struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id"`
	Tool       string    `json:"tool"`
	Effect     string    `json:"effect"`
	Detail     string    `json:"detail"`
	PluginID   string    `json:"plugin_id,omitempty"`
	ScopeID    string    `json:"scope_id,omitempty"`
	ScopeLabel string    `json:"scope_label,omitempty"`
	CreatedAt  string    `json:"created_at"`
	ch         chan bool `json:"-"`
}

type modelInfo struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Provider        string   `json:"provider"`
	ContextLimit    int      `json:"context_limit"`
	OutputLimit     int      `json:"output_limit"`
	ThinkingModes   []string `json:"thinking_modes"`
	DefaultThinking string   `json:"default_thinking,omitempty"`
	SupportsImages  *bool    `json:"supports_images,omitempty"`
	RecommendedAPI  string   `json:"-"`
	ReasoningField  string   `json:"-"`
}

// ============================================================================
// SQLite Store (in-process modernc.org/sqlite + WAL mode + parameterized SQL)
// ============================================================================

type sqliteStore struct {
	// db is the single writer connection. All mutations and transactions run
	// through it so writes stay serialized.
	db *sql.DB
	// readDB is a separate read-only pool over the same WAL database, so
	// concurrent reads do not contend with the writer connection.
	readDB    *sql.DB
	masterKey []byte

	sessionQueueOnce       sync.Once
	sessionQueueErr        error
	sessionWorktreeOnce    sync.Once
	sessionWorktreeErr     error
	cronOnce               sync.Once
	pendingHooksOnce       sync.Once
	pendingHooksErr        error
	hotIndexesMu           sync.Mutex
	hotIndexesReady        bool
	pluginJobsOnce         sync.Once
	pluginScopesOnce       sync.Once
	pluginScopeColumnsOnce sync.Once
}

// hasTable reports whether a table exists yet; Go-side migrations may run
// before Flick's schema creates it.
func (s *sqliteStore) hasTable(name string) bool {
	if s == nil || s.db == nil {
		return false
	}
	var count int
	return s.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&count) == nil && count > 0
}

// reader returns the read pool, falling back to the writer for hand-built
// stores in tests that only set db.
func (s *sqliteStore) reader() *sql.DB {
	if s == nil {
		return nil
	}
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func loadMasterKeyFile(keyPath string) ([]byte, error) {
	b, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("invalid master.key length: got %d bytes, want 32", len(b))
	}
	_ = os.Chmod(keyPath, 0o600)
	return b, nil
}

func loadOrCreateMasterKey(dbPath string) ([]byte, error) {
	keyPath := filepath.Join(filepath.Dir(dbPath), "master.key")
	if b, err := loadMasterKeyFile(keyPath); err == nil {
		return b, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return loadMasterKeyFile(keyPath)
		}
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return nil, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(keyPath)
		return nil, err
	}
	return key, nil
}

const terminalConfigKey = "terminal_config"

func isSecretKey(k string) bool {
	lk := strings.ToLower(k)
	// The terminal profile is opaque pasted text that may embed credentials,
	// so it rides the same encrypted-at-rest path as provider keys.
	return lk == terminalConfigKey || strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "verifier") || strings.Contains(lk, "secret")
}

func (s *sqliteStore) encryptValue(plain string) (string, error) {
	if plain == "" {
		return plain, nil
	}
	if len(s.masterKey) != 32 {
		return "", errors.New("master key is missing or invalid")
	}
	block, err := aes.NewCipher(s.masterKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return "enc1:" + base64.RawStdEncoding.EncodeToString(ct), nil
}

func (s *sqliteStore) decryptValue(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if !strings.HasPrefix(stored, "enc1:") {
		return stored, nil
	}
	if len(s.masterKey) != 32 {
		return "", errors.New("master key is missing or invalid")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, "enc1:"))
	if err != nil {
		return "", errors.New("secret cannot be decrypted")
	}
	block, err := aes.NewCipher(s.masterKey)
	if err != nil {
		return "", errors.New("secret cannot be decrypted")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return "", errors.New("secret cannot be decrypted")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", errors.New("secret cannot be decrypted")
	}
	return string(plain), nil
}

func newSQLiteStore(dbPath string) (*sqliteStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	masterKey, err := loadOrCreateMasterKey(dbPath)
	if err != nil {
		return nil, err
	}
	// synchronous(FULL) makes every committed checkpoint fsync the WAL, so a
	// power loss cannot take checkpointed turn progress with it.
	writeDSN := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, err
	}
	// One writer connection serializes every write and transaction. Readers
	// use a separate pool below and only need WAL + busy_timeout + query_only.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	_ = os.Chmod(dbPath, 0o600)
	store := &sqliteStore{db: db, masterKey: masterKey}
	if err := store.ensureSessionQueueSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.ensureSessionWorktreeColumns(); err != nil {
		_ = db.Close()
		return nil, err
	}
	store.ensureCronSchema()
	store.ensureHotIndexes()

	readDSN := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=query_only(ON)"
	readDB, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	if err := readDB.Ping(); err != nil {
		_ = readDB.Close()
		_ = db.Close()
		return nil, err
	}
	store.readDB = readDB
	return store, nil
}

// Hot-query indexes mirrored in Storage.Schema. Missing tables/columns on a
// pre-migration database make these harmless no-ops; Flick's migration creates
// them once the tables and columns exist.
var hotIndexDDL = []string{
	`CREATE INDEX IF NOT EXISTS idx_messages_session_created ON messages(session_id, created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_tool_logs_session ON tool_logs(session_id)`,
	`CREATE INDEX IF NOT EXISTS idx_sessions_owner_scope_created ON sessions(owner_scope_id, created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_messages_status ON messages(status)`,
}

func (s *sqliteStore) ensureHotIndexes() {
	if s == nil || s.db == nil {
		return
	}
	s.hotIndexesMu.Lock()
	defer s.hotIndexesMu.Unlock()
	if s.hotIndexesReady {
		return
	}
	allReady := true
	for _, ddl := range hotIndexDDL {
		if _, err := s.db.Exec(ddl); err != nil {
			allReady = false
		}
	}
	if allReady {
		s.hotIndexesReady = true
	}
}

// ensureSessionWorktreeColumns adds the git-worktree columns to sessions on
// older databases (duplicate-column errors are the expected no-op). Flick's
// Schema migration carries the same ALTERs; this keeps Go-side readers
// (checkpoint tests, future primitives) safe before it runs.
func (s *sqliteStore) ensureSessionWorktreeColumns() error {
	if s == nil || s.db == nil || !s.hasTable("sessions") {
		return nil
	}
	s.sessionWorktreeOnce.Do(func() {
		for _, col := range []string{"worktree_path", "worktree_branch", "base_branch", "source_workspace"} {
			_, _ = s.db.Exec("ALTER TABLE sessions ADD COLUMN " + col + " TEXT NOT NULL DEFAULT ''")
		}
	})
	return s.sessionWorktreeErr
}

// ensureSessionQueueSchema creates the queue table/index if missing. A
// foreign key to a not-yet-created sessions table is legal in SQLite, so
// this is safe before Flick's schema migration runs. Guarded so it runs once
// per opened store instead of on every queue call.
func (s *sqliteStore) ensureSessionQueueSchema() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.sessionQueueOnce.Do(func() {
		if _, err := s.db.Exec(sessionQueueDDL); err != nil {
			s.sessionQueueErr = err
			return
		}
		_, s.sessionQueueErr = s.db.Exec(sessionQueueIndexDDL)
	})
	return s.sessionQueueErr
}

func decodeQueueStringList(raw string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(strings.TrimSpace(raw)), &out)
	if out == nil {
		return []string{}
	}
	return out
}

func encodeQueueStringList(values []string) string {
	if values == nil {
		values = []string{}
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(b)
}

type sessionQueueRef struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

const sessionQueueColumns = "id, session_id, position, content, attachment_ids_json, skills_json, references_json, created_at"

func scanSessionQueueRow(scan func(dest ...any) error) (sessionQueueRecord, error) {
	var rec sessionQueueRecord
	var attachmentsJSON, skillsJSON, refsJSON string
	err := scan(&rec.ID, &rec.SessionID, &rec.Position, &rec.Content,
		&attachmentsJSON, &skillsJSON, &refsJSON, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	rec.AttachmentIDs = decodeQueueStringList(attachmentsJSON)
	rec.Skills = decodeQueueStringList(skillsJSON)
	var refs []sessionQueueRef
	_ = json.Unmarshal([]byte(strings.TrimSpace(refsJSON)), &refs)
	rec.References = []struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}{}
	for _, ref := range refs {
		rec.References = append(rec.References, struct {
			Kind   string `json:"kind"`
			Target string `json:"target"`
		}{Kind: ref.Kind, Target: ref.Target})
	}
	return rec, nil
}

func encodeQueueReferences(refs []struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}) string {
	out := make([]sessionQueueRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, sessionQueueRef{Kind: ref.Kind, Target: ref.Target})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// listSessionQueueItems returns one session's queued sends in drain order.
func (s *sqliteStore) listSessionQueueItems(sessionID string) ([]sessionQueueRecord, error) {
	if err := s.ensureSessionQueueSchema(); err != nil {
		return nil, err
	}
	rows, err := s.reader().Query(
		"SELECT "+sessionQueueColumns+" FROM session_queue WHERE session_id = ? ORDER BY position ASC, created_at ASC, rowid ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sessionQueueRecord{}
	for rows.Next() {
		rec, err := scanSessionQueueRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// enqueueSessionQueueItem appends one item at the tail position (unless the
// caller pinned one) and returns the stored row.
func (s *sqliteStore) enqueueSessionQueueItem(rec sessionQueueRecord) (sessionQueueRecord, error) {
	if err := s.ensureSessionQueueSchema(); err != nil {
		return rec, err
	}
	if rec.ID == "" {
		rec.ID = newID("queue")
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if rec.Position == 0 {
		var next int
		err := s.db.QueryRow(
			"SELECT COALESCE(MAX(position), 0) + 1 FROM session_queue WHERE session_id = ?", rec.SessionID,
		).Scan(&next)
		if err != nil {
			return rec, err
		}
		rec.Position = next
	}
	_, err := s.db.Exec(
		`INSERT INTO session_queue(id, session_id, position, content, attachment_ids_json, skills_json, references_json, created_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		rec.ID, rec.SessionID, rec.Position, rec.Content,
		encodeQueueStringList(rec.AttachmentIDs), encodeQueueStringList(rec.Skills),
		encodeQueueReferences(rec.References), rec.CreatedAt,
	)
	if err != nil {
		return rec, err
	}
	return scanSessionQueueRow(func(dest ...any) error {
		return s.db.QueryRow("SELECT "+sessionQueueColumns+" FROM session_queue WHERE id = ?", rec.ID).Scan(dest...)
	})
}

// deleteSessionQueueItem removes one item; the bool reports affected rows.
func (s *sqliteStore) deleteSessionQueueItem(sessionID, id string) (bool, error) {
	if err := s.ensureSessionQueueSchema(); err != nil {
		return false, err
	}
	res, err := s.db.Exec("DELETE FROM session_queue WHERE session_id = ? AND id = ?", sessionID, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// takeFirstSessionQueueItem atomically removes and returns the head item.
func (s *sqliteStore) takeFirstSessionQueueItem(sessionID string) (sessionQueueRecord, bool, error) {
	if err := s.ensureSessionQueueSchema(); err != nil {
		return sessionQueueRecord{}, false, err
	}
	items, err := s.listSessionQueueItems(sessionID)
	if err != nil || len(items) == 0 {
		return sessionQueueRecord{}, false, err
	}
	head := items[0]
	deleted, err := s.deleteSessionQueueItem(sessionID, head.ID)
	if err != nil || !deleted {
		return sessionQueueRecord{}, false, err
	}
	return head, true, nil
}

// clearSessionQueue drops every queued item of a session (session deletion
// also relies on ON DELETE CASCADE; this is the explicit counterpart).
func (s *sqliteStore) clearSessionQueue(sessionID string) error {
	if err := s.ensureSessionQueueSchema(); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM session_queue WHERE session_id = ?", sessionID)
	return err
}

func (s *sqliteStore) getSessionACPID(sessionID string) string {
	if s == nil || sessionID == "" {
		return ""
	}
	var acpID string
	_ = s.reader().QueryRow("SELECT acp_session_id FROM sessions WHERE id = ?", sessionID).Scan(&acpID)
	return strings.TrimSpace(acpID)
}

func (s *sqliteStore) setSessionACPID(sessionID, acpSessionID string) error {
	if s == nil || sessionID == "" {
		return nil
	}
	_, err := s.db.Exec("UPDATE sessions SET acp_session_id = ? WHERE id = ?", strings.TrimSpace(acpSessionID), sessionID)
	return err
}

func decodeRoleOverrides(raw string) []roleOverride {
	out := []roleOverride{}
	raw = strings.TrimSpace(raw)
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (s *sqliteStore) listRoles() ([]roleRecord, error) {
	rows, err := s.reader().Query("SELECT id, name, provider, model, thinking, policy_overrides_json, system_prompt FROM roles ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []roleRecord{}
	for rows.Next() {
		var r roleRecord
		var overridesJSON string
		if err := rows.Scan(&r.ID, &r.Name, &r.Provider, &r.Model, &r.Thinking, &overridesJSON, &r.Prompt); err != nil {
			return nil, err
		}
		r.PolicyOverrides = decodeRoleOverrides(overridesJSON)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *sqliteStore) getRole(id string) (*roleRecord, error) {
	var r roleRecord
	var overridesJSON string
	err := s.reader().QueryRow("SELECT id, name, provider, model, thinking, policy_overrides_json, system_prompt FROM roles WHERE id = ?", id).
		Scan(&r.ID, &r.Name, &r.Provider, &r.Model, &r.Thinking, &overridesJSON, &r.Prompt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.PolicyOverrides = decodeRoleOverrides(overridesJSON)
	return &r, nil
}

// decodeThinkingMap reads the persisted per-model thinking choices. The raw
// text may predate this column, so malformed/empty JSON means "no choices".
func decodeThinkingMap(raw string) map[string]string {
	out := map[string]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func thinkingChoices(choices map[string]string) []thinkingChoice {
	out := make([]thinkingChoice, 0, len(choices))
	models := make([]string, 0, len(choices))
	for model := range choices {
		models = append(models, model)
	}
	sort.Strings(models)
	for _, model := range models {
		out = append(out, thinkingChoice{Model: model, Mode: choices[model]})
	}
	return out
}

func (s *sqliteStore) getSession(id string) (*sessionRecord, error) {
	var sRec sessionRecord
	var thinkingJSON string
	err := s.reader().QueryRow(
		"SELECT id, workspace, title, provider, model, thinking_by_model_json, active_head_id, created_at, acp_session_id, acp_synced_head_id FROM sessions WHERE id = ?", id,
	).Scan(&sRec.ID, &sRec.Workspace, &sRec.Title, &sRec.Provider, &sRec.Model, &thinkingJSON, &sRec.ActiveHeadID, &sRec.CreatedAt, &sRec.ACPSessionID, &sRec.ACPSyncedHead)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sRec.ThinkingByModel = thinkingChoices(decodeThinkingMap(thinkingJSON))
	return &sRec, nil
}

func (s *sqliteStore) resetSessionACP(id string) error {
	_, err := s.db.Exec("UPDATE sessions SET acp_session_id = '', acp_synced_head_id = '' WHERE id = ?", id)
	return err
}

func (s *sqliteStore) getSessionACPState(id string) (acpID, syncedHead string) {
	_ = s.reader().QueryRow("SELECT acp_session_id, acp_synced_head_id FROM sessions WHERE id = ?", id).Scan(&acpID, &syncedHead)
	return strings.TrimSpace(acpID), strings.TrimSpace(syncedHead)
}

// setACPSyncedHead records the ACP-sync watermark: the newest assistant
// message whose content the provider's session already holds. Synthetic
// (provider-initiated) turns finalized in Go advance the watermark here,
// mirroring Flick's SessionStore.set_acp_synced_head for regular turns.
func (s *sqliteStore) setACPSyncedHead(id, head string) error {
	_, err := s.db.Exec("UPDATE sessions SET acp_synced_head_id = ? WHERE id = ?", head, id)
	return err
}

// updateMessageParent rewrites a message's parent pointer. upsertMessage
// deliberately keeps identity fields on conflict, so inserting a synthetic
// turn into an existing chain (preempted by a user message that was already
// appended under the synthetic's parent) needs this direct update.
func (s *sqliteStore) updateMessageParent(id, parent string) error {
	_, err := s.db.Exec("UPDATE messages SET parent_id = ? WHERE id = ?", parent, id)
	return err
}

// pendingHook is one queued turn_end hook payload: a synthetic ACP turn is
// finalized in Go, which cannot run Flick's HookRuntime, so the completion
// is queued here and drained by Flick (which owns rule matching/logging).
type pendingHook struct {
	SessionID string
	Payload   string
}

const pendingHooksDDL = `CREATE TABLE IF NOT EXISTS acp_pending_hooks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL DEFAULT '',
	payload TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT ''
)`

// ensurePendingHooksSchema creates the lazy hook queue table once per store.
func (s *sqliteStore) ensurePendingHooksSchema() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.pendingHooksOnce.Do(func() {
		_, s.pendingHooksErr = s.db.Exec(pendingHooksDDL)
	})
	return s.pendingHooksErr
}

// enqueuePendingHook stores one turn_end payload for Flick to fire. The
// table is created lazily so no schema migration is needed for the queue.
func (s *sqliteStore) enqueuePendingHook(sessionID, payload string) error {
	if err := s.ensurePendingHooksSchema(); err != nil {
		return err
	}
	_, err := s.db.Exec(
		"INSERT INTO acp_pending_hooks(session_id, payload, created_at) VALUES(?,?,?)",
		sessionID, payload, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// takePendingHooks atomically reads and deletes every queued payload in
// insertion order, so a drain never fires the same completion twice.
func (s *sqliteStore) takePendingHooks() ([]pendingHook, error) {
	if err := s.ensurePendingHooksSchema(); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT session_id, payload FROM acp_pending_hooks ORDER BY id ASC")
	if err != nil {
		return nil, err
	}
	out := []pendingHook{}
	for rows.Next() {
		var h pendingHook
		if err := rows.Scan(&h.SessionID, &h.Payload); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if _, err := tx.Exec("DELETE FROM acp_pending_hooks"); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *sqliteStore) insertCompaction(rec compactionRecord) error {
	_, err := s.db.Exec(
		"INSERT INTO session_compactions(id, session_id, covered_through_id, summary, created_at) VALUES(?,?,?,?,?)",
		rec.ID, rec.SessionID, rec.CoveredThroughID, rec.Summary, rec.CreatedAt,
	)
	return err
}

func (s *sqliteStore) listCompactions(sessionID string) ([]compactionRecord, error) {
	rows, err := s.reader().Query(
		"SELECT id, session_id, covered_through_id, summary, created_at FROM session_compactions WHERE session_id = ? ORDER BY created_at ASC, rowid ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []compactionRecord{}
	for rows.Next() {
		var rec compactionRecord
		if err := rows.Scan(&rec.ID, &rec.SessionID, &rec.CoveredThroughID, &rec.Summary, &rec.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *sqliteStore) saveSessionUsage(u sessionUsage) error {
	_, err := s.db.Exec(
		`INSERT INTO session_usage(session_id, input_tokens, output_tokens, cache_read_tokens, model, measured_at)
		 VALUES(?,?,?,?,?,?)
		 ON CONFLICT(session_id) DO UPDATE SET
		   input_tokens = excluded.input_tokens,
		   output_tokens = excluded.output_tokens,
		   cache_read_tokens = excluded.cache_read_tokens,
		   model = excluded.model,
		   measured_at = excluded.measured_at`,
		u.SessionID, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.Model, u.MeasuredAt,
	)
	return err
}

func (s *sqliteStore) getSessionUsage(sessionID string) (sessionUsage, bool, error) {
	var u sessionUsage
	err := s.reader().QueryRow(
		"SELECT session_id, input_tokens, output_tokens, cache_read_tokens, model, measured_at FROM session_usage WHERE session_id = ?",
		sessionID,
	).Scan(&u.SessionID, &u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.Model, &u.MeasuredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionUsage{}, false, nil
	}
	if err != nil {
		return sessionUsage{}, false, err
	}
	return u, true, nil
}

func (s *sqliteStore) clearSessionUsage(sessionID string) error {
	_, err := s.db.Exec("DELETE FROM session_usage WHERE session_id = ?", sessionID)
	return err
}

func encodeAttachments(attachments []attachmentRecord) string {
	if len(attachments) == 0 {
		return ""
	}
	b, err := json.Marshal(attachments)
	if err != nil {
		return ""
	}
	return string(b)
}

func encodeMessageContext(ctx *messageContext) string {
	if ctx.isEmpty() {
		return ""
	}
	b, err := json.Marshal(ctx)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeMessageContext(raw string) *messageContext {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var ctx messageContext
	if json.Unmarshal([]byte(raw), &ctx) != nil {
		return nil
	}
	if ctx.isEmpty() {
		return nil
	}
	return &ctx
}

func decodeAttachments(raw string) []attachmentRecord {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []attachmentRecord
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

const messageColumns = "id, session_id, parent_id, author, model, thinking, content, tool_calls_json, attachments_json, context_json, parts_json, created_at, ttft_ms, duration_ms, output_tokens, status"

type messageScanRow struct {
	record          messageRecord
	toolCallsJSON   string
	attachmentsJSON string
	contextJSON     string
	partsJSON       string
}

func (r *messageScanRow) finish() messageRecord {
	m := r.record
	m.Status = normalizeMessageStatus(m.Status)
	m.Attachments = decodeAttachments(r.attachmentsJSON)
	m.Context = decodeMessageContext(r.contextJSON)
	if r.toolCallsJSON != "" {
		var logs []toolCallLog
		if json.Unmarshal([]byte(r.toolCallsJSON), &logs) == nil && len(logs) > 0 {
			m.ToolCalls = logs
		}
	}
	if r.partsJSON != "" {
		var parts []messagePartRecord
		if json.Unmarshal([]byte(r.partsJSON), &parts) == nil && len(parts) > 0 {
			m.Parts = parts
		}
	}
	return m
}

func scanMessageRow(scan func(dest ...any) error) (messageRecord, error) {
	var row messageScanRow
	err := scan(&row.record.ID, &row.record.SessionID, &row.record.ParentID, &row.record.Author, &row.record.Model, &row.record.Thinking, &row.record.Content, &row.toolCallsJSON, &row.attachmentsJSON, &row.contextJSON, &row.partsJSON, &row.record.CreatedAt, &row.record.TtftMs, &row.record.DurationMs, &row.record.OutputTokens, &row.record.Status)
	if err != nil {
		return messageRecord{}, err
	}
	return row.finish(), nil
}

// getMessage reads one message by id; the second result is false when no such
// row exists. Streaming checkpoints snapshot the live draft through it.
func (s *sqliteStore) getMessage(id string) (messageRecord, bool, error) {
	m, err := scanMessageRow(func(dest ...any) error {
		return s.reader().QueryRow("SELECT "+messageColumns+" FROM messages WHERE id = ?", id).Scan(dest...)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return messageRecord{}, false, nil
	}
	if err != nil {
		return messageRecord{}, false, err
	}
	return m, true, nil
}

func (s *sqliteStore) listMessages(sessionID string) ([]messageRecord, error) {
	rows, err := s.reader().Query(
		"SELECT "+messageColumns+" FROM messages WHERE session_id = ? ORDER BY created_at ASC, rowid ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []messageRecord{}
	for rows.Next() {
		m, err := scanMessageRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *sqliteStore) insertMessage(m messageRecord) error {
	query, args := insertMessageSQL(m)
	_, err := s.db.Exec(query, args...)
	return err
}

func insertMessageSQL(m messageRecord) (string, []any) {
	toolCallsJSON := ""
	if len(m.ToolCalls) > 0 {
		if b, err := json.Marshal(m.ToolCalls); err == nil {
			toolCallsJSON = string(b)
		}
	}
	partsJSON := ""
	if len(m.Parts) > 0 {
		if b, err := json.Marshal(m.Parts); err == nil {
			partsJSON = string(b)
		}
	}
	return "INSERT INTO messages(id, session_id, parent_id, author, model, thinking, content, tool_calls_json, attachments_json, context_json, parts_json, created_at, ttft_ms, duration_ms, output_tokens, status) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		[]any{m.ID, m.SessionID, m.ParentID, m.Author, m.Model, m.Thinking, m.Content, toolCallsJSON, encodeAttachments(m.Attachments), encodeMessageContext(m.Context), partsJSON, m.CreatedAt, m.TtftMs, m.DurationMs, m.OutputTokens, normalizeMessageStatus(m.Status)}
}

// upsertMessageSQL is the checkpoint write: the first call inserts the live
// draft, later calls refresh only the fields a turn accumulates. Identity
// fields (session, parent, created_at, attachments, context) stay as first
// written so a checkpoint can never reparent a message.
func upsertMessageSQL(m messageRecord) (string, []any) {
	query, args := insertMessageSQL(m)
	query += " ON CONFLICT(id) DO UPDATE SET author=excluded.author, model=excluded.model, thinking=excluded.thinking, content=excluded.content, tool_calls_json=excluded.tool_calls_json, parts_json=excluded.parts_json, ttft_ms=excluded.ttft_ms, duration_ms=excluded.duration_ms, output_tokens=excluded.output_tokens, status=excluded.status"
	return query, args
}

func (s *sqliteStore) upsertMessage(m messageRecord) error {
	query, args := upsertMessageSQL(m)
	_, err := s.db.Exec(query, args...)
	return err
}

// close flushes and closes both SQLite pools so a graceful shutdown finishes
// the WAL cleanly instead of leaving it to the next open. Readers close first
// so the writer's final close can checkpoint without active readers.
func (s *sqliteStore) close() error {
	if s == nil {
		return nil
	}
	var errs []error
	if s.readDB != nil {
		if err := s.readDB.Close(); err != nil {
			errs = append(errs, err)
		}
		s.readDB = nil
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			errs = append(errs, err)
		}
		s.db = nil
	}
	return errors.Join(errs...)
}

const interruptedToolOutput = "interrupted: daemon restarted"

// interruptRunningCalls closes every unfinished call in place: a call with no
// terminal status yet (empty or "running") becomes an error carrying the
// interruption marker when it produced no output of its own.
func interruptRunningCalls(calls []toolCallLog) {
	for i := range calls {
		if st := strings.TrimSpace(calls[i].Status); st == "" || st == "running" {
			calls[i].Status = "error"
			if strings.TrimSpace(calls[i].Output) == "" {
				calls[i].Output = interruptedToolOutput
			}
		}
	}
}

func marshalToolCalls(calls []toolCallLog) string {
	if len(calls) == 0 {
		return ""
	}
	b, err := json.Marshal(calls)
	if err != nil {
		return ""
	}
	return string(b)
}

func marshalParts(parts []messagePartRecord) string {
	if len(parts) == 0 {
		return ""
	}
	b, err := json.Marshal(parts)
	if err != nil {
		return ""
	}
	return string(b)
}

func hasMessageProgress(m messageRecord, toolCallsJSON, partsJSON string) bool {
	if strings.TrimSpace(m.Content) != "" || strings.TrimSpace(m.Thinking) != "" {
		return true
	}
	for _, raw := range []string{toolCallsJSON, partsJSON} {
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" && trimmed != "[]" && trimmed != "null" {
			return true
		}
	}
	return false
}

// recoverInterruptedTurns settles drafts a crashed process left behind, in
// one transaction: a draft with progress becomes "interrupted" (its running
// tool calls closed as errors) and takes over the head when the head still
// sits on its parent, so it rejoins the branch and the next turn's context;
// an empty draft is deleted without touching the head.
func (s *sqliteStore) recoverInterruptedTurns() error {
	if s == nil || s.db == nil {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query("SELECT " + messageColumns + " FROM messages WHERE status = 'streaming'")
	if err != nil {
		return err
	}
	var drafts []messageScanRow
	for rows.Next() {
		var row messageScanRow
		if err := rows.Scan(&row.record.ID, &row.record.SessionID, &row.record.ParentID, &row.record.Author, &row.record.Model, &row.record.Thinking, &row.record.Content, &row.toolCallsJSON, &row.attachmentsJSON, &row.contextJSON, &row.partsJSON, &row.record.CreatedAt, &row.record.TtftMs, &row.record.DurationMs, &row.record.OutputTokens, &row.record.Status); err != nil {
			_ = rows.Close()
			return err
		}
		drafts = append(drafts, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	for _, row := range drafts {
		m := row.record
		if !hasMessageProgress(m, row.toolCallsJSON, row.partsJSON) {
			if _, err := tx.Exec("DELETE FROM messages WHERE id = ?", m.ID); err != nil {
				return err
			}
			continue
		}
		var calls []toolCallLog
		if strings.TrimSpace(row.toolCallsJSON) != "" {
			_ = json.Unmarshal([]byte(row.toolCallsJSON), &calls)
		}
		interruptRunningCalls(calls)
		var parts []messagePartRecord
		if strings.TrimSpace(row.partsJSON) != "" {
			_ = json.Unmarshal([]byte(row.partsJSON), &parts)
		}
		for i := range parts {
			if parts[i].PartType == "tools" {
				interruptRunningCalls(parts[i].ToolCalls)
			}
		}
		if _, err := tx.Exec(
			"UPDATE messages SET status = 'interrupted', tool_calls_json = ?, parts_json = ? WHERE id = ?",
			marshalToolCalls(calls), marshalParts(parts), m.ID,
		); err != nil {
			return err
		}
		if _, err := tx.Exec(
			"UPDATE sessions SET active_head_id = ? WHERE id = ? AND active_head_id = ?",
			m.ID, m.SessionID, m.ParentID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// recoverStreamingMessage settles one orphaned streaming draft with the same
// rules as recoverInterruptedTurns: progress becomes "interrupted" (running
// tool calls closed as errors) and takes over the head when the head still
// sits on its parent; an empty draft is deleted. Settled rows and missing
// ids are left alone, so callers may run it unconditionally after a turn
// ends without finish_turn.
func (s *sqliteStore) recoverStreamingMessage(id string) error {
	if s == nil || s.db == nil {
		return nil
	}
	rec, ok, err := s.getMessage(id)
	if err != nil || !ok {
		return err
	}
	if normalizeMessageStatus(rec.Status) != "streaming" {
		return nil
	}
	hasProgress := strings.TrimSpace(rec.Content) != "" || strings.TrimSpace(rec.Thinking) != "" ||
		len(rec.ToolCalls) > 0 || len(rec.Parts) > 0
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if !hasProgress {
		if _, err := tx.Exec("DELETE FROM messages WHERE id = ? AND status = 'streaming'", id); err != nil {
			return err
		}
		return tx.Commit()
	}
	calls := rec.ToolCalls
	interruptRunningCalls(calls)
	parts := rec.Parts
	for i := range parts {
		if parts[i].PartType == "tools" {
			interruptRunningCalls(parts[i].ToolCalls)
		}
	}
	if _, err := tx.Exec(
		"UPDATE messages SET status = 'interrupted', tool_calls_json = ?, parts_json = ? WHERE id = ? AND status = 'streaming'",
		marshalToolCalls(calls), marshalParts(parts), id,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(
		"UPDATE sessions SET active_head_id = ? WHERE id = ? AND active_head_id = ?",
		id, rec.SessionID, rec.ParentID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// appendMessageAtHead inserts a message under the session's current active
// head and moves the head onto it in one transaction. A turn that starts while
// an older one is still persisting therefore extends the branch instead of
// forking it, and the new message is visible in the history of the branch the
// session points at right away.
func (s *sqliteStore) appendMessageAtHead(m messageRecord) (messageRecord, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	var head sql.NullString
	if err := tx.QueryRow("SELECT active_head_id FROM sessions WHERE id = ?", m.SessionID).Scan(&head); err != nil {
		return m, err
	}
	if m.ParentID == "" {
		m.ParentID = head.String
	}
	m.Status = normalizeMessageStatus(m.Status)
	query, args := insertMessageSQL(m)
	if _, err := tx.Exec(query, args...); err != nil {
		return m, err
	}
	if _, err := tx.Exec("UPDATE sessions SET active_head_id = ? WHERE id = ?", m.ID, m.SessionID); err != nil {
		return m, err
	}
	return m, tx.Commit()
}

// advanceSessionHead moves the active head only while it still points at
// expected, so a cancelled turn that finishes after the user steered cannot
// rewind the branch of the turn that already continued it.
func (s *sqliteStore) advanceSessionHead(id, expected, head string) (bool, error) {
	res, err := s.db.Exec(
		"UPDATE sessions SET active_head_id = ? WHERE id = ? AND active_head_id = ?",
		head, id, expected,
	)
	if err != nil {
		return false, err
	}
	moved, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return moved > 0, nil
}

// --- attachments -----------------------------------------------------------

func (s *sqliteStore) insertAttachment(item attachmentRow) error {
	_, err := s.db.Exec(
		"INSERT INTO attachments(id, session_id, name, mime, size, width, height, storage_path, thumbnail_path, created_at, kind, line_count) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		item.Attachment.ID, item.Attachment.SessionID, item.Attachment.Name, item.Attachment.Mime,
		item.Attachment.Size, item.Attachment.Width, item.Attachment.Height, item.StoragePath,
		item.ThumbnailPath, item.Attachment.CreatedAt, item.Attachment.Kind, item.Attachment.LineCount,
	)
	return err
}

func (s *sqliteStore) getAttachment(id string) (attachmentRow, error) {
	var item attachmentRow
	err := s.reader().QueryRow(
		"SELECT id, session_id, name, mime, size, width, height, storage_path, thumbnail_path, created_at, kind, line_count FROM attachments WHERE id = ?",
		id,
	).Scan(
		&item.Attachment.ID, &item.Attachment.SessionID, &item.Attachment.Name, &item.Attachment.Mime,
		&item.Attachment.Size, &item.Attachment.Width, &item.Attachment.Height,
		&item.StoragePath, &item.ThumbnailPath, &item.Attachment.CreatedAt,
		&item.Attachment.Kind, &item.Attachment.LineCount,
	)
	if err != nil {
		return item, err
	}
	item.Attachment.HasThumbnail = item.ThumbnailPath != ""
	return item, nil
}

func (s *sqliteStore) deleteAttachment(id string) (string, string, error) {
	var storagePath, thumbnailPath string
	err := s.db.QueryRow("SELECT storage_path, thumbnail_path FROM attachments WHERE id = ?", id).
		Scan(&storagePath, &thumbnailPath)
	if err != nil {
		return "", "", err
	}
	if _, err := s.db.Exec("DELETE FROM attachments WHERE id = ?", id); err != nil {
		return "", "", err
	}
	return storagePath, thumbnailPath, nil
}

func (s *sqliteStore) getSettings() (map[string]string, error) {
	// The opaque terminal profile (up to 64 KiB) is only read by its dedicated
	// endpoint, so bulk settings consumers never pay to decrypt it.
	rows, err := s.reader().Query("SELECT key, value FROM settings WHERE key <> ?", terminalConfigKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if isSecretKey(k) {
			dec, dErr := s.decryptValue(v)
			if dErr != nil {
				return nil, fmt.Errorf("settings %s: %w", k, dErr)
			}
			v = dec
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *sqliteStore) getSetting(key string) (string, bool, error) {
	var val string
	err := s.reader().QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if isSecretKey(key) {
		dec, dErr := s.decryptValue(val)
		if dErr != nil {
			return "", false, fmt.Errorf("setting %s: %w", key, dErr)
		}
		val = dec
	}
	return val, true, nil
}

func (s *sqliteStore) setSetting(key, val string) error {
	stored := val
	if isSecretKey(key) && val != "" {
		enc, err := s.encryptValue(val)
		if err != nil {
			return err
		}
		stored = enc
	}
	_, err := s.db.Exec(
		"INSERT INTO settings(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, stored,
	)
	return err
}

// loadModelContextLimits restores the windows learned from ACP agents so a
// restart does not lose them. The key matches the in-memory acpModelLimits map.
func (s *sqliteStore) loadModelContextLimits() map[string]int {
	out := map[string]int{}
	if s == nil {
		return out
	}
	rows, err := s.reader().Query("SELECT provider, model, context_limit FROM model_context_limits WHERE context_limit > 0")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var provider, model string
		var limit int
		if err := rows.Scan(&provider, &model, &limit); err != nil {
			return out
		}
		if provider != "" && model != "" && limit > 0 {
			out[provider+"::"+model] = limit
		}
	}
	return out
}

// modelCatalogSnapshot is the discovered provider catalog persisted between
// daemon runs. Reading it back is what keeps a catalog read from spawning an
// ACP agent: only an explicit refresh (or a machine with no snapshot at all)
// pays for a probe session.
type modelCatalogSnapshot struct {
	Models    []modelInfo       `json:"models"`
	Errors    map[string]string `json:"errors"`
	FetchedAt time.Time         `json:"fetched_at"`
}

const modelCatalogSettingKey = "model_catalog_snapshot"

// loadModelCatalog returns the persisted catalog; ok is false when the daemon
// has never completed a refresh on this machine.
func (s *sqliteStore) loadModelCatalog() (modelCatalogSnapshot, bool) {
	var out modelCatalogSnapshot
	if s == nil {
		return out, false
	}
	raw, found, err := s.getSetting(modelCatalogSettingKey)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return out, false
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return modelCatalogSnapshot{}, false
	}
	if out.Errors == nil {
		out.Errors = map[string]string{}
	}
	return out, true
}

func (s *sqliteStore) saveModelCatalog(snapshot modelCatalogSnapshot) {
	if s == nil {
		return
	}
	if snapshot.Errors == nil {
		snapshot.Errors = map[string]string{}
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	_ = s.setSetting(modelCatalogSettingKey, string(raw))
}

func (s *sqliteStore) saveModelContextLimit(provider, model string, limit int) error {
	if s == nil || provider == "" || model == "" || limit <= 0 {
		return nil
	}
	_, err := s.db.Exec(
		"INSERT INTO model_context_limits(provider, model, context_limit, updated_at) VALUES(?,?,?,?) ON CONFLICT(provider, model) DO UPDATE SET context_limit=excluded.context_limit, updated_at=excluded.updated_at",
		provider, model, limit, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

const cronColumnsSQL = "id, name, schedule, prompt, role_id, workspace, provider, model, thinking, permission_mode, enabled, last_run_at, created_at, COALESCE(owner_plugin_id, ''), COALESCE(scope_id, ''), COALESCE(kind, 'cron'), COALESCE(run_at, ''), COALESCE(paused, 0), COALESCE(last_claimed_occurrence, ''), COALESCE(delivery_target, '')"

const cronRunsDDL = `CREATE TABLE IF NOT EXISTS cron_runs (
	id TEXT PRIMARY KEY,
	cron_id TEXT NOT NULL,
	status TEXT NOT NULL,
	trigger TEXT NOT NULL DEFAULT 'schedule',
	workspace TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	thinking TEXT NOT NULL DEFAULT '',
	permission_mode TEXT NOT NULL DEFAULT 'read_only',
	prompt TEXT NOT NULL DEFAULT '',
	thinking_text TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	tool_calls_json TEXT NOT NULL DEFAULT '',
	parts_json TEXT NOT NULL DEFAULT '',
	error_text TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	started_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT '',
	FOREIGN KEY (cron_id) REFERENCES crons(id) ON DELETE CASCADE
)`

const cronRunsIndexDDL = `CREATE INDEX IF NOT EXISTS idx_cron_runs_cron ON cron_runs(cron_id, started_at DESC)`

// ensureCronSchema mirrors the Flick schema (Storage.Schema) for Go-side
// readers: the crons table plus its executor columns on older databases,
// and the cron_runs table with its index. Duplicate-column errors from the
// ALTERs are the expected no-op on migrated databases. Guarded so the DDL
// runs once per opened store instead of on every cron write/claim.
func (s *sqliteStore) ensureCronSchema() {
	if s == nil || s.db == nil {
		return
	}
	s.cronOnce.Do(func() {
		_, _ = s.db.Exec(`CREATE TABLE IF NOT EXISTS crons (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, schedule TEXT NOT NULL, prompt TEXT NOT NULL,
			role_id TEXT NOT NULL DEFAULT '', workspace TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', permission_mode TEXT NOT NULL DEFAULT 'read_only',
			enabled INTEGER NOT NULL DEFAULT 1, last_run_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`)
		for _, ddl := range []string{
			"ALTER TABLE crons ADD COLUMN workspace TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN provider TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN model TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN thinking TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN permission_mode TEXT NOT NULL DEFAULT 'read_only'",
			"ALTER TABLE crons ADD COLUMN owner_plugin_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN scope_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN kind TEXT NOT NULL DEFAULT 'cron'",
			"ALTER TABLE crons ADD COLUMN run_at TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN paused INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE crons ADD COLUMN last_claimed_occurrence TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE crons ADD COLUMN delivery_target TEXT NOT NULL DEFAULT ''",
			cronRunsDDL,
			cronRunsIndexDDL,
		} {
			_, _ = s.db.Exec(ddl)
		}
	})
}

func normalizePermissionMode(mode string) string {
	if strings.TrimSpace(mode) == "" {
		return "read_only"
	}
	return strings.TrimSpace(mode)
}

func scanCronRecord(scan func(dest ...any) error) (cronRecord, error) {
	var c cronRecord
	var en int
	var paused int
	err := scan(&c.ID, &c.Name, &c.Schedule, &c.Prompt, &c.RoleID, &c.Workspace, &c.Provider, &c.Model, &c.Thinking, &c.PermissionMode, &en, &c.LastRunAt, &c.CreatedAt, &c.OwnerPluginID, &c.ScopeID, &c.Kind, &c.RunAt, &paused, &c.LastClaimedOccurrence, &c.DeliveryTarget)
	if err != nil {
		return c, err
	}
	c.Enabled = en != 0
	c.Paused = paused != 0
	if strings.TrimSpace(c.Kind) == "" {
		c.Kind = "cron"
	}
	c.PermissionMode = normalizePermissionMode(c.PermissionMode)
	return c, nil
}

func (s *sqliteStore) listCrons() ([]cronRecord, error) {
	rows, err := s.reader().Query("SELECT " + cronColumnsSQL + " FROM crons ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cronRecord{}
	for rows.Next() {
		c, err := scanCronRecord(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *sqliteStore) getCron(id string) (*cronRecord, error) {
	row := s.reader().QueryRow("SELECT "+cronColumnsSQL+" FROM crons WHERE id = ?", id)
	c, err := scanCronRecord(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// upsertCron persists one cron row (the Go twin of Storage.Crons.upsert_cron,
// used by tests and daemon-side writers; HTTP writes stay in Flick).
func (s *sqliteStore) upsertCron(c cronRecord) error {
	s.ensureCronSchema()
	kind := strings.TrimSpace(c.Kind)
	if kind == "" {
		kind = "cron"
	}
	_, err := s.db.Exec(
		`INSERT INTO crons(id, name, schedule, prompt, role_id, workspace, provider, model, thinking, permission_mode, enabled, last_run_at, created_at, owner_plugin_id, scope_id, kind, run_at, paused, last_claimed_occurrence, delivery_target)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, schedule=excluded.schedule, prompt=excluded.prompt, role_id=excluded.role_id, workspace=excluded.workspace, provider=excluded.provider, model=excluded.model, thinking=excluded.thinking, permission_mode=excluded.permission_mode, enabled=excluded.enabled, last_run_at=excluded.last_run_at, owner_plugin_id=excluded.owner_plugin_id, scope_id=excluded.scope_id, kind=excluded.kind, run_at=excluded.run_at, paused=excluded.paused, last_claimed_occurrence=excluded.last_claimed_occurrence, delivery_target=excluded.delivery_target`,
		c.ID, c.Name, c.Schedule, c.Prompt, c.RoleID, c.Workspace, c.Provider, c.Model, c.Thinking, normalizePermissionMode(c.PermissionMode), boolInt(c.Enabled), c.LastRunAt, c.CreatedAt, c.OwnerPluginID, c.ScopeID, kind, c.RunAt, boolInt(c.Paused), c.LastClaimedOccurrence, c.DeliveryTarget,
	)
	return err
}

func (s *sqliteStore) claimCronOccurrence(cronID, occurrenceKey string) (bool, error) {
	s.ensureCronSchema()
	res, err := s.db.Exec(
		`UPDATE crons SET last_claimed_occurrence = ? WHERE id = ? AND COALESCE(last_claimed_occurrence, '') != ?`,
		occurrenceKey, cronID, occurrenceKey,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *sqliteStore) touchCronLastRun(cronID, at string) error {
	_, err := s.db.Exec("UPDATE crons SET last_run_at = ? WHERE id = ?", at, cronID)
	return err
}

const cronRunColumnsSQL = "id, cron_id, status, trigger, workspace, provider, model, thinking, permission_mode, prompt, thinking_text, content, tool_calls_json, parts_json, error_text, duration_ms, input_tokens, output_tokens, started_at, finished_at"

// encodeCronRunJSON renders one parsed list for its JSON column: the empty
// list is "" (the messages convention), never "[]".
func encodeCronRunJSON[T any](items []T) string {
	if len(items) == 0 {
		return ""
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return ""
	}
	return string(raw)
}

func decodeCronRunJSON[T any](raw string) []T {
	out := []T{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []T{}
	}
	return out
}

// upsertCronRun inserts the run on first use and refreshes its mutable
// progress on every later checkpoint, mirroring upsertMessage.
func (s *sqliteStore) upsertCronRun(run cronRunRecord) error {
	_, err := s.db.Exec(
		`INSERT INTO cron_runs(id, cron_id, status, trigger, workspace, provider, model, thinking, permission_mode, prompt, thinking_text, content, tool_calls_json, parts_json, error_text, duration_ms, input_tokens, output_tokens, started_at, finished_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET status=excluded.status, thinking_text=excluded.thinking_text, content=excluded.content, tool_calls_json=excluded.tool_calls_json, parts_json=excluded.parts_json, error_text=excluded.error_text, duration_ms=excluded.duration_ms, input_tokens=excluded.input_tokens, output_tokens=excluded.output_tokens, finished_at=excluded.finished_at`,
		run.ID, run.CronID, run.Status, run.Trigger, run.Workspace, run.Provider, run.Model, run.Thinking, normalizePermissionMode(run.PermissionMode), run.Prompt, run.ThinkingText, run.Content, encodeCronRunJSON(run.ToolCalls), encodeCronRunJSON(normalizedParts(run.Parts)), run.ErrorText, run.DurationMs, run.InputTokens, run.OutputTokens, run.StartedAt, run.FinishedAt,
	)
	return err
}

// normalizedParts guarantees the JSON shape the Flick decoders (and the UI)
// expect: parts always carry a tool_calls array, never null.
func normalizedParts(parts []messagePartRecord) []messagePartRecord {
	out := make([]messagePartRecord, 0, len(parts))
	for _, part := range parts {
		if part.ToolCalls == nil {
			part.ToolCalls = []toolCallLog{}
		}
		out = append(out, part)
	}
	return out
}

func scanCronRunRecord(scan func(dest ...any) error) (cronRunRecord, error) {
	var run cronRunRecord
	var toolCallsJSON, partsJSON string
	err := scan(&run.ID, &run.CronID, &run.Status, &run.Trigger, &run.Workspace, &run.Provider, &run.Model, &run.Thinking, &run.PermissionMode, &run.Prompt, &run.ThinkingText, &run.Content, &toolCallsJSON, &partsJSON, &run.ErrorText, &run.DurationMs, &run.InputTokens, &run.OutputTokens, &run.StartedAt, &run.FinishedAt)
	if err != nil {
		return run, err
	}
	run.PermissionMode = normalizePermissionMode(run.PermissionMode)
	run.ToolCalls = decodeCronRunJSON[toolCallLog](toolCallsJSON)
	run.Parts = normalizedParts(decodeCronRunJSON[messagePartRecord](partsJSON))
	return run, nil
}

func (s *sqliteStore) getCronRun(id string) (cronRunRecord, bool, error) {
	row := s.reader().QueryRow("SELECT "+cronRunColumnsSQL+" FROM cron_runs WHERE id = ?", id)
	run, err := scanCronRunRecord(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return run, false, nil
	}
	if err != nil {
		return run, false, err
	}
	return run, true, nil
}

func (s *sqliteStore) listCronRuns(cronID string, limit int) ([]cronRunRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.reader().Query("SELECT "+cronRunColumnsSQL+" FROM cron_runs WHERE cron_id = ? ORDER BY started_at DESC, rowid DESC LIMIT ?", cronID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cronRunRecord{}
	for rows.Next() {
		run, err := scanCronRunRecord(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// failRunningCronRuns settles runs a previous process left behind at daemon
// startup: they can never finish now, so they read as failed instead of
// running forever.
func (s *sqliteStore) failRunningCronRuns(reason string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		"UPDATE cron_runs SET status = 'failed', error_text = ?, finished_at = ? WHERE status = 'running'",
		reason, now,
	)
	return err
}

// cancelCronRunRow marks a still-running row cancelled without touching its
// accumulated output; the runner's final upsert rewrites the same terminal
// state with the full record.
func (s *sqliteStore) cancelCronRunRow(id, now string) error {
	_, err := s.db.Exec(
		"UPDATE cron_runs SET status = 'cancelled', error_text = 'cancelled', finished_at = ? WHERE id = ? AND status = 'running'",
		now, id,
	)
	return err
}

func (s *sqliteStore) upsertJob(j jobRecord) error {
	_, err := s.db.Exec(
		`INSERT INTO jobs(id, kind, title, status, session_id, output, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET status=excluded.status, output=excluded.output, updated_at=excluded.updated_at`,
		j.ID, j.Kind, j.Title, j.Status, j.SessionID, j.Output, j.CreatedAt, j.UpdatedAt,
	)
	return err
}

func (s *sqliteStore) createSubagentTask(task subagentTaskRecord) error {
	snapshot, _ := json.Marshal(task.RoleSnapshot)
	_, err := s.db.Exec(
		`INSERT INTO subagent_tasks(id, session_id, role_snapshot_json, prompt, status, result_text, error_text, created_at, started_at, finished_at, delivered, notification_pending)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		task.ID, task.SessionID, string(snapshot), task.Prompt, task.Status, task.ResultText, task.ErrorText, task.CreatedAt, task.StartedAt, task.FinishedAt, boolInt(task.Delivered), boolInt(task.NotificationPending),
	)
	return err
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *sqliteStore) updateSubagentTask(task subagentTaskRecord) error {
	_, err := s.db.Exec(
		`UPDATE subagent_tasks SET status = ?, result_text = ?, error_text = ?, started_at = ?, finished_at = ?, delivered = ?, notification_pending = ? WHERE id = ?`,
		task.Status, task.ResultText, task.ErrorText, task.StartedAt, task.FinishedAt, boolInt(task.Delivered), boolInt(task.NotificationPending), task.ID,
	)
	return err
}

func scanSubagentTask(scan func(dest ...any) error) (subagentTaskRecord, error) {
	var task subagentTaskRecord
	var snapshotJSON string
	var delivered, pending int
	err := scan(&task.ID, &task.SessionID, &snapshotJSON, &task.Prompt, &task.Status, &task.ResultText, &task.ErrorText, &task.CreatedAt, &task.StartedAt, &task.FinishedAt, &delivered, &pending)
	if err != nil {
		return task, err
	}
	_ = json.Unmarshal([]byte(snapshotJSON), &task.RoleSnapshot)
	if task.RoleSnapshot.PolicyOverrides == nil {
		task.RoleSnapshot.PolicyOverrides = []roleOverride{}
	}
	task.Delivered = delivered != 0
	task.NotificationPending = pending != 0
	return task, nil
}

const subagentTaskColumns = "id, session_id, role_snapshot_json, prompt, status, result_text, error_text, created_at, started_at, finished_at, delivered, notification_pending"

func (s *sqliteStore) getSubagentTask(id string) (*subagentTaskRecord, error) {
	task, err := scanSubagentTask(func(dest ...any) error {
		return s.reader().QueryRow("SELECT "+subagentTaskColumns+" FROM subagent_tasks WHERE id = ?", id).Scan(dest...)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

func (s *sqliteStore) listSubagentTasks(sessionID string) ([]subagentTaskRecord, error) {
	rows, err := s.reader().Query("SELECT "+subagentTaskColumns+" FROM subagent_tasks WHERE session_id = ? ORDER BY created_at ASC", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subagentTaskRecord{}
	for rows.Next() {
		task, err := scanSubagentTask(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *sqliteStore) listAllSubagentTasks(limit int) ([]subagentTaskRecord, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.reader().Query("SELECT "+subagentTaskColumns+" FROM subagent_tasks ORDER BY created_at DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subagentTaskRecord{}
	for rows.Next() {
		task, err := scanSubagentTask(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *sqliteStore) listPendingSubagentTasks(sessionID string) ([]subagentTaskRecord, error) {
	rows, err := s.reader().Query("SELECT "+subagentTaskColumns+" FROM subagent_tasks WHERE session_id = ? AND notification_pending = 1 AND delivered = 0 ORDER BY created_at ASC", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subagentTaskRecord{}
	for rows.Next() {
		task, err := scanSubagentTask(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *sqliteStore) markSubagentDelivered(id string) error {
	_, err := s.db.Exec("UPDATE subagent_tasks SET delivered = 1, notification_pending = 0 WHERE id = ?", id)
	return err
}

func (s *sqliteStore) failRunningSubagents(reason string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		"UPDATE subagent_tasks SET status = 'failed', error_text = ?, finished_at = ?, notification_pending = 0 WHERE status IN ('queued', 'running')",
		reason, now,
	)
	return err
}

func (s *sqliteStore) logTool(sessionID, tool, effect, detail, output, status string) {
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(
		"INSERT INTO tool_logs(id, session_id, tool_name, effect_kind, detail, output, status, created_at) VALUES(?,?,?,?,?,?,?,?)",
		newID("tlog"), sessionID, tool, effect, detail, output, status, now,
	)
}

// ffiOpenStore is the FFI entry point: it opens the SQLite store and hands the
// opaque handle back to Flick. The schema is Flick's (Storage.Schema). A
// failure is returned as `Err` for Flick to report (via `fatal` in Main.fl);
// the Go boundary never terminates the process itself.
func ffiOpenStore(_ *flickrt.Fiber, dbPath flickrt.Value) (flickrt.Value, error) {
	store, err := newSQLiteStore(flickrt.AsString(dbPath))
	if err != nil {
		return nil, err
	}
	return putHandle(store), nil
}

// ffiCloseStore is the graceful-shutdown counterpart of ffiOpenStore: it
// closes the connection so the WAL is finished cleanly on exit. The handle
// is deleted from the registry first, so a second close (or any later use)
// finds nothing instead of touching a closed store; an unknown handle is
// logged and ignored rather than crashing shutdown.
func ffiCloseStore(_ *flickrt.Fiber, storeVal flickrt.Value) flickrt.Value {
	store, ok := lookupStore(storeVal)
	if !ok {
		fmt.Fprintf(os.Stderr, "cathedral sqlite close failed: unknown store handle\n")
		return flickrt.Unit
	}
	handleRegistry.Delete(flickrt.AsString(storeVal))
	if err := store.close(); err != nil {
		fmt.Fprintf(os.Stderr, "cathedral sqlite close failed: %v\n", err)
	}
	return flickrt.Unit
}

// ============================================================================
// plugin_kv: per-plugin state shared by RPC callbacks, Flick and Export/Import
// ============================================================================

// plugin_kv: the plugin id is always the process-owned id; no caller-supplied
// id reaches this layer from a plugin process callback.
func (s *sqliteStore) pluginKVGet(pluginID, key string) (string, bool, error) {
	var value string
	err := s.reader().QueryRow(
		"SELECT value FROM plugin_kv WHERE plugin_id = ? AND key = ?",
		pluginID, key,
	).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// pluginKVSetAt upserts one row. An empty updatedAt stamps the current time;
// Export/Import passes the preserved timestamp instead.
func (s *sqliteStore) pluginKVSetAt(pluginID, key, value, updatedAt string) error {
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(
		`INSERT INTO plugin_kv(plugin_id, key, value, updated_at)
		 VALUES(?,?,?,?)
		 ON CONFLICT(plugin_id, key) DO UPDATE SET
		   value=excluded.value, updated_at=excluded.updated_at`,
		pluginID, key, value, updatedAt,
	)
	return err
}

func (s *sqliteStore) pluginKVDelete(pluginID, key string) error {
	_, err := s.db.Exec(
		"DELETE FROM plugin_kv WHERE plugin_id = ? AND key = ?",
		pluginID, key,
	)
	return err
}

// builtinPluginEnabled is the tri-state check for a built-in plugin: an
// explicit plugin_states row wins, otherwise the built-in default
// (enabled) applies. A missing store also keeps the default, so Go-side
// paths without a database behave as before.
func (s *sqliteStore) builtinPluginEnabled(pluginID string) (bool, error) {
	if s == nil || s.db == nil {
		return true, nil
	}
	var enabled int
	err := s.reader().QueryRow(
		"SELECT enabled FROM plugin_states WHERE plugin_id = ?", pluginID,
	).Scan(&enabled)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return enabled != 0, nil
}

// pluginEnabled is the admission check for process starts and calls: a
// missing row is disabled, never an implicit allow.
func (s *sqliteStore) pluginEnabled(pluginID string) (bool, error) {
	var enabled int
	err := s.reader().QueryRow(
		"SELECT enabled FROM plugin_states WHERE plugin_id = ?", pluginID,
	).Scan(&enabled)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled != 0, nil
}

// pluginKVKeys selects keys only for kv/list; the prefix filter stays here so
// no values are loaded for a keys request.
func (s *sqliteStore) pluginKVKeys(pluginID, prefix string) ([]string, error) {
	rows, err := s.reader().Query(
		"SELECT key FROM plugin_kv WHERE plugin_id = ? ORDER BY key ASC", pluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if prefix == "" || strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	return keys, rows.Err()
}
