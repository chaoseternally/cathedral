package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ============================================================================
// Core plugin process pool (stdio JSON-RPC, JSONL)
// ============================================================================

const (
	pluginRPCDefaultTimeoutMS = 15000
	pluginRPCMaxLineBytes     = 4 << 20
	pluginRPCBadFramesLimit   = 32
	pluginRPCMaxQueue         = 128
	pluginRPCGracePeriod      = 2 * time.Second
)

type pluginLaunchConfig struct {
	ProjectID    string
	PluginID     string
	Root         string
	Command      []string
	TimeoutMS    int
	Capabilities []string
}

func (c pluginLaunchConfig) key() string { return c.ProjectID + "\x00" + c.PluginID }

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func samePluginLaunch(a, b pluginLaunchConfig) bool {
	return a.ProjectID == b.ProjectID &&
		a.PluginID == b.PluginID &&
		a.Root == b.Root &&
		a.TimeoutMS == b.TimeoutMS &&
		sameStringSlice(a.Command, b.Command) &&
		sameStringSlice(a.Capabilities, b.Capabilities)
}

func hasCapability(caps []string, want string) bool {
	for _, cap := range caps {
		if cap == want {
			return true
		}
	}
	return false
}

func pluginBwrapEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CATHEDRAL_PLUGIN_BWRAP"))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// resolvePluginExecutable reuses the contained asset resolver for relative
// commands, then requires a regular executable file. A bare command uses PATH.
func resolvePluginExecutable(root, name string) (string, error) {
	name = strings.TrimSpace(name)
	if root == "" {
		return "", errors.New("plugin root is missing")
	}
	if name == "" || strings.ContainsRune(name, 0) {
		return "", errors.New("plugin command is empty")
	}
	if !strings.Contains(name, "/") && !strings.HasPrefix(name, ".") {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("plugin executable %q not found: %w", name, err)
		}
		return path, nil
	}
	target, err := resolvePluginAsset(root, strings.TrimPrefix(name, "./"))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("plugin executable is not a regular file")
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", errors.New("plugin executable is not executable")
	}
	return target, nil
}

// pluginProcessEnv keeps host credentials out of the child's ambient
// environment. Only shell/locale plumbing and explicit plugin coordinates pass.
func pluginProcessEnv(cfg pluginLaunchConfig, cwd string) []string {
	allowed := map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true, "TEMP": true, "TMP": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TERM": true,
		"USER": true, "LOGNAME": true,
	}
	env := make([]string, 0, 16)
	for _, entry := range os.Environ() {
		key := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			key = entry[:i]
		}
		if allowed[key] {
			env = append(env, entry)
		}
	}
	env = append(env,
		"CATHEDRAL_PLUGIN_ID="+cfg.PluginID,
		"CATHEDRAL_PLUGIN_ROOT="+cfg.Root,
		"CATHEDRAL_PROJECT_ID="+cfg.ProjectID,
		"CATHEDRAL_WORKSPACE="+cwd,
	)
	return env
}

func buildPluginCommand(cfg pluginLaunchConfig, cwd string) (*exec.Cmd, error) {
	exe, err := resolvePluginExecutable(cfg.Root, cfg.Command[0])
	if err != nil {
		return nil, err
	}
	args := append([]string{exe}, cfg.Command[1:]...)
	if bwrapBin, lookupErr := exec.LookPath("bwrap"); lookupErr == nil && pluginBwrapEnabled() {
		bwrapArgs := []string{"--die-with-parent", "--unshare-pid", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}
		// Runtime-only mounts: never the host root, home, daemon config or
		// Unix sockets. A missing runtime path is simply absent.
		for _, path := range []string{"/nix/store", "/usr", "/bin", "/sbin", "/lib", "/lib64"} {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				bwrapArgs = append(bwrapArgs, "--ro-bind", path, path)
			}
		}
		for _, path := range []string{
			"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/passwd",
			"/etc/group", "/etc/ssl", "/etc/ca-certificates", "/etc/ld.so.cache",
			"/etc/ld.so.conf", "/etc/ld.so.conf.d",
		} {
			if _, err := os.Stat(path); err == nil {
				bwrapArgs = append(bwrapArgs, "--ro-bind", path, path)
			}
		}
		if !hasCapability(cfg.Capabilities, "net") {
			bwrapArgs = append(bwrapArgs, "--unshare-net")
		}
		// Workspace cwd first, then plugin code read-only, so a nested root
		// cannot be remounted writable through the cwd bind.
		selectedCwd := cfg.Root
		workspaceMount := ""
		if hasCapability(cfg.Capabilities, "fs_write") {
			workspaceMount = "--bind"
		} else if hasCapability(cfg.Capabilities, "fs_read") {
			workspaceMount = "--ro-bind"
		}
		if workspaceMount != "" && cwd != cfg.Root {
			selectedCwd = cwd
			bwrapArgs = append(bwrapArgs, workspaceMount, cwd, cwd)
		}
		bwrapArgs = append(bwrapArgs, "--ro-bind", cfg.Root, cfg.Root)
		bwrapArgs = append(bwrapArgs, "--chdir", selectedCwd, "--")
		bwrapArgs = append(bwrapArgs, args...)
		cmd := exec.Command(bwrapBin, bwrapArgs...)
		cmd.Dir = selectedCwd
		return cmd, nil
	}
	cmd := exec.Command(exe, cfg.Command[1:]...)
	cmd.Dir = cwd
	return cmd, nil
}

type pluginRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type pluginRPCEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *pluginRPCError `json:"error,omitempty"`
}

type pluginRPCReply struct {
	result json.RawMessage
	err    error
}

// pluginProcess is one immutable launch generation. The pool replaces it on
// config changes or after it stops; callbacks and pending calls never observe
// a different generation's config, cache or channels.
type pluginProcess struct {
	daemon *cathedralDaemon
	cfg    pluginLaunchConfig

	startMu  sync.Mutex
	mu       sync.Mutex
	status   string
	errText  string
	cmd      *exec.Cmd
	writeCh  chan []byte
	done     chan struct{}
	stopping bool
	retired  bool

	pendingMu sync.Mutex
	pending   map[int64]chan pluginRPCReply
	nextID    int64

	cacheMu sync.Mutex
	cache   map[string]string
}

func newPluginProcess(d *cathedralDaemon, cfg pluginLaunchConfig) *pluginProcess {
	return &pluginProcess{
		daemon:  d,
		cfg:     cfg,
		status:  "stopped",
		pending: map[int64]chan pluginRPCReply{},
		cache:   map[string]string{},
	}
}

func (p *pluginProcess) clearCache() {
	p.cacheMu.Lock()
	p.cache = map[string]string{}
	p.cacheMu.Unlock()
}

func (p *pluginProcess) failPending(err error) {
	p.pendingMu.Lock()
	for id, ch := range p.pending {
		select {
		case ch <- pluginRPCReply{err: err}:
		default:
		}
		delete(p.pending, id)
	}
	p.pendingMu.Unlock()
}

func (p *pluginProcess) fail(err error) {
	p.mu.Lock()
	if p.retired || p.stopping || p.status != "running" {
		p.mu.Unlock()
		return
	}
	p.status = "error"
	p.errText = err.Error()
	cmd := p.cmd
	p.mu.Unlock()
	killPluginGroup(cmd)
	p.clearCache()
	p.failPending(err)
}

func (p *pluginProcess) ensureStarted() (chan struct{}, error) {
	p.startMu.Lock()
	defer p.startMu.Unlock()

	p.mu.Lock()
	if p.retired {
		p.mu.Unlock()
		return nil, errors.New("plugin process generation is retired")
	}
	if p.status == "running" && p.cmd != nil && p.done != nil {
		done := p.done
		p.mu.Unlock()
		return done, nil
	}
	if p.status == "error" {
		errText := p.errText
		p.mu.Unlock()
		if errText == "" {
			errText = "plugin process failed"
		}
		return nil, errors.New(errText)
	}
	p.status = "starting"
	cfg := p.cfg
	p.mu.Unlock()

	cwd, err := p.daemon.pluginWorkingDir(cfg.ProjectID)
	if err != nil {
		p.setError(err)
		return nil, err
	}
	cmd, err := buildPluginCommand(cfg, cwd)
	if err != nil {
		p.setError(err)
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		p.setError(err)
		return nil, err
	}
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		p.setError(err)
		return nil, err
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = nil // no inherited writer/copy goroutine to block Wait
	cmd.Env = pluginProcessEnv(cfg, cwd)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		p.setError(err)
		return nil, err
	}
	_ = stdoutW.Close()

	done := make(chan struct{})
	writeCh := make(chan []byte, pluginRPCMaxQueue)
	p.mu.Lock()
	p.cmd = cmd
	p.writeCh = writeCh
	p.done = done
	p.status = "running"
	p.errText = ""
	p.mu.Unlock()
	p.clearCache()

	go p.writeLoop(stdinPipe, writeCh, done)
	go p.readLoop(stdoutR, done)
	go p.waitLoop(cmd, done)
	return done, nil
}

func (p *pluginProcess) setError(err error) {
	p.mu.Lock()
	p.status = "error"
	p.errText = err.Error()
	p.mu.Unlock()
}

func (p *pluginProcess) writeLoop(stdin io.WriteCloser, writeCh <-chan []byte, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case line := <-writeCh:
			if _, err := stdin.Write(line); err != nil {
				select {
				case <-done:
					return
				default:
					p.fail(fmt.Errorf("plugin stdin write failed: %w", err))
					return
				}
			}
		}
	}
}

func readPluginRPCLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > pluginRPCMaxLineBytes {
			return nil, errors.New("plugin stdout frame exceeds 4 MiB")
		}
		buf = append(buf, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return buf, nil
			}
			return nil, err
		}
		return buf, nil
	}
}

func (p *pluginProcess) readLoop(stdout *os.File, done <-chan struct{}) {
	defer stdout.Close()
	reader := bufio.NewReaderSize(stdout, 64<<10)
	badFrames := 0
	for {
		line, err := readPluginRPCLine(reader)
		if err != nil {
			select {
			case <-done:
				return
			default:
				p.fail(fmt.Errorf("plugin stdout closed: %w", err))
				return
			}
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var env pluginRPCEnvelope
		if err := json.Unmarshal(line, &env); err != nil || env.JSONRPC != "2.0" {
			badFrames++
			if badFrames >= pluginRPCBadFramesLimit {
				p.fail(errors.New("plugin produced too many invalid stdout frames"))
				return
			}
			continue
		}
		badFrames = 0
		if env.Method != "" {
			p.handlePluginFrame(env)
			continue
		}
		if len(env.ID) == 0 || string(env.ID) == "null" || (len(env.Result) == 0 && env.Error == nil) {
			continue
		}
		var id int64
		if json.Unmarshal(env.ID, &id) != nil {
			continue
		}
		p.pendingMu.Lock()
		ch := p.pending[id]
		delete(p.pending, id)
		p.pendingMu.Unlock()
		if ch == nil {
			continue
		}
		if env.Error != nil {
			ch <- pluginRPCReply{err: fmt.Errorf("plugin error %d: %s", env.Error.Code, env.Error.Message)}
		} else {
			ch <- pluginRPCReply{result: env.Result}
		}
	}
}

func (p *pluginProcess) handlePluginFrame(env pluginRPCEnvelope) {
	if env.Method != "ws/emit" && len(env.ID) == 0 {
		return // notifications other than ws/emit have no callback contract
	}
	result, rpcErr := p.handleCallback(env.Method, env.Params)
	if len(env.ID) == 0 || string(env.ID) == "null" {
		return
	}
	payload := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(env.ID)}
	if rpcErr != nil {
		payload["error"] = rpcErr
	} else {
		payload["result"] = result
	}
	line, err := json.Marshal(payload)
	if err != nil || len(line)+1 > pluginRPCMaxLineBytes {
		return
	}
	line = append(line, '\n')
	if err := p.sendLine(line); err != nil {
		p.fail(err)
	}
}

func (p *pluginProcess) handleCallback(method string, params json.RawMessage) (any, *pluginRPCError) {
	badParams := func(message string) *pluginRPCError {
		return &pluginRPCError{Code: -32602, Message: message}
	}
	switch method {
	case "kv/get":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid kv/get params")
		}
		value, ok, err := p.daemon.store.pluginKVGet(p.cfg.PluginID, in.Key)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		if !ok {
			return map[string]any{"value": nil}, nil
		}
		return map[string]any{"value": value}, nil
	case "kv/set":
		var in struct{ Key, Value string }
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid kv/set params")
		}
		if err := validatePluginKVScope(p.cfg.PluginID, in.Key); err != nil {
			return nil, badParams(err.Error())
		}
		if err := p.daemon.store.pluginKVSetAt(p.cfg.PluginID, in.Key, in.Value, ""); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil
	case "kv/delete":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid kv/delete params")
		}
		if err := validatePluginKVScope(p.cfg.PluginID, in.Key); err != nil {
			return nil, badParams(err.Error())
		}
		if err := p.daemon.store.pluginKVDelete(p.cfg.PluginID, in.Key); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil
	case "kv/list":
		var in struct {
			Prefix string `json:"prefix"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, badParams("invalid kv/list params")
			}
		}
		keys, err := p.daemon.store.pluginKVKeys(p.cfg.PluginID, in.Prefix)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"keys": keys}, nil
	case "ws/emit":
		var in struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid ws/emit params")
		}
		if err := p.daemon.hub.broadcastPluginEvent(p.cfg.PluginID, p.cfg.ProjectID, in.Event, in.Data); err != nil {
			return nil, badParams(err.Error())
		}
		return map[string]any{"ok": true}, nil
	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

func (p *pluginProcess) sendLine(line []byte) error {
	p.mu.Lock()
	ch := p.writeCh
	done := p.done
	running := p.status == "running"
	p.mu.Unlock()
	if !running || ch == nil || done == nil {
		return errors.New("plugin process is not running")
	}
	select {
	case ch <- line:
		return nil
	case <-done:
		return errors.New("plugin process stopped")
	default:
		err := errors.New("plugin stdin queue is full")
		p.fail(err)
		return err
	}
}

func (p *pluginProcess) waitLoop(cmd *exec.Cmd, done chan struct{}) {
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	waitErr := cmd.Wait()
	// The leader is reaped; kill the process group so no detached child
	// survives an unexpected exit.
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	errText := "plugin process exited"
	if waitErr != nil {
		errText = waitErr.Error()
	}
	p.mu.Lock()
	if p.done == done {
		close(done)
		p.done = nil
		p.cmd = nil
		p.writeCh = nil
		if !p.stopping && p.status != "error" {
			p.status = "error"
			p.errText = errText
		}
	}
	p.mu.Unlock()
	p.clearCache()
	p.failPending(errors.New(errText))
}

func killPluginGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

func terminatePluginGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// stop marks the generation stopped and reaps its process. done channels and
// pending calls belong to this generation only.
func (p *pluginProcess) stop(reason string, eager bool) {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.Lock()
	p.stopping = true
	p.retired = true
	p.status = "stopped"
	cmd := p.cmd
	done := p.done
	p.mu.Unlock()

	if cmd != nil {
		terminatePluginGroup(cmd)
		if eager {
			killPluginGroup(cmd)
		}
		if done != nil {
			wait := pluginRPCGracePeriod
			if eager {
				wait = 500 * time.Millisecond
			}
			select {
			case <-done:
			case <-time.After(wait):
				killPluginGroup(cmd)
			}
		} else {
			killPluginGroup(cmd)
		}
	}
	p.failPending(errors.New("plugin process stopped: " + reason))
	p.clearCache()
}

// ============================================================================
// Pool and FFI entry points
// ============================================================================

type pluginPool struct {
	daemon     *cathedralDaemon
	mu         sync.Mutex
	procs      map[string]*pluginProcess
	configs    map[string]pluginLaunchConfig
	configErrs map[string]error
	closed     bool
}

func newPluginPool(d *cathedralDaemon) *pluginPool {
	return &pluginPool{
		daemon:     d,
		procs:      map[string]*pluginProcess{},
		configs:    map[string]pluginLaunchConfig{},
		configErrs: map[string]error{},
	}
}

func (d *cathedralDaemon) pluginWorkingDir(projectID string) (string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return d.workspaceDir, nil
	}
	var root string
	if err := d.store.db.QueryRow("SELECT root_path FROM projects WHERE id = ?", projectID).Scan(&root); err != nil {
		return "", fmt.Errorf("unknown project: %s", projectID)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("project folder is unavailable: %s", root)
	}
	return root, nil
}

func (p *pluginPool) configure(cfg pluginLaunchConfig, cfgErr error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	key := cfg.key()
	old := p.procs[key]
	same := cfgErr == nil && p.configErrs[key] == nil &&
		p.configs[key].key() == key && samePluginLaunch(p.configs[key], cfg)
	if same {
		if old == nil {
			p.procs[key] = newPluginProcess(p.daemon, cfg)
		}
		p.mu.Unlock()
		return
	}
	p.configs[key] = cfg
	p.configErrs[key] = cfgErr
	delete(p.procs, key)
	p.mu.Unlock()
	if old != nil {
		old.stop("launch configuration changed", false)
	}
}

// admit checks the stored enabled row under the pool lock, then returns the
// current generation, replacing one that stopped.
func (p *pluginPool) admit(projectID, pluginID string) (*pluginProcess, error) {
	projectID = strings.TrimSpace(projectID)
	pluginID = strings.TrimSpace(pluginID)
	key := projectID + "\x00" + pluginID
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("plugin process pool is shut down")
	}
	enabled, err := p.daemon.store.pluginEnabled(pluginID)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if !enabled {
		p.mu.Unlock()
		return nil, fmt.Errorf("plugin %s is not enabled", pluginID)
	}
	cfg, ok := p.configs[key]
	if !ok {
		p.mu.Unlock()
		return nil, fmt.Errorf("plugin %s process is not configured", pluginID)
	}
	if cfgErr := p.configErrs[key]; cfgErr != nil {
		p.mu.Unlock()
		return nil, cfgErr
	}
	proc := p.procs[key]
	if proc == nil || !proc.reusable() {
		proc = newPluginProcess(p.daemon, cfg)
		p.procs[key] = proc
	}
	p.mu.Unlock()
	return proc, nil
}

func (p *pluginProcess) reusable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A fresh/unstarted generation (status "stopped", done nil) is reusable:
	// otherwise a second admit before the first ensureStarted would replace it
	// and both could start.
	return !p.retired && p.status != "error"
}

func (p *pluginPool) status(projectID, pluginID string) string {
	projectID = strings.TrimSpace(projectID)
	pluginID = strings.TrimSpace(pluginID)
	key := projectID + "\x00" + pluginID
	p.mu.Lock()
	cfgErr := p.configErrs[key]
	proc := p.procs[key]
	p.mu.Unlock()
	if cfgErr != nil {
		return "error"
	}
	if proc == nil {
		return "stopped"
	}
	proc.mu.Lock()
	defer proc.mu.Unlock()
	if proc.status == "error" {
		return "error"
	}
	if proc.status == "running" {
		return "running"
	}
	return "stopped"
}

func (p *pluginPool) stopPlugin(pluginID string) {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return
	}
	suffix := "\x00" + pluginID
	p.mu.Lock()
	targets := make([]*pluginProcess, 0, 1)
	for key, proc := range p.procs {
		if strings.HasSuffix(key, suffix) {
			targets = append(targets, proc)
			delete(p.procs, key)
		}
	}
	for key := range p.configs {
		if strings.HasSuffix(key, suffix) {
			delete(p.configs, key)
			delete(p.configErrs, key)
		}
	}
	p.mu.Unlock()
	stopConcurrent(targets, "plugin disabled", false)
}

func (p *pluginPool) stopAll() {
	p.mu.Lock()
	p.closed = true
	targets := make([]*pluginProcess, 0, len(p.procs))
	for key, proc := range p.procs {
		targets = append(targets, proc)
		delete(p.procs, key)
		delete(p.configs, key)
		delete(p.configErrs, key)
	}
	p.mu.Unlock()
	stopConcurrent(targets, "daemon shutting down", true)
}

func stopConcurrent(targets []*pluginProcess, reason string, eager bool) {
	var wg sync.WaitGroup
	for _, proc := range targets {
		wg.Add(1)
		go func(proc *pluginProcess) {
			defer wg.Done()
			proc.stop(reason, eager)
		}(proc)
	}
	wg.Wait()
}

func (d *cathedralDaemon) stopPlugins() {
	if d != nil && d.plugins != nil {
		d.plugins.stopAll()
	}
}

func validateLaunchConfig(projectID, pluginID, root string, command []string, timeoutMS int) (pluginLaunchConfig, error) {
	cfg := pluginLaunchConfig{
		ProjectID: strings.TrimSpace(projectID),
		PluginID:  strings.TrimSpace(pluginID),
		Root:      strings.TrimSpace(root),
		Command:   command,
		TimeoutMS: timeoutMS,
	}
	if !validPluginID(cfg.PluginID) {
		return cfg, errors.New("invalid plugin id")
	}
	if cfg.Root == "" {
		return cfg, errors.New("plugin root is required")
	}
	abs, err := filepath.Abs(cfg.Root)
	if err != nil {
		return cfg, err
	}
	cfg.Root = abs
	if len(cfg.Command) == 0 || strings.TrimSpace(cfg.Command[0]) == "" {
		return cfg, errors.New("plugin command is required")
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = pluginRPCDefaultTimeoutMS
	}
	return cfg, nil
}

func ffiPluginRPCConfigure(_ *flickrt.Fiber, daemonVal, projectVal, pluginVal, rootVal, commandVal, timeoutVal, capsVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	cfg, err := validateLaunchConfig(
		flickrt.AsString(projectVal),
		flickrt.AsString(pluginVal),
		flickrt.AsString(rootVal),
		stringsFromList(commandVal),
		int(flickrt.AsInt(timeoutVal)),
	)
	cfg.Capabilities = stringsFromList(capsVal)
	d.plugins.configure(cfg, err)
	return flickrt.Unit
}

func pluginRPCResult(d *cathedralDaemon, projectID, pluginID, method, params string, cached bool) flickrt.Value {
	if d.plugins == nil {
		return flickrt.Err("plugin process pool is not available")
	}
	proc, err := d.plugins.admit(projectID, pluginID)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	result, err := proc.call(method, params, cached)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(result)
}

func ffiPluginRPCCall(_ *flickrt.Fiber, daemonVal, projectVal, pluginVal, methodVal, paramsVal flickrt.Value) flickrt.Value {
	return pluginRPCResult(
		takeDaemon(daemonVal),
		flickrt.AsString(projectVal), flickrt.AsString(pluginVal),
		flickrt.AsString(methodVal), flickrt.AsString(paramsVal), false,
	)
}

func ffiPluginRPCCallCached(_ *flickrt.Fiber, daemonVal, projectVal, pluginVal, methodVal, paramsVal flickrt.Value) flickrt.Value {
	return pluginRPCResult(
		takeDaemon(daemonVal),
		flickrt.AsString(projectVal), flickrt.AsString(pluginVal),
		flickrt.AsString(methodVal), flickrt.AsString(paramsVal), true,
	)
}

func ffiPluginCoreStatus(_ *flickrt.Fiber, daemonVal, projectVal, pluginVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if d.plugins == nil {
		return "stopped"
	}
	return d.plugins.status(flickrt.AsString(projectVal), flickrt.AsString(pluginVal))
}

func ffiStopPluginProcess(_ *flickrt.Fiber, daemonVal, pluginVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if d.plugins != nil {
		d.plugins.stopPlugin(flickrt.AsString(pluginVal))
	}
	return flickrt.Unit
}

func (p *pluginProcess) call(method, paramsJSON string, cached bool) (string, error) {
	if strings.TrimSpace(method) == "" {
		return "", errors.New("plugin rpc method is required")
	}
	if strings.TrimSpace(paramsJSON) == "" {
		paramsJSON = "{}"
	}
	if !json.Valid([]byte(paramsJSON)) {
		return "", errors.New("plugin rpc params are not valid JSON")
	}
	cacheKey := method + "\x00" + paramsJSON
	done, err := p.ensureStarted()
	if err != nil {
		return "", err
	}
	if cached {
		p.cacheMu.Lock()
		if value, ok := p.cache[cacheKey]; ok {
			p.cacheMu.Unlock()
			return value, nil
		}
		p.cacheMu.Unlock()
	}

	p.pendingMu.Lock()
	p.nextID++
	id := p.nextID
	ch := make(chan pluginRPCReply, 1)
	p.pending[id] = ch
	p.pendingMu.Unlock()

	line, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  json.RawMessage(paramsJSON),
	})
	if err != nil || len(line)+1 > pluginRPCMaxLineBytes {
		p.removePending(id)
		return "", errors.New("plugin rpc request exceeds 4 MiB")
	}
	line = append(line, '\n')
	if err := p.sendLine(line); err != nil {
		p.removePending(id)
		return "", err
	}

	timeoutMS := p.cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = pluginRPCDefaultTimeoutMS
	}
	timer := time.NewTimer(time.Duration(timeoutMS) * time.Millisecond)
	defer timer.Stop()

	select {
	case reply := <-ch:
		if reply.err != nil {
			return "", reply.err
		}
		result := string(reply.result)
		if cached {
			p.cacheMu.Lock()
			p.cache[cacheKey] = result
			p.cacheMu.Unlock()
		}
		return result, nil
	case <-timer.C:
		p.removePending(id)
		err := fmt.Errorf("plugin rpc %s timed out after %dms", method, timeoutMS)
		p.fail(err)
		return "", err
	case <-done:
		p.removePending(id)
		p.mu.Lock()
		errText := p.errText
		p.mu.Unlock()
		if errText == "" {
			errText = "plugin process stopped"
		}
		return "", errors.New(errText)
	}
}

func (p *pluginProcess) removePending(id int64) {
	p.pendingMu.Lock()
	delete(p.pending, id)
	p.pendingMu.Unlock()
}
