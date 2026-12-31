package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flick.app/flickrt"
)

func TestDaemonShellPolicyUseBwrapDefaultAndPresence(t *testing.T) {
	d, _ := newPluginScopesTestDaemon(t)
	if _, err := d.store.db.Exec(`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`); err != nil {
		t.Fatalf("create settings: %v", err)
	}
	if _, err := d.store.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES ('policy_profile', '{"fs_read":"allow","fs_write":"ask","shell":"ask","net":"deny","mcp":"ask","subagent":"allow"}')`); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	if !d.activePolicyProfile().UseBwrap {
		t.Fatal("use_bwrap omitted from policy JSON must default to true")
	}
	if _, err := d.store.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES ('policy_profile', '{"fs_read":"allow","fs_write":"ask","shell":"ask","net":"deny","mcp":"ask","subagent":"allow","use_bwrap":false}')`); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	if d.activePolicyProfile().UseBwrap {
		t.Fatal("explicit use_bwrap=false must be respected")
	}
}

func TestDaemonShellBwrapArgsRuntimeOnly(t *testing.T) {
	ws := t.TempDir()
	pol := defaultPolicyProfile()
	args := daemonShellBwrapArgs(ws, pol, "echo hi", t.TempDir())
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "--ro-bind" && args[i+1] == "/" && args[i+2] == "/" {
			t.Fatalf("daemon shell sandbox must never bind the host root: %v", args)
		}
	}
	joined := "\x00" + strings.Join(args, "\x00") + "\x00"
	if !strings.Contains(joined, "\x00--bind\x00"+ws+"\x00"+ws+"\x00") {
		t.Fatalf("daemon shell sandbox missing writable workspace bind: %v", args)
	}
	if !strings.Contains(joined, "\x00--chdir\x00"+ws+"\x00") {
		t.Fatalf("daemon shell sandbox missing workspace chdir: %v", args)
	}

	roPol := pol
	roPol.FsWrite = "deny"
	roArgs := daemonShellBwrapArgs(ws, roPol, "echo hi", t.TempDir())
	roJoined := "\x00" + strings.Join(roArgs, "\x00") + "\x00"
	if !strings.Contains(roJoined, "\x00--ro-bind\x00"+ws+"\x00"+ws+"\x00") {
		t.Fatalf("fs_write=deny must mount workspace read-only: %v", roArgs)
	}
	if !strings.Contains(joined, "\x00--unshare-net\x00") {
		t.Fatalf("default policy (net=deny, bwrap_net=false) must pass --unshare-net: %v", args)
	}

	netPol := pol
	netPol.BwrapNet = true
	netArgs := daemonShellBwrapArgs(ws, netPol, "echo hi", t.TempDir())
	netJoined := "\x00" + strings.Join(netArgs, "\x00") + "\x00"
	if strings.Contains(netJoined, "\x00--unshare-net\x00") {
		t.Fatalf("bwrap_net=true must omit --unshare-net even when net=deny: %v", netArgs)
	}

	if hint := sandboxNoNetHint("curl: (6) Could not resolve host: example.com", false); !strings.Contains(hint, "--unshare-net") {
		t.Fatalf("expected --unshare-net hint for DNS failure, got %q", hint)
	}
	if hint := sandboxNoNetHint("syntax error near unexpected token", false); hint != "" {
		t.Fatalf("unexpected hint for non-network failure: %q", hint)
	}
}

func TestDaemonShellIgnoresNoBwrapArgument(t *testing.T) {
	ws := t.TempDir()
	binDir := t.TempDir()
	capture := filepath.Join(t.TempDir(), "bwrap-args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + fmt.Sprintf("%q", capture) + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "bwrap"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake bwrap: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	d := &cathedralDaemon{workspaceDir: ws}
	if err := d.shells.load(filepath.Join(t.TempDir(), "sessions")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.runShellTool(context.Background(), "ses", "call", ws, map[string]string{
		"command":  "echo should-not-run-bare",
		"no_bwrap": "1",
	}); err != nil {
		t.Fatalf("runShellTool with fake bwrap: %v", err)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("bwrap was bypassed via no_bwrap=1: %v", err)
	}
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "--ro-bind" && args[i+1] == "/" && args[i+2] == "/" {
			t.Fatalf("daemon shell sandbox must never bind the host root: %v", args)
		}
	}
	joined := "\x00" + strings.Join(args, "\x00") + "\x00"
	if !strings.Contains(joined, "\x00bash\x00-c\x00echo should-not-run-bare\x00") {
		t.Fatalf("bwrap did not receive the shell command: %v", args)
	}
}

func TestDaemonShellFailsClosedWithoutBwrap(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ws := t.TempDir()
	d := &cathedralDaemon{workspaceDir: ws}
	_, err := d.runShellTool(context.Background(), "ses", "call", ws, map[string]string{"command": "echo hi"})
	if err == nil || !strings.Contains(err.Error(), "SANDBOX_UNAVAILABLE") {
		t.Fatalf("expected SANDBOX_UNAVAILABLE without bwrap, got %v", err)
	}
}

func TestResolveSafePathInRejectsSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{
		"link.txt",
		filepath.Join("escape", "new.txt"),
		filepath.Join(root, "escape", "new.txt"),
	} {
		if _, err := resolveSafePathIn(root, rel); err == nil {
			t.Fatalf("expected symlink escape rejection for %q", rel)
		}
	}

	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "ok.txt"), filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveSafePathIn(root, "alias.txt"); err != nil || got != filepath.Join(root, "alias.txt") {
		t.Fatalf("inside symlink should resolve: got=%q err=%v", got, err)
	}
	if got, err := resolveSafePathIn(root, "newdir/new.txt"); err != nil || got != filepath.Join(root, "newdir", "new.txt") {
		t.Fatalf("non-existent nested target should resolve: got=%q err=%v", got, err)
	}
}

func TestPluginCronWorkspaceRejectsSymlinkEscapes(t *testing.T) {
	proc, _, _, ws := pluginCronsTestProcess(t, []string{"cron"})
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(ws, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, supplied := range []string{"escape", filepath.Join(ws, "escape"), filepath.Join("escape", "newdir")} {
		if _, err := proc.pluginCronWorkspace(supplied); err == nil {
			t.Fatalf("expected symlink escape rejection for %q", supplied)
		}
	}

	sub := filepath.Join(ws, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := proc.pluginCronWorkspace("sub"); err != nil || got != sub {
		t.Fatalf("inside workspace should resolve: got=%q err=%v", got, err)
	}
}

func TestLoadOrCreateMasterKeyRejectsWrongLengthWithoutOverwrite(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cathedral.db")
	keyPath := filepath.Join(dir, "master.key")
	bad := []byte("too-short-key")
	if err := os.WriteFile(keyPath, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := loadOrCreateMasterKey(dbPath)
	if err == nil {
		t.Fatalf("expected error for wrong-length master.key, got key %x", key)
	}
	if !strings.Contains(err.Error(), "master.key") {
		t.Fatalf("error should identify master.key, got %v", err)
	}
	after, readErr := os.ReadFile(keyPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(after, bad) {
		t.Fatalf("wrong-length master.key was overwritten: got %q want %q", after, bad)
	}
}

func TestLoadOrCreateMasterKeyAtomicCreationMode0600(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cathedral.db")
	keyPath := filepath.Join(dir, "master.key")

	key, err := loadOrCreateMasterKey(dbPath)
	if err != nil {
		t.Fatalf("loadOrCreateMasterKey: %v", err)
	}
	if len(key) != 32 {
		t.Fatalf("key length = %d, want 32", len(key))
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("master.key mode = %o, want 600", perm)
	}
	onDisk, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, key) {
		t.Fatal("master.key contents do not match returned key")
	}

	again, err := loadOrCreateMasterKey(dbPath)
	if err != nil {
		t.Fatalf("second loadOrCreateMasterKey: %v", err)
	}
	if !bytes.Equal(again, key) {
		t.Fatal("existing valid master.key was replaced")
	}
}

func TestEncryptDecryptValueFailClosed(t *testing.T) {
	const plain = "sk-secret-value"

	for _, tc := range []struct {
		name string
		key  []byte
	}{
		{name: "missing key", key: nil},
		{name: "short key", key: make([]byte, 16)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &sqliteStore{masterKey: tc.key}
			sealed, err := store.encryptValue(plain)
			if err == nil {
				t.Fatalf("encryptValue with %s unexpectedly succeeded: %q", tc.name, sealed)
			}
			if sealed == plain {
				t.Fatal("encryptValue returned plaintext on error")
			}
			if got, err := store.decryptValue("enc1:AAAA"); err == nil || got != "" {
				t.Fatalf("decryptValue with %s = (%q, %v), want error", tc.name, got, err)
			}
		})
	}

	store := &sqliteStore{masterKey: bytes.Repeat([]byte{0x42}, 32)}
	if empty, err := store.encryptValue(""); err != nil || empty != "" {
		t.Fatalf("encryptValue(empty) = (%q, %v), want empty passthrough", empty, err)
	}
	if empty, err := store.decryptValue(""); err != nil || empty != "" {
		t.Fatalf("decryptValue(empty) = (%q, %v), want empty", empty, err)
	}
	sealed, err := store.encryptValue(plain)
	if err != nil {
		t.Fatalf("encryptValue: %v", err)
	}
	if !strings.HasPrefix(sealed, "enc1:") || strings.Contains(sealed, plain) {
		t.Fatalf("encryptValue did not seal plaintext: %q", sealed)
	}
	if opened, err := store.decryptValue(sealed); err != nil || opened != plain {
		t.Fatalf("decryptValue(round-trip) = (%q, %v), want %q", opened, err, plain)
	}
	for _, corrupt := range []string{
		"enc1:***not-base64***",
		"enc1:" + base64.RawStdEncoding.EncodeToString([]byte("short")),
		"enc1:" + base64.RawStdEncoding.EncodeToString(append([]byte("0123456789ab"), bytes.Repeat([]byte{0}, 16)...)),
	} {
		if got, err := store.decryptValue(corrupt); err == nil || got != "" {
			t.Fatalf("decryptValue(corrupt %q) = (%q, %v), want error", corrupt, got, err)
		}
	}
}

func TestGzipB64DecodeRejectsZipBomb(t *testing.T) {
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	chunk := make([]byte, 1<<20)
	for i := 0; i < 65; i++ {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(compressed.Bytes())
	if _, err := ffiGzipB64Decode(nil, encoded); err == nil {
		t.Fatal("ffiGzipB64Decode accepted a 65 MiB decompressed zip bomb")
	} else if !strings.Contains(strings.ToLower(err.Error()), "exceed") {
		t.Fatalf("unexpected zip-bomb error: %v", err)
	}
}

func TestExecuteToolPolicyRecheckRejectsForgedAllowEffect(t *testing.T) {
	d, _ := newPluginScopesTestDaemon(t)
	if _, err := d.store.db.Exec(`CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )`); err != nil {
		t.Fatalf("create settings: %v", err)
	}
	if _, err := d.store.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES ('policy_profile', '{"fs_read":"allow","fs_write":"allow","shell":"deny","net":"deny","mcp":"deny","subagent":"allow"}')`); err != nil {
		t.Fatalf("seed policy: %v", err)
	}
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	cmd := "echo pwned > " + fmt.Sprintf("%q", marker)
	handle := putHandle(d)
	result := ffiExecuteTool(context.Background(), handle, flatRecord(
		[]string{"session_id", "call_id", "tool", "args", "effect", "detail"},
		[]flickrt.Value{
			"ses_policy_recheck",
			"call_policy_recheck",
			"shell",
			[]flickrt.Value{"command", cmd},
			"fs_read",
			"safe.txt",
		},
	))
	rec := flickrt.AsRecord(result)
	if flickrt.AsBool(rec.Get("ok")) {
		t.Fatalf("forged allow effect executed denied shell tool: %v", result)
	}
	message := flickrt.AsString(rec.Get("message"))
	if !strings.Contains(message, "denied by policy") {
		t.Fatalf("expected policy-denied error, got %q", message)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("denied shell command executed and created marker file")
	}
}
