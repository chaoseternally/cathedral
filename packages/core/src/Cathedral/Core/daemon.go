package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"flick.app/flickrt"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
	_ "modernc.org/sqlite"
)

// ============================================================================
// Data Models (aligned with packages/contract/src/Cathedral/Contract.fl)
// ============================================================================

type roleRecord struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
}

type sessionRecord struct {
	ID           string      `json:"id"`
	Workspace    string      `json:"workspace"`
	Title        string      `json:"title"`
	RoleSnapshot *roleRecord `json:"role_snapshot"`
	ActiveHeadID string      `json:"active_head_id"`
	CreatedAt    string      `json:"created_at"`
}

type toolCallLog struct {
	CallID    string `json:"call_id"`
	Tool      string `json:"tool"`
	Detail    string `json:"detail"`
	Arguments string `json:"arguments,omitempty"`
	Status    string `json:"status"`
	Output    string `json:"output"`
}

type messageRecord struct {
	ID        string        `json:"id"`
	SessionID string        `json:"session_id"`
	ParentID  string        `json:"parent_id"`
	Author    string        `json:"author"`
	Model     string        `json:"model"`
	Thinking  string        `json:"thinking"`
	Content   string        `json:"content"`
	ToolCalls []toolCallLog `json:"tool_calls,omitempty"`
	CreatedAt string        `json:"created_at"`
}

type exportPayload struct {
	Version      int               `json:"version"`
	DefaultModel string            `json:"default_model"`
	Theme        string            `json:"theme"`
	Roles        []roleRecord      `json:"roles"`
	Settings     map[string]string `json:"settings,omitempty"`
	Secrets      map[string]string `json:"secrets,omitempty"`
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

type cronRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Schedule  string `json:"schedule"`
	Prompt    string `json:"prompt"`
	RoleID    string `json:"role_id"`
	Enabled   bool   `json:"enabled"`
	LastRunAt string `json:"last_run_at"`
	CreatedAt string `json:"created_at"`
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

type mcpRecord struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	URL     string   `json:"url"`
}

type skillMeta struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

type pendingApproval struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	Tool      string    `json:"tool"`
	Effect    string    `json:"effect"`
	Detail    string    `json:"detail"`
	CreatedAt string    `json:"created_at"`
	ch        chan bool `json:"-"`
}

type modelInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
}

// ============================================================================
// SQLite Store (in-process modernc.org/sqlite + WAL mode + parameterized SQL)
// ============================================================================

type sqliteStore struct {
	db        *sql.DB
	masterKey []byte
}

func loadOrCreateMasterKey(dbPath string) ([]byte, error) {
	keyPath := filepath.Join(filepath.Dir(dbPath), "master.key")
	if b, err := os.ReadFile(keyPath); err == nil && len(b) == 32 {
		_ = os.Chmod(keyPath, 0o600)
		return b, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func isSecretKey(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "verifier") || strings.Contains(lk, "secret")
}

func (s *sqliteStore) encryptValue(plain string) (string, error) {
	if plain == "" || len(s.masterKey) != 32 {
		return plain, nil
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

func (s *sqliteStore) decryptValue(stored string) string {
	if !strings.HasPrefix(stored, "enc1:") || len(s.masterKey) != 32 {
		return stored
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, "enc1:"))
	if err != nil {
		return ""
	}
	block, err := aes.NewCipher(s.masterKey)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return ""
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return ""
	}
	return string(plain)
}

func maskSecret(val string) string {
	v := strings.TrimSpace(val)
	if v == "" {
		return ""
	}
	if len(v) <= 6 {
		return "••••"
	}
	return "••••" + v[len(v)-4:]
}

func newSQLiteStore(dbPath string) (*sqliteStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	masterKey, err := loadOrCreateMasterKey(dbPath)
	if err != nil {
		return nil, err
	}
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	schema := `
CREATE TABLE IF NOT EXISTS roles (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  system_prompt TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  workspace TEXT NOT NULL,
  title TEXT NOT NULL,
  role_snapshot_json TEXT NOT NULL DEFAULT '',
  active_head_id TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS messages (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  parent_id TEXT NOT NULL DEFAULT '',
  author TEXT NOT NULL,
  model TEXT NOT NULL DEFAULT '',
  thinking TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL,
  tool_calls_json TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS crons (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  schedule TEXT NOT NULL,
  prompt TEXT NOT NULL,
  role_id TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  last_run_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  status TEXT NOT NULL,
  session_id TEXT NOT NULL DEFAULT '',
  output TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mcp_servers (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  command TEXT NOT NULL DEFAULT '',
  args_json TEXT NOT NULL DEFAULT '[]',
  url TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tool_logs (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  tool_name TEXT NOT NULL,
  effect_kind TEXT NOT NULL,
  detail TEXT NOT NULL,
  output TEXT NOT NULL,
  status TEXT NOT NULL,
  created_at TEXT NOT NULL
);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Seamless migration for existing v0.1/v0.2 databases without `thinking` / `tool_calls_json` columns
	_, _ = db.Exec("ALTER TABLE messages ADD COLUMN thinking TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE messages ADD COLUMN tool_calls_json TEXT NOT NULL DEFAULT ''")
	_ = os.Chmod(dbPath, 0o600)
	return &sqliteStore{db: db, masterKey: masterKey}, nil
}

func (s *sqliteStore) listRoles() ([]roleRecord, error) {
	rows, err := s.db.Query("SELECT id, name, provider, model, system_prompt FROM roles ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []roleRecord{}
	for rows.Next() {
		var r roleRecord
		if err := rows.Scan(&r.ID, &r.Name, &r.Provider, &r.Model, &r.SystemPrompt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *sqliteStore) getRole(id string) (*roleRecord, error) {
	var r roleRecord
	err := s.db.QueryRow("SELECT id, name, provider, model, system_prompt FROM roles WHERE id = ?", id).
		Scan(&r.ID, &r.Name, &r.Provider, &r.Model, &r.SystemPrompt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *sqliteStore) upsertRole(r roleRecord) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`INSERT INTO roles(id, name, provider, model, system_prompt, created_at) VALUES(?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, provider=excluded.provider, model=excluded.model, system_prompt=excluded.system_prompt`,
		r.ID, r.Name, r.Provider, r.Model, r.SystemPrompt, now,
	)
	return err
}

func (s *sqliteStore) deleteRole(id string) error {
	_, err := s.db.Exec("DELETE FROM roles WHERE id = ?", id)
	return err
}

func (s *sqliteStore) listSessions() ([]sessionRecord, error) {
	rows, err := s.db.Query("SELECT id, workspace, title, role_snapshot_json, active_head_id, created_at FROM sessions ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := []sessionRecord{}
	for rows.Next() {
		var sRec sessionRecord
		var snapJSON string
		if err := rows.Scan(&sRec.ID, &sRec.Workspace, &sRec.Title, &snapJSON, &sRec.ActiveHeadID, &sRec.CreatedAt); err != nil {
			return nil, err
		}
		if snapJSON != "" {
			var rr roleRecord
			if json.Unmarshal([]byte(snapJSON), &rr) == nil {
				sRec.RoleSnapshot = &rr
			}
		}
		res = append(res, sRec)
	}
	return res, rows.Err()
}

func (s *sqliteStore) getSession(id string) (*sessionRecord, error) {
	var sRec sessionRecord
	var snapJSON string
	err := s.db.QueryRow("SELECT id, workspace, title, role_snapshot_json, active_head_id, created_at FROM sessions WHERE id = ?", id).
		Scan(&sRec.ID, &sRec.Workspace, &sRec.Title, &snapJSON, &sRec.ActiveHeadID, &sRec.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if snapJSON != "" {
		var rr roleRecord
		if json.Unmarshal([]byte(snapJSON), &rr) == nil {
			sRec.RoleSnapshot = &rr
		}
	}
	return &sRec, nil
}

func (s *sqliteStore) createSession(sess sessionRecord) error {
	snapJSON := ""
	if sess.RoleSnapshot != nil {
		b, _ := json.Marshal(sess.RoleSnapshot)
		snapJSON = string(b)
	}
	_, err := s.db.Exec(
		"INSERT INTO sessions(id, workspace, title, role_snapshot_json, active_head_id, created_at) VALUES(?,?,?,?,?,?)",
		sess.ID, sess.Workspace, sess.Title, snapJSON, sess.ActiveHeadID, sess.CreatedAt,
	)
	return err
}

func (s *sqliteStore) setSessionHead(sessionID, headID string) error {
	_, err := s.db.Exec("UPDATE sessions SET active_head_id = ? WHERE id = ?", headID, sessionID)
	return err
}

func (s *sqliteStore) listMessages(sessionID string) ([]messageRecord, error) {
	rows, err := s.db.Query(
		"SELECT id, session_id, parent_id, author, model, thinking, content, tool_calls_json, created_at FROM messages WHERE session_id = ? ORDER BY created_at ASC, rowid ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []messageRecord{}
	for rows.Next() {
		var m messageRecord
		var toolCallsJSON string
		if err := rows.Scan(&m.ID, &m.SessionID, &m.ParentID, &m.Author, &m.Model, &m.Thinking, &m.Content, &toolCallsJSON, &m.CreatedAt); err != nil {
			return nil, err
		}
		if toolCallsJSON != "" {
			var logs []toolCallLog
			if json.Unmarshal([]byte(toolCallsJSON), &logs) == nil && len(logs) > 0 {
				m.ToolCalls = logs
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *sqliteStore) insertMessage(m messageRecord) error {
	toolCallsJSON := ""
	if len(m.ToolCalls) > 0 {
		if b, err := json.Marshal(m.ToolCalls); err == nil {
			toolCallsJSON = string(b)
		}
	}
	_, err := s.db.Exec(
		"INSERT INTO messages(id, session_id, parent_id, author, model, thinking, content, tool_calls_json, created_at) VALUES(?,?,?,?,?,?,?,?,?)",
		m.ID, m.SessionID, m.ParentID, m.Author, m.Model, m.Thinking, m.Content, toolCallsJSON, m.CreatedAt,
	)
	return err
}

func (s *sqliteStore) getSettings() (map[string]string, error) {
	rows, err := s.db.Query("SELECT key, value FROM settings")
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
			v = s.decryptValue(v)
		}
		out[k] = v
	}
	return out, rows.Err()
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

func (s *sqliteStore) deleteSetting(key string) error {
	_, err := s.db.Exec("DELETE FROM settings WHERE key = ?", key)
	return err
}

func (s *sqliteStore) listCrons() ([]cronRecord, error) {
	rows, err := s.db.Query("SELECT id, name, schedule, prompt, role_id, enabled, last_run_at, created_at FROM crons ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cronRecord{}
	for rows.Next() {
		var c cronRecord
		var en int
		if err := rows.Scan(&c.ID, &c.Name, &c.Schedule, &c.Prompt, &c.RoleID, &en, &c.LastRunAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.Enabled = en != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *sqliteStore) upsertCron(c cronRecord) error {
	en := 0
	if c.Enabled {
		en = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO crons(id, name, schedule, prompt, role_id, enabled, last_run_at, created_at) VALUES(?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, schedule=excluded.schedule, prompt=excluded.prompt, role_id=excluded.role_id, enabled=excluded.enabled`,
		c.ID, c.Name, c.Schedule, c.Prompt, c.RoleID, en, c.LastRunAt, c.CreatedAt,
	)
	return err
}

func (s *sqliteStore) deleteCron(id string) error {
	_, err := s.db.Exec("DELETE FROM crons WHERE id = ?", id)
	return err
}

func (s *sqliteStore) listJobs() ([]jobRecord, error) {
	rows, err := s.db.Query("SELECT id, kind, title, status, session_id, output, created_at, updated_at FROM jobs ORDER BY created_at DESC LIMIT 50")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []jobRecord{}
	for rows.Next() {
		var j jobRecord
		if err := rows.Scan(&j.ID, &j.Kind, &j.Title, &j.Status, &j.SessionID, &j.Output, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *sqliteStore) upsertJob(j jobRecord) error {
	_, err := s.db.Exec(
		`INSERT INTO jobs(id, kind, title, status, session_id, output, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET status=excluded.status, output=excluded.output, updated_at=excluded.updated_at`,
		j.ID, j.Kind, j.Title, j.Status, j.SessionID, j.Output, j.CreatedAt, j.UpdatedAt,
	)
	return err
}

func (s *sqliteStore) listMCP() ([]mcpRecord, error) {
	rows, err := s.db.Query("SELECT id, name, command, args_json, url FROM mcp_servers ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []mcpRecord{}
	for rows.Next() {
		var m mcpRecord
		var argsJSON string
		if err := rows.Scan(&m.ID, &m.Name, &m.Command, &argsJSON, &m.URL); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(argsJSON), &m.Args)
		if m.Args == nil {
			m.Args = []string{}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *sqliteStore) upsertMCP(m mcpRecord) error {
	argsB, _ := json.Marshal(m.Args)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`INSERT INTO mcp_servers(id, name, command, args_json, url, created_at) VALUES(?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, command=excluded.command, args_json=excluded.args_json, url=excluded.url`,
		m.ID, m.Name, m.Command, string(argsB), m.URL, now,
	)
	return err
}

func (s *sqliteStore) deleteMCP(id string) error {
	_, err := s.db.Exec("DELETE FROM mcp_servers WHERE id = ?", id)
	return err
}

func (s *sqliteStore) logTool(sessionID, tool, effect, detail, output, status string) {
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(
		"INSERT INTO tool_logs(id, session_id, tool_name, effect_kind, detail, output, status, created_at) VALUES(?,?,?,?,?,?,?,?)",
		newID("tlog"), sessionID, tool, effect, detail, output, status, now,
	)
}

// ============================================================================
// WebSocket Hub (github.com/coder/websocket)
// ============================================================================

type wsClient struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (c *wsClient) sendText(ctx context.Context, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.conn.Write(wctx, websocket.MessageText, payload)
}

type wsHub struct {
	mu      sync.Mutex
	clients map[*wsClient]struct{}
}

func newWSHub() *wsHub {
	return &wsHub{clients: map[*wsClient]struct{}{}}
}

func (h *wsHub) broadcast(event any) {
	b, err := json.Marshal(event)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if err := c.sendText(context.Background(), b); err != nil {
			_ = c.conn.Close(websocket.StatusGoingAway, "write failed")
			delete(h.clients, c)
		}
	}
}

func (h *wsHub) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // local daemon may be reached via Vite dev proxy
	})
	if err != nil {
		return
	}
	client := &wsClient{conn: conn}
	h.mu.Lock()
	h.clients[client] = struct{}{}
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.clients, client)
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	_ = client.sendText(r.Context(), []byte(`{"type":"connected"}`))

	for {
		if _, _, err := conn.Read(r.Context()); err != nil {
			return
		}
	}
}

// ============================================================================
// Providers: Fake, OpenCode Go (OpenAI-compat), OpenAI Codex (OAuth), agy ACP
// ============================================================================

type activeTurn struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{}
}

type cathedralDaemon struct {
	store         *sqliteStore
	hub           *wsHub
	cronSched     *cron.Cron
	cronMu        sync.Mutex
	cronEntries   map[string]cron.EntryID
	approvalMu    sync.Mutex
	approvals     map[string]*pendingApproval
	turnsMu       sync.Mutex
	activeTurns   map[string]*activeTurn
	modelsMu      sync.Mutex
	cachedModels  []modelInfo
	cachedModErrs map[string]string
	modelsFetched time.Time
	staticDir     string
	workspaceDir  string
	fakeLLM       bool
}

func (d *cathedralDaemon) cancelActiveTurn(sessionID string) (*activeTurn, bool) {
	d.turnsMu.Lock()
	turn, ok := d.activeTurns[sessionID]
	d.turnsMu.Unlock()
	if !ok || turn == nil {
		return nil, false
	}
	turn.cancel()
	d.hub.broadcast(map[string]any{
		"type":       "turn_cancelled",
		"session_id": sessionID,
		"message_id": turn.id,
	})
	return turn, true
}

func newID(prefix string) string {
	id, err := uuid.NewV7()
	if err != nil {
		return prefix + "_" + uuid.NewString()
	}
	return prefix + "_" + id.String()
}

func (d *cathedralDaemon) streamProvider(ctx context.Context, sessionID, provider, model, systemPrompt string, history []messageRecord, onThinking func(string), onDelta func(string)) (string, string, []toolCallLog, error) {
	if onThinking == nil {
		onThinking = func(string) {}
	}
	if onDelta == nil {
		onDelta = func(string) {}
	}
	if d.fakeLLM || provider == "fake" || provider == "" {
		t, r, err := d.streamFake(ctx, model, history, onThinking, onDelta)
		return t, r, nil, err
	}
	settings, _ := d.store.getSettings()
	switch provider {
	case "opencode-go":
		baseURL := firstNonEmpty(os.Getenv("OPENCODE_GO_BASE_URL"), settings["opencode_go_base_url"], "https://opencode.ai/zen/go/v1")
		if baseURL == "https://api.opencode.ai/v1" {
			baseURL = "https://opencode.ai/zen/go/v1"
		}
		apiKey := firstNonEmpty(os.Getenv("OPENCODE_GO_API_KEY"), settings["opencode_go_api_key"])
		if apiKey == "" {
			return "", "", nil, errors.New("opencode-go API key not configured (set OPENCODE_GO_API_KEY or configure in Settings)")
		}
		return d.streamOpenAICompat(ctx, sessionID, provider, baseURL, apiKey, model, systemPrompt, history, onThinking, onDelta)

	case "openai-codex":
		baseURL := firstNonEmpty(os.Getenv("OPENAI_CODEX_BASE_URL"), settings["codex_base_url"], "https://api.openai.com/v1")
		token := firstNonEmpty(os.Getenv("OPENAI_CODEX_ACCESS_TOKEN"), settings["codex_access_token"])
		if token == "" {
			return "", "", nil, errors.New("openai-codex OAuth token not configured (connect via Settings -> Providers)")
		}
		return d.streamOpenAICompat(ctx, sessionID, provider, baseURL, token, model, systemPrompt, history, onThinking, onDelta)

	case "agy-acp":
		t, r, err := d.streamAgyACP(ctx, model, history, onThinking, onDelta)
		return t, r, nil, err

	default:
		t, r, err := d.streamFake(ctx, model, history, onThinking, onDelta)
		return t, r, nil, err
	}
}

func (d *cathedralDaemon) streamFake(ctx context.Context, model string, history []messageRecord, onThinking func(string), onDelta func(string)) (string, string, error) {
	lastPrompt := ""
	if len(history) > 0 {
		lastPrompt = history[len(history)-1].Content
	}
	thought := fmt.Sprintf("Анализирую запрос (%d символов) и формирую ответ для %s.", len(lastPrompt), model)
	var fullThought strings.Builder
	for i, w := range strings.Split(thought, " ") {
		if ctx.Err() != nil {
			return fullThought.String(), "", ctx.Err()
		}
		chunk := w
		if i > 0 {
			chunk = " " + w
		}
		fullThought.WriteString(chunk)
		onThinking(chunk)
		select {
		case <-ctx.Done():
			return fullThought.String(), "", ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}

	reply := fmt.Sprintf("[fake:%s] Получил запрос: %s", model, lastPrompt)
	var full strings.Builder
	for i, w := range strings.Split(reply, " ") {
		if ctx.Err() != nil {
			return fullThought.String(), full.String(), ctx.Err()
		}
		chunk := w
		if i > 0 {
			chunk = " " + w
		}
		full.WriteString(chunk)
		onDelta(chunk)
		select {
		case <-ctx.Done():
			return fullThought.String(), full.String(), ctx.Err()
		case <-time.After(12 * time.Millisecond):
		}
	}
	return fullThought.String(), full.String(), nil
}

type openAIToolCallFn struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function openAIToolCallFn `json:"function"`
}

type openAIChatMsg struct {
	Role       string           `json:"role"`
	Content    any              `json:"content"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
}

func builtInOpenAITools() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "read",
				"description": "Read a text file from the current workspace.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "Relative path to the file inside the workspace."},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "write",
				"description": "Create or overwrite a file in the current workspace.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Relative path to write."},
						"content": map[string]any{"type": "string", "description": "Full file contents."},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "edit",
				"description": "Replace the first occurrence of an exact text snippet in a workspace file.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "Relative path to the file."},
						"old":  map[string]any{"type": "string", "description": "Exact existing text to replace."},
						"new":  map[string]any{"type": "string", "description": "Replacement text."},
					},
					"required": []string{"path", "old", "new"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "glob",
				"description": "Find workspace files matching a glob pattern (e.g. '**/*.fl' or 'packages/ui/**/*').",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"pattern": map[string]any{"type": "string", "description": "Glob pattern relative to workspace root."},
					},
					"required": []string{"pattern"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "grep",
				"description": "Search for a literal substring across workspace text files.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Substring to search for."},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "shell",
				"description": "Run a shell command in the workspace (guarded by policy/approval and bwrap sandbox).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{"type": "string", "description": "Bash command to execute."},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "web_fetch",
				"description": "Fetch text content from an HTTP/HTTPS URL (guarded by net policy).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{"type": "string", "description": "URL to fetch."},
					},
					"required": []string{"url"},
				},
			},
		},
	}
}

func parseToolArgs(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]string{}, nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(parsed))
	for k, v := range parsed {
		switch val := v.(type) {
		case string:
			out[k] = val
		case nil:
			out[k] = ""
		default:
			if b, err := json.Marshal(val); err == nil {
				out[k] = string(b)
			} else {
				out[k] = fmt.Sprint(val)
			}
		}
	}
	return out, nil
}

func (d *cathedralDaemon) streamOpenAICompatStep(
	ctx context.Context,
	sessionID, provider, baseURL, bearer, model string,
	msgs []openAIChatMsg,
	includeTools bool,
	onThinking func(string),
	onDelta func(string),
) (string, string, []openAIToolCall, error) {
	payload := map[string]any{
		"model":    model,
		"stream":   true,
		"messages": msgs,
	}
	if includeTools {
		payload["tools"] = builtInOpenAITools()
		payload["tool_choice"] = "auto"
	}
	bodyBytes, _ := json.Marshal(payload)
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("User-Agent", "cathedral/0.2.0")
	if provider == "opencode-go" {
		sid := firstNonEmpty(sessionID, newID("ses"))
		req.Header.Set("x-opencode-session", sid)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", "", nil, fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var stepThought strings.Builder
	var stepContent strings.Builder
	toolCallsByIdx := map[int]*openAIToolCall{}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Thinking         string `json:"thinking"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 {
			del := chunk.Choices[0].Delta
			thoughtDelta := firstNonEmpty(del.ReasoningContent, del.Reasoning, del.Thinking)
			if thoughtDelta != "" {
				stepThought.WriteString(thoughtDelta)
				onThinking(thoughtDelta)
			}
			if del.Content != "" {
				stepContent.WriteString(del.Content)
				onDelta(del.Content)
			}
			for _, tcDelta := range del.ToolCalls {
				acc, ok := toolCallsByIdx[tcDelta.Index]
				if !ok {
					acc = &openAIToolCall{Type: "function"}
					toolCallsByIdx[tcDelta.Index] = acc
				}
				if tcDelta.ID != "" {
					acc.ID = tcDelta.ID
				}
				if tcDelta.Type != "" {
					acc.Type = tcDelta.Type
				}
				if tcDelta.Function.Name != "" {
					acc.Function.Name += tcDelta.Function.Name
				}
				if tcDelta.Function.Arguments != "" {
					acc.Function.Arguments += tcDelta.Function.Arguments
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return stepThought.String(), stepContent.String(), nil, err
	}

	indices := make([]int, 0, len(toolCallsByIdx))
	for idx := range toolCallsByIdx {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	toolCalls := make([]openAIToolCall, 0, len(indices))
	for _, idx := range indices {
		tc := toolCallsByIdx[idx]
		if tc.Function.Name == "" {
			continue
		}
		if tc.ID == "" {
			tc.ID = newID("call")
		}
		if tc.Type == "" {
			tc.Type = "function"
		}
		toolCalls = append(toolCalls, *tc)
	}
	return stepThought.String(), stepContent.String(), toolCalls, nil
}

func (d *cathedralDaemon) streamOpenAICompat(ctx context.Context, sessionID, provider, baseURL, bearer, model, systemPrompt string, history []messageRecord, onThinking func(string), onDelta func(string)) (string, string, []toolCallLog, error) {
	msgs := []openAIChatMsg{}
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, openAIChatMsg{Role: "system", Content: systemPrompt})
	}
	for _, m := range history {
		if m.Author != "user" && m.Author != "assistant" {
			continue
		}
		role := "user"
		if m.Author == "assistant" {
			role = "assistant"
		}
		msgs = append(msgs, openAIChatMsg{Role: role, Content: m.Content})
	}

	const maxAgentSteps = 12
	var fullThought strings.Builder
	var fullContent strings.Builder
	var toolLogs []toolCallLog

	appendStepText := func(stepThought, stepContent string) {
		if stepThought != "" {
			if fullThought.Len() > 0 {
				fullThought.WriteString("\n")
			}
			fullThought.WriteString(stepThought)
		}
		if stepContent != "" {
			if fullContent.Len() > 0 {
				fullContent.WriteString("\n")
			}
			fullContent.WriteString(stepContent)
		}
	}

	for step := 0; step < maxAgentSteps; step++ {
		needContentSep := fullContent.Len() > 0
		needThoughtSep := fullThought.Len() > 0
		stepThought, stepContent, toolCalls, err := d.streamOpenAICompatStep(
			ctx, sessionID, provider, baseURL, bearer, model, msgs, true,
			func(t string) {
				if needThoughtSep {
					onThinking("\n")
					needThoughtSep = false
				}
				onThinking(t)
			},
			func(c string) {
				if needContentSep {
					onDelta("\n")
					needContentSep = false
				}
				onDelta(c)
			},
		)
		if err != nil {
			return fullThought.String(), fullContent.String(), toolLogs, err
		}
		appendStepText(stepThought, stepContent)

		if len(toolCalls) == 0 {
			return fullThought.String(), fullContent.String(), toolLogs, nil
		}

		var assistantContent any = stepContent
		if stepContent == "" {
			assistantContent = nil
		}
		msgs = append(msgs, openAIChatMsg{
			Role:      "assistant",
			Content:   assistantContent,
			ToolCalls: toolCalls,
		})

		for _, tc := range toolCalls {
			args, parseErr := parseToolArgs(tc.Function.Arguments)
			var out string
			status := "ok"
			detail := ""
			if parseErr != nil {
				status = "error"
				detail = tc.Function.Arguments
				out = "invalid tool arguments JSON: " + parseErr.Error()
				d.hub.broadcast(map[string]any{
					"type": "tool_started", "session_id": sessionID, "call_id": tc.ID, "tool": tc.Function.Name, "detail": detail,
				})
				d.hub.broadcast(map[string]any{
					"type": "tool_finished", "session_id": sessionID, "call_id": tc.ID, "tool": tc.Function.Name, "detail": detail, "status": status, "output": out,
				})
			} else {
				_, detail = toolEffectAndDetail(tc.Function.Name, args)
				var tErr error
				out, tErr = d.executeToolWithCallID(ctx, sessionID, tc.ID, tc.Function.Name, args)
				if ctx.Err() != nil {
					return fullThought.String(), fullContent.String(), toolLogs, ctx.Err()
				}
				if tErr != nil {
					status = "error"
					if out == "" {
						out = tErr.Error()
					}
				}
			}

			if len(out) > 32768 {
				out = out[:32768] + "\n...[truncated]"
			}
			toolLogs = append(toolLogs, toolCallLog{
				CallID:    tc.ID,
				Tool:      tc.Function.Name,
				Detail:    detail,
				Arguments: tc.Function.Arguments,
				Status:    status,
				Output:    out,
			})
			msgs = append(msgs, openAIChatMsg{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    out,
			})
		}
	}

	// Step limit reached: request one final summary response without tools.
	needContentSep := fullContent.Len() > 0
	needThoughtSep := fullThought.Len() > 0
	stepThought, stepContent, _, err := d.streamOpenAICompatStep(
		ctx, sessionID, provider, baseURL, bearer, model, msgs, false,
		func(t string) {
			if needThoughtSep {
				onThinking("\n")
				needThoughtSep = false
			}
			onThinking(t)
		},
		func(c string) {
			if needContentSep {
				onDelta("\n")
				needContentSep = false
			}
			onDelta(c)
		},
	)
	appendStepText(stepThought, stepContent)
	return fullThought.String(), fullContent.String(), toolLogs, err
}

func (d *cathedralDaemon) streamAgyACP(ctx context.Context, model string, history []messageRecord, onThinking func(string), onDelta func(string)) (string, string, error) {
	agyBin, err := exec.LookPath("agy")
	if err != nil {
		return "", "", errors.New("agy CLI not found in PATH for agy-acp provider")
	}
	prompt := ""
	if len(history) > 0 {
		prompt = history[len(history)-1].Content
	}
	cmd := exec.CommandContext(ctx, agyBin, "acp")
	cmd.Dir = d.workspaceDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	if err := cmd.Start(); err != nil {
		return "", "", err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	writeRPC := func(obj any) error {
		b, _ := json.Marshal(obj)
		_, err := stdin.Write(append(b, '\n'))
		return err
	}
	_ = writeRPC(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}},
	})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var fullThought strings.Builder
	var full strings.Builder
	sessionSent := false
	promptSent := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if idVal, ok := msg["id"].(float64); ok {
			if int(idVal) == 1 && !sessionSent {
				sessionSent = true
				_ = writeRPC(map[string]any{
					"jsonrpc": "2.0", "id": 2, "method": "session/new",
					"params": map[string]any{"cwd": d.workspaceDir, "mcpServers": []any{}},
				})
			} else if int(idVal) == 2 && !promptSent {
				promptSent = true
				sid := ""
				if res, ok := msg["result"].(map[string]any); ok {
					if s, ok := res["sessionId"].(string); ok {
						sid = s
					}
				}
				if model != "" {
					_ = writeRPC(map[string]any{
						"jsonrpc": "2.0", "id": 25, "method": "session/set_model",
						"params": map[string]any{"sessionId": sid, "modelId": model},
					})
				}
				_ = writeRPC(map[string]any{
					"jsonrpc": "2.0", "id": 3, "method": "session/prompt",
					"params": map[string]any{
						"sessionId": sid,
						"prompt":    []map[string]any{{"type": "text", "text": prompt}},
					},
				})
			} else if int(idVal) == 3 {
				break
			}
		}
		if method, _ := msg["method"].(string); method == "session/update" {
			if params, ok := msg["params"].(map[string]any); ok {
				if upd, ok := params["update"].(map[string]any); ok {
					updType, _ := upd["sessionUpdate"].(string)
					if content, ok := upd["content"].(map[string]any); ok {
						if txt, ok := content["text"].(string); ok && txt != "" {
							cType, _ := content["type"].(string)
							if updType == "agent_thought_chunk" || cType == "thinking" {
								fullThought.WriteString(txt)
								onThinking(txt)
							} else {
								full.WriteString(txt)
								onDelta(txt)
							}
						}
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		return fullThought.String(), full.String(), ctx.Err()
	}
	return fullThought.String(), full.String(), nil
}

// ============================================================================
// HTTP API Handlers
// ============================================================================

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (d *cathedralDaemon) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"version":  "0.1.0",
		"fake_llm": d.fakeLLM,
	})
}

func (d *cathedralDaemon) handleProviders(w http.ResponseWriter, r *http.Request) {
	settings, _ := d.store.getSettings()
	_, agyErr := exec.LookPath("agy")

	ocEnv := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	ocVault := strings.TrimSpace(settings["opencode_go_api_key"])
	ocSource, ocHint := "none", ""
	if ocEnv != "" {
		ocSource, ocHint = "env", maskSecret(ocEnv)
	} else if ocVault != "" {
		ocSource, ocHint = "vault", maskSecret(ocVault)
	}

	cxEnv := strings.TrimSpace(os.Getenv("OPENAI_CODEX_ACCESS_TOKEN"))
	cxVault := strings.TrimSpace(settings["codex_access_token"])
	cxSource, cxHint := "none", ""
	if cxEnv != "" {
		cxSource, cxHint = "env", maskSecret(cxEnv)
	} else if cxVault != "" {
		cxSource, cxHint = "vault", maskSecret(cxVault)
	}

	providers := []map[string]any{
		{
			"id":          "opencode-go",
			"name":        "OpenCode Go",
			"subtitle":    "OpenAI-compatible API (ключ)",
			"configured":  ocSource != "none",
			"source":      ocSource,
			"masked_hint": ocHint,
			"base_url":    firstNonEmpty(os.Getenv("OPENCODE_GO_BASE_URL"), strings.ReplaceAll(settings["opencode_go_base_url"], "https://api.opencode.ai/v1", "https://opencode.ai/zen/go/v1"), "https://opencode.ai/zen/go/v1"),
		},
		{
			"id":          "openai-codex",
			"name":        "OpenAI Codex",
			"subtitle":    "OAuth 2.0 / PKCE подписка",
			"configured":  cxSource != "none",
			"source":      cxSource,
			"masked_hint": cxHint,
			"base_url":    firstNonEmpty(os.Getenv("OPENAI_CODEX_BASE_URL"), settings["codex_base_url"], "https://api.openai.com/v1"),
		},
		{
			"id":          "agy-acp",
			"name":        "Antigravity CLI",
			"subtitle":    "Gemini / Claude через локальный agy acp",
			"configured":  agyErr == nil,
			"source":      map[bool]string{true: "cli", false: "none"}[agyErr == nil],
			"masked_hint": "",
			"base_url":    "",
		},
	}
	if d.fakeLLM {
		providers = append(providers, map[string]any{
			"id":          "fake",
			"name":        "Deterministic Fake LLM",
			"subtitle":    "Локальный sandbox-провайдер",
			"configured":  true,
			"source":      "sandbox",
			"masked_hint": "",
			"base_url":    "",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"fake_llm":  d.fakeLLM,
		"encrypted": true,
		"providers": providers,
	})
}

func (d *cathedralDaemon) handleProviderSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/providers/")
	if rest == "codex/oauth/start" && r.Method == http.MethodPost {
		d.handleCodexOAuthStart(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[1] == "secret" && r.Method == http.MethodDelete {
		switch parts[0] {
		case "opencode-go":
			_ = d.store.deleteSetting("opencode_go_api_key")
		case "openai-codex":
			_ = d.store.deleteSetting("codex_access_token")
			_ = d.store.deleteSetting("codex_refresh_token")
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown provider"})
			return
		}
		d.invalidateModelCache()
		writeJSON(w, http.StatusOK, map[string]string{"cleared": parts[0]})
		return
	}
	http.NotFound(w, r)
}

func (d *cathedralDaemon) handleCodexOAuthStart(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	_ = d.store.setSetting("codex_pkce_verifier", verifier)
	authURL := "https://auth.openai.com/oauth/authorize?" + url.Values{
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"scope":                 {"openid profile email offline_access"},
	}.Encode()
	writeJSON(w, http.StatusOK, map[string]any{"auth_url": authURL})
}

func (d *cathedralDaemon) handleRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		roles, err := d.store.listRoles()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"roles": roles})

	case http.MethodPost:
		var req roleRecord
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Model) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and model are required"})
			return
		}
		if req.ID == "" {
			req.ID = newID("role")
		}
		if req.Provider == "" {
			req.Provider = "opencode-go"
		}
		if err := d.store.upsertRole(req); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, req)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *cathedralDaemon) handleRoleByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/roles/")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		if err := d.store.deleteRole(id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (d *cathedralDaemon) handleSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		sessions, err := d.store.listSessions()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})

	case http.MethodPost:
		var req struct {
			Workspace string `json:"workspace"`
			Title     string `json:"title"`
			RoleID    string `json:"role_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		var snap *roleRecord
		if req.RoleID != "" {
			snap, _ = d.store.getRole(req.RoleID)
		}
		sess := sessionRecord{
			ID:           newID("ses"),
			Workspace:    firstNonEmpty(req.Workspace, filepath.Base(d.workspaceDir)),
			Title:        firstNonEmpty(req.Title, "Новая сессия"),
			RoleSnapshot: snap,
			CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		}
		if err := d.store.createSession(sess); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, sess)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *cathedralDaemon) handleSessionSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	sessionID := parts[0]
	action := parts[1]

	switch action {
	case "branches":
		d.handleSessionBranches(w, r, sessionID)
		return
	case "branch":
		d.handleSessionSwitchBranch(w, r, sessionID)
		return
	case "context":
		d.handleSessionContext(w, r, sessionID)
		return
	case "compact":
		d.handleSessionCompact(w, r, sessionID)
		return
	case "cancel":
		d.handleSessionCancel(w, r, sessionID)
		return
	case "messages":
		// handled below
	default:
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		msgs, err := d.store.listMessages(sessionID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})

	case http.MethodPost:
		var req struct {
			Content  string `json:"content"`
			ParentID string `json:"parent_id"`
			Provider string `json:"provider"`
			Model    string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Content) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "content is required"})
			return
		}
		// Steering: if a turn is already running in this session, cancel it first
		// and wait briefly for it to persist partial output before starting the new turn.
		if prevTurn, ok := d.cancelActiveTurn(sessionID); ok {
			select {
			case <-prevTurn.done:
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
				return
			}
		}

		sess, err := d.store.getSession(sessionID)
		if err != nil || sess == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		parentID := firstNonEmpty(req.ParentID, sess.ActiveHeadID)
		now := time.Now().UTC().Format(time.RFC3339)
		userMsg := messageRecord{
			ID:        newID("msg"),
			SessionID: sessionID,
			ParentID:  parentID,
			Author:    "user",
			Content:   req.Content,
			CreatedAt: now,
		}
		if err := d.store.insertMessage(userMsg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		provider := req.Provider
		model := req.Model
		sysPrompt := ""
		if sess.RoleSnapshot != nil {
			if provider == "" {
				provider = sess.RoleSnapshot.Provider
			}
			if model == "" {
				model = sess.RoleSnapshot.Model
			}
			sysPrompt = sess.RoleSnapshot.SystemPrompt
		}
		if d.fakeLLM && provider == "" {
			provider = "fake"
		}
		if model == "" && provider == "fake" {
			model = "fake-default"
		}

		history := d.activeBranchMessages(sessionID, userMsg.ID)
		assistantID := newID("msg")
		turnCtx, turnCancel := context.WithCancel(r.Context())
		turn := &activeTurn{id: assistantID, cancel: turnCancel, done: make(chan struct{})}
		d.turnsMu.Lock()
		d.activeTurns[sessionID] = turn
		d.turnsMu.Unlock()
		defer func() {
			turnCancel()
			d.turnsMu.Lock()
			if d.activeTurns[sessionID] == turn {
				delete(d.activeTurns, sessionID)
			}
			d.turnsMu.Unlock()
			close(turn.done)
		}()

		var thinkingText string
		var replyText string
		var toolLogs []toolCallLog
		var streamErr error

		// Agent tool loop: direct `/tool <name> <arg>` invocation runs through real PolicyLayer + Approval Gate
		if strings.HasPrefix(strings.TrimSpace(req.Content), "/tool ") {
			toolOut, tErr := d.runSlashTool(turnCtx, sessionID, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.Content), "/tool ")))
			if tErr != nil {
				if errors.Is(tErr, context.Canceled) || turnCtx.Err() != nil {
					streamErr = context.Canceled
				} else {
					replyText = "Ошибка инструмента: " + tErr.Error()
				}
			} else {
				replyText = toolOut
			}
			if replyText != "" {
				d.hub.broadcast(map[string]any{
					"type": "token_delta", "session_id": sessionID,
					"message_id": assistantID, "delta": replyText, "model": model,
				})
			}
		} else {
			thinkingText, replyText, toolLogs, streamErr = d.streamProvider(
				turnCtx, sessionID, provider, model, sysPrompt, history,
				func(tDelta string) {
					d.hub.broadcast(map[string]any{
						"type":       "thinking_delta",
						"session_id": sessionID,
						"message_id": assistantID,
						"delta":      tDelta,
						"model":      model,
					})
				},
				func(delta string) {
					d.hub.broadcast(map[string]any{
						"type":       "token_delta",
						"session_id": sessionID,
						"message_id": assistantID,
						"delta":      delta,
						"model":      model,
					})
				},
			)
		}

		cancelled := errors.Is(streamErr, context.Canceled) || turnCtx.Err() != nil
		assistantAuthor := "assistant"
		if cancelled {
			if strings.TrimSpace(replyText) == "" {
				replyText = "[остановлено пользователем]"
			} else {
				replyText = strings.TrimRight(replyText, "\n") + "\n\n[остановлено]"
			}
		} else if streamErr != nil {
			assistantAuthor = "error"
			replyText = "Ошибка провайдера (" + provider + "): " + streamErr.Error()
		}

		assistantMsg := messageRecord{
			ID:        assistantID,
			SessionID: sessionID,
			ParentID:  userMsg.ID,
			Author:    assistantAuthor,
			Model:     model,
			Thinking:  thinkingText,
			Content:   replyText,
			ToolCalls: toolLogs,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		_ = d.store.insertMessage(assistantMsg)
		if assistantAuthor == "assistant" {
			_ = d.store.setSessionHead(sessionID, assistantMsg.ID)
		}
		d.hub.broadcast(map[string]any{
			"type":       "turn_done",
			"session_id": sessionID,
			"cancelled":  cancelled,
			"message":    assistantMsg,
		})
		writeJSON(w, http.StatusCreated, map[string]any{
			"user_message":      userMsg,
			"assistant_message": assistantMsg,
			"cancelled":         cancelled,
		})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *cathedralDaemon) handleSessionCancel(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, cancelled := d.cancelActiveTurn(sessionID)
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id": sessionID,
		"cancelled":  cancelled,
	})
}

func (d *cathedralDaemon) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	includeSecrets := r.URL.Query().Get("include_secrets") == "1"
	roles, _ := d.store.listRoles()
	settings, _ := d.store.getSettings()

	pubSettings := map[string]string{}
	secrets := map[string]string{}
	for k, v := range settings {
		if strings.Contains(k, "key") || strings.Contains(k, "token") || strings.Contains(k, "verifier") {
			if includeSecrets {
				secrets[k] = v
			}
		} else {
			pubSettings[k] = v
		}
	}
	payload := exportPayload{
		Version:      1,
		DefaultModel: settings["default_model"],
		Theme:        firstNonEmpty(settings["theme"], "blooming-dark"),
		Roles:        roles,
		Settings:     pubSettings,
		Secrets:      secrets,
	}
	rawJSON, _ := json.Marshal(payload)
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(rawJSON)
	_ = gw.Close()
	encoded := "cath1_" + base64.RawURLEncoding.EncodeToString(gzBuf.Bytes())
	writeJSON(w, http.StatusOK, map[string]any{"bundle": encoded, "roles_count": len(roles)})
}

func (d *cathedralDaemon) handleConfigImport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Bundle string `json:"bundle"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	rawStr := strings.TrimSpace(req.Bundle)
	if !strings.HasPrefix(rawStr, "cath1_") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bundle must start with cath1_"})
		return
	}
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(rawStr, "cath1_"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid base64url"})
		return
	}
	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid gzip stream"})
		return
	}
	defer gr.Close()
	var payload exportPayload
	if err := json.NewDecoder(gr).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bundle json"})
		return
	}
	for _, role := range payload.Roles {
		_ = d.store.upsertRole(role)
	}
	if payload.DefaultModel != "" {
		_ = d.store.setSetting("default_model", payload.DefaultModel)
	}
	if payload.Theme != "" {
		_ = d.store.setSetting("theme", payload.Theme)
	}
	for k, v := range payload.Settings {
		_ = d.store.setSetting(k, v)
	}
	for k, v := range payload.Secrets {
		_ = d.store.setSetting(k, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported_roles": len(payload.Roles), "theme": payload.Theme})
}

func (d *cathedralDaemon) handleWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	files := []string{}
	_ = filepath.WalkDir(d.workspaceDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() && (name == ".git" || name == "node_modules" || name == "dist" || name == ".flick" || name == ".cathedral") {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(d.workspaceDir, path)
			files = append(files, rel)
			if len(files) >= 300 {
				return filepath.SkipAll
			}
		}
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (d *cathedralDaemon) handleWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	clean := filepath.Clean(rel)
	if rel == "" || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	b, err := os.ReadFile(filepath.Join(d.workspaceDir, clean))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": clean, "content": string(b)})
}

func (d *cathedralDaemon) handleWorkspaceGit(w http.ResponseWriter, r *http.Request) {
	cmd := exec.Command("git", "-C", d.workspaceDir, "status", "--porcelain")
	out, _ := cmd.Output()
	type gitFile struct {
		Status string `json:"status"`
		Path   string `json:"path"`
	}
	items := []gitFile{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		st := strings.TrimSpace(line[:2])
		p := strings.TrimSpace(line[3:])
		items = append(items, gitFile{Status: st, Path: p})
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": items})
}

func (d *cathedralDaemon) handleWorkspaceDiff(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	args := []string{"-C", d.workspaceDir, "diff"}
	if rel != "" {
		args = append(args, "--", filepath.Clean(rel))
	}
	out, _ := exec.Command("git", args...).Output()
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "diff": string(out)})
}

func (d *cathedralDaemon) staticHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.staticDir == "" {
			http.NotFound(w, r)
			return
		}
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		target := filepath.Join(d.staticDir, clean)
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			http.ServeFile(w, r, target)
			return
		}
		index := filepath.Join(d.staticDir, "index.html")
		if _, err := os.Stat(index); err == nil {
			http.ServeFile(w, r, index)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"cathedral": "core running; build packages/ui to serve SPA"})
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			if u, err := url.Parse(origin); err == nil {
				host := u.Hostname()
				if host == "127.0.0.1" || host == "localhost" || host == "::1" {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Vary", "Origin")
				}
			}
		}
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ============================================================================
// Flick FFI Entry Point: serveDaemon
// ============================================================================

func serveDaemon(_ *flickrt.Fiber, portVal, dbVal, staticVal, wsVal, fakeVal flickrt.Value) flickrt.Value {
	port := portVal.(string)
	dbPath := dbVal.(string)
	staticDir := staticVal.(string)
	wsDir := wsVal.(string)
	fakeLLM := fakeVal.(bool)

	absWS, err := filepath.Abs(wsDir)
	if err != nil {
		absWS = wsDir
	}

	store, err := newSQLiteStore(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cathedral sqlite init failed: %v\n", err)
		os.Exit(1)
	}

	d := &cathedralDaemon{
		store:        store,
		hub:          newWSHub(),
		cronSched:    cron.New(),
		cronEntries:  map[string]cron.EntryID{},
		approvals:    map[string]*pendingApproval{},
		activeTurns:  map[string]*activeTurn{},
		staticDir:    staticDir,
		workspaceDir: absWS,
		fakeLLM:      fakeLLM,
	}
	d.loadAndStartCrons()

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", d.hub.handleWS)
	mux.HandleFunc("/api/health", d.handleHealth)
	mux.HandleFunc("/api/models", d.handleModels)
	mux.HandleFunc("/api/settings", d.handleSettings)
	mux.HandleFunc("/api/providers", d.handleProviders)
	mux.HandleFunc("/api/providers/", d.handleProviderSubroutes)
	mux.HandleFunc("/api/roles", d.handleRoles)
	mux.HandleFunc("/api/roles/", d.handleRoleByID)
	mux.HandleFunc("/api/sessions", d.handleSessions)
	mux.HandleFunc("/api/sessions/", d.handleSessionSubroutes)
	mux.HandleFunc("/api/tools/run", d.handleToolRun)
	mux.HandleFunc("/api/approvals", d.handleApprovals)
	mux.HandleFunc("/api/approvals/", d.handleApprovalResolve)
	mux.HandleFunc("/api/skills", d.handleSkills)
	mux.HandleFunc("/api/skills/", d.handleSkillByName)
	mux.HandleFunc("/api/mcp", d.handleMCP)
	mux.HandleFunc("/api/mcp/", d.handleMCPSubroutes)
	mux.HandleFunc("/api/crons", d.handleCrons)
	mux.HandleFunc("/api/crons/", d.handleCronByID)
	mux.HandleFunc("/api/subagents", d.handleSubagents)
	mux.HandleFunc("/api/config/export", d.handleConfigExport)
	mux.HandleFunc("/api/config/import", d.handleConfigImport)
	mux.HandleFunc("/api/workspace/files", d.handleWorkspaceFiles)
	mux.HandleFunc("/api/workspace/file", d.handleWorkspaceFile)
	mux.HandleFunc("/api/workspace/git", d.handleWorkspaceGit)
	mux.HandleFunc("/api/workspace/diff", d.handleWorkspaceDiff)
	mux.Handle("/", d.staticHandler())

	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cathedral listen failed: %v\n", err)
		os.Exit(1)
	}

	srv := &http.Server{Handler: withCORS(mux)}
	fmt.Printf("CATHEDRAL_LISTEN=http://%s\n", ln.Addr().String())
	_ = os.Stdout.Sync()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "cathedral server error: %v\n", err)
		os.Exit(1)
	}
	return nil
}

// ============================================================================
// v0.2: Built-in Tools, Policy Enforcement, Approval Gate & bwrap Sandbox
// ============================================================================

func (d *cathedralDaemon) resolveSafePath(rel string) (string, error) {
	clean := filepath.Clean(rel)
	if rel == "" || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", errors.New("path escapes workspace")
	}
	return filepath.Join(d.workspaceDir, clean), nil
}

func (d *cathedralDaemon) enforcePolicy(ctx context.Context, sessionID, tool, effect, detail string) error {
	pol := defaultPolicyProfile()
	rule := "deny"
	switch effect {
	case "fs_read":
		rule = pol.FsRead
	case "fs_write":
		rule = pol.FsWrite
	case "shell":
		rule = pol.Shell
	case "net":
		rule = pol.Net
	case "mcp":
		rule = pol.Mcp
	case "subagent":
		rule = pol.Subagent
	}
	if rule == "allow" {
		return nil
	}
	if rule != "ask" {
		d.store.logTool(sessionID, tool, effect, detail, "denied by policy", "denied")
		return fmt.Errorf("denied by policy (%s): %s", effect, detail)
	}

	ap := &pendingApproval{
		ID:        newID("apr"),
		SessionID: sessionID,
		Tool:      tool,
		Effect:    effect,
		Detail:    detail,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ch:        make(chan bool, 1),
	}
	d.approvalMu.Lock()
	d.approvals[ap.ID] = ap
	d.approvalMu.Unlock()

	defer func() {
		d.approvalMu.Lock()
		delete(d.approvals, ap.ID)
		d.approvalMu.Unlock()
	}()

	d.hub.broadcast(map[string]any{
		"type":     "approval_requested",
		"approval": ap,
	})

	select {
	case allowed := <-ap.ch:
		if !allowed {
			d.store.logTool(sessionID, tool, effect, detail, "rejected by user", "denied")
			return fmt.Errorf("rejected by user: %s", detail)
		}
		return nil
	case <-ctx.Done():
		d.hub.broadcast(map[string]any{"type": "approval_resolved", "id": ap.ID, "allow": false})
		return ctx.Err()
	case <-time.After(5 * time.Minute):
		return errors.New("approval timed out")
	}
}

func toolEffectAndDetail(name string, args map[string]string) (string, string) {
	switch name {
	case "read":
		return "fs_read", args["path"]
	case "glob":
		return "fs_read", args["pattern"]
	case "grep":
		return "fs_read", args["query"]
	case "write", "edit":
		return "fs_write", args["path"]
	case "shell":
		return "shell", args["command"]
	case "web_fetch":
		return "net", args["url"]
	default:
		return "", ""
	}
}

func (d *cathedralDaemon) executeTool(ctx context.Context, sessionID, name string, args map[string]string) (string, error) {
	return d.executeToolWithCallID(ctx, sessionID, "", name, args)
}

func (d *cathedralDaemon) executeToolWithCallID(ctx context.Context, sessionID, callID, name string, args map[string]string) (string, error) {
	effect, detail := toolEffectAndDetail(name, args)
	if effect == "" {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	if err := d.enforcePolicy(ctx, sessionID, name, effect, detail); err != nil {
		d.hub.broadcast(map[string]any{
			"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": "error", "output": err.Error(),
		})
		return err.Error(), err
	}

	d.hub.broadcast(map[string]any{
		"type": "tool_started", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail,
	})

	var out string
	var err error

	switch name {
	case "read":
		p, pErr := d.resolveSafePath(args["path"])
		if pErr != nil {
			err = pErr
		} else {
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				err = rErr
			} else {
				if len(b) > 32768 {
					b = b[:32768]
				}
				out = string(b)
			}
		}

	case "write":
		p, pErr := d.resolveSafePath(args["path"])
		if pErr != nil {
			err = pErr
		} else {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if wErr := os.WriteFile(p, []byte(args["content"]), 0o644); wErr != nil {
				err = wErr
			} else {
				out = fmt.Sprintf("wrote %d bytes to %s", len(args["content"]), args["path"])
			}
		}

	case "edit":
		p, pErr := d.resolveSafePath(args["path"])
		if pErr != nil {
			err = pErr
		} else {
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				err = rErr
			} else if !strings.Contains(string(b), args["old"]) {
				err = errors.New("target text not found in file")
			} else {
				updated := strings.Replace(string(b), args["old"], args["new"], 1)
				if wErr := os.WriteFile(p, []byte(updated), 0o644); wErr != nil {
					err = wErr
				} else {
					out = "edited " + args["path"]
				}
			}
		}

	case "glob":
		pat := firstNonEmpty(args["pattern"], "**/*")
		matches := []string{}
		_ = filepath.WalkDir(d.workspaceDir, func(path string, entry os.DirEntry, wErr error) error {
			if wErr != nil {
				return nil
			}
			n := entry.Name()
			if entry.IsDir() && (n == ".git" || n == "node_modules" || n == ".flick" || n == "dist") {
				return filepath.SkipDir
			}
			if !entry.IsDir() {
				rel, _ := filepath.Rel(d.workspaceDir, path)
				if ok, _ := doublestar.PathMatch(pat, filepath.ToSlash(rel)); ok {
					matches = append(matches, rel)
					if len(matches) >= 200 {
						return filepath.SkipAll
					}
				}
			}
			return nil
		})
		out = strings.Join(matches, "\n")

	case "grep":
		q := args["query"]
		if q == "" {
			err = errors.New("query is required")
		} else {
			hits := []string{}
			_ = filepath.WalkDir(d.workspaceDir, func(path string, entry os.DirEntry, wErr error) error {
				if wErr != nil {
					return nil
				}
				n := entry.Name()
				if entry.IsDir() && (n == ".git" || n == "node_modules" || n == ".flick" || n == "dist") {
					return filepath.SkipDir
				}
				if !entry.IsDir() {
					b, rErr := os.ReadFile(path)
					if rErr == nil && len(b) < 256*1024 {
						rel, _ := filepath.Rel(d.workspaceDir, path)
						for idx, line := range strings.Split(string(b), "\n") {
							if strings.Contains(line, q) {
								hits = append(hits, fmt.Sprintf("%s:%d:%s", rel, idx+1, strings.TrimSpace(line)))
								if len(hits) >= 100 {
									return filepath.SkipAll
								}
							}
						}
					}
				}
				return nil
			})
			out = strings.Join(hits, "\n")
		}

	case "shell":
		cmdStr := args["command"]
		var cmd *exec.Cmd
		if bwrapBin, bErr := exec.LookPath("bwrap"); bErr == nil && args["no_bwrap"] != "1" {
			cmd = exec.CommandContext(ctx, bwrapBin,
				"--ro-bind", "/", "/",
				"--bind", d.workspaceDir, d.workspaceDir,
				"--dev", "/dev",
				"--tmpfs", "/tmp",
				"--chdir", d.workspaceDir,
				"bash", "-c", cmdStr,
			)
		} else {
			cmd = exec.CommandContext(ctx, "bash", "-c", cmdStr)
			cmd.Dir = d.workspaceDir
		}
		rawOut, cErr := cmd.CombinedOutput()
		out = string(rawOut)
		if cErr != nil {
			err = fmt.Errorf("%w\n%s", cErr, out)
		}

	case "web_fetch":
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, args["url"], nil)
		if rErr != nil {
			err = rErr
		} else {
			resp, dErr := http.DefaultClient.Do(req)
			if dErr != nil {
				err = dErr
			} else {
				defer resp.Body.Close()
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 32768))
				out = string(b)
			}
		}
	}

	status := "ok"
	if err != nil {
		status = "error"
		out = err.Error()
	}
	d.store.logTool(sessionID, name, effect, detail, out, status)
	d.hub.broadcast(map[string]any{
		"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": status, "output": out,
	})
	return out, err
}

func (d *cathedralDaemon) runSlashTool(ctx context.Context, sessionID, rest string) (string, error) {
	parts := strings.SplitN(rest, " ", 2)
	tool := parts[0]
	arg := ""
	if len(parts) > 1 {
		arg = strings.TrimSpace(parts[1])
	}
	args := map[string]string{}
	switch tool {
	case "read":
		args["path"] = arg
	case "glob":
		args["pattern"] = arg
	case "grep":
		args["query"] = arg
	case "shell":
		args["command"] = arg
	case "web_fetch":
		args["url"] = arg
	default:
		return "", fmt.Errorf("unsupported /tool %s", tool)
	}
	return d.executeTool(ctx, sessionID, tool, args)
}

func (d *cathedralDaemon) handleToolRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID string            `json:"session_id"`
		Tool      string            `json:"tool"`
		Args      map[string]string `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	out, err := d.executeTool(r.Context(), req.SessionID, req.Tool, req.Args)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "output": out})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tool": req.Tool, "output": out})
}

func (d *cathedralDaemon) handleApprovals(w http.ResponseWriter, r *http.Request) {
	d.approvalMu.Lock()
	list := make([]*pendingApproval, 0, len(d.approvals))
	for _, ap := range d.approvals {
		list = append(list, ap)
	}
	d.approvalMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (d *cathedralDaemon) handleApprovalResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/approvals/")
	var req struct {
		Allow bool `json:"allow"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	d.approvalMu.Lock()
	ap, ok := d.approvals[id]
	d.approvalMu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "approval not found"})
		return
	}
	select {
	case ap.ch <- req.Allow:
	default:
	}
	d.hub.broadcast(map[string]any{"type": "approval_resolved", "id": id, "allow": req.Allow})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "allow": req.Allow})
}

// ============================================================================
// v0.2: Branching, Context Inspector & Compaction
// ============================================================================

func (d *cathedralDaemon) activeBranchMessages(sessionID, headID string) []messageRecord {
	all, err := d.store.listMessages(sessionID)
	if err != nil || len(all) == 0 {
		return []messageRecord{}
	}
	if headID == "" {
		return all
	}
	byID := make(map[string]messageRecord, len(all))
	for _, m := range all {
		byID[m.ID] = m
	}
	chain := []messageRecord{}
	cur := headID
	seen := map[string]bool{}
	for cur != "" && !seen[cur] {
		m, ok := byID[cur]
		if !ok {
			break
		}
		seen[cur] = true
		chain = append(chain, m)
		cur = m.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

func (d *cathedralDaemon) handleSessionBranches(w http.ResponseWriter, r *http.Request, sessionID string) {
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	all, _ := d.store.listMessages(sessionID)
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id":     sessionID,
		"active_head_id": sess.ActiveHeadID,
		"nodes":          all,
	})
}

func (d *cathedralDaemon) handleSessionSwitchBranch(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		HeadID string `json:"head_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := d.store.setSessionHead(sessionID, req.HeadID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": sessionID, "active_head_id": req.HeadID})
}

func (d *cathedralDaemon) handleSessionContext(w http.ResponseWriter, r *http.Request, sessionID string) {
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	chain := d.activeBranchMessages(sessionID, sess.ActiveHeadID)
	sysTok := 120
	if sess.RoleSnapshot != nil && sess.RoleSnapshot.SystemPrompt != "" {
		sysTok += len(sess.RoleSnapshot.SystemPrompt)/4 + 1
	}
	toolsTok := 480
	histTok := 0
	for _, m := range chain {
		if m.Author == "error" {
			continue
		}
		histTok += len(m.Content)/4 + 8
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id":     sessionID,
		"active_head_id": sess.ActiveHeadID,
		"node_count":     len(chain),
		"system_tokens":  sysTok,
		"tools_tokens":   toolsTok,
		"history_tokens": histTok,
		"total_tokens":   sysTok + toolsTok + histTok,
		"limit_tokens":   128000,
	})
}

func (d *cathedralDaemon) handleSessionCompact(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	chain := d.activeBranchMessages(sessionID, sess.ActiveHeadID)
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[Compacted summary of %d messages]\n", len(chain)))
	for _, m := range chain {
		preview := m.Content
		if len(preview) > 90 {
			preview = preview[:90] + "…"
		}
		b.WriteString(fmt.Sprintf("- %s: %s\n", m.Author, preview))
	}
	summaryMsg := messageRecord{
		ID:        newID("msg"),
		SessionID: sessionID,
		ParentID:  "", // new compacted root in branch tree
		Author:    "assistant",
		Model:     "compactor",
		Content:   b.String(),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	_ = d.store.insertMessage(summaryMsg)
	_ = d.store.setSessionHead(sessionID, summaryMsg.ID)
	writeJSON(w, http.StatusOK, map[string]any{"summary_message": summaryMsg, "compacted_count": len(chain)})
}

// ============================================================================
// v0.2: SKILL.md Loader, MCP Client, Subagents, Crons & Settings
// ============================================================================

func (d *cathedralDaemon) discoverSkills() []skillMeta {
	roots := []string{filepath.Join(d.workspaceDir, ".cathedral", "skills")}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".agents", "skills"))
	}
	seen := map[string]bool{}
	out := []skillMeta{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			skillFile := filepath.Join(root, e.Name(), "SKILL.md")
			b, err := os.ReadFile(skillFile)
			if err != nil {
				continue
			}
			name, desc := e.Name(), ""
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(line, "name:") {
					name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "name:")), `"'`)
				} else if strings.HasPrefix(line, "description:") {
					desc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description:")), `"'`)
				}
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, skillMeta{Name: name, Description: desc, Path: skillFile})
			}
		}
	}
	return out
}

func (d *cathedralDaemon) handleSkills(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"skills": d.discoverSkills()})
}

func (d *cathedralDaemon) handleSkillByName(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/skills/")
	for _, s := range d.discoverSkills() {
		if s.Name == name {
			b, err := os.ReadFile(s.Path)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"name": s.Name, "description": s.Description, "content": string(b)})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found"})
}

func (d *cathedralDaemon) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := d.store.listMCP()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"servers": list})
	case http.MethodPost:
		var m mcpRecord
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil || strings.TrimSpace(m.Name) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		if m.ID == "" {
			m.ID = newID("mcp")
		}
		if m.Args == nil {
			m.Args = []string{}
		}
		if err := d.store.upsertMCP(m); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, m)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *cathedralDaemon) handleMCPSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/mcp/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if len(parts) == 1 && r.Method == http.MethodDelete {
		_ = d.store.deleteMCP(id)
		writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
		return
	}
	if len(parts) == 2 && parts[1] == "tools" && r.Method == http.MethodPost {
		list, _ := d.store.listMCP()
		for _, srv := range list {
			if srv.ID == id && srv.Command != "" {
				cmd := exec.CommandContext(r.Context(), srv.Command, srv.Args...)
				stdin, err := cmd.StdinPipe()
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
					return
				}
				stdout, _ := cmd.StdoutPipe()
				if err := cmd.Start(); err != nil {
					writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
					return
				}
				_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"cathedral","version":"0.2.0"}}}`+"\n")
				_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`+"\n")
				_ = stdin.Close()
				raw, _ := io.ReadAll(io.LimitReader(stdout, 128*1024))
				_ = cmd.Wait()
				writeJSON(w, http.StatusOK, map[string]any{"server": srv.Name, "raw": string(raw)})
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "mcp server not found"})
		return
	}
	http.NotFound(w, r)
}

func (d *cathedralDaemon) loadAndStartCrons() {
	crons, _ := d.store.listCrons()
	for _, c := range crons {
		if c.Enabled {
			d.scheduleCron(c)
		}
	}
	d.cronSched.Start()
}

func (d *cathedralDaemon) scheduleCron(c cronRecord) {
	d.cronMu.Lock()
	defer d.cronMu.Unlock()
	if oldID, ok := d.cronEntries[c.ID]; ok {
		d.cronSched.Remove(oldID)
		delete(d.cronEntries, c.ID)
	}
	if !c.Enabled {
		return
	}
	entryID, err := d.cronSched.AddFunc(c.Schedule, func() {
		d.spawnBackgroundJob("cron", c.Name, c.Prompt, c.RoleID)
	})
	if err == nil {
		d.cronEntries[c.ID] = entryID
	}
}

func (d *cathedralDaemon) handleCrons(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := d.store.listCrons()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"crons": list})
	case http.MethodPost:
		var c cronRecord
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil || strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Schedule) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and schedule are required"})
			return
		}
		if _, err := cron.ParseStandard(c.Schedule); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cron schedule: " + err.Error()})
			return
		}
		if c.ID == "" {
			c.ID = newID("cron")
		}
		c.Enabled = true
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := d.store.upsertCron(c); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.scheduleCron(c)
		writeJSON(w, http.StatusCreated, c)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *cathedralDaemon) handleCronByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/crons/")
	if r.Method == http.MethodDelete {
		d.cronMu.Lock()
		if eid, ok := d.cronEntries[id]; ok {
			d.cronSched.Remove(eid)
			delete(d.cronEntries, id)
		}
		d.cronMu.Unlock()
		_ = d.store.deleteCron(id)
		writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (d *cathedralDaemon) spawnBackgroundJob(kind, title, prompt, roleID string) jobRecord {
	now := time.Now().UTC().Format(time.RFC3339)
	job := jobRecord{
		ID:        newID("job"),
		Kind:      kind,
		Title:     title,
		Status:    "running",
		CreatedAt: now,
		UpdatedAt: now,
	}
	_ = d.store.upsertJob(job)
	d.hub.broadcast(map[string]any{"type": "job_updated", "job": job})

	go func() {
		provider, model, sys := "", "", ""
		if d.fakeLLM {
			provider, model = "fake", "fake-default"
		}
		if roleID != "" {
			if r, _ := d.store.getRole(roleID); r != nil {
				provider, model, sys = r.Provider, r.Model, r.SystemPrompt
			}
		}
		_, out, _, err := d.streamProvider(context.Background(), job.ID, provider, model, sys, []messageRecord{{Author: "user", Content: prompt}}, nil, nil)
		if err != nil {
			job.Status = "failed"
			job.Output = err.Error()
		} else {
			job.Status = "done"
			job.Output = out
		}
		job.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = d.store.upsertJob(job)
		d.hub.broadcast(map[string]any{"type": "job_updated", "job": job})
	}()
	return job
}

func (d *cathedralDaemon) handleSubagents(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		jobs, err := d.store.listJobs()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
	case http.MethodPost:
		var req struct {
			Title  string `json:"title"`
			Prompt string `json:"prompt"`
			RoleID string `json:"role_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "prompt is required"})
			return
		}
		job := d.spawnBackgroundJob("subagent", firstNonEmpty(req.Title, "Subagent"), req.Prompt, req.RoleID)
		writeJSON(w, http.StatusCreated, job)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *cathedralDaemon) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Key) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key is required"})
		return
	}
	if err := d.store.setSetting(req.Key, req.Value); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	d.invalidateModelCache()
	writeJSON(w, http.StatusOK, map[string]string{"saved": req.Key})
}

// ============================================================================
// Dynamic Model Discovery across Connected Providers (GET /api/models)
// ============================================================================

func (d *cathedralDaemon) invalidateModelCache() {
	d.modelsMu.Lock()
	d.modelsFetched = time.Time{}
	d.modelsMu.Unlock()
}

func (d *cathedralDaemon) fetchOpenAICompatModels(ctx context.Context, provider, baseURL, bearer string) ([]modelInfo, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	endpoint := strings.TrimRight(baseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("User-Agent", "cathedral/0.2.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := make([]modelInfo, 0, len(body.Data))
	for _, m := range body.Data {
		if m.ID != "" {
			out = append(out, modelInfo{ID: m.ID, Name: m.ID, Provider: provider})
		}
	}
	return out, nil
}

func (d *cathedralDaemon) fetchAgyACPModels(ctx context.Context) ([]modelInfo, error) {
	agyBin, err := exec.LookPath("agy")
	if err != nil {
		return nil, nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(reqCtx, agyBin, "acp")
	cmd.Dir = d.workspaceDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	writeRPC := func(obj any) {
		b, _ := json.Marshal(obj)
		_, _ = stdin.Write(append(b, '\n'))
	}
	writeRPC(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}},
	})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	sentNew := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw struct {
			ID     float64         `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal([]byte(line), &raw) != nil {
			continue
		}
		if int(raw.ID) == 1 && !sentNew {
			sentNew = true
			writeRPC(map[string]any{
				"jsonrpc": "2.0", "id": 2, "method": "session/new",
				"params": map[string]any{"cwd": d.workspaceDir, "mcpServers": []any{}},
			})
		} else if int(raw.ID) == 2 {
			var res struct {
				Models struct {
					AvailableModels []struct {
						ModelID string `json:"modelId"`
						Name    string `json:"name"`
					} `json:"availableModels"`
				} `json:"models"`
			}
			if err := json.Unmarshal(raw.Result, &res); err != nil {
				return nil, err
			}
			out := make([]modelInfo, 0, len(res.Models.AvailableModels))
			for _, m := range res.Models.AvailableModels {
				if m.ModelID != "" {
					name := firstNonEmpty(m.Name, m.ModelID)
					out = append(out, modelInfo{ID: m.ModelID, Name: name, Provider: "agy-acp"})
				}
			}
			return out, nil
		}
	}
	return nil, errors.New("agy acp closed before returning models")
}

func (d *cathedralDaemon) handleModels(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh") == "1"
	d.modelsMu.Lock()
	if !refresh && !d.modelsFetched.IsZero() && time.Since(d.modelsFetched) < 60*time.Second {
		cached := append([]modelInfo(nil), d.cachedModels...)
		errs := map[string]string{}
		for k, v := range d.cachedModErrs {
			errs[k] = v
		}
		d.modelsMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"models": cached, "errors": errs, "cached": true})
		return
	}
	d.modelsMu.Unlock()

	if d.fakeLLM && r.URL.Query().Get("include_live") != "1" {
		fakeList := []modelInfo{{ID: "fake-default", Name: "Fake LLM", Provider: "fake"}}
		writeJSON(w, http.StatusOK, map[string]any{"models": fakeList, "errors": map[string]string{}, "cached": false})
		return
	}

	settings, _ := d.store.getSettings()
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		models = []modelInfo{}
		errs   = map[string]string{}
	)

	if key := firstNonEmpty(os.Getenv("OPENCODE_GO_API_KEY"), settings["opencode_go_api_key"]); key != "" {
		baseURL := firstNonEmpty(os.Getenv("OPENCODE_GO_BASE_URL"), settings["opencode_go_base_url"], "https://opencode.ai/zen/go/v1")
		if baseURL == "https://api.opencode.ai/v1" {
			baseURL = "https://opencode.ai/zen/go/v1"
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := d.fetchOpenAICompatModels(r.Context(), "opencode-go", baseURL, key)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs["opencode-go"] = err.Error()
			} else {
				models = append(models, list...)
			}
		}()
	}

	if tok := firstNonEmpty(os.Getenv("OPENAI_CODEX_ACCESS_TOKEN"), settings["codex_access_token"]); tok != "" {
		baseURL := firstNonEmpty(os.Getenv("OPENAI_CODEX_BASE_URL"), settings["codex_base_url"], "https://api.openai.com/v1")
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := d.fetchOpenAICompatModels(r.Context(), "openai-codex", baseURL, tok)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs["openai-codex"] = err.Error()
			} else {
				models = append(models, list...)
			}
		}()
	}

	if _, err := exec.LookPath("agy"); err == nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := d.fetchAgyACPModels(r.Context())
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs["agy-acp"] = err.Error()
			} else {
				models = append(models, list...)
			}
		}()
	}

	wg.Wait()

	d.modelsMu.Lock()
	d.cachedModels = models
	d.cachedModErrs = errs
	d.modelsFetched = time.Now()
	d.modelsMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"models": models, "errors": errs, "cached": false})
}
