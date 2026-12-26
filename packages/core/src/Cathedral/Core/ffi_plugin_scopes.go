package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"flick.app/flickrt"
)

// ============================================================================
// Plugin Scopes & Multi-Root Path Resolver (Phase 1)
// ============================================================================
//
// Portable scope logic lives in `PluginScopesLogic.fl` (schema, normalization,
// manifest ceiling, SQLite CRUD, `scopes/*` validation). This file keeps the
// Go runtime seams: the pending grant-request channel waits tied to process
// lifecycle and hub broadcasts, filesystem private-root allocation, and the
// thin RPC/FFI adapters.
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

// --- Go bridge helpers ------------------------------------------------------

var flickStoreHandles sync.Map

// flickStoreHandle registers a hand-built store (tests) lazily so Flick SQL
// helpers can resolve it through the same handle registry as open_store.
func flickStoreHandle(s *sqliteStore) string {
	if s == nil {
		return ""
	}
	if value, ok := flickStoreHandles.Load(s); ok {
		return value.(string)
	}
	handle := putHandle(s)
	actual, _ := flickStoreHandles.LoadOrStore(s, handle)
	if actual.(string) != handle {
		handleRegistry.Delete(handle)
	}
	return actual.(string)
}

func scopesCallError(raw string) error {
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return err
	}
	if !res.OK {
		if res.Error == "" {
			return errors.New("scope operation failed")
		}
		return errors.New(res.Error)
	}
	return nil
}

// --- schema -----------------------------------------------------------------

func (s *sqliteStore) ensurePluginScopeSchema() {
	if s == nil || s.db == nil {
		return
	}
	s.pluginScopesOnce.Do(func() {
		_ = F_Cathedral_Core_PluginScopesLogic__ensure_scope_schema(flickBridgeFiber(), flickStoreHandle(s))
	})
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

// --- grant validation wrappers ---------------------------------------------

func normalizeScopeGrantInput(in pluginScopeGrantInput) (pluginScopeGrantInput, string, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return in, "", err
	}
	raw := F_Cathedral_Core_PluginScopesLogic__normalize_scope_grant_json(flickBridgeFiber(), string(payload))
	var res struct {
		OK         bool                  `json:"ok"`
		Grant      pluginScopeGrantInput `json:"grant"`
		ConfigJSON string                `json:"config_json"`
		Error      string                `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return in, "", err
	}
	if !res.OK {
		return in, "", errors.New(res.Error)
	}
	if res.Grant.Config == nil {
		res.Grant.Config = map[string]any{}
	}
	return res.Grant, res.ConfigJSON, nil
}

func asStringSlice(v any) ([]string, bool) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	raw := F_Cathedral_Core_PluginScopesLogic__as_string_slice_json(flickBridgeFiber(), string(encoded))
	var res struct {
		OK     bool     `json:"ok"`
		Values []string `json:"values"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || !res.OK {
		return nil, false
	}
	return res.Values, true
}

// grantAllowedByManifest enforces the manifest capability ceiling: a plugin
// can never request or use a scope grant exceeding its declared plugin.json
// capabilities.
func grantAllowedByManifest(caps []string, g pluginScopeGrantInput) bool {
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return false
	}
	grantJSON, err := json.Marshal(g)
	if err != nil {
		return false
	}
	return F_Cathedral_Core_PluginScopesLogic__grant_allowed_by_manifest_json(
		flickBridgeFiber(), string(capsJSON), string(grantJSON),
	)
}

func boolConfig(cfg map[string]any, key string) bool {
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return false
	}
	return F_Cathedral_Core_PluginScopesLogic__bool_config_json(flickBridgeFiber(), string(encoded), key)
}

// --- SQLite CRUD wrappers ---------------------------------------------------

func (s *sqliteStore) createPluginScope(ownerPluginID, label, privateRoot string) (pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	if !validPluginID(ownerPluginID) {
		return pluginScopeRecord{}, errors.New("invalid plugin id")
	}
	scopeID := newID("scp")
	if privateRoot == "" {
		root, err := allocatePluginScopePrivateRoot(ownerPluginID, scopeID)
		if err != nil {
			return pluginScopeRecord{}, err
		}
		privateRoot = root
	}
	payload, _ := json.Marshal(map[string]any{
		"owner_plugin_id": ownerPluginID,
		"label":           label,
		"private_root":    filepath.Clean(privateRoot),
		"scope_id":        scopeID,
		"grant_id":        newID("grn"),
		"now":             time.Now().UTC().Format(time.RFC3339),
	})
	raw := F_Cathedral_Core_PluginScopesLogic__create_scope_json(flickBridgeFiber(), flickStoreHandle(s), string(payload))
	var res struct {
		OK    bool               `json:"ok"`
		Scope *pluginScopeRecord `json:"scope"`
		Error string             `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return pluginScopeRecord{}, err
	}
	if !res.OK {
		return pluginScopeRecord{}, errors.New(res.Error)
	}
	if res.Scope == nil {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	return *res.Scope, nil
}

func (s *sqliteStore) getPluginScope(scopeID string) (*pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	raw := F_Cathedral_Core_PluginScopesLogic__get_scope_json(flickBridgeFiber(), flickStoreHandle(s), scopeID)
	var res struct {
		OK    bool               `json:"ok"`
		Scope *pluginScopeRecord `json:"scope"`
		Error string             `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, errors.New(res.Error)
	}
	return res.Scope, nil
}

func (s *sqliteStore) listPluginScopes(ownerPluginID string) ([]pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	raw := F_Cathedral_Core_PluginScopesLogic__list_scopes_json(flickBridgeFiber(), flickStoreHandle(s), ownerPluginID)
	var res struct {
		OK     bool                `json:"ok"`
		Scopes []pluginScopeRecord `json:"scopes"`
		Error  string              `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, errors.New(res.Error)
	}
	return res.Scopes, nil
}

func (s *sqliteStore) upsertPluginScopeGrants(scopeID string, grants []pluginScopeGrantInput, grantedBy string) (pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	grantIDs := make([]string, 0, len(grants))
	for range grants {
		grantIDs = append(grantIDs, newID("grn"))
	}
	payload, err := json.Marshal(map[string]any{
		"scope_id":   scopeID,
		"grants":     grants,
		"grant_ids":  grantIDs,
		"granted_by": grantedBy,
		"now":        time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return pluginScopeRecord{}, err
	}
	raw := F_Cathedral_Core_PluginScopesLogic__upsert_grants_json(flickBridgeFiber(), flickStoreHandle(s), string(payload))
	var res struct {
		OK    bool               `json:"ok"`
		Scope *pluginScopeRecord `json:"scope"`
		Error string             `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return pluginScopeRecord{}, err
	}
	if !res.OK {
		return pluginScopeRecord{}, errors.New(res.Error)
	}
	if res.Scope == nil {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	return *res.Scope, nil
}

func (s *sqliteStore) revokePluginScope(scopeID string) (pluginScopeRecord, error) {
	s.ensurePluginScopeSchema()
	payload, _ := json.Marshal(map[string]any{
		"scope_id": scopeID,
		"now":      time.Now().UTC().Format(time.RFC3339),
	})
	raw := F_Cathedral_Core_PluginScopesLogic__revoke_scope_json(flickBridgeFiber(), flickStoreHandle(s), string(payload))
	var res struct {
		OK    bool               `json:"ok"`
		Scope *pluginScopeRecord `json:"scope"`
		Error string             `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return pluginScopeRecord{}, err
	}
	if !res.OK {
		return pluginScopeRecord{}, errors.New(res.Error)
	}
	if res.Scope == nil {
		return pluginScopeRecord{}, errors.New("SCOPE_NOT_FOUND")
	}
	return *res.Scope, nil
}

func (s *sqliteStore) revokePluginScopeGrant(scopeID, kind, target string) (pluginScopeRecord, error) {
	return s.upsertPluginScopeGrants(scopeID, []pluginScopeGrantInput{{
		Kind:   kind,
		Target: target,
		Revoke: true,
	}}, "plugin_revoke")
}

// --- pending grant elevation requests (Go runtime seam) --------------------

func clampGrantTimeoutMS(ms int) int {
	return int(F_Cathedral_Core_PluginScopesLogic__clamp_grant_timeout_ms(flickBridgeFiber(), int32(ms)))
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

type scopeBridgeResponse struct {
	OK        bool            `json:"ok"`
	Code      int             `json:"code"`
	Message   string          `json:"message"`
	Error     string          `json:"error"`
	Result    json.RawMessage `json:"result"`
	Label     string          `json:"label"`
	ScopeID   string          `json:"scope_id"`
	ScopeLbl  string          `json:"scope_label"`
	Grants    json.RawMessage `json:"grants"`
	Reason    string          `json:"reason"`
	TimeoutMS int             `json:"timeout_ms"`
}

func scopePayload(method string, p *pluginProcess, params json.RawMessage, extra map[string]any) string {
	paramsText := "{}"
	if trimmed := strings.TrimSpace(string(params)); trimmed != "" {
		paramsText = trimmed
	}
	capsJSON, _ := json.Marshal(p.cfg.Capabilities)
	payload := map[string]any{
		"plugin_id": p.cfg.PluginID,
		"caps":      json.RawMessage(capsJSON),
		"method":    method,
		"params":    json.RawMessage(paramsText),
		"now":       time.Now().UTC().Format(time.RFC3339),
	}
	for key, value := range extra {
		payload[key] = value
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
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
		raw := F_Cathedral_Core_PluginScopesLogic__prepare_scope_create(flickBridgeFiber(), flickStoreHandle(p.daemon.store), scopePayload(method, p, params, nil))
		var res scopeBridgeResponse
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return nil, pluginRPCInternal(err)
		}
		if !res.OK {
			return nil, &pluginRPCError{Code: res.Code, Message: res.Message}
		}
		rec, err := p.daemon.store.createPluginScope(p.cfg.PluginID, res.Label, "")
		if err != nil {
			return nil, pluginRPCInternal(err)
		}
		return map[string]any{"scope": rec}, nil

	case "scopes/request_grant":
		raw := F_Cathedral_Core_PluginScopesLogic__prepare_grant_request(flickBridgeFiber(), flickStoreHandle(p.daemon.store), scopePayload(method, p, params, nil))
		var res scopeBridgeResponse
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return nil, pluginRPCInternal(err)
		}
		if !res.OK {
			return nil, &pluginRPCError{Code: res.Code, Message: res.Message}
		}
		var grants []pluginScopeGrantInput
		_ = json.Unmarshal(res.Grants, &grants)
		req := &pendingPluginGrantRequest{
			ID:         newID("greq"),
			PluginID:   p.cfg.PluginID,
			ScopeID:    res.ScopeID,
			ScopeLabel: res.ScopeLbl,
			Grants:     grants,
			Reason:     res.Reason,
			TimeoutMS:  res.TimeoutMS,
			ch:         make(chan pluginGrantRequestResult, 1),
		}
		result := p.daemon.awaitPluginGrantRequest(p, req, time.Duration(res.TimeoutMS)*time.Millisecond)
		updated, _ := p.daemon.store.getPluginScope(req.ScopeID)
		return map[string]any{
			"req_id":    req.ID,
			"answered":  result.Answered,
			"approved":  result.Approved,
			"cancelled": result.Cancelled,
			"reason":    result.Reason,
			"scope":     updated,
		}, nil

	default:
		raw := F_Cathedral_Core_PluginScopesLogic__handle_scope_rpc(flickBridgeFiber(), flickStoreHandle(p.daemon.store), scopePayload(method, p, params, nil))
		var res scopeBridgeResponse
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return nil, pluginRPCInternal(err)
		}
		if !res.OK {
			return nil, &pluginRPCError{Code: res.Code, Message: res.Message}
		}
		if method == "scopes/revoke" {
			var result struct {
				ScopeID string `json:"scope_id"`
			}
			_ = json.Unmarshal(res.Result, &result)
			if result.ScopeID != "" {
				p.daemon.cancelPluginGrantRequestsForScope(result.ScopeID)
			}
		}
		var out any
		if err := json.Unmarshal(res.Result, &out); err != nil {
			return nil, pluginRPCInternal(err)
		}
		return out, nil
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
	if d == nil || d.store == nil {
		return nil, errors.New("plugin store is unavailable")
	}
	payload, _ := json.Marshal(map[string]any{
		"plugin_id": strings.TrimSpace(flickrt.AsString(pluginIDVal)),
		"scope_id":  strings.TrimSpace(flickrt.AsString(scopeIDVal)),
		"body":      strings.TrimSpace(flickrt.AsString(bodyVal)),
		"now":       time.Now().UTC().Format(time.RFC3339),
	})
	raw := F_Cathedral_Core_PluginScopesLogic__mutate_scope_grant_json(flickBridgeFiber(), flickStoreHandle(d.store), string(payload))
	var res struct {
		OK    bool   `json:"ok"`
		Body  string `json:"body"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, errors.New(res.Error)
	}
	return res.Body, nil
}
