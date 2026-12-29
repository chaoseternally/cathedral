package main

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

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
	if head := d.pendingSteers[sessionID]; head != nil {
		if mode == steerNeverCancel {
			req.next = head
			d.pendingSteers[sessionID] = req
		} else {
			for head.next != nil {
				head = head.next
			}
			head.next = req
		}
	} else {
		d.pendingSteers[sessionID] = req
	}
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
		if req.next != nil {
			d.pendingSteers[sessionID] = req.next
			req.next = nil
		} else {
			delete(d.pendingSteers, sessionID)
		}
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

// The owner comes from the authenticated plugin process. A plugin cannot
// address a chat session or another project's queue by guessing its ID.
type steerKey struct {
	project, plugin, session, source string
}
type steerStore struct {
	mu     sync.Mutex
	queues map[steerKey][]sessionQueueRecord
	legacy map[string]string
}

func chatQueue(id string) steerKey { return steerKey{session: id, source: "user"} }

// Take by ID and drain share one critical section, including the lookup.
func (s *steerStore) apply(key steerKey, op, id string, item sessionQueueRecord) (sessionQueueRecord, []sessionQueueRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queues[key]
	var result sessionQueueRecord
	ok := true
	switch op {
	case "enqueue", "restore", "forceSend":
		item.SessionID = key.session
		if op != "restore" {
			item.ID = newID("queue")
			item.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			item.Position = 1
			if len(q) > 0 {
				item.Position = q[len(q)-1].Position + 1
			}
		}
		if item.AttachmentIDs == nil {
			item.AttachmentIDs = []string{}
		}
		if item.Skills == nil {
			item.Skills = []string{}
		}
		if item.References == nil {
			item.References = make([]struct {
				Kind   string `json:"kind"`
				Target string `json:"target"`
			}, 0)
		}
		result = item
		if op == "restore" {
			i := 0
			for _, existing := range q {
				if existing.ID == item.ID {
					return result, nil, false
				}
			}
			for i < len(q) && q[i].Position < item.Position {
				i++
			}
			q = append(q, sessionQueueRecord{})
			copy(q[i+1:], q[i:])
			q[i] = item
		} else if op == "enqueue" {
			q = append(q, item)
		}
	case "list":
	case "clear":
		q = nil
	case "take", "remove", "force", "get", "update":
		ok = false
		for i, v := range q {
			if op != "take" && v.ID != id {
				continue
			}
			result = v
			ok = true
			if op == "update" {
				item.SessionID = v.SessionID
				item.ID = v.ID
				item.Position = v.Position
				item.CreatedAt = v.CreatedAt
				q[i] = item
				result = item
			} else if op != "get" {
				copy(q[i:], q[i+1:])
				q[len(q)-1] = sessionQueueRecord{}
				q = q[:len(q)-1]
			}
			break
		}
	default:
		return result, nil, false
	}
	if len(q) == 0 {
		delete(s.queues, key)
	} else {
		if s.queues == nil {
			s.queues = make(map[steerKey][]sessionQueueRecord)
		}
		s.queues[key] = q
	}
	if op == "list" {
		return result, append([]sessionQueueRecord{}, q...), true
	}
	return result, nil, ok
}

func (d *cathedralDaemon) enqueueSessionQueueItem(item sessionQueueRecord) (sessionQueueRecord, error) {
	v, _, _ := d.steerQueues.apply(chatQueue(item.SessionID), "enqueue", "", item)
	return v, nil
}
func (d *cathedralDaemon) listSessionQueueItems(id string) ([]sessionQueueRecord, error) {
	_, q, _ := d.steerQueues.apply(chatQueue(id), "list", "", sessionQueueRecord{})
	return q, nil
}
func (d *cathedralDaemon) takeFirstSessionQueueItem(id string) (sessionQueueRecord, bool, error) {
	v, _, ok := d.steerQueues.apply(chatQueue(id), "take", "", sessionQueueRecord{})
	return v, ok, nil
}
func (d *cathedralDaemon) deleteSessionQueueItem(session, id string) (bool, error) {
	_, _, ok := d.steerQueues.apply(chatQueue(session), "remove", id, sessionQueueRecord{})
	return ok, nil
}
func (d *cathedralDaemon) clearSessionQueue(id string) error {
	d.steerQueues.apply(chatQueue(id), "clear", "", sessionQueueRecord{})
	return nil
}

func ffiSteerStore(_ *flickrt.Fiber, daemon, session, operation, payload flickrt.Value) flickrt.Value {
	d := takeDaemon(daemon)
	op := flickrt.AsString(operation)
	sid := flickrt.AsString(session)
	raw := flickrt.AsString(payload)
	var item sessionQueueRecord
	switch op {
	case "enqueue", "restore", "update", "forceSend":
		if json.Unmarshal([]byte(raw), &item) != nil {
			return "null"
		}
	case "ack", "get", "remove", "force":
		item.ID = raw
	}
	uid := item.ID
	if op == "ack" {
		return d.ackLegacy(sid, uid)
	}
	v, q, ok := d.steerQueues.apply(chatQueue(sid), op, uid, item)
	if ok && op == "remove" {
		d.ackLegacy(sid, uid)
	}
	if ok && op == "update" {
		d.editLegacy(v)
	}
	if ok && op == "clear" {
		d.clearLegacy(sid)
	}
	if !ok {
		return "null"
	}
	if op == "list" {
		b, _ := json.Marshal(q)
		return string(b)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Compatibility for messages queued before the switch to RAM. No new
// messages are written here. Keep each original until accepted or removed.
func (d *cathedralDaemon) loadLegacyQueue() error {
	rows, err := d.store.db.Query("SELECT " + sessionQueueColumns + " FROM session_queue ORDER BY session_id,position,created_at,rowid")
	if err != nil {
		return err
	}
	defer rows.Close()
	var old []sessionQueueRecord
	for rows.Next() {
		v, e := scanSessionQueueRow(rows.Scan)
		if e != nil {
			return e
		}
		old = append(old, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s := &d.steerQueues
	s.legacy = map[string]string{}
	for _, v := range old {
		s.legacy[v.ID] = v.SessionID
		s.apply(chatQueue(v.SessionID), "restore", "", v)
	}
	return nil
}
func (d *cathedralDaemon) ackLegacy(sid, id string) string {
	s := &d.steerQueues
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner, ok := s.legacy[id]; ok && owner == sid {
		if _, err := d.store.db.Exec("DELETE FROM session_queue WHERE session_id=? AND id=?", sid, id); err != nil {
			return "null"
		}
		delete(s.legacy, id)
	}
	return "true"
}
func (d *cathedralDaemon) editLegacy(v sessionQueueRecord) {
	s := &d.steerQueues
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.legacy[v.ID] == v.SessionID {
		_, _ = d.store.db.Exec("UPDATE session_queue SET content=?,attachment_ids_json=?,skills_json=?,references_json=? WHERE session_id=? AND id=?", v.Content, encodeQueueStringList(v.AttachmentIDs), encodeQueueStringList(v.Skills), encodeQueueReferences(v.References), v.SessionID, v.ID)
	}
}
func (d *cathedralDaemon) clearLegacy(sid string) {
	s := &d.steerQueues
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, owner := range s.legacy {
		if owner == sid {
			if _, err := d.store.db.Exec("DELETE FROM session_queue WHERE session_id=? AND id=?", sid, id); err == nil {
				delete(s.legacy, id)
			}
		}
	}
}

// Deliver directly at the provider boundary. Corrections never enter chat
// history, the user's queue, or the plugin's saved messages.
func (s *steerStore) correct(key steerKey, guard nativeLoop, prompt string) string {
	if guard.period == 0 && !guard.final {
		return prompt
	}
	key.source = "system"
	msg, _, _ := s.apply(key, "forceSend", "", sessionQueueRecord{Content: guard.steer("")})
	return prompt + msg.Content
}
