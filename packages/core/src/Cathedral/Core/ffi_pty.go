package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"github.com/coder/websocket"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ============================================================================
// PTY terminals: one interactive shell per tab, in-memory only
// ============================================================================

// terminalRingLimit bounds the replay buffer each shell keeps in RAM; output is
// never written to disk.
const terminalRingLimit = 512 * 1024

type terminalEvent struct {
	binary []byte
	exit   bool
	code   int
}

type terminalSub struct {
	ch     chan terminalEvent
	cancel context.CancelFunc
}

type ptyTerminal struct {
	id        string
	projectID string
	root      string
	createdAt time.Time
	cmd       *exec.Cmd
	ptmx      *os.File
	done      chan struct{}

	mu          sync.Mutex
	cols, rows  int
	ring        []byte
	start, size int
	subs        map[*terminalSub]struct{}
	exit        int
	exited      bool
	closed      bool
}

type terminalInfo struct {
	TerminalID string `json:"terminal_id"`
	ProjectID  string `json:"project_id"`
	Root       string `json:"root"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	Buffered   int    `json:"buffered_bytes"`
	CreatedAt  string `json:"created_at"`
}

type terminalSizeFrame struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

type terminalExitFrame struct {
	Type string `json:"type"`
	Code int    `json:"code"`
}

// creack/pty opens a blocking master. Register a nonblocking descriptor with
// Go's poller so closing it or setting a deadline interrupts a pending read.
func pollablePTY(master *os.File) (*os.File, error) {
	defer master.Close()
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), master.Name()), nil
}

func (d *cathedralDaemon) startTerminal(projectID, root string) (*ptyTerminal, error) {
	d.terminalsMu.Lock()
	defer d.terminalsMu.Unlock()
	if d.terminalsClosed {
		return nil, errors.New("daemon is shutting down")
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/sh"
	}
	const cols, rows = 100, 30
	cmd := exec.Command(shell, "-i")
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	ptmx, err := pollablePTY(master)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	t := &ptyTerminal{
		id:        newID("term"),
		projectID: projectID,
		root:      root,
		createdAt: time.Now().UTC(),
		cmd:       cmd,
		ptmx:      ptmx,
		cols:      cols,
		rows:      rows,
		done:      make(chan struct{}),
		subs:      make(map[*terminalSub]struct{}),
	}
	d.terminals[t.id] = t
	go t.run()
	return t, nil
}

func (t *ptyTerminal) run() {
	defer close(t.done)
	wait := make(chan int, 1)
	go func() {
		_ = t.cmd.Wait()
		// Drain final output even if a background job still holds the slave.
		_ = t.ptmx.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		wait <- t.cmd.ProcessState.ExitCode()
	}()
	var buf [4096]byte
	for {
		n, err := t.ptmx.Read(buf[:])
		if n > 0 {
			t.appendOutput(buf[:n])
		}
		if err != nil {
			break
		}
	}
	_ = t.ptmx.Close()
	code := <-wait
	t.mu.Lock()
	defer t.mu.Unlock()
	t.exited, t.exit = true, code
	t.publish(terminalEvent{exit: true, code: code})
}

// appendOutput writes only the new bytes into the bounded circular buffer.
// The read buffer is reused; all live subscribers share one immutable copy.
func (t *ptyTerminal) appendOutput(chunk []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ring == nil {
		t.ring = make([]byte, terminalRingLimit)
	}
	end := (t.start + t.size) % terminalRingLimit
	n := copy(t.ring[end:], chunk)
	copy(t.ring, chunk[n:])
	t.size += len(chunk)
	if over := t.size - terminalRingLimit; over > 0 {
		t.start = (t.start + over) % terminalRingLimit
		t.size = terminalRingLimit
	}
	if len(t.subs) > 0 {
		t.publish(terminalEvent{binary: bytes.Clone(chunk)})
	}
}

// publish requires t.mu. A stalled socket reconnects for a fresh snapshot
// rather than silently losing bytes or an exit event.
func (t *ptyTerminal) publish(event terminalEvent) {
	for sub := range t.subs {
		select {
		case sub.ch <- event:
		default:
			delete(t.subs, sub)
			sub.cancel()
		}
	}
}

func (t *ptyTerminal) subscribe(sub *terminalSub) (terminalSizeFrame, []byte, bool, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.exited {
		t.subs[sub] = struct{}{}
	}
	snapshot := make([]byte, t.size)
	if t.size > 0 {
		n := copy(snapshot, t.ring[t.start:])
		copy(snapshot[n:], t.ring[:t.start])
	}
	return terminalSizeFrame{Type: "ready", Cols: t.cols, Rows: t.rows}, snapshot, t.exited, t.exit
}

func (t *ptyTerminal) resize(cols, rows int) {
	if cols <= 0 || rows <= 0 || cols > 1000 || rows > 500 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed && !t.exited && (t.cols != cols || t.rows != rows) {
		if err := pty.Setsize(t.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err == nil {
			t.cols, t.rows = cols, rows
		}
	}
}

// Jobs of an interactive shell can be in other process groups. Take process
// handles before signaling the shell, while its descendants are still linked.
func (t *ptyTerminal) terminate() {
	t.mu.Lock()
	t.closed = true
	exited := t.exited
	t.mu.Unlock()
	if exited {
		return
	}
	pid := t.cmd.Process.Pid
	jobs := terminalJobs(pid)
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		_ = syscall.Kill(-pid, sig)
		for _, job := range jobs {
			_ = job.Signal(sig)
		}
	}
	_ = t.ptmx.Close()
	if len(jobs) == 0 {
		select {
		case <-t.done:
			return
		case <-time.After(400 * time.Millisecond):
		}
	} else {
		time.Sleep(400 * time.Millisecond)
	}
	_ = t.cmd.Process.Kill()
	for _, job := range jobs {
		_ = job.Kill()
		_ = job.Release()
	}
}

func terminalJobs(root int) []*os.Process {
	queue := []int{root}
	seen := map[int]bool{root: true}
	var jobs []*os.Process
	for i := 0; i < len(queue); i++ {
		parent := queue[i]
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", parent, parent))
		if err != nil {
			continue
		}
		for _, field := range strings.Fields(string(data)) {
			child, err := strconv.Atoi(field)
			if err != nil || child <= 1 || seen[child] {
				continue
			}
			p, err := os.FindProcess(child)
			if err != nil {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
			jobs = append(jobs, p)
		}
	}
	return jobs
}

func (t *ptyTerminal) info() terminalInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	status := "running"
	if t.exited {
		status = "exited"
	}
	return terminalInfo{
		TerminalID: t.id,
		ProjectID:  t.projectID,
		Root:       t.root,
		Status:     status,
		ExitCode:   t.exit,
		Cols:       t.cols,
		Rows:       t.rows,
		Buffered:   t.size,
		CreatedAt:  t.createdAt.Format(time.RFC3339Nano),
	}
}

func (d *cathedralDaemon) listTerminals(projectID string) []terminalInfo {
	d.terminalsMu.Lock()
	defer d.terminalsMu.Unlock()
	out := make([]terminalInfo, 0)
	for _, term := range d.terminals {
		if term.projectID == projectID {
			if info := term.info(); info.Status == "running" {
				out = append(out, info)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

func (d *cathedralDaemon) stopTerminals() {
	d.terminalsMu.Lock()
	d.terminalsClosed = true
	terms := d.terminals
	d.terminals = nil
	d.terminalsMu.Unlock()
	var wg sync.WaitGroup
	for _, term := range terms {
		wg.Go(term.terminate)
	}
	wg.Wait()
}

// The terminal provides a host shell, so unlike the other local API routes it
// accepts only loopback Host values and same-origin browser requests.
func terminalLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = strings.Trim(r.Host, "[]")
	}
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && !ip.IsLoopback() {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return err == nil && u.Scheme == scheme && strings.EqualFold(u.Host, r.Host)
}

const (
	terminalConfigKey      = "terminal_config"
	terminalConfigMaxBytes = 64 << 10
	// JSON envelope + escaping overhead for 64 KiB of pasted text.
	terminalConfigMaxBody = 6*terminalConfigMaxBytes + 1024
)

// handleTerminalConfig stores and returns the pasted terminal profile as an
// opaque string. It deliberately performs no parsing or evaluation: the value
// is preserved byte-for-byte (whitespace, comments and unknown lines included)
// so the UI alone decides what is supported.
func (d *cathedralDaemon) handleTerminalConfig(w http.ResponseWriter, r *http.Request) {
	if !terminalLocalRequest(r) {
		http.Error(w, "forbidden terminal origin", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		config, _, err := d.store.getSetting(terminalConfigKey)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"config": config})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var req struct {
		Config *string `json:"config"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, terminalConfigMaxBody))
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if req.Config == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "config must be a string"})
		return
	}
	if len(*req.Config) > terminalConfigMaxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "config exceeds 64 KiB"})
		return
	}
	if err := d.store.setSetting(terminalConfigKey, *req.Config); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"config": *req.Config})
}

func (d *cathedralDaemon) handleProjectTerminals(w http.ResponseWriter, r *http.Request, projectID string) {
	if !terminalLocalRequest(r) {
		http.Error(w, "forbidden terminal origin", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var root string
	err := d.store.db.QueryRowContext(r.Context(), "SELECT root_path FROM projects WHERE id = ?", projectID).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown project: " + projectID})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"terminals": d.listTerminals(projectID)})
		return
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + root})
		return
	}
	term, err := d.startTerminal(projectID, root)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start shell: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, term.info())
}

func (d *cathedralDaemon) handleTerminalSubroutes(w http.ResponseWriter, r *http.Request) {
	if !terminalLocalRequest(r) {
		http.Error(w, "forbidden terminal origin", http.StatusForbidden)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/terminals/")
	if r.Method != http.MethodHead && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "HEAD, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	d.terminalsMu.Lock()
	term := d.terminals[id]
	if r.Method == http.MethodDelete && term != nil {
		delete(d.terminals, id)
	}
	d.terminalsMu.Unlock()
	if term == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "terminal not found"})
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	term.terminate()
	writeJSON(w, http.StatusOK, map[string]string{"closed": id})
}

// A ready frame and exactly one binary snapshot precede live output.
func (d *cathedralDaemon) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	if !terminalLocalRequest(r) {
		http.Error(w, "forbidden terminal origin", http.StatusForbidden)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/ws/terminals/")
	d.terminalsMu.Lock()
	term := d.terminals[id]
	d.terminalsMu.Unlock()
	if term == nil {
		http.Error(w, "terminal not found", http.StatusNotFound)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	sub := &terminalSub{ch: make(chan terminalEvent, 128), cancel: cancel}
	ready, snapshot, exited, exitCode := term.subscribe(sub)
	defer func() {
		term.mu.Lock()
		delete(term.subs, sub)
		term.mu.Unlock()
	}()

	write := func(kind websocket.MessageType, payload []byte) error {
		writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
		defer writeCancel()
		return conn.Write(writeCtx, kind, payload)
	}
	finish := func(code int) {
		payload, _ := json.Marshal(terminalExitFrame{Type: "exit", Code: code})
		if write(websocket.MessageText, payload) == nil {
			_ = conn.Close(websocket.StatusNormalClosure, "")
		}
	}
	payload, _ := json.Marshal(ready)
	if write(websocket.MessageText, payload) != nil || write(websocket.MessageBinary, snapshot) != nil {
		return
	}
	if exited {
		finish(exitCode)
		return
	}

	go func() {
		defer cancel()
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageBinary {
				if len(data) > 0 {
					_ = term.ptmx.SetWriteDeadline(time.Now().Add(time.Second))
					if _, err := term.ptmx.Write(data); err != nil {
						return
					}
				}
				continue
			}
			var frame terminalSizeFrame
			if json.Unmarshal(data, &frame) == nil && frame.Type == "resize" {
				term.resize(frame.Cols, frame.Rows)
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.ch:
			if ev.exit {
				finish(ev.code)
				return
			}
			if write(websocket.MessageBinary, ev.binary) != nil {
				return
			}
		}
	}
}

// ffiStopTerminals is the FFI entry point for the daemon's PTY teardown.
func ffiStopTerminals(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).stopTerminals()
	return flickrt.Unit
}
