package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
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
	"strings"
	"sync"
	"syscall"
	"time"

	"flick.app/flickrt"
	"github.com/coder/websocket"
	"github.com/google/uuid"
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

type messageRecord struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	ParentID  string `json:"parent_id"`
	Author    string `json:"author"`
	Model     string `json:"model"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

type exportPayload struct {
	Version      int               `json:"version"`
	DefaultModel string            `json:"default_model"`
	Theme        string            `json:"theme"`
	Roles        []roleRecord      `json:"roles"`
	Settings     map[string]string `json:"settings,omitempty"`
	Secrets      map[string]string `json:"secrets,omitempty"`
}

// ============================================================================
// SQLite Store (in-process modernc.org/sqlite + WAL mode + parameterized SQL)
// ============================================================================

type sqliteStore struct {
	db *sql.DB
}

func newSQLiteStore(dbPath string) (*sqliteStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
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
  content TEXT NOT NULL,
  created_at TEXT NOT NULL,
  FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &sqliteStore{db: db}, nil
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
		"SELECT id, session_id, parent_id, author, model, content, created_at FROM messages WHERE session_id = ? ORDER BY created_at ASC, rowid ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []messageRecord{}
	for rows.Next() {
		var m messageRecord
		if err := rows.Scan(&m.ID, &m.SessionID, &m.ParentID, &m.Author, &m.Model, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *sqliteStore) insertMessage(m messageRecord) error {
	_, err := s.db.Exec(
		"INSERT INTO messages(id, session_id, parent_id, author, model, content, created_at) VALUES(?,?,?,?,?,?,?)",
		m.ID, m.SessionID, m.ParentID, m.Author, m.Model, m.Content, m.CreatedAt,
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
		out[k] = v
	}
	return out, rows.Err()
}

func (s *sqliteStore) setSetting(key, val string) error {
	_, err := s.db.Exec(
		"INSERT INTO settings(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, val,
	)
	return err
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

type cathedralDaemon struct {
	store        *sqliteStore
	hub          *wsHub
	staticDir    string
	workspaceDir string
	fakeLLM      bool
}

func newID(prefix string) string {
	id, err := uuid.NewV7()
	if err != nil {
		return prefix + "_" + uuid.NewString()
	}
	return prefix + "_" + id.String()
}

func (d *cathedralDaemon) streamProvider(ctx context.Context, provider, model, systemPrompt string, history []messageRecord, onDelta func(string)) (string, error) {
	if d.fakeLLM || provider == "fake" || provider == "" {
		return d.streamFake(model, history, onDelta), nil
	}
	settings, _ := d.store.getSettings()
	switch provider {
	case "opencode-go":
		baseURL := firstNonEmpty(os.Getenv("OPENCODE_GO_BASE_URL"), settings["opencode_go_base_url"], "https://api.opencode.ai/v1")
		apiKey := firstNonEmpty(os.Getenv("OPENCODE_GO_API_KEY"), settings["opencode_go_api_key"])
		if apiKey == "" {
			return "", errors.New("opencode-go API key not configured (set OPENCODE_GO_API_KEY or configure in Settings)")
		}
		return d.streamOpenAICompat(ctx, baseURL, apiKey, model, systemPrompt, history, onDelta)

	case "openai-codex":
		baseURL := firstNonEmpty(os.Getenv("OPENAI_CODEX_BASE_URL"), settings["codex_base_url"], "https://api.openai.com/v1")
		token := firstNonEmpty(os.Getenv("OPENAI_CODEX_ACCESS_TOKEN"), settings["codex_access_token"])
		if token == "" {
			return "", errors.New("openai-codex OAuth token not configured (connect via Settings -> Providers)")
		}
		return d.streamOpenAICompat(ctx, baseURL, token, model, systemPrompt, history, onDelta)

	case "agy-acp":
		return d.streamAgyACP(ctx, history, onDelta)

	default:
		return d.streamFake(model, history, onDelta), nil
	}
}

func (d *cathedralDaemon) streamFake(model string, history []messageRecord, onDelta func(string)) string {
	lastPrompt := ""
	if len(history) > 0 {
		lastPrompt = history[len(history)-1].Content
	}
	reply := fmt.Sprintf("[fake:%s] Получил запрос: %s", model, lastPrompt)
	words := strings.Split(reply, " ")
	var full strings.Builder
	for i, w := range words {
		chunk := w
		if i > 0 {
			chunk = " " + w
		}
		full.WriteString(chunk)
		onDelta(chunk)
		time.Sleep(12 * time.Millisecond)
	}
	return full.String()
}

func (d *cathedralDaemon) streamOpenAICompat(ctx context.Context, baseURL, bearer, model, systemPrompt string, history []messageRecord, onDelta func(string)) (string, error) {
	type chatMsg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	msgs := []chatMsg{}
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, chatMsg{Role: "system", Content: systemPrompt})
	}
	for _, m := range history {
		role := "user"
		if m.Author == "assistant" {
			role = "assistant"
		}
		msgs = append(msgs, chatMsg{Role: role, Content: m.Content})
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"model":    model,
		"stream":   true,
		"messages": msgs,
	})
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var full strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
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
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 {
			delta := chunk.Choices[0].Delta.Content
			if delta != "" {
				full.WriteString(delta)
				onDelta(delta)
			}
		}
	}
	return full.String(), scanner.Err()
}

func (d *cathedralDaemon) streamAgyACP(ctx context.Context, history []messageRecord, onDelta func(string)) (string, error) {
	agyBin, err := exec.LookPath("agy")
	if err != nil {
		return "", errors.New("agy CLI not found in PATH for agy-acp provider")
	}
	prompt := ""
	if len(history) > 0 {
		prompt = history[len(history)-1].Content
	}
	cmd := exec.CommandContext(ctx, agyBin, "acp")
	cmd.Dir = d.workspaceDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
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
					if content, ok := upd["content"].(map[string]any); ok {
						if txt, ok := content["text"].(string); ok && txt != "" {
							full.WriteString(txt)
							onDelta(txt)
						}
					}
				}
			}
		}
	}
	return full.String(), nil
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
	writeJSON(w, http.StatusOK, map[string]any{
		"fake_llm": d.fakeLLM,
		"providers": []map[string]any{
			{
				"id":         "opencode-go",
				"name":       "OpenCode Go (OpenAI-compat)",
				"configured": firstNonEmpty(os.Getenv("OPENCODE_GO_API_KEY"), settings["opencode_go_api_key"]) != "",
			},
			{
				"id":         "openai-codex",
				"name":       "OpenAI Codex (OAuth)",
				"configured": firstNonEmpty(os.Getenv("OPENAI_CODEX_ACCESS_TOKEN"), settings["codex_access_token"]) != "",
			},
			{
				"id":         "agy-acp",
				"name":       "Gemini via Antigravity CLI (agy acp)",
				"configured": agyErr == nil,
			},
			{
				"id":         "fake",
				"name":       "Deterministic Fake LLM",
				"configured": true,
			},
		},
	})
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
	if len(parts) < 2 || parts[1] != "messages" {
		http.NotFound(w, r)
		return
	}
	sessionID := parts[0]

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
		model = firstNonEmpty(model, "codex-5.3")
		if d.fakeLLM && provider == "" {
			provider = "fake"
		}

		history, _ := d.store.listMessages(sessionID)
		assistantID := newID("msg")
		replyText, streamErr := d.streamProvider(r.Context(), provider, model, sysPrompt, history, func(delta string) {
			d.hub.broadcast(map[string]any{
				"type":       "token_delta",
				"session_id": sessionID,
				"message_id": assistantID,
				"delta":      delta,
				"model":      model,
			})
		})
		if streamErr != nil {
			replyText = "Ошибка провайдера (" + provider + "): " + streamErr.Error()
		}

		assistantMsg := messageRecord{
			ID:        assistantID,
			SessionID: sessionID,
			ParentID:  userMsg.ID,
			Author:    "assistant",
			Model:     model,
			Content:   replyText,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		_ = d.store.insertMessage(assistantMsg)
		_ = d.store.setSessionHead(sessionID, assistantMsg.ID)
		d.hub.broadcast(map[string]any{
			"type":       "turn_done",
			"session_id": sessionID,
			"message":    assistantMsg,
		})
		writeJSON(w, http.StatusCreated, map[string]any{
			"user_message":      userMsg,
			"assistant_message": assistantMsg,
		})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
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
		DefaultModel: firstNonEmpty(settings["default_model"], "codex-5.3"),
		Theme:        firstNonEmpty(settings["theme"], "fuji-morning"),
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
		w.Header().Set("Access-Control-Allow-Origin", "*")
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
		staticDir:    staticDir,
		workspaceDir: absWS,
		fakeLLM:      fakeLLM,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", d.hub.handleWS)
	mux.HandleFunc("/api/health", d.handleHealth)
	mux.HandleFunc("/api/providers", d.handleProviders)
	mux.HandleFunc("/api/providers/codex/oauth/start", d.handleCodexOAuthStart)
	mux.HandleFunc("/api/roles", d.handleRoles)
	mux.HandleFunc("/api/roles/", d.handleRoleByID)
	mux.HandleFunc("/api/sessions", d.handleSessions)
	mux.HandleFunc("/api/sessions/", d.handleSessionSubroutes)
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
