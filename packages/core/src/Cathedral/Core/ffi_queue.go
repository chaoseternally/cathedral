package main

import (
	"encoding/json"
	"strings"

	"flick.app/flickrt"
)

// queueSteerLocked records req as the session's pending steer and applies
// the cancellation mode to the active turn, if any. Returns false when no
// turn is active (the caller launches the steer as a fresh turn instead).
// turnsMu must be held by the caller.
func (d *cathedralDaemon) queueSteerLocked(sessionID string, req *steerRequest, mode int) (*activeTurn, bool) {
	turn := d.activeTurns[sessionID]
	if turn == nil {
		return nil, false
	}
	if d.pendingSteers == nil {
		d.pendingSteers = map[string]*steerRequest{}
	}
	d.pendingSteers[sessionID] = req
	turn.steered = true
	return turn, true
}

func (d *cathedralDaemon) queueSteer(sessionID string, req *steerRequest, mode int) (*activeTurn, bool) {
	d.turnsMu.Lock()
	turn, active := d.queueSteerLocked(sessionID, req, mode)
	toolsRunning := int32(0)
	if turn != nil {
		toolsRunning = turn.toolsRunning.Load()
	}
	d.turnsMu.Unlock()
	if !active || turn == nil {
		return nil, false
	}
	cancelNow := mode == steerCancelAlways || (mode == steerCancelIfIdle && toolsRunning == 0)
	if cancelNow {
		turn.cancel()
		if d.hub != nil {
			d.hub.broadcast(map[string]any{
				"type":       "turn_cancelled",
				"session_id": sessionID,
				"message_id": turn.id,
			})
		}
	}
	return turn, true
}

// takeSteer pops the session's pending steer payload, if any.
func (d *cathedralDaemon) takeSteer(sessionID string) (*steerRequest, bool) {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	req, ok := d.pendingSteers[sessionID]
	if ok {
		delete(d.pendingSteers, sessionID)
	}
	return req, ok
}

// steerPending reports whether a steer payload waits for the active turn.
func (d *cathedralDaemon) steerPending(sessionID string) bool {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	return d.pendingSteers[sessionID] != nil
}

// activeTurnForSession returns the live turn of a session, if any.
func (d *cathedralDaemon) activeTurnForSession(sessionID string) *activeTurn {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	return d.activeTurns[sessionID]
}

func parseSteerRequestJSON(raw string) (*steerRequest, error) {
	var req steerRequest
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &req); err != nil {
		return nil, err
	}
	if req.AttachmentIDs == nil {
		req.AttachmentIDs = []string{}
	}
	if req.Skills == nil {
		req.Skills = []string{}
	}
	if req.References == nil {
		req.References = []struct {
			Kind   string `json:"kind"`
			Target string `json:"target"`
		}{}
	}
	return &req, nil
}

// ffiQueueSteer stores one steer payload for the session's active turn and
// applies the cancellation mode (see steerRequest modes). Returns whether a
// turn was active; with none active the Flick caller launches the payload
// as a fresh turn right away.
func ffiQueueSteer(_ *flickrt.Fiber, daemonVal, sessionVal, payloadVal, modeVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	req, err := parseSteerRequestJSON(flickrt.AsString(payloadVal))
	if err != nil {
		return false
	}
	_, active := d.queueSteer(flickrt.AsString(sessionVal), req, int(flickrt.AsInt(modeVal)))
	return active
}

// ffiTakeSteer pops the pending steer payload and returns it as JSON (the
// exact shape it was stored with), or None.
func ffiTakeSteer(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	req, ok := d.takeSteer(flickrt.AsString(sessionVal))
	if !ok {
		return flickrt.None
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return flickrt.None
	}
	return flickrt.Some(string(raw))
}

func ffiTurnSteerPending(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).steerPending(flickrt.AsString(sessionVal))
}

func ffiTurnActive(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).activeTurnForSession(flickrt.AsString(sessionVal)) != nil
}

// ffiActiveTurnID returns the assistant message id of the session's active
// turn, or None when no turn is running.
func ffiActiveTurnID(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	turn := takeDaemon(daemonVal).activeTurnForSession(flickrt.AsString(sessionVal))
	if turn == nil {
		return flickrt.None
	}
	return flickrt.Some(turn.id)
}

// ffiBroadcastQueueUpdated fans a queue change out to every WS client. The
// items JSON array is built by Flick (Storage.SessionQueue) so the wire
// shape matches the HTTP queue response exactly.
func ffiBroadcastQueueUpdated(_ *flickrt.Fiber, daemonVal, sessionVal, itemsVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	var items []any
	if err := json.Unmarshal([]byte(flickrt.AsString(itemsVal)), &items); err != nil || items == nil {
		items = []any{}
	}
	d.hub.broadcast(map[string]any{
		"type":       "queue_updated",
		"session_id": flickrt.AsString(sessionVal),
		"items":      items,
	})
	return flickrt.Unit
}
