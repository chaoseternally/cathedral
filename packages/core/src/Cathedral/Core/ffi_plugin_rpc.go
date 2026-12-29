package main

import (
	"bufio"
	"bytes"
	"context"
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
	"sync/atomic"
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
	// pluginRPCMaxConcurrentCallbacks bounds in-flight callbacks so a plugin
	// cannot fan out unbounded goroutines; excess requests get a JSON-RPC error.
	pluginRPCMaxConcurrentCallbacks = 64
)

type pluginLaunchConfig struct {
	ProjectID    string
	PluginID     string
	Root         string
	Command      []string
	TimeoutMS    int
	Capabilities []string
	// Requires is the caller's declared plugin dependencies, enforced by
	// the host for inter-plugin `service/call` callbacks.
	Requires []string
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
		sameStringSlice(a.Capabilities, b.Capabilities) &&
		sameStringSlice(a.Requires, b.Requires)
}

func normalizePluginRequires(requires []string) []string {
	raw := F_Cathedral_Core_PluginRpcLogic__normalize_requires(flickBridgeFiber(), encodeQueueStringList(requires))
	return decodeQueueStringList(raw)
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

// pluginDataDir is the per-plugin writable directory
// `<home>/.cathedral/plugin-data/<pluginID>`. The id is re-validated here
// (not only in validateLaunchConfig) and the result is checked to be a
// direct child of the plugin-data directory, so a crafted id can never
// traverse out of it.
func pluginDataDir(pluginID string) (string, error) {
	if !validPluginID(pluginID) {
		return "", errors.New("invalid plugin id")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("plugin data dir: %w", err)
	}
	if strings.TrimSpace(home) == "" {
		return "", errors.New("plugin data dir: home directory is missing")
	}
	parent := filepath.Join(home, ".cathedral", "plugin-data")
	dir := filepath.Clean(filepath.Join(parent, pluginID))
	if filepath.Dir(dir) != filepath.Clean(parent) || filepath.Base(dir) != pluginID {
		return "", errors.New("invalid plugin id")
	}
	return dir, nil
}

// ensurePluginDataDir creates the per-plugin data directory (0700,
// tightened even when it already existed with looser permissions).
func ensurePluginDataDir(pluginID string) (string, error) {
	dir, err := pluginDataDir(pluginID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("plugin data dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("plugin data dir: %w", err)
	}
	return dir, nil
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
	if dataDir, err := pluginDataDir(cfg.PluginID); err == nil {
		env = append(env, "CATHEDRAL_PLUGIN_DATA_DIR="+dataDir)
	}
	return env
}

func buildPluginCommand(cfg pluginLaunchConfig, cwd string) (*exec.Cmd, error) {
	exe, err := resolvePluginExecutable(cfg.Root, cfg.Command[0])
	if err != nil {
		return nil, err
	}
	args := append([]string{exe}, cfg.Command[1:]...)
	// Writable per-plugin data dir, created for both the bwrap and the
	// plain-exec paths; buildPluginCommand fails closed when it cannot
	// be created rather than launching without a writable home for data.
	dataDir, err := ensurePluginDataDir(cfg.PluginID)
	if err != nil {
		return nil, err
	}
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
		// Writable plugin data dir alongside the workspace mount and
		// before the read-only plugin root / --chdir, so later mounts
		// can never shadow or make it read-only.
		bwrapArgs = append(bwrapArgs, "--bind", dataDir, dataDir)
		bwrapArgs = append(bwrapArgs, "--ro-bind", cfg.Root, cfg.Root)
		bwrapArgs = append(bwrapArgs, "--chdir", selectedCwd, "--")
		bwrapArgs = append(bwrapArgs, args...)
		cmd := exec.Command(bwrapBin, bwrapArgs...)
		cmd.Dir = selectedCwd
		cmd.Env = pluginProcessEnv(cfg, cwd)
		return cmd, nil
	}
	cmd := exec.Command(exe, cfg.Command[1:]...)
	cmd.Dir = cwd
	cmd.Env = pluginProcessEnv(cfg, cwd)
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

type pendingProviderStream struct {
	deltas chan providerDelta
	done   chan struct{}
}

type pluginRPCReply struct {
	result json.RawMessage
	err    error
}

// pluginProcess is one immutable launch generation. The pool replaces it on
// config changes or after it stops; callbacks and pending calls never observe
// a different generation's config, cache or channels.
type pluginProcess struct {
	lifecycleDepth atomic.Int32
	daemon         *cathedralDaemon
	cfg            pluginLaunchConfig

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
	streams   map[int64]pendingProviderStream
	nextID    int64

	callbackOnce  sync.Once
	callbackSlots chan struct{}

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
	notifyCh := make(chan pluginRPCEnvelope, pluginRPCMaxQueue)
	notifyStop := make(chan struct{})
	defer close(notifyStop)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-notifyStop:
				return
			case env := <-notifyCh:
				p.handlePluginFrame(env)
			}
		}
	}()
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
			if env.Method == "ws/emit" && len(env.ID) == 0 {
				// Keep plugin-emitted events in arrival order on a dedicated
				// worker so a slow callback never blocks the reader.
				select {
				case notifyCh <- env:
				case <-done:
					return
				default:
					p.dispatchPluginCallback(env, done)
				}
				continue
			}
			if pluginFrameNeedsAsyncCallback(env) {
				p.dispatchPluginCallback(env, done)
			} else {
				p.handlePluginFrame(env)
			}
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
		reply := pluginRPCReply{result: env.Result}
		if env.Error != nil {
			reply = pluginRPCReply{err: fmt.Errorf("plugin error %d: %s", env.Error.Code, env.Error.Message)}
		}
		select {
		case ch <- reply:
		case <-done:
			return
		}
	}
}

// pluginFrameNeedsAsyncCallback leaves ordered streaming deltas and ignored
// notifications on the reader fast path; every callback/request is offloaded
// so a slow or re-entrant host callback cannot block response/event delivery.
func pluginFrameNeedsAsyncCallback(env pluginRPCEnvelope) bool {
	if env.Method == "llm_provider/delta" && len(env.ID) == 0 {
		return false
	}
	if env.Method != "ws/emit" && len(env.ID) == 0 {
		return false
	}
	return true
}

func (p *pluginProcess) callbackSemaphore() chan struct{} {
	p.callbackOnce.Do(func() {
		p.callbackSlots = make(chan struct{}, pluginRPCMaxConcurrentCallbacks)
	})
	return p.callbackSlots
}

func (p *pluginProcess) dispatchPluginCallback(env pluginRPCEnvelope, done <-chan struct{}) {
	sem := p.callbackSemaphore()
	select {
	case sem <- struct{}{}:
	case <-done:
		return
	default:
		p.sendPluginCallbackReply(env.ID, nil, &pluginRPCError{
			Code:    -32000,
			Message: "plugin callback concurrency limit exceeded",
		})
		return
	}
	go func() {
		defer func() {
			<-sem
			if r := recover(); r != nil {
				p.sendPluginCallbackReply(env.ID, nil, &pluginRPCError{
					Code:    -32603,
					Message: fmt.Sprintf("plugin callback panicked: %v", r),
				})
			}
		}()
		select {
		case <-done:
			return
		default:
		}
		p.handlePluginFrame(env)
	}()
}

func (p *pluginProcess) invokePluginCallbackSafe(method string, params json.RawMessage) (result any, rpcErr *pluginRPCError) {
	defer func() {
		if r := recover(); r != nil {
			result = nil
			rpcErr = &pluginRPCError{Code: -32603, Message: fmt.Sprintf("plugin callback panicked: %v", r)}
		}
	}()
	return p.handleCallback(method, params)
}

func (p *pluginProcess) sendPluginCallbackReply(id json.RawMessage, result any, rpcErr *pluginRPCError) {
	if len(id) == 0 || string(id) == "null" {
		return
	}
	payload := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id)}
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

func (p *pluginProcess) handlePluginFrame(env pluginRPCEnvelope) {
	if env.Method == "llm_provider/delta" && len(env.ID) == 0 {
		var delta providerDelta
		if json.Unmarshal(env.Params, &delta) != nil {
			return
		}
		p.pendingMu.Lock()
		stream, ok := p.streams[delta.RequestID]
		p.pendingMu.Unlock()
		if ok {
			select {
			case stream.deltas <- delta:
			case <-stream.done:
			}
		}
		return
	}
	if env.Method != "ws/emit" && len(env.ID) == 0 {
		return // notifications other than ws/emit have no callback contract
	}
	result, rpcErr := p.invokePluginCallbackSafe(env.Method, env.Params)
	p.sendPluginCallbackReply(env.ID, result, rpcErr)
}

func (p *pluginProcess) handleCallback(method string, params json.RawMessage) (any, *pluginRPCError) {
	var plan struct {
		Route, Key, Value, Message string
		Code                       int
	}
	permissions, _ := json.Marshal(map[string][]string{"caps": p.cfg.Capabilities, "requires": p.cfg.Requires})
	raw := F_Cathedral_Core_PluginRpcLogic__callback(flickBridgeFiber(), p.cfg.PluginID, method, string(params), string(permissions))
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
	}
	if plan.Code != 0 {
		return nil, &pluginRPCError{Code: plan.Code, Message: plan.Message}
	}
	switch plan.Route {
	case "kv/get":
		value, ok, err := p.daemon.store.pluginKVGet(p.cfg.PluginID, plan.Key)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		if !ok {
			return map[string]any{"value": nil}, nil
		}
		return map[string]any{"value": value}, nil
	case "kv/set":
		if err := p.daemon.store.pluginKVSetAt(p.cfg.PluginID, plan.Key, plan.Value, ""); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil
	case "kv/delete":
		if err := p.daemon.store.pluginKVDelete(p.cfg.PluginID, plan.Key); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil
	case "kv/list":
		keys, err := p.daemon.store.pluginKVKeys(p.cfg.PluginID, plan.Key)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"keys": keys}, nil
	case "ws/emit":
		badParams := func(message string) *pluginRPCError {
			return &pluginRPCError{Code: -32602, Message: message}
		}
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
	case "agents":
		return p.handlePluginAgent(method, params)
	case "scopes":
		return p.handlePluginScopes(method, params)
	case "llm/complete":
		return p.handleLLMComplete(params)
	case "jobs":
		return p.handlePluginJobs(method, params)
	case "ui/ask":
		return p.handlePluginAsk(params)
	case "crons":
		return p.handleCronsCallback(method, params)
	case "service/call":
		target := plan.Key
		if !p.daemon.serviceTargetAvailable(p.cfg.ProjectID, target) || !p.daemon.pluginEffectivelyEnabled(p.cfg.ProjectID, target) {
			return nil, &pluginRPCError{Code: -32001, Message: "service/call denied: target plugin is disabled or unavailable"}
		}
		// Preserve the nested payload verbatim, including large JSON numbers.
		var in struct{ Params json.RawMessage }
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &pluginRPCError{Code: -32602, Message: "invalid service/call params"}
		}
		result, err := p.daemon.callPluginService(p.cfg.ProjectID, target, plan.Value, in.Params)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return result, nil
	case "sessions":
		return p.handlePluginSessions(method, params)
	case "subagents":
		if !p.daemon.subagentsPluginEnabled() {
			return nil, &pluginRPCError{Code: -32001, Message: "subagents denied: cathedral-subagents plugin is disabled"}
		}
		return p.handlePluginSubagents(method, params)
	default:
		return nil, &pluginRPCError{Code: -32603, Message: "invalid plugin callback route"}
	}
}

func (p *pluginProcess) sendNotification(method string, params any) error {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	line, err := json.Marshal(pluginRPCEnvelope{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	})
	if err != nil {
		return err
	}
	line = append(line, '\n')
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
		// Best-effort push: never kill the plugin process if its stdin queue is full.
		return errors.New("plugin stdin queue is full")
	}
}

func (p *pluginPool) notifyPlugin(pluginID, projectID, event string, data json.RawMessage) int {
	pluginID = strings.TrimSpace(pluginID)
	projectID = strings.TrimSpace(projectID)
	if pluginID == "" || event == "" || len(event) > 128 {
		return 0
	}
	for _, r := range event {
		if r < 0x20 || r == 0x7f {
			return 0
		}
	}
	if len(data) > 0 && !json.Valid(data) {
		return 0
	}
	var payload any
	if len(data) > 0 {
		payload = data
	}
	p.mu.Lock()
	targets := make([]*pluginProcess, 0, 2)
	for _, proc := range p.procs {
		if proc == nil || proc.cfg.PluginID != pluginID {
			continue
		}
		if projectID != "" && proc.cfg.ProjectID != projectID {
			continue
		}
		targets = append(targets, proc)
	}
	p.mu.Unlock()
	sent := 0
	for _, proc := range targets {
		params := map[string]any{
			"event":      event,
			"plugin_id":  pluginID,
			"project_id": proc.cfg.ProjectID,
			"data":       payload,
		}
		if err := proc.sendNotification("event/notify", params); err == nil {
			sent++
		}
	}
	return sent
}

func (d *cathedralDaemon) emitPluginEvent(pluginID, projectID, event string, data json.RawMessage) {
	if d == nil {
		return
	}
	if d.hub != nil {
		_ = d.hub.broadcastPluginEvent(pluginID, projectID, event, data)
	}
	if d.plugins != nil {
		d.plugins.notifyPlugin(pluginID, projectID, event, data)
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
	if p.daemon != nil {
		p.daemon.cancelPluginArtifacts(p.cfg.PluginID)
	}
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
	if p.daemon != nil {
		p.daemon.cancelPluginArtifacts(p.cfg.PluginID)
	}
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
	if err := d.store.reader().QueryRow("SELECT root_path FROM projects WHERE id = ?", projectID).Scan(&root); err != nil {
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
	if d != nil {
		d.pluginAgents.stop("")
	}
	if d != nil && d.plugins != nil {
		d.plugins.stopAll()
	}
	if d != nil {
		d.stopWasmPlugins()
	}
}

func validateLaunchConfig(projectID, pluginID, root string, command []string, timeoutMS int) (pluginLaunchConfig, error) {
	cfg := pluginLaunchConfig{
		ProjectID: strings.TrimSpace(projectID),
		PluginID:  strings.TrimSpace(pluginID),
		Root:      strings.TrimSpace(root),
		Command:   command,
		TimeoutMS: int(F_Cathedral_Core_PluginRpcLogic__timeout(flickBridgeFiber(), int32(timeoutMS))),
	}
	var executable string
	if len(command) > 0 {
		executable = command[0]
	}
	if msg := F_Cathedral_Core_PluginRpcLogic__launch_error(flickBridgeFiber(), cfg.PluginID, cfg.Root, executable); msg != "" {
		return cfg, errors.New(msg)
	}
	abs, err := filepath.Abs(cfg.Root)
	if err != nil {
		return cfg, err
	}
	cfg.Root = abs
	return cfg, nil
}

func ffiPluginRPCConfigure(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	projectVal := rec.Get("project_id")
	pluginVal := rec.Get("plugin_id")
	rootVal := rec.Get("root")
	commandVal := rec.Get("command")
	timeoutVal := rec.Get("timeout_ms")
	capsVal := rec.Get("capabilities")
	requiresVal := rec.Get("requires")
	d := takeDaemon(daemonVal)
	cfg, err := validateLaunchConfig(
		flickrt.AsString(projectVal),
		flickrt.AsString(pluginVal),
		flickrt.AsString(rootVal),
		stringsFromList(commandVal),
		int(flickrt.AsInt(timeoutVal)),
	)
	cfg.Capabilities = stringsFromList(capsVal)
	cfg.Requires = normalizePluginRequires(stringsFromList(requiresVal))
	d.plugins.configure(cfg, err)
	return flickrt.Unit
}

func pluginRPCResult(ctx context.Context, d *cathedralDaemon, projectID, pluginID, method, params string, cached bool) (flickrt.Value, error) {
	if d.plugins == nil {
		return nil, errors.New("plugin process pool is not available")
	}
	proc, err := d.plugins.admit(projectID, pluginID)
	if err != nil {
		return nil, err
	}
	result, err := proc.callContext(ctx, method, params, cached)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func ffiPluginRPCCall(ctx context.Context, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	return pluginRPCResult(
		ctx, d,
		flickrt.FieldString(rec.Get("project_id")), flickrt.FieldString(rec.Get("plugin_id")),
		flickrt.FieldString(rec.Get("method")), flickrt.FieldString(rec.Get("params")), false,
	)
}

func ffiPluginRPCCallCached(ctx context.Context, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	return pluginRPCResult(
		ctx, d,
		flickrt.FieldString(rec.Get("project_id")), flickrt.FieldString(rec.Get("plugin_id")),
		flickrt.FieldString(rec.Get("method")), flickrt.FieldString(rec.Get("params")), true,
	)
}

func ffiPluginCoreStatus(_ *flickrt.Fiber, daemonVal, projectVal, pluginVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	projectID := flickrt.AsString(projectVal)
	pluginID := flickrt.AsString(pluginVal)
	if pool := d.wasmPool(); pool != nil && pool.hasConfig(projectID, pluginID) {
		return pool.status(projectID, pluginID)
	}
	if d.plugins == nil {
		return "stopped"
	}
	return d.plugins.status(projectID, pluginID)
}

func (p *pluginProcess) call(method, paramsJSON string, cached bool) (string, error) {
	return p.callContext(context.Background(), method, paramsJSON, cached)
}

// callContext is call with a caller context: cancelling it abandons the
// wait for the reply (the pending entry is dropped) instead of blocking
// until the per-process timeout fires.
func (p *pluginProcess) callContext(ctx context.Context, method, paramsJSON string, cached bool) (string, error) {
	ctx = ffiCallContext(ctx)
	if method == "lifecycle/event" {
		p.lifecycleDepth.Add(1)
		defer p.lifecycleDepth.Add(-1)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(paramsJSON) == "" {
		paramsJSON = "{}"
	}
	if msg := F_Cathedral_Core_PluginRpcLogic__call_error(flickBridgeFiber(), method, paramsJSON); msg != "" {
		return "", errors.New(msg)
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
	stream, _ := ctx.Value(providerStreamKey{}).(*providerStream)
	var deltas chan providerDelta
	if stream != nil && method == "llm_provider/complete" {
		deltas = make(chan providerDelta)
		closed := make(chan struct{})
		if p.streams == nil {
			p.streams = make(map[int64]pendingProviderStream)
		}
		p.streams[id] = pendingProviderStream{deltas, closed}
		defer func() {
			close(closed)
			p.pendingMu.Lock()
			delete(p.streams, id)
			p.pendingMu.Unlock()
		}()
	}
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

	for {
		select {
		case delta := <-deltas:
			stream.emit(delta)
		case <-ctx.Done():
			p.removePending(id)
			return "", ctx.Err()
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
}

func (p *pluginProcess) removePending(id int64) {
	p.pendingMu.Lock()
	delete(p.pending, id)
	p.pendingMu.Unlock()
}

// ============================================================================
// Inter-plugin service/call: permission checks + cathedral-git service
// (kept in this file: flick copies only Go files named by a foreign decl)
// ============================================================================

// Inter-plugin `service/call` (host callback `service/call` from a
// `stdio-jsonrpc` plugin): the target must be in the caller's declared
// `requires` (enforced in handleCallback) and currently effectively
// enabled. Built-in service providers run in-process here
// (`cathedral-git`); configured external plugins are forwarded to their
// process over the same JSON-RPC it already speaks.

func (d *cathedralDaemon) pluginEffectivelyEnabled(projectID, pluginID string) bool {
	return d != nil && d.store != nil && F_Cathedral_Core_PluginRpcLogic__effective(flickBridgeFiber(), flickDaemonHandle(d), projectID, pluginID)
}

func ffiPluginOwnEnabled(_ *flickrt.Fiber, daemon, id, builtin flickrt.Value) flickrt.Value {
	store := takeDaemon(daemon).store
	read := store.pluginEnabled
	if flickrt.AsBool(builtin) {
		read = store.builtinPluginEnabled
	}
	enabled, err := read(flickrt.AsString(id))
	return err == nil && enabled
}

func ffiPluginPoolRequires(_ *flickrt.Fiber, daemon, project, id flickrt.Value) flickrt.Value {
	requires := takeDaemon(daemon).plugins.requiresOf(flickrt.AsString(project), flickrt.AsString(id))
	out := make([]flickrt.Value, len(requires))
	for i, dependency := range requires {
		out[i] = dependency
	}
	return out
}

func (p *pluginPool) requiresOf(projectID, pluginID string) []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if cfg, ok := p.configs[projectID+"\x00"+pluginID]; ok {
		return cfg.Requires
	}
	suffix := "\x00" + pluginID
	for key, cfg := range p.configs {
		if strings.HasSuffix(key, suffix) {
			return cfg.Requires
		}
	}
	return nil
}

func (p *pluginPool) hasConfig(projectID, pluginID string) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	key := projectID + "\x00" + pluginID
	if _, ok := p.configs[key]; ok {
		return p.configErrs[key] == nil
	}
	suffix := "\x00" + pluginID
	for k := range p.configs {
		if strings.HasSuffix(k, suffix) {
			return p.configErrs[k] == nil
		}
	}
	return false
}

// serviceTargetAvailable reports whether `target` is a registered service
// provider: the built-in `cathedral-git` and `cathedral-subagents`
// services, or a configured external core plugin process.
func (d *cathedralDaemon) serviceTargetAvailable(projectID, target string) bool {
	if target == "cathedral-git" || target == "cathedral-subagents" {
		return true
	}
	if d == nil {
		return false
	}
	if d.plugins != nil && d.plugins.hasConfig(projectID, target) {
		return true
	}
	if pool := d.wasmPool(); pool != nil {
		return pool.hasConfig(projectID, target)
	}
	return false
}

// callPluginService executes one permitted inter-plugin service call for
// the caller's project: the built-in git service runs in-process against
// the caller's workspace and the built-in subagents service against the
// task store; an external target is admitted through the pool and called
// over its stdio JSON-RPC.
func (d *cathedralDaemon) callPluginService(projectID, target, method string, params json.RawMessage) (any, error) {
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	if target == "cathedral-git" {
		root, err := d.pluginWorkingDir(projectID)
		if err != nil {
			return nil, err
		}
		raw := F_Cathedral_Core_PluginGitService__call(flickBridgeFiber(), root, method, string(params))
		if !strings.HasPrefix(raw, "{") {
			return nil, errors.New(raw)
		}
		return json.RawMessage(raw), nil
	}
	if target == "cathedral-subagents" {
		return d.subagentsServiceCall(method, params)
	}
	if pool := d.wasmPool(); pool != nil && pool.hasConfig(projectID, target) && (d.plugins == nil || !d.plugins.hasConfig(projectID, target)) {
		result, err := d.callWasmPlugin(projectID, target, method, params)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(result), nil
	}
	if d.plugins == nil {
		return nil, fmt.Errorf("service target %s is unavailable", target)
	}
	proc, err := d.plugins.admit(projectID, target)
	if err != nil {
		return nil, err
	}
	result, err := proc.call(method, string(params), false)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(result), nil
}

func (d *cathedralDaemon) subagentsServiceCall(method string, params json.RawMessage) (any, error) {
	raw := F_Cathedral_Core_PluginRpcLogic__subagent(flickBridgeFiber(), method, string(params))
	var id string
	if err := json.Unmarshal([]byte(raw), &id); err != nil {
		return nil, errors.New(raw)
	}
	if method == "status" {
		task, err := d.store.getSubagentTask(id)
		if err != nil || task == nil {
			return nil, fmt.Errorf("subagent task not found: %s", id)
		}
		return task, nil
	}
	var tasks []subagentTaskRecord
	var err error
	if id == "" {
		tasks, err = d.store.listAllSubagentTasks(200)
	} else {
		tasks, err = d.store.listSubagentTasks(id)
	}
	if err != nil {
		return nil, err
	}
	if tasks == nil {
		tasks = []subagentTaskRecord{}
	}
	return map[string]any{"tasks": tasks}, nil
}

func ffiPluginGitSize(_ *flickrt.Fiber, root, path flickrt.Value) flickrt.Value {
	if info, err := os.Stat(filepath.Join(flickrt.AsString(root), flickrt.AsString(path))); err == nil {
		return fmt.Sprint(info.Size())
	}
	return "0"
}

func ffiPluginGitRaw(_ *flickrt.Fiber, root, args flickrt.Value) flickrt.Value {
	raw, err := runGitRaw(flickrt.AsString(root), stringsFromList(args)...)
	message := ""
	if err != nil {
		message = err.Error()
	}
	return flatRecord([]string{"raw", "problem"}, []flickrt.Value{raw, message})
}

// runGitRaw runs git without trimming the unified diff (runWorktreeGit
// trims; hunk lines must survive verbatim).
func runGitRaw(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}
