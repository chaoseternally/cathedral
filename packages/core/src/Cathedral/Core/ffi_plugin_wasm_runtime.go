package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"flick.app/flickrt"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// ============================================================================
// Core plugin WASM pool (wazero)
// ============================================================================
//
// Guest ABI:
//   - exports `memory`, `cathedral_alloc(size i32) -> ptr i32` and
//     `cathedral_call(method_ptr, method_len, params_ptr, params_len i32)
//     -> packed_ptr_len i64` (upper 32 bits = ptr, lower 32 bits = len of a
//     JSON response `{"result": ...}` or
//     `{"error": {"code": ..., "message": ...}}`).
//   - imports module "cathedral" function
//     `host_call(method_ptr, method_len, params_ptr, params_len i32)
//     -> packed_ptr_len i64`, routed through the exact same
//     `pluginProcess.handleCallback` as stdio plugins (same capability
//     gates), with the response allocated in guest memory via
//     `cathedral_alloc`.
//
// Each launch generation owns one wazero runtime and a cached compiled
// module; guest calls are serialized per generation and run under a
// per-call timeout context (`WithCloseOnContextDone(true)`), so a runaway
// guest is aborted cleanly and the closed instance is discarded.

const (
	wasmPluginDefaultTimeoutMS  = pluginRPCDefaultTimeoutMS
	wasmPluginMaxMemoryPages    = 1024     // 64 MiB hard ceiling per instance
	wasmPluginSoftMemLimitBytes = 16 << 20 // 16 MiB high-water recycle for stateful
	wasmPluginDefaultIdleTTL    = 60 * time.Second
)

type wasmLaunchConfig struct {
	ProjectID    string
	PluginID     string
	Root         string
	Module       string
	Stateful     bool
	TimeoutMS    int
	Capabilities []string
	Requires     []string
}

func (c wasmLaunchConfig) key() string { return c.ProjectID + "\x00" + c.PluginID }

func sameWasmLaunch(a, b wasmLaunchConfig) bool {
	return a.ProjectID == b.ProjectID &&
		a.PluginID == b.PluginID &&
		a.Root == b.Root &&
		a.Module == b.Module &&
		a.Stateful == b.Stateful &&
		a.TimeoutMS == b.TimeoutMS &&
		sameStringSlice(a.Capabilities, b.Capabilities) &&
		sameStringSlice(a.Requires, b.Requires)
}

func validateWasmLaunchConfig(projectID, pluginID, root, module string, timeoutMS int) (wasmLaunchConfig, error) {
	cfg := wasmLaunchConfig{
		ProjectID: strings.TrimSpace(projectID),
		PluginID:  strings.TrimSpace(pluginID),
		Root:      strings.TrimSpace(root),
		Module:    strings.TrimSpace(module),
		TimeoutMS: timeoutMS,
	}
	if !validPluginID(cfg.PluginID) {
		return cfg, errors.New("invalid plugin id")
	}
	if cfg.Root == "" {
		return cfg, errors.New("plugin root is required")
	}
	absRoot, err := filepath.Abs(cfg.Root)
	if err != nil {
		return cfg, err
	}
	cfg.Root = absRoot
	if cfg.Module == "" {
		return cfg, errors.New("wasm module is required")
	}
	if cfg.Module != strings.TrimPrefix(cfg.Module, "./") {
		// A leading ./ is normalized here; the containment check itself
		// happens in resolvePluginAsset when the module is read.
		cfg.Module = strings.TrimPrefix(cfg.Module, "./")
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = wasmPluginDefaultTimeoutMS
	}
	return cfg, nil
}

// wasmPlugin is one immutable launch generation, mirroring pluginProcess:
// the pool replaces it on config changes or after it stops.
type wasmPlugin struct {
	daemon *cathedralDaemon
	cfg    wasmLaunchConfig
	// proc is a synthetic stdio process carrying this generation's
	// capabilities/requires so host_call reuses handleCallback verbatim.
	proc *pluginProcess

	mu                   sync.Mutex // serializes guest calls and instance lifecycle
	stateMu              sync.Mutex
	stopped              bool
	cancel               context.CancelFunc
	runtime              wazero.Runtime
	compiled             wazero.CompiledModule
	mod                  api.Module
	idleTimer            *time.Timer
	idleTTLOverride      time.Duration
	softMemLimitOverride uint32
	wasiOn               bool
	catOn                bool
}

func newWasmPlugin(d *cathedralDaemon, cfg wasmLaunchConfig) *wasmPlugin {
	return &wasmPlugin{
		daemon: d,
		cfg:    cfg,
		proc: &pluginProcess{
			daemon: d,
			cfg: pluginLaunchConfig{
				ProjectID:    cfg.ProjectID,
				PluginID:     cfg.PluginID,
				Root:         cfg.Root,
				TimeoutMS:    cfg.TimeoutMS,
				Capabilities: cfg.Capabilities,
				Requires:     cfg.Requires,
			},
		},
	}
}

func (w *wasmPlugin) isStopped() bool {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()
	return w.stopped
}

// stop retires this generation: an in-flight call is cancelled via its
// context, then the runtime (and its cached compiled module) is closed.
func (w *wasmPlugin) stop() {
	w.stateMu.Lock()
	w.stopped = true
	cancel := w.cancel
	w.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.clearInstanceLocked()
	if w.runtime != nil {
		_ = w.runtime.Close(context.Background())
		w.runtime = nil
		w.compiled = nil
		w.wasiOn = false
		w.catOn = false
	}
}

func (w *wasmPlugin) clearInstanceLocked() {
	w.stopIdleTimerLocked()
	if w.mod != nil {
		_ = w.mod.Close(context.Background())
		w.mod = nil
	}
}

func (w *wasmPlugin) idleTTL() time.Duration {
	if w.idleTTLOverride > 0 {
		return w.idleTTLOverride
	}
	return wasmPluginDefaultIdleTTL
}

func (w *wasmPlugin) softMemLimit() uint32 {
	if w.softMemLimitOverride > 0 {
		return w.softMemLimitOverride
	}
	return wasmPluginSoftMemLimitBytes
}

func (w *wasmPlugin) stopIdleTimerLocked() {
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
}

func (w *wasmPlugin) armIdleTimerLocked() {
	w.stopIdleTimerLocked()
	if !w.cfg.Stateful || w.mod == nil || w.isStopped() {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(w.idleTTL(), func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.idleTimer != timer {
			return
		}
		w.idleTimer = nil
		w.clearInstanceLocked()
	})
	w.idleTimer = timer
}

func (w *wasmPlugin) setCancel(cancel context.CancelFunc) {
	w.stateMu.Lock()
	w.cancel = cancel
	w.stateMu.Unlock()
}

func (w *wasmPlugin) clearCancel(cancel context.CancelFunc) {
	w.stateMu.Lock()
	if w.cancel != nil {
		// CancelFuncs are not comparable portably; clearing is safe
		// because calls are serialized per generation.
		w.cancel = nil
	}
	w.stateMu.Unlock()
	_ = cancel
}

// ensureInstanceLocked compiles (once per generation) and instantiates the
// guest with WASI mounts and the "cathedral" host module. Caller holds mu.
// Stateless plugins get a fresh instance per call (closed by caller);
// stateful plugins reuse w.mod until recycled by soft memory limit or idle TTL.
func (w *wasmPlugin) ensureInstanceLocked(ctx context.Context) (api.Module, error) {
	if w.cfg.Stateful {
		w.stopIdleTimerLocked()
		if w.mod != nil && !w.mod.IsClosed() {
			return w.mod, nil
		}
		w.mod = nil
	}
	if w.daemon == nil {
		return nil, errors.New("wasm plugin daemon is unavailable")
	}
	cwd, err := w.daemon.pluginWorkingDir(w.cfg.ProjectID)
	if err != nil {
		return nil, err
	}
	dataDir, err := ensurePluginDataDir(w.cfg.PluginID)
	if err != nil {
		return nil, err
	}
	if w.runtime == nil {
		w.runtime = wazero.NewRuntimeWithConfig(
			context.Background(),
			wazero.NewRuntimeConfigInterpreter().
				WithCloseOnContextDone(true).
				WithMemoryLimitPages(wasmPluginMaxMemoryPages),
		)
	}
	if !w.catOn {
		_, err := w.runtime.NewHostModuleBuilder("cathedral").
			NewFunctionBuilder().
			WithFunc(w.hostCall).
			Export("host_call").
			Instantiate(ctx)
		if err != nil {
			return nil, fmt.Errorf("wasm host module: %w", err)
		}
		w.catOn = true
	}
	if !w.wasiOn {
		if _, err := wasi_snapshot_preview1.Instantiate(ctx, w.runtime); err != nil {
			return nil, fmt.Errorf("wasm wasi: %w", err)
		}
		w.wasiOn = true
	}
	if w.compiled == nil {
		modulePath := strings.TrimPrefix(w.cfg.Module, "./")
		resolved, err := resolvePluginAsset(w.cfg.Root, modulePath)
		if err != nil {
			return nil, err
		}
		source, err := os.ReadFile(resolved)
		if err != nil {
			return nil, err
		}
		compiled, err := w.runtime.CompileModule(ctx, source)
		if err != nil {
			return nil, fmt.Errorf("wasm compile: %w", err)
		}
		w.compiled = compiled
	}
	fsConfig := wazero.NewFSConfig().WithDirMount(dataDir, "data")
	workspaceMounted := false
	if cwd != "" {
		if hasCapability(w.cfg.Capabilities, "fs_write") {
			fsConfig = fsConfig.WithDirMount(cwd, "workspace")
			workspaceMounted = true
		} else if hasCapability(w.cfg.Capabilities, "fs_read") {
			fsConfig = fsConfig.WithReadOnlyDirMount(cwd, "workspace")
			workspaceMounted = true
		}
	}
	workspaceEnv := cwd
	if workspaceMounted {
		workspaceEnv = "/workspace"
	}
	config := wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions().
		WithFSConfig(fsConfig).
		WithEnv("CATHEDRAL_PLUGIN_ID", w.cfg.PluginID).
		WithEnv("CATHEDRAL_PROJECT_ID", w.cfg.ProjectID).
		WithEnv("CATHEDRAL_WORKSPACE", workspaceEnv).
		WithEnv("CATHEDRAL_PLUGIN_DATA_DIR", "/data")
	mod, err := w.runtime.InstantiateModule(ctx, w.compiled, config)
	if err != nil {
		return nil, fmt.Errorf("wasm instantiate: %w", err)
	}
	if w.cfg.Stateful {
		w.mod = mod
	}
	return mod, nil
}

// hostCall is the guest-visible `cathedral.host_call` import.
func (w *wasmPlugin) hostCall(ctx context.Context, m api.Module, methodPtr, methodLen, paramsPtr, paramsLen uint32) uint64 {
	packedErr := func(code int, message string) uint64 {
		resp := wasmErrorJSON(code, message)
		return w.writeGuestResponse(ctx, m, resp)
	}
	mem := m.Memory()
	if mem == nil {
		return 0
	}
	methodBytes, ok := mem.Read(methodPtr, methodLen)
	if !ok {
		return packedErr(-32602, "host_call method is outside guest memory")
	}
	paramsBytes, ok := mem.Read(paramsPtr, paramsLen)
	if !ok {
		return packedErr(-32602, "host_call params are outside guest memory")
	}
	method := string(methodBytes)
	params := json.RawMessage(paramsBytes)
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	if !json.Valid(params) {
		return packedErr(-32602, "host_call params are not valid JSON")
	}
	if method == "llm_provider/delta" {
		stream, _ := ctx.Value(providerStreamKey{}).(*providerStream)
		if stream == nil {
			return packedErr(-32001, "no active completion")
		}
		var delta providerDelta
		if json.Unmarshal(params, &delta) != nil {
			return packedErr(-32602, "invalid provider delta")
		}
		stream.emit(delta)
		return w.writeGuestResponse(ctx, m, []byte(`{"result":null}`))
	}
	result, rpcErr := w.proc.handleCallback(method, params)
	var resp []byte
	if rpcErr != nil {
		resp = wasmErrorJSON(rpcErr.Code, rpcErr.Message)
	} else {
		raw, err := json.Marshal(map[string]any{"result": result})
		if err != nil {
			return packedErr(-32603, "host_call result is not encodable")
		}
		resp = raw
	}
	return w.writeGuestResponse(ctx, m, resp)
}

func wasmErrorJSON(code int, message string) []byte {
	raw, err := json.Marshal(map[string]any{
		"error": map[string]any{"code": code, "message": message},
	})
	if err != nil {
		return []byte(`{"error":{"code":-32603,"message":"internal error"}}`)
	}
	return raw
}

func packPtrLen(ptr, length uint32) uint64 {
	return uint64(ptr)<<32 | uint64(length)
}

// writeGuestResponse allocates resp in guest memory via cathedral_alloc and
// returns it packed; 0 (null,0) signals allocation failure to the guest.
func (w *wasmPlugin) writeGuestResponse(ctx context.Context, m api.Module, resp []byte) uint64 {
	ptr, ok := allocGuestBytes(ctx, m, resp)
	if !ok {
		return 0
	}
	return packPtrLen(ptr, uint32(len(resp)))
}

func allocGuestBytes(ctx context.Context, m api.Module, data []byte) (uint32, bool) {
	alloc := m.ExportedFunction("cathedral_alloc")
	if alloc == nil {
		return 0, false
	}
	results, err := alloc.Call(ctx, uint64(len(data)))
	if err != nil || len(results) == 0 {
		return 0, false
	}
	ptr := uint32(results[0])
	if !writeGuestBytes(m, ptr, data) {
		return 0, false
	}
	return ptr, true
}

func writeGuestBytes(m api.Module, ptr uint32, data []byte) bool {
	mem := m.Memory()
	if mem == nil {
		return false
	}
	if mem.Write(ptr, data) {
		return true
	}
	// Grow by whole pages until the range fits (bounded by the guest's
	// declared memory maximum, which Grow reports as failure).
	need := uint64(ptr) + uint64(len(data))
	for uint64(mem.Size()) < need {
		if _, ok := mem.Grow(1); !ok {
			return false
		}
		mem = m.Memory()
		if mem == nil {
			return false
		}
	}
	return mem.Write(ptr, data)
}

func freeGuestBytes(ctx context.Context, m api.Module, ptr, length uint32) {
	if m == nil || m.IsClosed() || length == 0 {
		return
	}
	freeFn := m.ExportedFunction("cathedral_free")
	if freeFn == nil {
		return
	}
	_, _ = freeFn.Call(ctx, uint64(ptr), uint64(length))
}

// call runs one JSON-RPC request into the guest.
func (w *wasmPlugin) call(method, paramsJSON string) (string, error) {
	return w.callContext(context.Background(), method, paramsJSON)
}

// callContext is call with a caller context: the timeout context passed to
// the guest is derived from it, so cancelling the caller interrupts the
// guest call instead of waiting out the per-plugin timeout.
func (w *wasmPlugin) callContext(parentCtx context.Context, method, paramsJSON string) (string, error) {
	parentCtx = ffiCallContext(parentCtx)
	if strings.TrimSpace(method) == "" {
		return "", errors.New("plugin wasm method is required")
	}
	if strings.TrimSpace(paramsJSON) == "" {
		paramsJSON = "{}"
	}
	if !json.Valid([]byte(paramsJSON)) {
		return "", errors.New("plugin wasm params are not valid JSON")
	}
	timeoutMS := w.cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = wasmPluginDefaultTimeoutMS
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.isStopped() {
		return "", errors.New("wasm plugin generation is retired")
	}
	ctx, cancel := context.WithTimeout(ffiCallContext(parentCtx), time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	w.setCancel(cancel)
	defer w.clearCancel(cancel)

	mod, err := w.ensureInstanceLocked(ctx)
	if err != nil {
		return "", err
	}
	if !w.cfg.Stateful {
		defer func() { _ = mod.Close(context.Background()) }()
	}
	alloc := mod.ExportedFunction("cathedral_alloc")
	callFn := mod.ExportedFunction("cathedral_call")
	if alloc == nil || callFn == nil {
		return "", errors.New("wasm guest does not export cathedral_alloc/cathedral_call")
	}
	methodPtr, ok := allocGuestBytes(ctx, mod, []byte(method))
	if !ok {
		return "", errors.New("wasm guest allocation failed for method")
	}
	paramsPtr, ok := allocGuestBytes(ctx, mod, []byte(paramsJSON))
	if !ok {
		if w.cfg.Stateful {
			freeGuestBytes(ctx, mod, methodPtr, uint32(len(method)))
		}
		return "", errors.New("wasm guest allocation failed for params")
	}
	results, err := callFn.Call(ctx,
		uint64(methodPtr), uint64(len(method)),
		uint64(paramsPtr), uint64(len(paramsJSON)),
	)
	if err != nil {
		// A timed-out / cancelled guest is closed by wazero; drop the
		// instance so the next call re-instantiates cleanly.
		if w.cfg.Stateful {
			w.clearInstanceLocked()
		}
		if errors.Is(parentCtx.Err(), context.Canceled) {
			return "", fmt.Errorf("plugin wasm %s cancelled: %w", method, parentCtx.Err())
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("plugin wasm %s timed out after %dms", method, timeoutMS)
		}
		return "", fmt.Errorf("plugin wasm %s failed: %w", method, err)
	}
	if len(results) == 0 {
		if w.cfg.Stateful {
			w.clearInstanceLocked()
		}
		return "", errors.New("wasm guest returned no result")
	}
	packed := results[0]
	respPtr, respLen := uint32(packed>>32), uint32(packed)
	mem := mod.Memory()
	if mem == nil {
		return "", errors.New("wasm guest has no memory")
	}
	respBytes, ok := mem.Read(respPtr, respLen)
	if !ok {
		return "", errors.New("wasm guest response is outside guest memory")
	}
	// Copy: the guest slice is a live view and the instance may be closed or reused.
	resp := append([]byte(nil), respBytes...)
	if w.cfg.Stateful {
		freeGuestBytes(ctx, mod, methodPtr, uint32(len(method)))
		freeGuestBytes(ctx, mod, paramsPtr, uint32(len(paramsJSON)))
		freeGuestBytes(ctx, mod, respPtr, respLen)
		if mem.Size() > w.softMemLimit() {
			w.clearInstanceLocked()
		} else {
			w.armIdleTimerLocked()
		}
	}
	return decodeWasmResponse(resp)
}

func decodeWasmResponse(resp []byte) (string, error) {
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *pluginRPCError `json:"error"`
	}
	if err := json.Unmarshal(resp, &envelope); err != nil {
		return "", fmt.Errorf("wasm guest returned invalid JSON: %w", err)
	}
	if envelope.Error != nil {
		return "", fmt.Errorf("plugin error %d: %s", envelope.Error.Code, envelope.Error.Message)
	}
	if envelope.Result != nil {
		return string(envelope.Result), nil
	}
	// Lenient fallback: a bare JSON value is treated as the result.
	return string(resp), nil
}

// ============================================================================
// Pool (mirrors pluginPool): configure retires changed generations.
// ============================================================================

type wasmPool struct {
	daemon     *cathedralDaemon
	mu         sync.Mutex
	entries    map[string]*wasmPlugin
	configs    map[string]wasmLaunchConfig
	configErrs map[string]error
	closed     bool
}

func newWasmPool(d *cathedralDaemon) *wasmPool {
	return &wasmPool{
		daemon:     d,
		entries:    map[string]*wasmPlugin{},
		configs:    map[string]wasmLaunchConfig{},
		configErrs: map[string]error{},
	}
}

func (d *cathedralDaemon) wasmPool() *wasmPool {
	if d == nil {
		return nil
	}
	d.wasmMu.Lock()
	defer d.wasmMu.Unlock()
	if d.wasmPlugins == nil {
		d.wasmPlugins = newWasmPool(d)
	}
	return d.wasmPlugins
}

func (p *wasmPool) configure(cfg wasmLaunchConfig, cfgErr error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	key := cfg.key()
	old := p.entries[key]
	same := cfgErr == nil && p.configErrs[key] == nil &&
		p.configs[key].key() == key && sameWasmLaunch(p.configs[key], cfg)
	if same {
		if old == nil {
			p.entries[key] = newWasmPlugin(p.daemon, cfg)
		}
		p.mu.Unlock()
		return
	}
	p.configs[key] = cfg
	p.configErrs[key] = cfgErr
	delete(p.entries, key)
	p.mu.Unlock()
	if old != nil {
		old.stop()
	}
}

func (p *wasmPool) admit(projectID, pluginID string) (*wasmPlugin, error) {
	projectID = strings.TrimSpace(projectID)
	pluginID = strings.TrimSpace(pluginID)
	key := projectID + "\x00" + pluginID
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("wasm plugin pool is shut down")
	}
	if p.daemon == nil || p.daemon.store == nil {
		return nil, errors.New("wasm plugin daemon store is unavailable")
	}
	enabled, err := p.daemon.store.pluginEnabled(pluginID)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, fmt.Errorf("plugin %s is not enabled", pluginID)
	}
	cfg, ok := p.configs[key]
	if !ok {
		return nil, fmt.Errorf("plugin %s wasm is not configured", pluginID)
	}
	if cfgErr := p.configErrs[key]; cfgErr != nil {
		return nil, cfgErr
	}
	entry := p.entries[key]
	if entry == nil || entry.isStopped() {
		entry = newWasmPlugin(p.daemon, cfg)
		p.entries[key] = entry
	}
	return entry, nil
}

func (p *wasmPool) hasConfig(projectID, pluginID string) bool {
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

func (p *wasmPool) status(projectID, pluginID string) string {
	if p == nil {
		return "stopped"
	}
	p.mu.Lock()
	cfgErr := p.configErrs[projectID+"\x00"+pluginID]
	entry := p.entries[projectID+"\x00"+pluginID]
	p.mu.Unlock()
	if cfgErr != nil {
		return "error"
	}
	if entry == nil || entry.isStopped() {
		return "stopped"
	}
	entry.mu.Lock()
	running := entry.mod != nil && !entry.mod.IsClosed()
	entry.mu.Unlock()
	if running {
		return "running"
	}
	return "stopped"
}

func (p *wasmPool) stopPlugin(pluginID string) {
	if p == nil {
		return
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return
	}
	suffix := "\x00" + pluginID
	p.mu.Lock()
	targets := make([]*wasmPlugin, 0, 1)
	for key, entry := range p.entries {
		if strings.HasSuffix(key, suffix) {
			targets = append(targets, entry)
			delete(p.entries, key)
		}
	}
	for key := range p.configs {
		if strings.HasSuffix(key, suffix) {
			delete(p.configs, key)
			delete(p.configErrs, key)
		}
	}
	p.mu.Unlock()
	for _, entry := range targets {
		entry.stop()
	}
}

func (p *wasmPool) stopAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	targets := make([]*wasmPlugin, 0, len(p.entries))
	for key, entry := range p.entries {
		targets = append(targets, entry)
		delete(p.entries, key)
		delete(p.configs, key)
		delete(p.configErrs, key)
	}
	p.mu.Unlock()
	for _, entry := range targets {
		entry.stop()
	}
}

func (d *cathedralDaemon) stopWasmPlugins() {
	if pool := d.wasmPool(); pool != nil {
		pool.stopAll()
	}
}

// callWasmPlugin is the service/call fallback for wasm targets configured
// in this daemon (stdio targets keep using pluginPool).
func (d *cathedralDaemon) callWasmPlugin(projectID, pluginID, method string, params json.RawMessage) (string, error) {
	pool := d.wasmPool()
	entry, err := pool.admit(projectID, pluginID)
	if err != nil {
		return "", err
	}
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	return entry.call(method, string(params))
}

// ============================================================================
// FFI entry points
// ============================================================================

func ffiPluginWasmConfigure(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	projectVal := rec.Get("project_id")
	pluginVal := rec.Get("plugin_id")
	rootVal := rec.Get("root")
	moduleVal := rec.Get("module_path")
	statefulVal := rec.Get("stateful")
	timeoutVal := rec.Get("timeout_ms")
	capsVal := rec.Get("capabilities")
	requiresVal := rec.Get("requires")
	d := takeDaemon(daemonVal)
	cfg, err := validateWasmLaunchConfig(
		flickrt.AsString(projectVal),
		flickrt.AsString(pluginVal),
		flickrt.AsString(rootVal),
		flickrt.AsString(moduleVal),
		int(flickrt.AsInt(timeoutVal)),
	)
	cfg.Stateful = flickrt.AsBool(statefulVal)
	cfg.Capabilities = stringsFromList(capsVal)
	cfg.Requires = normalizePluginRequires(stringsFromList(requiresVal))
	d.wasmPool().configure(cfg, err)
	return flickrt.Unit
}

func ffiPluginWasmCall(ctx context.Context, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	projectVal := rec.Get("project_id")
	pluginVal := rec.Get("plugin_id")
	methodVal := rec.Get("method")
	paramsVal := rec.Get("params")
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	pool := d.wasmPool()
	if pool == nil {
		return nil, errors.New("wasm plugin pool is not available")
	}
	entry, err := pool.admit(flickrt.AsString(projectVal), flickrt.AsString(pluginVal))
	if err != nil {
		return nil, err
	}
	result, err := entry.callContext(ctx, flickrt.AsString(methodVal), flickrt.AsString(paramsVal))
	if err != nil {
		return nil, err
	}
	return result, nil
}

func ffiPluginWasmStop(_ *flickrt.Fiber, daemonVal, pluginVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if pool := d.wasmPool(); pool != nil {
		pool.stopPlugin(flickrt.AsString(pluginVal))
	}
	return flickrt.Unit
}

func ffiPluginWasmStopAll(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if pool := d.wasmPool(); pool != nil {
		pool.stopAll()
	}
	return flickrt.Unit
}
