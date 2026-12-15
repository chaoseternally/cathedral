package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"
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
	title       string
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
	if !d.terminalPluginEnabled() {
		return nil, errors.New("cathedral-terminal is disabled")
	}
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

// renameTerminal sets one shell's display title and returns its metadata.
func (d *cathedralDaemon) renameTerminal(id, title string) (terminalInfo, error) {
	d.terminalsMu.Lock()
	term := d.terminals[id]
	d.terminalsMu.Unlock()
	if term == nil {
		return terminalInfo{}, errors.New("terminal not found")
	}
	term.mu.Lock()
	term.title = title
	term.mu.Unlock()
	return term.info(), nil
}

// closeAllTerminals terminates every running shell and forgets them, without
// shutting the daemon down: re-enabling `cathedral-terminal` may start new
// ones. Used when the plugin is toggled off.
func (d *cathedralDaemon) closeAllTerminals() {
	d.terminalsMu.Lock()
	terms := d.terminals
	d.terminals = map[string]*ptyTerminal{}
	d.terminalsMu.Unlock()
	var wg sync.WaitGroup
	for _, term := range terms {
		wg.Go(term.terminate)
	}
	wg.Wait()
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

// terminalValue encodes one terminal's public metadata for Flick.
func terminalValue(t terminalInfo) flickrt.Value {
	return flatRecord(
		[]string{"terminal_id", "project_id", "root", "status", "exit_code", "cols", "rows", "buffered_bytes", "created_at"},
		[]flickrt.Value{t.TerminalID, t.ProjectID, t.Root, t.Status, int32(t.ExitCode), int32(t.Cols), int32(t.Rows), int32(t.Buffered), t.CreatedAt},
	)
}

// byteListValue encodes raw bytes as the Flick `List Int` WebSocketSendBytes reads.
func byteListValue(b []byte) []flickrt.Value {
	out := make([]flickrt.Value, len(b))
	for i, x := range b {
		out[i] = int32(x)
	}
	return out
}

// wsSendText sends one text frame; a closed socket fails instead of panicking.
func wsSendText(socket flickrt.Value, text string) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	flickrt.WebSocketSendText(nil, socket, text)
	return true
}

// wsSendBytes sends one binary frame; a closed socket fails instead of panicking.
func wsSendBytes(socket flickrt.Value, data []byte) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	flickrt.WebSocketSendBytes(nil, socket, byteListValue(data))
	return true
}

// ffiStartTerminal starts an interactive shell in a project and returns its info.
func ffiStartTerminal(_ *flickrt.Fiber, daemonVal, projectIDVal, rootVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	term, err := d.startTerminal(flickrt.AsString(projectIDVal), flickrt.AsString(rootVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(terminalValue(term.info()))
}

// ffiListTerminals returns the running terminals of one project.
func ffiListTerminals(_ *flickrt.Fiber, daemonVal, projectIDVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	terms := d.listTerminals(flickrt.AsString(projectIDVal))
	out := make([]flickrt.Value, 0, len(terms))
	for _, term := range terms {
		out = append(out, terminalValue(term))
	}
	return out
}

// ffiTerminalExists reports whether a terminal id is still live.
func ffiTerminalExists(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.terminalsMu.Lock()
	_, ok := d.terminals[flickrt.AsString(idVal)]
	d.terminalsMu.Unlock()
	return ok
}

// ffiCloseTerminal stops and forgets one terminal.
func ffiCloseTerminal(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	id := flickrt.AsString(idVal)
	d.terminalsMu.Lock()
	term := d.terminals[id]
	if term != nil {
		delete(d.terminals, id)
	}
	d.terminalsMu.Unlock()
	if term == nil {
		return flickrt.Err("terminal not found")
	}
	term.terminate()
	return flickrt.Ok(flickrt.Unit)
}

// ffiRenameTerminal sets one shell's display title and returns its metadata.
func ffiRenameTerminal(_ *flickrt.Fiber, daemonVal, idVal, titleVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	info, err := d.renameTerminal(flickrt.AsString(idVal), flickrt.AsString(titleVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(terminalValue(info))
}

// ffiCloseAllTerminals terminates every running shell (plugin toggled off).
func ffiCloseAllTerminals(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).closeAllTerminals()
	return flickrt.Unit
}

// ffiTerminalPluginEnabled reports whether `cathedral-terminal` is enabled.
func ffiTerminalPluginEnabled(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).terminalPluginEnabled()
}

// ffiRegisterTerminalWS attaches one UI socket to a terminal: it sends the
// ready frame and snapshot, then a goroutine forwards live output and the exit
// frame. The Flick handler reads input and resize frames.
func ffiRegisterTerminalWS(_ *flickrt.Fiber, daemonVal, idVal, socketVal flickrt.Value) flickrt.Value {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return flickrt.Err("cathedral: unknown daemon handle")
	}
	if !d.terminalPluginEnabled() {
		return flickrt.Err("cathedral-terminal is disabled")
	}
	id := flickrt.AsString(idVal)
	d.terminalsMu.Lock()
	term := d.terminals[id]
	d.terminalsMu.Unlock()
	if term == nil {
		return flickrt.Err("terminal not found")
	}
	ctx, cancel := context.WithCancel(context.Background())
	sub := &terminalSub{ch: make(chan terminalEvent, 128), cancel: cancel}
	ready, snapshot, exited, exitCode := term.subscribe(sub)
	cleanup := func() {
		term.mu.Lock()
		delete(term.subs, sub)
		term.mu.Unlock()
		d.terminalWSMu.Lock()
		delete(d.terminalWS, socketVal)
		d.terminalWSMu.Unlock()
	}
	readyPayload, _ := json.Marshal(ready)
	if !wsSendText(socketVal, string(readyPayload)) || !wsSendBytes(socketVal, snapshot) {
		cleanup()
		return flickrt.Ok(flickrt.Unit)
	}
	if exited {
		payload, _ := json.Marshal(terminalExitFrame{Type: "exit", Code: exitCode})
		wsSendText(socketVal, string(payload))
		cleanup()
		return flickrt.Ok(flickrt.Unit)
	}
	d.terminalWSMu.Lock()
	d.terminalWS[socketVal] = sub
	d.terminalWSMu.Unlock()
	go func() {
		defer cleanup()
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-sub.ch:
				if ev.exit {
					payload, _ := json.Marshal(terminalExitFrame{Type: "exit", Code: ev.code})
					wsSendText(socketVal, string(payload))
					return
				}
				if !wsSendBytes(socketVal, ev.binary) {
					return
				}
			}
		}
	}()
	return flickrt.Ok(flickrt.Unit)
}

// ffiUnregisterTerminalWS stops forwarding output to a socket the handler ends.
func ffiUnregisterTerminalWS(_ *flickrt.Fiber, daemonVal, socketVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.terminalWSMu.Lock()
	sub := d.terminalWS[socketVal]
	delete(d.terminalWS, socketVal)
	d.terminalWSMu.Unlock()
	if sub != nil {
		sub.cancel()
	}
	return flickrt.Unit
}

// ffiTerminalWrite forwards binary input to the shell's standard input.
func ffiTerminalWrite(_ *flickrt.Fiber, daemonVal, idVal, dataVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.terminalsMu.Lock()
	term := d.terminals[flickrt.AsString(idVal)]
	d.terminalsMu.Unlock()
	if term == nil {
		return flickrt.Unit
	}
	items := valuesFromList(dataVal)
	if len(items) == 0 {
		return flickrt.Unit
	}
	buf := make([]byte, 0, len(items))
	for _, item := range items {
		buf = append(buf, byte(flickrt.AsInt(item)))
	}
	_ = term.ptmx.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = term.ptmx.Write(buf)
	return flickrt.Unit
}

// ffiTerminalResize resizes the shell's window.
func ffiTerminalResize(_ *flickrt.Fiber, daemonVal, idVal, colsVal, rowsVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.terminalsMu.Lock()
	term := d.terminals[flickrt.AsString(idVal)]
	d.terminalsMu.Unlock()
	if term != nil {
		term.resize(int(flickrt.AsInt(colsVal)), int(flickrt.AsInt(rowsVal)))
	}
	return flickrt.Unit
}

// ffiStopTerminals is the FFI entry point for the daemon's PTY teardown.
func ffiStopTerminals(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).stopTerminals()
	return flickrt.Unit
}
