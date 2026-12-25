package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flick.app/flickrt"
)

// ============================================================================
// Plugin Scopes & Multi-Root Path Resolver (Phase 1)
// ============================================================================
//
// Implements opaque host-issued scopes (`scopes/*`), grant storage in SQLite,
// user-mediated grant elevation (`scopes/request_grant`), owner-checked HTTP
// management routes, and `resolveScopedPath` with symlink containment.
//
// Anchored in the Flick build by `list_plugin_scopes`, `mutate_plugin_scope_grant`,
// `revoke_plugin_scope`, and `resolve_plugin_grant_request` in Ffi.fl.

const (
	pluginScopesCapability       = "scopes"
	pluginGrantDefaultTimeoutMS  = 60000
	pluginGrantMinTimeoutMS      = 5000
	pluginGrantMaxTimeoutMS      = 120000
	pluginScopeMaxLabelLen       = 120
	pluginScopeMaxGrantsPerReq   = 16
	pluginScopeMaxPerPluginCount = 128
)

var validScopeGrantKinds = map[string]bool{
	"private_fs": true,
	"project_fs": true,
	"shell":      true,
	"net":        true,
	"mcp":        true,
	"skills":     true,
	"sessions":   true,
	"subagent":   true,
	"cron":       true,
}

type pluginScopeRecord struct {
	ID            string                   `json:"scope_id"`
	OwnerPluginID string                   `json:"owner_plugin_id"`
	Label         string                   `json:"label"`
	PrivateRoot   string                   `json:"private_root"`
	GrantsVersion int                      `json:"grants_version"`
	CreatedAt     string                   `json:"created_at"`
	UpdatedAt     string                   `json:"updated_at"`
	RevokedAt     string                   `json:"revoked_at,omitempty"`
	Grants        []pluginScopeGrantRecord `json:"grants"`
}

type pluginScopeGrantRecord struct {
	ID         string         `json:"id"`
	ScopeID    string         `json:"scope_id"`
	Kind       string         `json:"kind"`
	Target     string         `json:"target"`
	Mode       string         `json:"mode"`
	Config     map[string]any `json:"config"`
	ConfigJSON string         `json:"-"`
	GrantedBy  string         `json:"granted_by"`
	CreatedAt  string         `json:"created_at"`
	RevokedAt  string         `json:"revoked_at,omitempty"`
}

type pluginScopeGrantInput struct {
	Kind   string         `json:"kind"`
	Target string         `json:"target"`
	Mode   string         `json:"mode"`
	Config map[string]any `json:"config"`
	Revoke bool           `json:"revoke"`
}

type pluginGrantRequestResult struct {
	Answered  bool   `json:"answered"`
	Approved  bool   `json:"approved"`
	Cancelled bool   `json:"cancelled"`
	Reason    string `json:"reason,omitempty"`
}

type pendingPluginGrantRequest struct {
	ID         string
	PluginID   string
	ScopeID    string
	ScopeLabel string
	Grants     []pluginScopeGrantInput
	Reason     string
	TimeoutMS  int
	ch         chan pluginGrantRequestResult
}

type scopedPathError struct {
	Code    string
	Message string
}

func (e *scopedPathError) Error() string { return e.Code + ": " + e.Message }

// --- schema -----------------------------------------------------------------

func (s *sqliteStore) ensurePluginScopeSchema() {
	if s == nil || s.db == nil {
		return
	}
	s.pluginScopesOnce.Do(func() {
		for _, ddl := range []string{
			`CREATE TABLE IF NOT EXISTS plugin_scopes (
				id TEXT PRIMARY KEY,
				owner_plugin_id TEXT NOT NULL,
				label TEXT NOT NULL DEFAULT '',
				private_root TEXT NOT NULL,
				grants_version INTEGER NOT NULL DEFAULT 1,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				revoked_at TEXT
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plugin_scopes_owner ON plugin_scopes(owner_plugin_id)`,
			`CREATE TABLE IF NOT EXISTS plugin_scope_grants (
				id TEXT PRIMARY KEY,
				scope_id TEXT NOT NULL,
				kind TEXT NOT NULL,
				target TEXT NOT NULL DEFAULT '',
				mode TEXT NOT NULL,
				config_json TEXT NOT NULL DEFAULT '{}',
				granted_by TEXT NOT NULL,
				created_at TEXT NOT NULL,
				revoked_at TEXT,
				UNIQUE (scope_id, kind, target),
				FOREIGN KEY (scope_id) REFERENCES plugin_scopes(id) ON DELETE CASCADE
			)`,
			`CREATE INDEX IF NOT EXISTS idx_scope_grants_scope ON plugin_scope_grants(scope_id)`,
		} {
			_, _ = s.db.Exec(ddl)
		}
	})
	if s.hasTable("sessions") {
		s.pluginScopeColumnsOnce.Do(func() {
			for _, alter := range []string{
				`ALTER TABLE sessions ADD COLUMN owner_plugin_id TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE sessions ADD COLUMN owner_scope_id TEXT NOT NULL DEFAULT ''`,
			} {
				_, _ = s.db.Exec(alter)
			}
		})
	}
}

func (d *cathedralDaemon) ensurePluginGrantMapsLocked() {
	if d.pluginGrantReqs == nil {
		d.pluginGrantReqs = map[string]*pendingPluginGrantRequest{}
	}
}

// --- root allocation --------------------------------------------------------

func allocatePluginScopePrivateRoot(pluginID, scopeID string) (string, error) {
	if !validPluginID(pluginID) {
		return "", errors.New("invalid plugin id")
	}
	if !strings.HasPrefix(scopeID, "scp_") || strings.ContainsAny(scopeID, "/\\\x00") || strings.Contains(scopeID, "..") {
		return "", errors.New("invalid scope id")
	}
	base, err := pluginDataDir(pluginID)
	if err != nil {
		return "", err
	}
	scopesDir := filepath.Join(base, "scopes")
	scopeDir := filepath.Clean(filepath.Join(scopesDir, scopeID))
	if filepath.Dir(scopeDir) != filepath.Clean(scopesDir) {
		return "", errors.New("invalid scope path")
	}
	filesDir := filepath.Join(scopeDir, "files")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		return "", fmt.Errorf("create scope private root: %w", err)
	}
	return filesDir, nil
}

// --- grant validation -------------------------------------------------------

func normalizeScopeGrantInput(in pluginScopeGrantInput) (pluginScopeGrantInput, string, error) {
	kind := strings.TrimSpace(in.Kind)
	if !validScopeGrantKinds[kind] {
		return in, "", fmt.Errorf("invalid grant kind: %s", kind)
	}
	target := strings.TrimSpace(in.Target)
	mode := strings.TrimSpace(in.Mode)
	if strings.ContainsRune(target, 0) {
		return in, "", errors.New("invalid grant target")
	}
	cfg := map[string]any{}
	if in.Config != nil {
		for k, v := range in.Config {
			cfg[k] = v
		}
	}

	if in.Revoke {
		if mode == "" {
			mode = "deny"
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return in, "", fmt.Errorf("invalid grant config: %w", err)
		}
		return pluginScopeGrantInput{Kind: kind, Target: target, Mode: mode, Config: cfg, Revoke: true}, string(raw), nil
	}

	switch kind {
	case "private_fs":
		target = ""
		if mode != "ro" && mode != "rw" {
			return in, "", errors.New("private_fs mode must be ro or rw")
		}
	case "project_fs":
		if target == "" {
			return in, "", errors.New("project_fs requires target project_id")
		}
		if mode != "ro" && mode != "rw" {
			return in, "", errors.New("project_fs mode must be ro or rw")
		}
		// Whole-project grants in Phase 1; subpaths are deferred.
		delete(cfg, "subpaths")
	case "shell":
		target = ""
		if mode != "deny" && mode != "private_only" && mode != "scoped" {
			return in, "", errors.New("shell mode must be deny, private_only, or scoped")
		}
	case "net":
		target = ""
		if mode != "deny" && mode != "allow" {
			return in, "", errors.New("net mode must be deny or allow")
		}
		if _, ok := cfg["allow_private_net"]; !ok {
			cfg["allow_private_net"] = false
		} else if _, ok := cfg["allow_private_net"].(bool); !ok {
			return in, "", errors.New("net.allow_private_net must be boolean")
		}
		if hostsRaw, ok := cfg["allow_hosts"]; ok && hostsRaw != nil {
			hosts, ok := asStringSlice(hostsRaw)
			if !ok {
				return in, "", errors.New("net.allow_hosts must be string array")
			}
			cfg["allow_hosts"] = hosts
		} else {
			cfg["allow_hosts"] = []string{}
		}
	case "mcp":
		if target == "" {
			return in, "", errors.New("mcp grant requires target server_id")
		}
		if mode != "deny" && mode != "allow" {
			return in, "", errors.New("mcp mode must be deny or allow")
		}
		if toolsRaw, ok := cfg["tools"]; ok && toolsRaw != nil {
			tools, ok := asStringSlice(toolsRaw)
			if !ok {
				return in, "", errors.New("mcp.tools must be string array")
			}
			cfg["tools"] = tools
		}
	case "skills":
		if target == "" {
			return in, "", errors.New("skills grant requires target skill name or *")
		}
		if mode != "deny" && mode != "allow" {
			return in, "", errors.New("skills mode must be deny or allow")
		}
	case "sessions":
		if target == "" {
			return in, "", errors.New("sessions grant requires target project_id or *")
		}
		if mode != "deny" && mode != "allow" {
			return in, "", errors.New("sessions mode must be deny or allow")
		}
	case "subagent":
		if target == "" {
			return in, "", errors.New("subagent grant requires target role_id or *")
		}
		if mode != "deny" && mode != "allow" {
			return in, "", errors.New("subagent mode must be deny or allow")
		}
	case "cron":
		target = ""
		if mode != "deny" && mode != "allow" {
			return in, "", errors.New("cron mode must be deny or allow")
		}
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		return in, "", fmt.Errorf("invalid grant config: %w", err)
	}
	return pluginScopeGrantInput{Kind: kind, Target: target, Mode: mode, Config: cfg}, string(raw), nil
}

func asStringSlice(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		out := make([]string, 0, len(x))
		for _, s := range x {
			s = strings.TrimSpace(s)
			if s != "" {
				out = append(out, s)
			}
		}
		return out, true
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			s = strings.TrimSpace(s)
			if s != "" {
				out = append(out, s)
			}
		}
		return out, true
	default:
		return nil, false
	}
}

// grantAllowedByManifest enforces the manifest capability ceiling: a plugin
// can never request or use a scope grant exceeding its declared plugin.json
// capabilities.
func grantAllowedByManifest(caps []string, g pluginScopeGrantInput) bool {
	if g.Revoke || g.Mode == "deny" {
		return true
	}
	switch g.Kind {
	case "private_fs", "project_fs":
		if g.Mode == "rw" {
			return hasCapability(caps, "fs_write")
		}
		return hasCapability(caps, "fs_read") || hasCapability(caps, "fs_write")
	case "shell":
		return hasCapability(caps, "shell")
	case "net":
		return hasCapability(caps, "net")
	case "mcp":
		return hasCapability(caps, "mcp")
	case "skills":
		return hasCapability(caps, "fs_read")
	case "sessions":
		wantWrite := boolConfig(g.Config, "create") || boolConfig(g.Config, "send")
		if wantWrite {
			return hasCapability(caps, "sessions_write")
		}
		return hasCapability(caps, "sessions_read") || hasCapability(caps, "sessions_write")
	case "subagent":
		return hasCapability(caps, "subagent")
	case "cron":
		return hasCapability(caps, "cron")
	default:
		return false
	}
}

func boolConfig(cfg map[string]any, key string) bool {
	v, ok := cfg[key].(bool)
	return ok && v
}

// --- SQLite CRUD ------------------------------------------------------------

func (s *sqliteStore) createPluginScope(ownerPluginID, label, privateRoot string) (pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	if !validPluginID(ownerPluginID) {
		return pluginScopeRecord{}, errors.New("invalid plugin id")
	}
	label = strings.TrimSpace(label)
	if len(label) > pluginScopeMaxLabelLen {
		label = label[:pluginScopeMaxLabelLen]
	}
	var count int
	_ = s.reader().QueryRow("SELECT COUNT(*) FROM plugin_scopes WHERE owner_plugin_id = ? AND revoked_at IS NULL", ownerPluginID).Scan(&count)
	if count >= pluginScopeMaxPerPluginCount {
		return pluginScopeRecord{}, errors.New("SCOPE_LIMIT")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	scopeID := newID("scp")
	if privateRoot == "" {
		var err error
		privateRoot, err = allocatePluginScopePrivateRoot(ownerPluginID, scopeID)
		if err != nil {
			return pluginScopeRecord{}, err
		}
	}
	grantID := newID("grn")
	tx, err := s.db.Begin()
	if err != nil {
		return pluginScopeRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`INSERT INTO plugin_scopes(id, owner_plugin_id, label, private_root, grants_version, created_at, updated_at, revoked_at)
		 VALUES (?, ?, ?, ?, 1, ?, ?, NULL)`,
		scopeID, ownerPluginID, label, filepath.Clean(privateRoot), now, now,
	); err != nil {
		return pluginScopeRecord{}, err
	}
	// Default grant: ONLY private_fs rw inside the host-allocated private root.
	if _, err := tx.Exec(
		`INSERT INTO plugin_scope_grants(id, scope_id, kind, target, mode, config_json, granted_by, created_at, revoked_at)
		 VALUES (?, ?, 'private_fs', '', 'rw', '{}', 'default', ?, NULL)`,
		grantID, scopeID, now,
	); err != nil {
		return pluginScopeRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return pluginScopeRecord{}, err
	}
	rec, err := s.getPluginScope(scopeID)
	if err != nil {
		return pluginScopeRecord{}, err
	}
	if rec == nil {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	return *rec, nil
}

func (s *sqliteStore) listPluginScopeGrants(scopeID string) ([]pluginScopeGrantRecord, error) {
	s.ensurePluginScopeSchema()
	rows, err := s.reader().Query(
		`SELECT id, scope_id, kind, target, mode, config_json, granted_by, created_at, COALESCE(revoked_at, '')
		 FROM plugin_scope_grants
		 WHERE scope_id = ?
		 ORDER BY kind ASC, target ASC`,
		scopeID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pluginScopeGrantRecord{}
	for rows.Next() {
		var g pluginScopeGrantRecord
		if err := rows.Scan(&g.ID, &g.ScopeID, &g.Kind, &g.Target, &g.Mode, &g.ConfigJSON, &g.GrantedBy, &g.CreatedAt, &g.RevokedAt); err != nil {
			return nil, err
		}
		g.Config = map[string]any{}
		if g.ConfigJSON != "" {
			_ = json.Unmarshal([]byte(g.ConfigJSON), &g.Config)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *sqliteStore) getPluginScope(scopeID string) (*pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	var rec pluginScopeRecord
	err := s.reader().QueryRow(
		`SELECT id, owner_plugin_id, label, private_root, grants_version, created_at, updated_at, COALESCE(revoked_at, '')
		 FROM plugin_scopes WHERE id = ?`,
		scopeID,
	).Scan(&rec.ID, &rec.OwnerPluginID, &rec.Label, &rec.PrivateRoot, &rec.GrantsVersion, &rec.CreatedAt, &rec.UpdatedAt, &rec.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	grants, err := s.listPluginScopeGrants(rec.ID)
	if err != nil {
		return nil, err
	}
	rec.Grants = grants
	return &rec, nil
}

func (s *sqliteStore) listPluginScopes(ownerPluginID string) ([]pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	rows, err := s.reader().Query(
		`SELECT id, owner_plugin_id, label, private_root, grants_version, created_at, updated_at, COALESCE(revoked_at, '')
		 FROM plugin_scopes
		 WHERE owner_plugin_id = ?
		 ORDER BY created_at ASC`,
		ownerPluginID,
	)
	if err != nil {
		return nil, err
	}
	out := []pluginScopeRecord{}
	for rows.Next() {
		var rec pluginScopeRecord
		if err := rows.Scan(&rec.ID, &rec.OwnerPluginID, &rec.Label, &rec.PrivateRoot, &rec.GrantsVersion, &rec.CreatedAt, &rec.UpdatedAt, &rec.RevokedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		grants, err := s.listPluginScopeGrants(out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Grants = grants
	}
	return out, nil
}

func (s *sqliteStore) upsertPluginScopeGrants(scopeID string, grants []pluginScopeGrantInput, grantedBy string) (pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	if len(grants) == 0 {
		rec, err := s.getPluginScope(scopeID)
		if err != nil {
			return pluginScopeRecord{}, err
		}
		if rec == nil {
			return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
		}
		return *rec, nil
	}
	type prepared struct {
		in  pluginScopeGrantInput
		raw string
	}
	items := make([]prepared, 0, len(grants))
	for _, g := range grants {
		norm, raw, err := normalizeScopeGrantInput(g)
		if err != nil {
			return pluginScopeRecord{}, err
		}
		items = append(items, prepared{in: norm, raw: raw})
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.Begin()
	if err != nil {
		return pluginScopeRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var revokedAt sql.NullString
	if err := tx.QueryRow("SELECT revoked_at FROM plugin_scopes WHERE id = ?", scopeID).Scan(&revokedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
		}
		return pluginScopeRecord{}, err
	}
	if revokedAt.Valid && revokedAt.String != "" {
		return pluginScopeRecord{}, errors.New("SCOPE_REVOKED")
	}

	for _, item := range items {
		if item.in.Revoke {
			if _, err := tx.Exec(
				`UPDATE plugin_scope_grants SET revoked_at = ?, mode = 'deny' WHERE scope_id = ? AND kind = ? AND target = ?`,
				now, scopeID, item.in.Kind, item.in.Target,
			); err != nil {
				return pluginScopeRecord{}, err
			}
			continue
		}
		id := newID("grn")
		if _, err := tx.Exec(
			`INSERT INTO plugin_scope_grants(id, scope_id, kind, target, mode, config_json, granted_by, created_at, revoked_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)
			 ON CONFLICT(scope_id, kind, target) DO UPDATE SET
			   mode = excluded.mode,
			   config_json = excluded.config_json,
			   granted_by = excluded.granted_by,
			   revoked_at = NULL`,
			id, scopeID, item.in.Kind, item.in.Target, item.in.Mode, item.raw, grantedBy, now,
		); err != nil {
			return pluginScopeRecord{}, err
		}
	}
	if _, err := tx.Exec(
		`UPDATE plugin_scopes SET grants_version = grants_version + 1, updated_at = ? WHERE id = ?`,
		now, scopeID,
	); err != nil {
		return pluginScopeRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return pluginScopeRecord{}, err
	}
	rec, err := s.getPluginScope(scopeID)
	if err != nil {
		return pluginScopeRecord{}, err
	}
	if rec == nil {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	return *rec, nil
}

func (s *sqliteStore) revokePluginScope(scopeID string) (pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`UPDATE plugin_scopes
		 SET revoked_at = COALESCE(revoked_at, ?), grants_version = grants_version + 1, updated_at = ?
		 WHERE id = ?`,
		now, now, scopeID,
	)
	if err != nil {
		return pluginScopeRecord{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	rec, err := s.getPluginScope(scopeID)
	if err != nil {
		return pluginScopeRecord{}, err
	}
	if rec == nil {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	return *rec, nil
}

func (s *sqliteStore) revokePluginScopeGrant(scopeID, kind, target string) (pluginScopeRecord, error) {
	return s.upsertPluginScopeGrants(scopeID, []pluginScopeGrantInput{{
		Kind:   kind,
		Target: target,
		Revoke: true,
	}}, "plugin_revoke")
}

// --- pending grant elevation requests ---------------------------------------

func clampGrantTimeoutMS(ms int) int {
	if ms <= 0 {
		return pluginGrantDefaultTimeoutMS
	}
	if ms < pluginGrantMinTimeoutMS {
		return pluginGrantMinTimeoutMS
	}
	if ms > pluginGrantMaxTimeoutMS {
		return pluginGrantMaxTimeoutMS
	}
	return ms
}

func (d *cathedralDaemon) claimPluginGrantRequest(id string, req *pendingPluginGrantRequest) bool {
	d.pluginGrantReqsMu.Lock()
	defer d.pluginGrantReqsMu.Unlock()
	d.ensurePluginGrantMapsLocked()
	if d.pluginGrantReqs[id] != req {
		return false
	}
	delete(d.pluginGrantReqs, id)
	return true
}

func (d *cathedralDaemon) broadcastGrantRequestResolved(req *pendingPluginGrantRequest, reason string) {
	if d == nil || d.hub == nil || req == nil {
		return
	}
	d.hub.broadcast(map[string]any{
		"type":      "scope_grant_resolved",
		"req_id":    req.ID,
		"plugin_id": req.PluginID,
		"scope_id":  req.ScopeID,
		"reason":    reason,
	})
}

func (d *cathedralDaemon) awaitPluginGrantRequest(p *pluginProcess, req *pendingPluginGrantRequest, timeout time.Duration) pluginGrantRequestResult {
	d.pluginGrantReqsMu.Lock()
	d.ensurePluginGrantMapsLocked()
	d.pluginGrantReqs[req.ID] = req
	d.pluginGrantReqsMu.Unlock()

	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type":        "scope_grant_requested",
			"req_id":      req.ID,
			"plugin_id":   req.PluginID,
			"scope_id":    req.ScopeID,
			"scope_label": req.ScopeLabel,
			"grants":      req.Grants,
			"reason":      req.Reason,
			"timeout_ms":  req.TimeoutMS,
		})
	}

	cancelled := pluginGrantRequestResult{Answered: false, Approved: false, Cancelled: true, Reason: "cancelled"}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	done := p.doneChan()
	for {
		select {
		case res := <-req.ch:
			return res
		case <-timer.C:
			if d.claimPluginGrantRequest(req.ID, req) {
				d.broadcastGrantRequestResolved(req, "timeout")
				return pluginGrantRequestResult{Answered: false, Approved: false, Cancelled: true, Reason: "timeout"}
			}
			return <-req.ch
		case <-done:
			if d.claimPluginGrantRequest(req.ID, req) {
				d.broadcastGrantRequestResolved(req, "cancelled")
				return cancelled
			}
			return <-req.ch
		}
	}
}

func (d *cathedralDaemon) resolvePluginGrantRequest(reqID string, approved bool) (pluginGrantRequestResult, *pluginScopeRecord, bool, error) {
	if d == nil || d.store == nil {
		return pluginGrantRequestResult{}, nil, false, errors.New("plugin store is unavailable")
	}
	d.pluginGrantReqsMu.Lock()
	d.ensurePluginGrantMapsLocked()
	req, ok := d.pluginGrantReqs[reqID]
	if ok {
		delete(d.pluginGrantReqs, reqID)
	}
	d.pluginGrantReqsMu.Unlock()
	if !ok {
		return pluginGrantRequestResult{}, nil, false, nil
	}

	var updated *pluginScopeRecord
	res := pluginGrantRequestResult{Answered: true, Approved: approved, Cancelled: false}
	if approved {
		rec, err := d.store.upsertPluginScopeGrants(req.ScopeID, req.Grants, "user")
		if err != nil {
			res.Approved = false
			res.Reason = err.Error()
			select {
			case req.ch <- res:
			default:
			}
			d.broadcastGrantRequestResolved(req, "error")
			return res, nil, true, err
		}
		updated = &rec
		res.Reason = "approved"
	} else {
		res.Reason = "denied"
	}
	select {
	case req.ch <- res:
	default:
	}
	d.broadcastGrantRequestResolved(req, res.Reason)
	return res, updated, true, nil
}

func (d *cathedralDaemon) cancelPluginGrantRequestsForPlugin(pluginID string) {
	if d == nil {
		return
	}
	d.pluginGrantReqsMu.Lock()
	d.ensurePluginGrantMapsLocked()
	var cancelled []*pendingPluginGrantRequest
	for id, req := range d.pluginGrantReqs {
		if req.PluginID == pluginID {
			delete(d.pluginGrantReqs, id)
			cancelled = append(cancelled, req)
		}
	}
	d.pluginGrantReqsMu.Unlock()
	for _, req := range cancelled {
		select {
		case req.ch <- pluginGrantRequestResult{Answered: false, Approved: false, Cancelled: true, Reason: "plugin_stopped"}:
		default:
		}
		d.broadcastGrantRequestResolved(req, "cancelled")
	}
}

func (d *cathedralDaemon) cancelPluginGrantRequestsForScope(scopeID string) {
	if d == nil {
		return
	}
	d.pluginGrantReqsMu.Lock()
	d.ensurePluginGrantMapsLocked()
	var cancelled []*pendingPluginGrantRequest
	for id, req := range d.pluginGrantReqs {
		if req.ScopeID == scopeID {
			delete(d.pluginGrantReqs, id)
			cancelled = append(cancelled, req)
		}
	}
	d.pluginGrantReqsMu.Unlock()
	for _, req := range cancelled {
		select {
		case req.ch <- pluginGrantRequestResult{Answered: false, Approved: false, Cancelled: true, Reason: "scope_revoked"}:
		default:
		}
		d.broadcastGrantRequestResolved(req, "cancelled")
	}
}

// --- RPC handler (scopes/*) -------------------------------------------------

func (p *pluginProcess) ownedPluginScope(scopeID string) (*pluginScopeRecord, *pluginRPCError) {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return nil, pluginRPCBadParams("scope_id is required")
	}
	rec, err := p.daemon.store.getPluginScope(scopeID)
	if err != nil {
		return nil, pluginRPCInternal(err)
	}
	if rec == nil || rec.OwnerPluginID != p.cfg.PluginID {
		return nil, pluginRPCDenied("SCOPE_NOT_FOUND")
	}
	return rec, nil
}

func (p *pluginProcess) handlePluginScopes(method string, params json.RawMessage) (any, *pluginRPCError) {
	if !hasCapability(p.cfg.Capabilities, pluginScopesCapability) {
		return nil, pluginRPCDenied("scopes capability required")
	}
	if p.daemon == nil || p.daemon.store == nil {
		return nil, pluginRPCInternal(errors.New("plugin store is unavailable"))
	}
	switch method {
	case "scopes/create":
		var in struct {
			Label  string                  `json:"label"`
			Grants []pluginScopeGrantInput `json:"grants"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, pluginRPCBadParams("invalid scopes/create params")
			}
		}
		// Never allow self-granting at creation time.
		if len(in.Grants) > 0 {
			return nil, pluginRPCDenied("GRANT_DENIED: scopes/create cannot self-grant permissions; use scopes/request_grant")
		}
		rec, err := p.daemon.store.createPluginScope(p.cfg.PluginID, in.Label, "")
		if err != nil {
			return nil, pluginRPCInternal(err)
		}
		return map[string]any{"scope": rec}, nil

	case "scopes/list":
		scopes, err := p.daemon.store.listPluginScopes(p.cfg.PluginID)
		if err != nil {
			return nil, pluginRPCInternal(err)
		}
		return map[string]any{"scopes": scopes}, nil

	case "scopes/get":
		var in struct {
			ScopeID string `json:"scope_id"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid scopes/get params")
		}
		rec, rpcErr := p.ownedPluginScope(in.ScopeID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"scope": rec}, nil

	case "scopes/request_grant":
		var in struct {
			ScopeID   string                  `json:"scope_id"`
			Grants    []pluginScopeGrantInput `json:"grants"`
			Reason    string                  `json:"reason"`
			TimeoutMS int                     `json:"timeout_ms"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid scopes/request_grant params")
		}
		rec, rpcErr := p.ownedPluginScope(in.ScopeID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if rec.RevokedAt != "" {
			return nil, pluginRPCDenied("SCOPE_REVOKED")
		}
		if len(in.Grants) == 0 || len(in.Grants) > pluginScopeMaxGrantsPerReq {
			return nil, pluginRPCBadParams("grants must contain 1..16 items")
		}
		normalized := make([]pluginScopeGrantInput, 0, len(in.Grants))
		for _, g := range in.Grants {
			norm, _, err := normalizeScopeGrantInput(g)
			if err != nil {
				return nil, pluginRPCBadParams(err.Error())
			}
			if !grantAllowedByManifest(p.cfg.Capabilities, norm) {
				return nil, pluginRPCDenied("GRANT_DENIED: grant exceeds manifest capabilities (" + norm.Kind + ")")
			}
			normalized = append(normalized, norm)
		}
		timeoutMS := clampGrantTimeoutMS(in.TimeoutMS)
		req := &pendingPluginGrantRequest{
			ID:         newID("greq"),
			PluginID:   p.cfg.PluginID,
			ScopeID:    rec.ID,
			ScopeLabel: rec.Label,
			Grants:     normalized,
			Reason:     strings.TrimSpace(in.Reason),
			TimeoutMS:  timeoutMS,
			ch:         make(chan pluginGrantRequestResult, 1),
		}
		result := p.daemon.awaitPluginGrantRequest(p, req, time.Duration(timeoutMS)*time.Millisecond)
		updated, _ := p.daemon.store.getPluginScope(rec.ID)
		return map[string]any{
			"req_id":    req.ID,
			"answered":  result.Answered,
			"approved":  result.Approved,
			"cancelled": result.Cancelled,
			"reason":    result.Reason,
			"scope":     updated,
		}, nil

	case "scopes/revoke_grant":
		var in struct {
			ScopeID string `json:"scope_id"`
			Kind    string `json:"kind"`
			Target  string `json:"target"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid scopes/revoke_grant params")
		}
		rec, rpcErr := p.ownedPluginScope(in.ScopeID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		updated, err := p.daemon.store.revokePluginScopeGrant(rec.ID, in.Kind, in.Target)
		if err != nil {
			return nil, pluginRPCBadParams(err.Error())
		}
		return map[string]any{"scope": updated}, nil

	case "scopes/revoke":
		var in struct {
			ScopeID string `json:"scope_id"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid scopes/revoke params")
		}
		rec, rpcErr := p.ownedPluginScope(in.ScopeID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		p.daemon.cancelPluginGrantRequestsForScope(rec.ID)
		updated, err := p.daemon.store.revokePluginScope(rec.ID)
		if err != nil {
			return nil, pluginRPCInternal(err)
		}
		return map[string]any{"scope": updated}, nil

	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

// --- Flick FFI exports (HTTP routes) ----------------------------------------

func ffiListPluginScopes(_ *flickrt.Fiber, daemonVal, pluginIDVal flickrt.Value) (flickrt.Value, error) {
	d := takeDaemon(daemonVal)
	pluginID := strings.TrimSpace(flickrt.AsString(pluginIDVal))
	if d == nil || d.store == nil {
		return nil, errors.New("plugin store is unavailable")
	}
	if !validPluginID(pluginID) {
		return nil, errors.New("invalid plugin id")
	}
	scopes, err := d.store.listPluginScopes(pluginID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(map[string]any{"scopes": scopes})
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func ffiMutatePluginScopeGrant(_ *flickrt.Fiber, daemonVal, pluginIDVal, scopeIDVal, bodyVal flickrt.Value) (flickrt.Value, error) {
	d := takeDaemon(daemonVal)
	pluginID := strings.TrimSpace(flickrt.AsString(pluginIDVal))
	scopeID := strings.TrimSpace(flickrt.AsString(scopeIDVal))
	body := strings.TrimSpace(flickrt.AsString(bodyVal))
	if d == nil || d.store == nil {
		return nil, errors.New("plugin store is unavailable")
	}
	rec, err := d.store.getPluginScope(scopeID)
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.OwnerPluginID != pluginID {
		return nil, errors.New("SCOPE_NOT_FOUND")
	}
	var in struct {
		Grants []pluginScopeGrantInput `json:"grants"`
		Kind   string                  `json:"kind"`
		Target string                  `json:"target"`
		Mode   string                  `json:"mode"`
		Config map[string]any          `json:"config"`
		Revoke bool                    `json:"revoke"`
	}
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		return nil, errors.New("invalid grant payload")
	}
	grants := in.Grants
	if len(grants) == 0 && strings.TrimSpace(in.Kind) != "" {
		grants = []pluginScopeGrantInput{{
			Kind:   in.Kind,
			Target: in.Target,
			Mode:   in.Mode,
			Config: in.Config,
			Revoke: in.Revoke,
		}}
	}
	if len(grants) == 0 {
		return nil, errors.New("at least one grant is required")
	}
	updated, err := d.store.upsertPluginScopeGrants(scopeID, grants, "user")
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(map[string]any{"scope": updated})
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}
