package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Minimal hand-rolled WASM binary builder for the guests under test.
// Only the instructions these guests need are encoded; no external wasm
// compiler is involved.
// ---------------------------------------------------------------------------

func wasmULEB(n uint32) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			return out
		}
	}
}

func wasmSLEB(n int64) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7 // arithmetic shift for int64
		sign := b & 0x40
		if (n == 0 && sign == 0) || (n == -1 && sign != 0) {
			out = append(out, b)
			return out
		}
		out = append(out, b|0x80)
	}
}

func wasmSection(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, wasmULEB(uint32(len(payload)))...)
	out = append(out, payload...)
	return out
}

func wasmVec(items [][]byte) []byte {
	out := wasmULEB(uint32(len(items)))
	for _, item := range items {
		out = append(out, item...)
	}
	return out
}

func wasmName(s string) []byte {
	out := wasmULEB(uint32(len(s)))
	return append(out, s...)
}

func wasmFuncType(params, results []byte) []byte {
	out := []byte{0x60}
	out = append(out, wasmULEB(uint32(len(params)))...)
	out = append(out, params...)
	out = append(out, wasmULEB(uint32(len(results)))...)
	out = append(out, results...)
	return out
}

const (
	wtI32 = 0x7f
	wtI64 = 0x7e
)

func wasmI32Const(n int32) []byte { return append([]byte{0x41}, wasmSLEB(int64(n))...) }
func wasmI64Const(n int64) []byte { return append([]byte{0x42}, wasmSLEB(n)...) }
func wasmLocalGet(i uint32) []byte {
	return append([]byte{0x20}, wasmULEB(i)...)
}
func wasmLocalSet(i uint32) []byte {
	return append([]byte{0x21}, wasmULEB(i)...)
}
func wasmGlobalGet(i uint32) []byte {
	return append([]byte{0x23}, wasmULEB(i)...)
}
func wasmGlobalSet(i uint32) []byte {
	return append([]byte{0x24}, wasmULEB(i)...)
}
func wasmCall(f uint32) []byte     { return append([]byte{0x10}, wasmULEB(f)...) }
func wasmDrop() []byte             { return []byte{0x1a} }
func wasmEqz() []byte              { return []byte{0x45} }
func wasmI32Eq() []byte            { return []byte{0x46} }
func wasmI32Add() []byte           { return []byte{0x6a} }
func wasmBlock(result byte) []byte { return []byte{0x02, result} }
func wasmLoop(result byte) []byte  { return []byte{0x03, result} }
func wasmIf(result byte) []byte    { return []byte{0x04, result} }
func wasmElse() []byte             { return []byte{0x05} }
func wasmEnd() []byte              { return []byte{0x0b} }
func wasmBr(i uint32) []byte       { return append([]byte{0x0c}, wasmULEB(i)...) }
func wasmBrIf(i uint32) []byte     { return append([]byte{0x0d}, wasmULEB(i)...) }
func wasmUnreachable() []byte      { return []byte{0x00} }
func wasmExtendI32U() []byte       { return []byte{0xad} }
func wasmI64Shl() []byte           { return []byte{0x86} }
func wasmI64Or() []byte            { return []byte{0x84} }
func wasmI32Load() []byte          { return []byte{0x28, 0x00, 0x00} }
func wasmI32Store8() []byte        { return []byte{0x3a, 0x00, 0x00} }
func wasmMemoryCopy() []byte       { return []byte{0xfc, 0x0a, 0x00, 0x00} }

func wasmConcat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// wasmLocals encodes a locals vector from (count, valtype) groups.
func wasmLocals(groups ...[2]byte) []byte {
	out := wasmULEB(uint32(len(groups)))
	for _, g := range groups {
		out = append(out, wasmULEB(uint32(g[0]))...)
		out = append(out, g[1])
	}
	return out
}

func wasmBody(locals []byte, instrs []byte) []byte {
	code := append(append([]byte{}, locals...), instrs...)
	code = append(code, 0x0b)
	return append(wasmULEB(uint32(len(code))), code...)
}

// wasmPackedConst returns (ptr << 32) | length for a static response.
func wasmPackedConst(ptr, length int32) []byte {
	return wasmConcat(
		wasmI32Const(ptr), wasmExtendI32U(),
		wasmI64Const(32), wasmI64Shl(),
		wasmI32Const(length), wasmExtendI32U(),
		wasmI64Or(),
	)
}

type wasmImportSpec struct {
	module, name string
	typeIdx      uint32
}

type wasmExportSpec struct {
	name string
	kind byte
	idx  uint32
}

type wasmDataSeg struct {
	offset int32
	data   []byte
}

type wasmModuleSpec struct {
	types        [][]byte
	imports      []wasmImportSpec
	funcTypes    []uint32
	extraGlobals [][]byte
	exports      []wasmExportSpec
	bodies       [][]byte
	data         []wasmDataSeg
}

func assembleWasmModule(spec wasmModuleSpec) []byte {
	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	out = append(out, wasmSection(1, wasmVec(spec.types))...)
	if len(spec.imports) > 0 {
		var items [][]byte
		for _, imp := range spec.imports {
			item := wasmName(imp.module)
			item = append(item, wasmName(imp.name)...)
			item = append(item, 0x00)
			item = append(item, wasmULEB(imp.typeIdx)...)
			items = append(items, item)
		}
		out = append(out, wasmSection(2, wasmVec(items))...)
	}
	var fnItems [][]byte
	for _, t := range spec.funcTypes {
		fnItems = append(fnItems, wasmULEB(t))
	}
	out = append(out, wasmSection(3, wasmVec(fnItems))...)
	// Memory 0: limits flags=1, min 1, max 10 pages.
	memory := []byte{0x01, 0x01, 0x0a}
	out = append(out, wasmSection(5, wasmVec([][]byte{memory}))...)
	// Global 0: mutable i32 bump pointer starting at 1024.
	global := []byte{wtI32, 0x01}
	global = append(global, wasmI32Const(1024)...)
	global = append(global, 0x0b)
	globals := append([][]byte{global}, spec.extraGlobals...)
	out = append(out, wasmSection(6, wasmVec(globals))...)
	var expItems [][]byte
	for _, e := range spec.exports {
		item := wasmName(e.name)
		item = append(item, e.kind)
		item = append(item, wasmULEB(e.idx)...)
		expItems = append(expItems, item)
	}
	out = append(out, wasmSection(7, wasmVec(expItems))...)
	out = append(out, wasmSection(10, wasmVec(spec.bodies))...)
	if len(spec.data) > 0 {
		var items [][]byte
		for _, seg := range spec.data {
			item := []byte{0x00}
			item = append(item, wasmI32Const(seg.offset)...)
			item = append(item, 0x0b)
			item = append(item, wasmULEB(uint32(len(seg.data)))...)
			item = append(item, seg.data...)
			items = append(items, item)
		}
		out = append(out, wasmSection(11, wasmVec(items))...)
	}
	return out
}

const (
	wasmTypeAlloc    = 0
	wasmTypeCall     = 1
	wasmTypePathOpen = 2
	wasmTypeFdWrite  = 3
)

func wasmAllocBody() []byte {
	// (func $alloc (param i32) (result i32) (local i32)
	//   local.set 1 = global; global += param; global.set; local.get 1)
	instrs := wasmConcat(
		wasmGlobalGet(0), wasmLocalSet(1),
		wasmGlobalGet(0), wasmLocalGet(0), wasmI32Add(), wasmGlobalSet(0),
		wasmLocalGet(1),
	)
	return wasmBody(wasmLocals([2]byte{1, wtI32}), instrs)
}

func wasmBaseTypes() [][]byte {
	return [][]byte{
		wasmFuncType([]byte{wtI32}, []byte{wtI32}),
		wasmFuncType([]byte{wtI32, wtI32, wtI32, wtI32}, []byte{wtI64}),
		wasmFuncType([]byte{wtI32, wtI32, wtI32, wtI32, wtI32, wtI64, wtI64, wtI32, wtI32}, []byte{wtI32}),
		wasmFuncType([]byte{wtI32, wtI32, wtI32, wtI32}, []byte{wtI32}),
	}
}

const (
	wasmEchoToolsPtr = 8200
	wasmEchoHTTPPtr  = 9000
	wasmEchoErrPtr   = 9800
)

var (
	wasmEchoToolsResp = `{"result":{"tools":[{"name":"echo-tool"}]}}`
	wasmEchoHTTPResp  = `{"result":{"ok":true,"path":"/x"}}`
	wasmEchoErrResp   = `{"error":{"code":-32601,"message":"unknown method"}}`
)

// echo module: cathedral_call answers by method length.
func wasmEchoModule() []byte {
	instrs := wasmConcat(
		wasmLocalGet(1), wasmI32Const(10), wasmI32Eq(),
		wasmIf(wtI64),
		wasmPackedConst(wasmEchoToolsPtr, int32(len(wasmEchoToolsResp))),
		wasmElse(),
		wasmLocalGet(1), wasmI32Const(11), wasmI32Eq(),
		wasmIf(wtI64),
		wasmPackedConst(wasmEchoHTTPPtr, int32(len(wasmEchoHTTPResp))),
		wasmElse(),
		wasmPackedConst(wasmEchoErrPtr, int32(len(wasmEchoErrResp))),
		wasmEnd(),
		wasmEnd(),
	)
	return assembleWasmModule(wasmModuleSpec{
		types:     wasmBaseTypes(),
		funcTypes: []uint32{wasmTypeAlloc, wasmTypeCall},
		exports: []wasmExportSpec{
			{"memory", 0x02, 0},
			{"cathedral_alloc", 0x00, 0},
			{"cathedral_call", 0x00, 1},
		},
		bodies: [][]byte{wasmAllocBody(), wasmBody(wasmLocals(), instrs)},
		data: []wasmDataSeg{
			{wasmEchoToolsPtr, []byte(wasmEchoToolsResp)},
			{wasmEchoHTTPPtr, []byte(wasmEchoHTTPResp)},
			{wasmEchoErrPtr, []byte(wasmEchoErrResp)},
		},
	})
}

// infinite-loop module: cathedral_call never returns.
func wasmLoopModule() []byte {
	instrs := wasmConcat(
		wasmBlock(0x40), wasmLoop(0x40),
		wasmI32Const(0), wasmBrIf(1), wasmBr(0),
		wasmEnd(), wasmEnd(),
		wasmUnreachable(),
	)
	return assembleWasmModule(wasmModuleSpec{
		types:     wasmBaseTypes(),
		funcTypes: []uint32{wasmTypeAlloc, wasmTypeCall},
		exports: []wasmExportSpec{
			{"memory", 0x02, 0},
			{"cathedral_alloc", 0x00, 0},
			{"cathedral_call", 0x00, 1},
		},
		bodies: [][]byte{wasmAllocBody(), wasmBody(wasmLocals(), instrs)},
	})
}

const (
	wasmHostKVSetMethodPtr = 9000
	wasmHostKVSetParamsPtr = 9100
	wasmHostKVGetMethodPtr = 9200
	wasmHostKVGetParamsPtr = 9300
	wasmHostLLMMethodPtr   = 9400
	wasmHostLLMParamsPtr   = 9500
)

var (
	wasmHostKVSetParams = `{"key":"greet","value":"hi"}`
	wasmHostKVGetParams = `{"key":"greet"}`
	wasmHostLLMParams   = `{"provider":"fake","model":"fake-default","messages":[{"role":"user","content":"hello"}]}`
)

// hostcall module: imports cathedral.host_call; method_len 3 ("llm") forwards
// an llm/complete call, anything else does kv/set then returns kv/get.
func wasmHostCallModule() []byte {
	allocIdx := uint32(1) // defined funcs follow the one import
	hostIdx := uint32(0)
	llmCall := wasmConcat(
		wasmI32Const(int32(len("llm/complete"))), wasmCall(allocIdx), wasmLocalSet(4),
		wasmLocalGet(4), wasmI32Const(wasmHostLLMMethodPtr), wasmI32Const(int32(len("llm/complete"))), wasmMemoryCopy(),
		wasmI32Const(int32(len(wasmHostLLMParams))), wasmCall(allocIdx), wasmLocalSet(5),
		wasmLocalGet(5), wasmI32Const(wasmHostLLMParamsPtr), wasmI32Const(int32(len(wasmHostLLMParams))), wasmMemoryCopy(),
		wasmLocalGet(4), wasmI32Const(int32(len("llm/complete"))), wasmLocalGet(5), wasmI32Const(int32(len(wasmHostLLMParams))), wasmCall(hostIdx),
	)
	kvSet := wasmConcat(
		wasmI32Const(int32(len("kv/set"))), wasmCall(allocIdx), wasmLocalSet(4),
		wasmLocalGet(4), wasmI32Const(wasmHostKVSetMethodPtr), wasmI32Const(int32(len("kv/set"))), wasmMemoryCopy(),
		wasmI32Const(int32(len(wasmHostKVSetParams))), wasmCall(allocIdx), wasmLocalSet(5),
		wasmLocalGet(5), wasmI32Const(wasmHostKVSetParamsPtr), wasmI32Const(int32(len(wasmHostKVSetParams))), wasmMemoryCopy(),
		wasmLocalGet(4), wasmI32Const(int32(len("kv/set"))), wasmLocalGet(5), wasmI32Const(int32(len(wasmHostKVSetParams))), wasmCall(hostIdx), wasmDrop(),
	)
	kvGet := wasmConcat(
		wasmI32Const(int32(len("kv/get"))), wasmCall(allocIdx), wasmLocalSet(4),
		wasmLocalGet(4), wasmI32Const(wasmHostKVGetMethodPtr), wasmI32Const(int32(len("kv/get"))), wasmMemoryCopy(),
		wasmI32Const(int32(len(wasmHostKVGetParams))), wasmCall(allocIdx), wasmLocalSet(5),
		wasmLocalGet(5), wasmI32Const(wasmHostKVGetParamsPtr), wasmI32Const(int32(len(wasmHostKVGetParams))), wasmMemoryCopy(),
		wasmLocalGet(4), wasmI32Const(int32(len("kv/get"))), wasmLocalGet(5), wasmI32Const(int32(len(wasmHostKVGetParams))), wasmCall(hostIdx),
	)
	root := wasmConcat(
		wasmLocalGet(1), wasmI32Const(3), wasmI32Eq(),
		wasmIf(wtI64),
		llmCall,
		wasmElse(),
		kvSet, kvGet,
		wasmEnd(),
	)
	return assembleWasmModule(wasmModuleSpec{
		types:     wasmBaseTypes(),
		imports:   []wasmImportSpec{{"cathedral", "host_call", wasmTypeCall}},
		funcTypes: []uint32{wasmTypeAlloc, wasmTypeCall},
		exports: []wasmExportSpec{
			{"memory", 0x02, 0},
			{"cathedral_alloc", 0x00, 1},
			{"cathedral_call", 0x00, 2},
		},
		bodies: [][]byte{
			wasmAllocBody(),
			wasmBody(wasmLocals([2]byte{2, wtI32}), root),
		},
		data: []wasmDataSeg{
			{wasmHostKVSetMethodPtr, []byte("kv/set")},
			{wasmHostKVSetParamsPtr, []byte(wasmHostKVSetParams)},
			{wasmHostKVGetMethodPtr, []byte("kv/get")},
			{wasmHostKVGetParamsPtr, []byte(wasmHostKVGetParams)},
			{wasmHostLLMMethodPtr, []byte("llm/complete")},
			{wasmHostLLMParamsPtr, []byte(wasmHostLLMParams)},
		},
	})
}

const (
	wasmWASIPathPtr   = 8000
	wasmWASITextPtr   = 8020
	wasmWASIResultPtr = 8100
	wasmWasIIOVPtr    = 8110
	wasmWASINPtr      = 8130
	wasmWASIOKPtr     = 8200
	wasmWASIErrPtr    = 8300
)

var (
	wasmWASIPath    = "probe.txt"
	wasmWASIText    = "mounted"
	wasmWASIOKResp  = `{"result":{"ok":true}}`
	wasmWASIErrResp = `{"error":{"code":-32603,"message":"wasi failed"}}`
)

// wasi module: path_open("/data/probe.txt", creat) + fd_write("mounted").
func wasmWASIModule() []byte {
	instrs := wasmConcat(
		wasmI32Const(3), wasmI32Const(0),
		wasmI32Const(wasmWASIPathPtr), wasmI32Const(int32(len(wasmWASIPath))),
		wasmI32Const(1), // oflags: creat
		wasmI64Const(-1), wasmI64Const(-1),
		wasmI32Const(0), wasmI32Const(wasmWASIResultPtr),
		wasmCall(0), wasmLocalSet(4),
		wasmLocalGet(4), wasmEqz(),
		wasmIf(wtI64),
		wasmI32Const(wasmWASIResultPtr), wasmI32Load(), wasmLocalSet(5),
		wasmLocalGet(5), wasmI32Const(wasmWasIIOVPtr), wasmI32Const(1), wasmI32Const(wasmWASINPtr),
		wasmCall(1), wasmLocalSet(4),
		wasmLocalGet(4), wasmEqz(),
		wasmIf(wtI64),
		wasmPackedConst(wasmWASIOKPtr, int32(len(wasmWASIOKResp))),
		wasmElse(),
		wasmPackedConst(wasmWASIErrPtr, int32(len(wasmWASIErrResp))),
		wasmEnd(),
		wasmElse(),
		wasmPackedConst(wasmWASIErrPtr, int32(len(wasmWASIErrResp))),
		wasmEnd(),
	)
	iov := make([]byte, 8)
	binary.LittleEndian.PutUint32(iov[0:4], wasmWASITextPtr)
	binary.LittleEndian.PutUint32(iov[4:8], uint32(len(wasmWASIText)))
	return assembleWasmModule(wasmModuleSpec{
		types: wasmBaseTypes(),
		imports: []wasmImportSpec{
			{"wasi_snapshot_preview1", "path_open", wasmTypePathOpen},
			{"wasi_snapshot_preview1", "fd_write", wasmTypeFdWrite},
		},
		funcTypes: []uint32{wasmTypeAlloc, wasmTypeCall},
		exports: []wasmExportSpec{
			{"memory", 0x02, 0},
			{"cathedral_alloc", 0x00, 2},
			{"cathedral_call", 0x00, 3},
		},
		bodies: [][]byte{
			wasmAllocBody(),
			wasmBody(wasmLocals([2]byte{2, wtI32}), instrs),
		},
		data: []wasmDataSeg{
			{wasmWASIPathPtr, []byte(wasmWASIPath)},
			{wasmWASITextPtr, []byte(wasmWASIText)},
			{wasmWasIIOVPtr, iov},
			{wasmWASIOKPtr, []byte(wasmWASIOKResp)},
			{wasmWASIErrPtr, []byte(wasmWASIErrResp)},
		},
	})
}

// ---------------------------------------------------------------------------
// Test harness
// ---------------------------------------------------------------------------

func wasmTestSetup(t *testing.T, caps []string, timeoutMS int, module []byte) (*wasmPlugin, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := newCheckpointTestStore(t)
	for _, ddl := range []string{
		`CREATE TABLE plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL DEFAULT 0 )`,
		`CREATE TABLE plugin_kv ( plugin_id TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, updated_at TEXT NOT NULL DEFAULT '', PRIMARY KEY(plugin_id, key) )`,
	} {
		if _, err := store.db.Exec(ddl); err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('wasm-demo', 1)`); err != nil {
		t.Fatalf("seed enabled: %v", err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "plugin.wasm"), module, 0o644); err != nil {
		t.Fatal(err)
	}
	d := &cathedralDaemon{
		store:        store,
		hub:          newWSHub(),
		workspaceDir: root,
	}
	cfg, err := validateWasmLaunchConfig("", "wasm-demo", root, "plugin.wasm", timeoutMS)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Capabilities = caps
	pool := d.wasmPool()
	pool.configure(cfg, nil)
	entry, err := pool.admit("", "wasm-demo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.stopAll() })
	dataDir := filepath.Join(home, ".cathedral", "plugin-data", "wasm-demo")
	return entry, root, dataDir
}

func TestWasmPluginEchoToolsAndHTTP(t *testing.T) {
	entry, _, _ := wasmTestSetup(t, nil, 15000, wasmEchoModule())

	out, err := entry.call("tools/list", "{}")
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	if !strings.Contains(out, "echo-tool") {
		t.Fatalf("tools/list result = %s, want echo-tool", out)
	}

	out, err = entry.call("http/handle", `{"path":"/x"}`)
	if err != nil {
		t.Fatalf("http/handle: %v", err)
	}
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("http/handle result = %s, want ok:true", out)
	}

	_, err = entry.call("nope", "{}")
	if err == nil || !strings.Contains(err.Error(), "plugin error -32601") {
		t.Fatalf("unknown method err = %v, want plugin error -32601", err)
	}
}

func TestWasmPluginHostCallKVAndLLMGate(t *testing.T) {
	entry, _, _ := wasmTestSetup(t, nil, 15000, wasmHostCallModule())

	out, err := entry.call("test", "{}")
	if err != nil {
		t.Fatalf("kv roundtrip: %v", err)
	}
	if !strings.Contains(out, `"value":"hi"`) {
		t.Fatalf("kv roundtrip result = %s, want value hi", out)
	}

	// llm/complete without the llm capability must hit the same -32001
	// gate as stdio plugins (handleCallback).
	_, err = entry.call("llm", "{}")
	if err == nil || !strings.Contains(err.Error(), "plugin error -32001") || !strings.Contains(err.Error(), "llm denied") {
		t.Fatalf("llm gate err = %v, want plugin error -32001 llm denied", err)
	}
}

func TestWasmPluginTimeoutCancelsLoop(t *testing.T) {
	entry, _, _ := wasmTestSetup(t, nil, 250, wasmLoopModule())
	start := time.Now()
	_, err := entry.call("tools/list", "{}")
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("loop err = %v, want timed out", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("timeout took %v, want prompt cancellation", elapsed)
	}
	// The closed instance is discarded: a second call also times out
	// cleanly instead of failing on a closed module.
	if _, err := entry.call("tools/list", "{}"); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("second loop err = %v, want timed out", err)
	}
}

func TestWasmPluginDataDirMountedAtData(t *testing.T) {
	entry, _, dataDir := wasmTestSetup(t, nil, 15000, wasmWASIModule())
	out, err := entry.call("test", "{}")
	if err != nil {
		t.Fatalf("wasi call: %v", err)
	}
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("wasi result = %s, want ok:true", out)
	}
	content, err := os.ReadFile(filepath.Join(dataDir, "probe.txt"))
	if err != nil {
		t.Fatalf("probe file in data dir: %v", err)
	}
	if string(content) != "mounted" {
		t.Fatalf("probe content = %q, want mounted", content)
	}
}

const (
	wasmCounterRespPtr = 8400
	wasmCounterResp    = `{"result":{"n":0,"f":0}}`
)

// counter module: Global 1 counts calls, Global 2 counts cathedral_free calls,
// and cathedral_call patches the single-digit counters into wasmCounterResp.
func wasmCounterModule() []byte {
	typeFree := uint32(4)
	types := append(wasmBaseTypes(), wasmFuncType([]byte{wtI32, wtI32}, nil))
	zeroGlobal := func() []byte {
		g := []byte{wtI32, 0x01}
		g = append(g, wasmI32Const(0)...)
		return append(g, 0x0b)
	}
	freeInstrs := wasmConcat(
		wasmGlobalGet(2), wasmI32Const(1), wasmI32Add(), wasmGlobalSet(2),
	)
	callInstrs := wasmConcat(
		wasmGlobalGet(1), wasmI32Const(1), wasmI32Add(), wasmGlobalSet(1),
		wasmI32Const(wasmCounterRespPtr+15), wasmGlobalGet(1), wasmI32Const('0'), wasmI32Add(), wasmI32Store8(),
		wasmI32Const(wasmCounterRespPtr+21), wasmGlobalGet(2), wasmI32Const('0'), wasmI32Add(), wasmI32Store8(),
		wasmPackedConst(wasmCounterRespPtr, int32(len(wasmCounterResp))),
	)
	return assembleWasmModule(wasmModuleSpec{
		types:        types,
		funcTypes:    []uint32{wasmTypeAlloc, wasmTypeCall, typeFree},
		extraGlobals: [][]byte{zeroGlobal(), zeroGlobal()},
		exports: []wasmExportSpec{
			{"memory", 0x02, 0},
			{"cathedral_alloc", 0x00, 0},
			{"cathedral_call", 0x00, 1},
			{"cathedral_free", 0x00, 2},
		},
		bodies: [][]byte{
			wasmAllocBody(),
			wasmBody(wasmLocals(), callInstrs),
			wasmBody(wasmLocals(), freeInstrs),
		},
		data: []wasmDataSeg{
			{wasmCounterRespPtr, []byte(wasmCounterResp)},
		},
	})
}

func TestWasmPluginStatelessByDefault(t *testing.T) {
	entry, _, _ := wasmTestSetup(t, nil, 15000, wasmCounterModule())
	if entry.cfg.Stateful {
		t.Fatalf("expected stateful=false by default")
	}

	out1, err := entry.call("ping", "{}")
	if err != nil {
		t.Fatalf("call 1: %v", err)
	}
	if out1 != `{"n":1,"f":0}` {
		t.Fatalf("call 1 = %s, want {\"n\":1,\"f\":0}", out1)
	}
	if entry.mod != nil {
		t.Fatalf("stateless plugin must not retain mod between calls")
	}
	if entry.compiled == nil {
		t.Fatalf("stateless plugin should keep compiled module cached")
	}

	out2, err := entry.call("ping", "{}")
	if err != nil {
		t.Fatalf("call 2: %v", err)
	}
	if out2 != `{"n":1,"f":0}` {
		t.Fatalf("call 2 = %s, want fresh instance {\"n\":1,\"f\":0}", out2)
	}
}

func TestWasmPluginStatefulReuseFreeRecycleAndIdleTTL(t *testing.T) {
	entry, _, _ := wasmTestSetup(t, nil, 15000, wasmCounterModule())
	entry.cfg.Stateful = true

	// Call 1 + Call 2 reuse the warm instance and invoke optional cathedral_free (3 buffers/call).
	out1, err := entry.call("ping", "{}")
	if err != nil || out1 != `{"n":1,"f":0}` {
		t.Fatalf("call 1 = (%q, %v), want ({\"n\":1,\"f\":0}, nil)", out1, err)
	}
	if entry.mod == nil {
		t.Fatalf("stateful plugin should keep warm mod between calls")
	}
	out2, err := entry.call("ping", "{}")
	if err != nil || out2 != `{"n":2,"f":3}` {
		t.Fatalf("call 2 = (%q, %v), want ({\"n\":2,\"f\":3}, nil)", out2, err)
	}

	// High-water soft memory limit recycles the instance immediately after call 3.
	entry.softMemLimitOverride = 1
	out3, err := entry.call("ping", "{}")
	if err != nil || out3 != `{"n":3,"f":6}` {
		t.Fatalf("call 3 = (%q, %v), want ({\"n\":3,\"f\":6}, nil)", out3, err)
	}
	if entry.mod != nil {
		t.Fatalf("expected high-water soft limit to recycle mod")
	}

	// Call 4 gets a fresh instance; then idle TTL recycles it after 40ms.
	entry.softMemLimitOverride = 0
	entry.idleTTLOverride = 40 * time.Millisecond
	out4, err := entry.call("ping", "{}")
	if err != nil || out4 != `{"n":1,"f":0}` {
		t.Fatalf("call 4 = (%q, %v), want ({\"n\":1,\"f\":0}, nil)", out4, err)
	}
	time.Sleep(120 * time.Millisecond)
	out5, err := entry.call("ping", "{}")
	if err != nil || out5 != `{"n":1,"f":0}` {
		t.Fatalf("call 5 after idle TTL = (%q, %v), want ({\"n\":1,\"f\":0}, nil)", out5, err)
	}
}
