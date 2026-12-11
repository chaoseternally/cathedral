package main

import (
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"sync"
	"sync/atomic"
)

// ============================================================================
// WebSocket Hub (runtime WebSockets)
// ============================================================================

const wsClientSendBuffer = 512

type wsClient struct {
	sock flickrt.Value
	ch   chan string
	done chan struct{}
	once sync.Once
}

func (c *wsClient) close() {
	c.once.Do(func() {
		close(c.done)
	})
}

// wsHub fans server events out to every connected UI. Each client owns a
// buffered send channel drained by a dedicated writer goroutine so a slow or
// stalled browser tab never blocks broadcast callers or ACP stdout readers.
type wsHub struct {
	mu      sync.Mutex
	clients map[flickrt.Value]*wsClient
	seq     atomic.Uint64
}

func newWSHub() *wsHub {
	return &wsHub{clients: map[flickrt.Value]*wsClient{}}
}

func (h *wsHub) add(sock flickrt.Value) {
	c := &wsClient{
		sock: sock,
		ch:   make(chan string, wsClientSendBuffer),
		done: make(chan struct{}),
	}
	h.mu.Lock()
	if prev, ok := h.clients[sock]; ok {
		prev.close()
	}
	h.clients[sock] = c
	h.mu.Unlock()

	go h.writeLoop(c)
}

func (h *wsHub) remove(sock flickrt.Value) {
	h.mu.Lock()
	c, ok := h.clients[sock]
	if ok {
		delete(h.clients, sock)
	}
	h.mu.Unlock()
	if ok {
		c.close()
	}
}

func (h *wsHub) writeLoop(c *wsClient) {
	for {
		select {
		case <-c.done:
			return
		case text := <-c.ch:
			if !h.sendText(c.sock, text) {
				h.remove(c.sock)
				return
			}
		}
	}
}

func (h *wsHub) broadcast(event any) {
	payload := event
	if m, ok := event.(map[string]any); ok {
		copied := make(map[string]any, len(m)+1)
		for k, v := range m {
			copied[k] = v
		}
		if _, hasSeq := copied["seq"]; !hasSeq {
			copied["seq"] = h.seq.Add(1)
		}
		payload = copied
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	text := string(b)

	var dropped []*wsClient
	h.mu.Lock()
	for sock, c := range h.clients {
		select {
		case c.ch <- text:
		default:
			// Client send queue is full (stalled/dead socket): evict instead of
			// blocking the hub or the ACP stdout reader.
			delete(h.clients, sock)
			dropped = append(dropped, c)
		}
	}
	h.mu.Unlock()
	for _, c := range dropped {
		c.close()
	}
}

// sendText sends one text frame; a socket that closed is dropped by the caller.
func (h *wsHub) sendText(sock flickrt.Value, text string) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	flickrt.WebSocketSendText(nil, sock, text)
	return true
}

// broadcastPluginEvent wraps plugin process output in the only frame a plugin
// may emit. The prefix is built here, so stdout cannot impersonate a built-in
// event such as `token_delta`.
func (h *wsHub) broadcastPluginEvent(pluginID, projectID, event string, data json.RawMessage) error {
	if event == "" {
		return errors.New("plugin event name is required")
	}
	if len(event) > 128 {
		return errors.New("plugin event name is too long")
	}
	for _, r := range event {
		if r < 0x20 || r == 0x7f {
			return errors.New("plugin event name contains control characters")
		}
	}
	if len(data) > 0 && !json.Valid(data) {
		return errors.New("plugin event data is not valid JSON")
	}
	var payload any
	if len(data) > 0 {
		payload = data
	}
	h.broadcast(map[string]any{
		"type":       "plugin:" + pluginID + ":" + event,
		"plugin_id":  pluginID,
		"project_id": projectID,
		"data":       payload,
	})
	return nil
}

// ============================================================================
// Flick record / option adapters (shared by the FFI layer)
// ============================================================================

// mapRecord adapts a flat map to a Flick record argument.
type mapRecord struct {
	keys []string
	vals map[string]flickrt.Value
}

func (r mapRecord) Get(k string) flickrt.Value { return r.vals[k] }
func (r mapRecord) Lookup(k string) (flickrt.Value, bool) {
	v, ok := r.vals[k]
	return v, ok
}
func (r mapRecord) Keys() []string         { return r.keys }
func (r mapRecord) Len() int               { return len(r.keys) }
func (r mapRecord) At(i int) flickrt.Value { return r.vals[r.keys[i]] }

func flatRecord(keys []string, vals []flickrt.Value) flickrt.Value {
	m := make(map[string]flickrt.Value, len(keys))
	for i, k := range keys {
		m[k] = vals[i]
	}
	return mapRecord{keys: keys, vals: m}
}

// optionPayload accepts both Option representations the backend emits: the
// typed OptRef of a specialized return and the erased *Data.
func optionPayload(v flickrt.Value) (flickrt.Value, bool) {
	switch option := v.(type) {
	case flickrt.OptRef:
		if option.IsNone() {
			return nil, false
		}
		return option.Unwrap(), true
	case nil:
		return nil, false
	}
	if flickrt.IsNone(v) {
		return nil, false
	}
	return flickrt.UnwrapSome(v), true
}

// ============================================================================
// WebSocket registration FFI
// ============================================================================

// ffiRegisterWSocket adds a connected UI socket to the hub.
func ffiRegisterWSocket(_ *flickrt.Fiber, daemonVal, socketVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).hub.add(socketVal)
	return flickrt.Unit
}

// ffiUnregisterWSocket removes a socket the `/ws` handler served.
func ffiUnregisterWSocket(_ *flickrt.Fiber, daemonVal, socketVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.hub.remove(socketVal)
	d.watcher.removeSocket(socketVal)
	return flickrt.Unit
}
