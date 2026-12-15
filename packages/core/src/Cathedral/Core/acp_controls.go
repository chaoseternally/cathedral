package main

import (
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"github.com/google/uuid"
	"strings"
	"time"
)

type acpModeInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type acpPlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

type acpElicitationReply struct {
	Action  string         `json:"action"` // accept | decline | cancel
	Content map[string]any `json:"content,omitempty"`
}

type pendingElicitation struct {
	ID              string         `json:"id"`
	SessionID       string         `json:"session_id"`
	Message         string         `json:"message"`
	Mode            string         `json:"mode,omitempty"` // form | url
	URL             string         `json:"url,omitempty"`
	RequestedSchema map[string]any `json:"requested_schema,omitempty"`
	CreatedAt       string         `json:"created_at"`
	replyCh         chan acpElicitationReply
}

type acpControlsSnapshot struct {
	Modes         []acpModeInfo         `json:"modes"`
	CurrentModeID string                `json:"current_mode_id"`
	ConfigOptions []acpConfigOption     `json:"config_options"`
	Commands      []acpAvailableCommand `json:"commands"`
	Plan          []acpPlanEntry        `json:"plan"`
	Elicitations  []pendingElicitation  `json:"elicitations"`
}

func parseACPPlanEntries(raw any) []acpPlanEntry {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]acpPlanEntry, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		content, _ := m["content"].(string)
		content = strings.TrimSpace(content)
		if content == "" {
			continue
		}
		status, _ := m["status"].(string)
		status = strings.TrimSpace(status)
		if status == "" {
			status = "pending"
		}
		priority, _ := m["priority"].(string)
		out = append(out, acpPlanEntry{
			Content:  content,
			Priority: strings.TrimSpace(priority),
			Status:   status,
		})
	}
	return out
}

func (d *cathedralDaemon) listPendingElicitations(sessionID string) []pendingElicitation {
	d.elicitationMu.Lock()
	defer d.elicitationMu.Unlock()
	out := []pendingElicitation{}
	for _, req := range d.elicitations {
		if req == nil {
			continue
		}
		if sessionID != "" && req.SessionID != sessionID {
			continue
		}
		out = append(out, pendingElicitation{
			ID:              req.ID,
			SessionID:       req.SessionID,
			Message:         req.Message,
			Mode:            req.Mode,
			URL:             req.URL,
			RequestedSchema: req.RequestedSchema,
			CreatedAt:       req.CreatedAt,
		})
	}
	return out
}

func (d *cathedralDaemon) requestACPElicitation(ctx context.Context, sessionID string, params map[string]any) (acpElicitationReply, error) {
	if sessionID == "" {
		return acpElicitationReply{Action: "cancel"}, errors.New("missing session id")
	}
	message, _ := params["message"].(string)
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Запрос от агента"
	}
	mode, _ := params["mode"].(string)
	mode = strings.TrimSpace(mode)
	urlVal, _ := params["url"].(string)
	urlVal = strings.TrimSpace(urlVal)
	var schema map[string]any
	if s, ok := params["requestedSchema"].(map[string]any); ok {
		schema = s
	} else if s, ok := params["requested_schema"].(map[string]any); ok {
		schema = s
	}
	if mode == "" {
		if urlVal != "" {
			mode = "url"
		} else {
			mode = "form"
		}
	}

	req := &pendingElicitation{
		ID:              "eli_" + uuid.NewString(),
		SessionID:       sessionID,
		Message:         message,
		Mode:            mode,
		URL:             urlVal,
		RequestedSchema: schema,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
		replyCh:         make(chan acpElicitationReply, 1),
	}

	d.elicitationMu.Lock()
	if d.elicitations == nil {
		d.elicitations = map[string]*pendingElicitation{}
	}
	d.elicitations[req.ID] = req
	d.elicitationMu.Unlock()

	defer func() {
		d.elicitationMu.Lock()
		delete(d.elicitations, req.ID)
		d.elicitationMu.Unlock()
	}()

	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type":        "acp_elicitation_created",
			"session_id":  sessionID,
			"elicitation": req,
		})
	}

	select {
	case reply := <-req.replyCh:
		if d.hub != nil {
			d.hub.broadcast(map[string]any{
				"type":       "acp_elicitation_resolved",
				"session_id": sessionID,
				"id":         req.ID,
				"action":     reply.Action,
			})
		}
		return reply, nil
	case <-ctx.Done():
		if d.hub != nil {
			d.hub.broadcast(map[string]any{
				"type":       "acp_elicitation_resolved",
				"session_id": sessionID,
				"id":         req.ID,
				"action":     "cancel",
			})
		}
		return acpElicitationReply{Action: "cancel"}, ctx.Err()
	}
}

func (d *cathedralDaemon) resolveACPElicitation(id string, reply acpElicitationReply) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("elicitation id is required")
	}
	action := strings.ToLower(strings.TrimSpace(reply.Action))
	switch action {
	case "accept", "decline", "cancel":
	default:
		return errors.New("invalid elicitation action: must be accept, decline, or cancel")
	}
	reply.Action = action

	d.elicitationMu.Lock()
	req := d.elicitations[id]
	d.elicitationMu.Unlock()
	if req == nil {
		return errors.New("elicitation not found or already resolved")
	}
	select {
	case req.replyCh <- reply:
		return nil
	default:
		return errors.New("elicitation already resolved")
	}
}

func (d *cathedralDaemon) snapshotACPControls(sessionID string) acpControlsSnapshot {
	snap := acpControlsSnapshot{
		Modes:         []acpModeInfo{},
		ConfigOptions: []acpConfigOption{},
		Commands:      []acpAvailableCommand{},
		Plan:          []acpPlanEntry{},
		Elicitations:  d.listPendingElicitations(sessionID),
	}
	if sessionID == "" {
		return snap
	}
	d.acpMu.Lock()
	s := d.acpSessions[sessionID]
	d.acpMu.Unlock()
	if s == nil {
		return snap
	}
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	snap.CurrentModeID = s.currentModeID
	if len(s.modes) > 0 {
		snap.Modes = append(snap.Modes, s.modes...)
	}
	if len(s.configOptions) > 0 {
		snap.ConfigOptions = append(snap.ConfigOptions, s.configOptions...)
	}
	if len(s.availableCommands) > 0 {
		snap.Commands = append(snap.Commands, s.availableCommands...)
	}
	if len(s.lastPlan) > 0 {
		snap.Plan = append(snap.Plan, s.lastPlan...)
	}
	return snap
}

func (d *cathedralDaemon) broadcastACPControls(s *agyACPSession, sessionID string) {
	if d == nil || d.hub == nil || s == nil || sessionID == "" {
		return
	}
	s.metaMu.Lock()
	modes := append([]acpModeInfo(nil), s.modes...)
	currentMode := s.currentModeID
	configs := append([]acpConfigOption(nil), s.configOptions...)
	commands := append([]acpAvailableCommand(nil), s.availableCommands...)
	s.metaMu.Unlock()
	if modes == nil {
		modes = []acpModeInfo{}
	}
	if configs == nil {
		configs = []acpConfigOption{}
	}
	if commands == nil {
		commands = []acpAvailableCommand{}
	}
	d.hub.broadcast(map[string]any{
		"type":            "acp_controls_updated",
		"session_id":      sessionID,
		"modes":           modes,
		"current_mode_id": currentMode,
		"config_options":  configs,
		"commands":        commands,
	})
}

func (d *cathedralDaemon) setACPMode(ctx context.Context, sessionID, modeID string) error {
	modeID = strings.TrimSpace(modeID)
	if sessionID == "" || modeID == "" {
		return errors.New("session_id and mode_id are required")
	}
	d.acpMu.Lock()
	s := d.acpSessions[sessionID]
	d.acpMu.Unlock()
	if s == nil || !s.isAlive() {
		return errors.New("no active ACP session for this chat yet")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isAlive() {
		return errors.New("ACP session is closed")
	}
	reqID := s.allocID()
	if err := s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  "session/set_mode",
		"params": map[string]any{
			"sessionId": s.acpSessionID,
			"modeId":    modeID,
		},
	}); err != nil {
		return err
	}
	if _, err := s.waitForResponse(ctx, reqID, nil, nil); err != nil {
		return err
	}
	s.metaMu.Lock()
	s.currentModeID = modeID
	s.metaMu.Unlock()
	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type":       "acp_mode_updated",
			"session_id": sessionID,
			"mode_id":    modeID,
		})
	}
	d.broadcastACPControls(s, sessionID)
	return nil
}

func (d *cathedralDaemon) setACPConfigOption(ctx context.Context, sessionID, configID string, value any) error {
	configID = strings.TrimSpace(configID)
	if sessionID == "" || configID == "" {
		return errors.New("session_id and config_id are required")
	}
	d.acpMu.Lock()
	s := d.acpSessions[sessionID]
	d.acpMu.Unlock()
	if s == nil || !s.isAlive() {
		return errors.New("no active ACP session for this chat yet")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isAlive() {
		return errors.New("ACP session is closed")
	}
	reqID := s.allocID()
	if err := s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  "session/set_config_option",
		"params": map[string]any{
			"sessionId": s.acpSessionID,
			"configId":  configID,
			"value":     value,
		},
	}); err != nil {
		return err
	}
	res, err := s.waitForResponse(ctx, reqID, nil, nil)
	if err != nil {
		return err
	}
	if b, mErr := json.Marshal(res); mErr == nil {
		var setup acpSessionSetup
		if json.Unmarshal(b, &setup) == nil && len(setup.ConfigOptions) > 0 {
			s.applySetup(setup)
		}
	}
	d.broadcastACPControls(s, sessionID)
	return nil
}

// FFI entrypoints for ACP controls and interactive elicitations.

func ffiACPSessionControls(ctx context.Context, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	if ffiCallContext(ctx).Err() != nil {
		return "{}"
	}
	d := takeDaemon(daemonVal)
	snap := d.snapshotACPControls(flickrt.AsString(sessionVal))
	b, err := json.Marshal(snap)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func ffiACPSetMode(ctx context.Context, daemonVal, sessionVal, bodyVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	var body struct {
		ModeID string `json:"mode_id"`
	}
	if err := json.Unmarshal([]byte(flickrt.AsString(bodyVal)), &body); err != nil {
		return flickrt.Err("invalid json body")
	}
	ctx, cancel := context.WithTimeout(ffiCallContext(ctx), 10*time.Second)
	defer cancel()
	if err := d.setACPMode(ctx, sessionID, body.ModeID); err != nil {
		return flickrt.Err(err.Error())
	}
	b, _ := json.Marshal(d.snapshotACPControls(sessionID))
	return flickrt.Ok(string(b))
}

func ffiACPSetConfig(ctx context.Context, daemonVal, sessionVal, bodyVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	var body struct {
		ConfigID string `json:"config_id"`
		Value    any    `json:"value"`
	}
	if err := json.Unmarshal([]byte(flickrt.AsString(bodyVal)), &body); err != nil {
		return flickrt.Err("invalid json body")
	}
	ctx, cancel := context.WithTimeout(ffiCallContext(ctx), 10*time.Second)
	defer cancel()
	if err := d.setACPConfigOption(ctx, sessionID, body.ConfigID, body.Value); err != nil {
		return flickrt.Err(err.Error())
	}
	b, _ := json.Marshal(d.snapshotACPControls(sessionID))
	return flickrt.Ok(string(b))
}

func ffiACPResolveElicitation(ctx context.Context, daemonVal, idVal, bodyVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	if err := ffiCallContext(ctx).Err(); err != nil {
		return flickrt.Err(err.Error())
	}
	id := flickrt.AsString(idVal)
	var reply acpElicitationReply
	if err := json.Unmarshal([]byte(flickrt.AsString(bodyVal)), &reply); err != nil {
		return flickrt.Err("invalid json body")
	}
	if err := d.resolveACPElicitation(id, reply); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(`{"ok":true}`)
}
