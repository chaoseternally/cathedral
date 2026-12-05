package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"github.com/coder/websocket"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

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

// httpDomainCall is one request handed to the Flick router; the worker owns
// the daemon fiber so the router's effectful primitives see a live fiber.
type httpDomainCall struct {
	request flickrt.Value
	reply   chan flickrt.Value
}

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

func applyFlick(fb *flickrt.Fiber, fn, arg flickrt.Value) flickrt.Value {
	var result flickrt.Value
	switch f := fn.(type) {
	case func(flickrt.Value) flickrt.Value:
		result = f(arg)
	case func(*flickrt.Fiber, flickrt.Value) flickrt.Value:
		result = f(fb, arg)
	default:
		panic("cathedral: HTTP router is not a function")
	}
	// An effectful router returns a task; run it in the daemon fiber.
	if task, ok := result.(flickrt.Eff); ok {
		return task(fb)
	}
	return result
}

// ffiServe is the single transport entry point: every HTTP request goes to
// the Flick router first. A `Some` response is written here; `None` falls
// back to the legacy Go mux until that domain is migrated.
func ffiServe(fb *flickrt.Fiber, daemonVal, portVal, routerVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	port := flickrt.AsString(portVal)

	fallback := http.NewServeMux()
	fallback.HandleFunc("/ws", d.hub.handleWS)
	fallback.HandleFunc("/api/models", d.handleModels)
	fallback.HandleFunc("/api/settings", d.handleSettings)
	fallback.HandleFunc("/api/settings/terminal-config", d.handleTerminalConfig)
	fallback.HandleFunc("/api/providers", d.handleProviders)
	fallback.HandleFunc("/api/providers/", d.handleProviderSubroutes)
	fallback.HandleFunc("/api/roles", d.handleRoles)
	fallback.HandleFunc("/api/roles/", d.handleRoleByID)
	fallback.HandleFunc("/api/sessions", d.handleSessions)
	fallback.HandleFunc("/api/sessions/", d.handleSessionSubroutes)
	fallback.HandleFunc("/api/tools/run", d.handleToolRun)
	fallback.HandleFunc("/api/approvals", d.handleApprovals)
	fallback.HandleFunc("/api/approvals/", d.handleApprovalResolve)
	fallback.HandleFunc("/api/skills", d.handleSkills)
	fallback.HandleFunc("/api/skills/", d.handleSkillByName)
	fallback.HandleFunc("/api/mcp", d.handleMCP)
	fallback.HandleFunc("/api/mcp/", d.handleMCPSubroutes)
	fallback.HandleFunc("/api/crons", d.handleCrons)
	fallback.HandleFunc("/api/crons/", d.handleCronByID)
	fallback.HandleFunc("/api/subagents", d.handleSubagents)
	fallback.HandleFunc("/api/subagents/", d.handleSubagentByID)
	fallback.HandleFunc("/api/config/export", d.handleConfigExport)
	fallback.HandleFunc("/api/config/import", d.handleConfigImport)
	fallback.HandleFunc("/api/projects", d.handleProjects)
	fallback.HandleFunc("/api/projects/open", d.handleProjectOpen)
	fallback.HandleFunc("/api/projects/", d.handleProjectSubroutes)
	fallback.HandleFunc("/api/fs/dirs", d.handleFSDirs)
	fallback.HandleFunc("/api/terminals/", d.handleTerminalSubroutes)
	fallback.HandleFunc("/ws/terminals/", d.handleTerminalWS)
	fallback.HandleFunc("/api/workspace/files", d.handleWorkspaceFiles)
	fallback.HandleFunc("/api/workspace/tree", d.handleWorkspaceTree)
	fallback.HandleFunc("/api/workspace/file", d.handleWorkspaceFile)
	fallback.HandleFunc("/api/workspace/git", d.handleWorkspaceGit)
	fallback.HandleFunc("/api/workspace/diff", d.handleWorkspaceDiff)
	fallback.Handle("/", d.staticHandler())

	// One worker owns the daemon fiber; HTTP goroutines only enqueue.
	jobs := make(chan httpDomainCall, 64)
	go func() {
		for job := range jobs {
			job.reply <- applyFlick(fb, routerVal, job.request)
		}
	}()

	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" || strings.HasPrefix(r.URL.Path, "/ws/") {
			fallback.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		request := flatRecord(
			[]string{"method", "path", "query", "body"},
			[]flickrt.Value{r.Method, r.URL.Path, r.URL.RawQuery, string(body)},
		)
		reply := make(chan flickrt.Value, 1)
		jobs <- httpDomainCall{request: request, reply: reply}
		response := <-reply
		payloadValue, some := optionPayload(response)
		if !some {
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			fallback.ServeHTTP(w, r)
			return
		}
		payload := flickrt.AsRecord(payloadValue)
		status := flickrt.FieldInt(payload.Get("status"))
		contentType := flickrt.FieldString(payload.Get("content_type"))
		if contentType == "" {
			contentType = "application/json; charset=utf-8"
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(int(status))
		_, _ = w.Write([]byte(flickrt.FieldString(payload.Get("body"))))
	})

	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cathedral listen failed: %v\n", err)
		os.Exit(1)
	}

	srv := &http.Server{Handler: withCORS(root)}
	fmt.Printf("CATHEDRAL_LISTEN=http://%s\n", ln.Addr().String())
	_ = os.Stdout.Sync()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	shutdownDone := make(chan struct{})
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		defer close(shutdownDone)
		_ = srv.Shutdown(ctx)
		d.stopTerminals()
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "cathedral server error: %v\n", err)
		d.stopTerminals()
		os.Exit(1)
	}
	<-shutdownDone
	return flickrt.Unit
}

// ffiJSONIntField reads one optional integer from a JSON object body.
func ffiJSONIntField(_ *flickrt.Fiber, bodyVal, keyVal flickrt.Value) flickrt.Value {
	var body map[string]any
	if err := json.Unmarshal([]byte(flickrt.AsString(bodyVal)), &body); err != nil {
		return flickrt.None
	}
	raw, ok := body[flickrt.AsString(keyVal)]
	if !ok {
		return flickrt.None
	}
	number, ok := raw.(float64)
	if !ok {
		return flickrt.None
	}
	return flickrt.Some(int32(number))
}

func jsonField(bodyVal, keyVal flickrt.Value) (any, bool) {
	var body map[string]any
	if err := json.Unmarshal([]byte(flickrt.AsString(bodyVal)), &body); err != nil {
		return nil, false
	}
	value, ok := body[flickrt.AsString(keyVal)]
	return value, ok
}

// ffiJSONFloatField reads one optional float from a JSON object body.
func ffiJSONFloatField(_ *flickrt.Fiber, bodyVal, keyVal flickrt.Value) flickrt.Value {
	value, ok := jsonField(bodyVal, keyVal)
	number, isNumber := value.(float64)
	if !ok || !isNumber {
		return flickrt.None
	}
	return flickrt.Some(number)
}

// ffiJSONBoolField reads one optional boolean from a JSON object body.
func ffiJSONBoolField(_ *flickrt.Fiber, bodyVal, keyVal flickrt.Value) flickrt.Value {
	value, ok := jsonField(bodyVal, keyVal)
	flag, isBool := value.(bool)
	if !ok || !isBool {
		return flickrt.None
	}
	return flickrt.Some(flag)
}

// ffiJSONStringField reads one optional string from a JSON object body.
func ffiJSONStringField(_ *flickrt.Fiber, bodyVal, keyVal flickrt.Value) flickrt.Value {
	value, ok := jsonField(bodyVal, keyVal)
	text, isString := value.(string)
	if !ok || !isString {
		return flickrt.None
	}
	return flickrt.Some(text)
}
