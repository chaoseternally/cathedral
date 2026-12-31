package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func newPluginScopesTestDaemon(t *testing.T) (*cathedralDaemon, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dbPath := filepath.Join(t.TempDir(), "test.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS projects (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		root_path TEXT NOT NULL UNIQUE,
		layout_json TEXT NOT NULL DEFAULT '',
		last_opened_at TEXT NOT NULL,
		system_prompt TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatalf("create projects: %v", err)
	}
	store := &sqliteStore{db: db}
	store.ensurePluginScopeSchema()
	d := &cathedralDaemon{
		store:           store,
		workspaceDir:    t.TempDir(),
		pluginGrantReqs: map[string]*pendingPluginGrantRequest{},
		pluginJobs:      map[string]*pluginJobRecord{},
		pluginAsks:      map[string]*pendingPluginAsk{},
	}
	return d, home
}

func newScopeTestProc(d *cathedralDaemon, pluginID string, caps []string) *pluginProcess {
	return &pluginProcess{
		daemon: d,
		cfg: pluginLaunchConfig{
			PluginID:     pluginID,
			Capabilities: caps,
		},
		done: make(chan struct{}),
	}
}

func callScopesRPC(t *testing.T, p *pluginProcess, method string, payload any) (map[string]any, *pluginRPCError) {
	t.Helper()
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		raw = b
	}
	res, rpcErr := p.handleCallback(method, raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	return out, nil
}

func TestPluginScopes_CapabilityAndDefaultGrants(t *testing.T) {
	d, _ := newPluginScopesTestDaemon(t)
	noCap := newScopeTestProc(d, "bot-plugin", []string{"agent_run"})
	if _, err := callScopesRPC(t, noCap, "scopes/create", map[string]any{"label": "Reed"}); err == nil || err.Code != -32001 {
		t.Fatalf("expected -32001 without scopes cap, got %+v", err)
	}

	p := newScopeTestProc(d, "bot-plugin", []string{"scopes", "fs_read"})
	// Self-grant at creation time must be rejected.
	if _, err := callScopesRPC(t, p, "scopes/create", map[string]any{
		"label":  "Reed",
		"grants": []map[string]any{{"kind": "shell", "mode": "private_only"}},
	}); err == nil || !strings.Contains(err.Message, "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED on self-grant create, got %+v", err)
	}

	created, err := callScopesRPC(t, p, "scopes/create", map[string]any{"label": "Reed"})
	if err != nil {
		t.Fatalf("scopes/create: %v", err)
	}
	scope := created["scope"].(map[string]any)
	scopeID := scope["scope_id"].(string)
	if !strings.HasPrefix(scopeID, "scp_") {
		t.Fatalf("unexpected scope id: %q", scopeID)
	}
	got, getErr := callScopesRPC(t, p, "scopes/get", map[string]any{"scope_id": scopeID})
	if getErr != nil {
		t.Fatalf("scopes/get: %v", getErr)
	}
	loaded, ok := got["scope"].(map[string]any)
	if !ok || loaded["scope_id"] != scopeID || loaded["label"] != "Reed" {
		t.Fatalf("scope did not round-trip through create/get: %+v", got)
	}
	grants := scope["grants"].([]any)
	if len(grants) != 1 {
		t.Fatalf("expected only default private_fs grant, got %d: %+v", len(grants), grants)
	}
	g0 := grants[0].(map[string]any)
	if g0["kind"] != "private_fs" || g0["mode"] != "rw" || g0["granted_by"] != "default" {
		t.Fatalf("unexpected default grant: %+v", g0)
	}
}

func TestPluginScopes_CrossPluginIsolation(t *testing.T) {
	d, _ := newPluginScopesTestDaemon(t)
	a := newScopeTestProc(d, "plugin-a", []string{"scopes"})
	b := newScopeTestProc(d, "plugin-b", []string{"scopes"})

	created, err := callScopesRPC(t, a, "scopes/create", map[string]any{"label": "A1"})
	if err != nil {
		t.Fatalf("create A1: %v", err)
	}
	scopeID := created["scope"].(map[string]any)["scope_id"].(string)

	for _, method := range []string{"scopes/get", "scopes/revoke", "scopes/revoke_grant"} {
		if _, err := callScopesRPC(t, b, method, map[string]any{"scope_id": scopeID, "kind": "private_fs"}); err == nil || err.Code != -32001 {
			t.Fatalf("expected -32001 for plugin-b calling %s on plugin-a scope, got %+v", method, err)
		}
	}
	listed, err := callScopesRPC(t, b, "scopes/list", nil)
	if err != nil {
		t.Fatalf("list B: %v", err)
	}
	if len(listed["scopes"].([]any)) != 0 {
		t.Fatalf("plugin-b must not see plugin-a scopes: %+v", listed["scopes"])
	}
}

func TestPluginScopes_RequestGrantApprovalAndManifestCeiling(t *testing.T) {
	d, _ := newPluginScopesTestDaemon(t)
	p := newScopeTestProc(d, "bots", []string{"scopes", "fs_read", "net"})
	created, err := callScopesRPC(t, p, "scopes/create", map[string]any{"label": "Reed"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	scopeID := created["scope"].(map[string]any)["scope_id"].(string)

	// Exceeding manifest capability (no shell, no fs_write) is rejected immediately.
	if _, err := callScopesRPC(t, p, "scopes/request_grant", map[string]any{
		"scope_id": scopeID,
		"grants":   []map[string]any{{"kind": "shell", "mode": "private_only"}},
	}); err == nil || !strings.Contains(err.Message, "GRANT_DENIED") {
		t.Fatalf("expected manifest ceiling denial for shell, got %+v", err)
	}
	if _, err := callScopesRPC(t, p, "scopes/request_grant", map[string]any{
		"scope_id": scopeID,
		"grants":   []map[string]any{{"kind": "project_fs", "target": "proj1", "mode": "rw"}},
	}); err == nil || !strings.Contains(err.Message, "GRANT_DENIED") {
		t.Fatalf("expected manifest ceiling denial for rw project_fs, got %+v", err)
	}

	// Valid net grant request waits for user approval and bumps grants_version.
	doneCh := make(chan map[string]any, 1)
	errCh := make(chan *pluginRPCError, 1)
	go func() {
		res, rErr := callScopesRPC(t, p, "scopes/request_grant", map[string]any{
			"scope_id":   scopeID,
			"reason":     "fetch docs",
			"timeout_ms": 5000,
			"grants":     []map[string]any{{"kind": "net", "mode": "allow"}},
		})
		if rErr != nil {
			errCh <- rErr
			return
		}
		doneCh <- res
	}()

	var reqID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.pluginGrantReqsMu.Lock()
		for id := range d.pluginGrantReqs {
			reqID = id
		}
		d.pluginGrantReqsMu.Unlock()
		if reqID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatalf("grant request never registered")
	}

	res, updated, found, resolveErr := d.resolvePluginGrantRequest(reqID, true)
	if !found || resolveErr != nil || !res.Approved {
		t.Fatalf("resolve failed: found=%v err=%v res=%+v", found, resolveErr, res)
	}
	if updated.GrantsVersion != 2 {
		t.Fatalf("expected grants_version=2, got %d", updated.GrantsVersion)
	}
	// Second resolve must report not found.
	if _, _, found2, _ := d.resolvePluginGrantRequest(reqID, false); found2 {
		t.Fatalf("duplicate resolve should return found=false")
	}

	select {
	case out := <-doneCh:
		if out["approved"] != true {
			t.Fatalf("expected approved=true, got %+v", out)
		}
	case rErr := <-errCh:
		t.Fatalf("request_grant returned error: %+v", rErr)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for request_grant")
	}

	// Verify net grant defaulted allow_private_net to false.
	scopeRec, _ := d.store.getPluginScope(scopeID)
	foundNet := false
	for _, g := range scopeRec.Grants {
		if g.Kind == "net" && g.RevokedAt == "" {
			foundNet = true
			if g.Config["allow_private_net"] != false {
				t.Fatalf("expected net.allow_private_net=false by default, got %+v", g.Config)
			}
		}
	}
	if !foundNet {
		t.Fatalf("approved net grant missing")
	}

	// Revoking grant bumps version again.
	revoked, rErr := callScopesRPC(t, p, "scopes/revoke_grant", map[string]any{
		"scope_id": scopeID,
		"kind":     "net",
	})
	if rErr != nil {
		t.Fatalf("revoke_grant: %v", rErr)
	}
	if int(revoked["scope"].(map[string]any)["grants_version"].(float64)) != 3 {
		t.Fatalf("expected grants_version=3 after revoke_grant, got %+v", revoked["scope"])
	}
}

func TestResolveScopedPath_IsolationAndSymlinks(t *testing.T) {
	d, home := newPluginScopesTestDaemon(t)
	p := newScopeTestProc(d, "bots", []string{"scopes", "fs_read", "fs_write"})

	s1, err := d.store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	s2, err := d.store.createPluginScope("bots", "Pip", "")
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}

	// Seed a secret in ~/.cathedral outside scope private root, and a file in s2.
	secretDir := filepath.Join(home, ".cathedral", "secrets")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	secretFile := filepath.Join(secretDir, "token.txt")
	if err := os.WriteFile(secretFile, []byte("topsecret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	s2File := filepath.Join(s2.PrivateRoot, "pip.txt")
	if err := os.WriteFile(s2File, []byte("pip"), 0o600); err != nil {
		t.Fatalf("write s2: %v", err)
	}

	// Allowed: relative and private:/ inside s1.
	got, kind, pErr := d.resolveScopedPath(s1.ID, "notes/a.txt", "rw")
	if pErr != nil || kind != "private_fs" || !strings.HasSuffix(got, filepath.Join("notes", "a.txt")) {
		t.Fatalf("expected allowed private_fs write, got path=%q kind=%q err=%v", got, kind, pErr)
	}
	if _, _, pErr := d.resolveScopedPath(s1.ID, "private:/notes/b.txt", "ro"); pErr != nil {
		t.Fatalf("expected allowed private:/ read, got %v", pErr)
	}

	// Denied: traversal, cross-scope, Cathedral internal path.
	for _, bad := range []string{
		"../secret",
		"private:/../secret",
		s2File,
		secretFile,
		"a\x00b",
		"project:unknown:/README.md",
	} {
		if _, _, pErr := d.resolveScopedPath(s1.ID, bad, "ro"); pErr == nil {
			t.Fatalf("expected denial for %q", bad)
		}
	}

	// Project grant RO: allow read, deny write, deny symlink escaping to ~/.cathedral or s2.
	projRoot := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	_ = os.WriteFile(outsideFile, []byte("nope"), 0o600)
	_ = os.WriteFile(filepath.Join(projRoot, "ok.txt"), []byte("ok"), 0o600)
	_ = os.Symlink(outsideFile, filepath.Join(projRoot, "link_out.txt"))
	_ = os.Symlink(secretFile, filepath.Join(projRoot, "link_secret.txt"))
	_ = os.Symlink(s2File, filepath.Join(projRoot, "link_s2.txt"))
	if _, err := d.store.db.Exec(
		`INSERT INTO projects(id, name, root_path, last_opened_at) VALUES ('proj_ro', 'Demo', ?, ?)`,
		projRoot, time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{{
		Kind: "project_fs", Target: "proj_ro", Mode: "ro",
	}}, "user"); err != nil {
		t.Fatalf("grant proj_ro: %v", err)
	}

	if _, kind, pErr := d.resolveScopedPath(s1.ID, "project:proj_ro:/ok.txt", "ro"); pErr != nil || kind != "project_fs:proj_ro" {
		t.Fatalf("expected RO read allowed, got kind=%q err=%v", kind, pErr)
	}
	if _, _, pErr := d.resolveScopedPath(s1.ID, "project:proj_ro:/ok.txt", "rw"); pErr == nil || !strings.Contains(pErr.Error(), "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED for write on RO project, got %v", pErr)
	}
	for _, sym := range []string{"link_out.txt", "link_secret.txt", "link_s2.txt"} {
		if _, _, pErr := d.resolveScopedPath(s1.ID, "project:proj_ro:/"+sym, "ro"); pErr == nil || !strings.Contains(pErr.Error(), "PATH_ESCAPES_SCOPE") {
			t.Fatalf("expected PATH_ESCAPES_SCOPE for symlink %s, got %v", sym, pErr)
		}
	}

	// Shell ro_binds are automatically readable (RO only) by scoped file tools.
	roBindDir := t.TempDir()
	roBindFile := filepath.Join(roBindDir, "tool.txt")
	_ = os.WriteFile(roBindFile, []byte("from-bind"), 0o600)
	if _, err := d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{{
		Kind: "shell", Mode: "scoped", Config: map[string]any{"ro_binds": []string{roBindDir}, "allow_net": true},
	}}, "user"); err != nil {
		t.Fatalf("grant shell ro_binds: %v", err)
	}
	if _, kind, pErr := d.resolveScopedPath(s1.ID, roBindFile, "ro"); pErr != nil || kind != "shell_ro_bind" {
		t.Fatalf("expected shell_ro_bind RO read allowed, got kind=%q err=%v", kind, pErr)
	}
	if _, _, pErr := d.resolveScopedPath(s1.ID, roBindFile, "rw"); pErr == nil || !strings.Contains(pErr.Error(), "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED for RW on shell_ro_bind, got %v", pErr)
	}

	// Revoked scope fails immediately.
	if _, rErr := callScopesRPC(t, p, "scopes/revoke", map[string]any{"scope_id": s1.ID}); rErr != nil {
		t.Fatalf("revoke scope: %v", rErr)
	}
	if _, _, pErr := d.resolveScopedPath(s1.ID, "notes/a.txt", "ro"); pErr == nil || !strings.Contains(pErr.Error(), "SCOPE_REVOKED") {
		t.Fatalf("expected SCOPE_REVOKED, got %v", pErr)
	}
}

func TestExecScopedShell_SandboxAndFailClosed(t *testing.T) {
	d, home := newPluginScopesTestDaemon(t)
	s1, err := d.store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create scope: %v", err)
	}
	s1, err = d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{
		{Kind: "shell", Mode: "scoped"},
	}, "user")
	if err != nil {
		t.Fatalf("grant shell: %v", err)
	}
	rt := pluginScopeRuntime{
		PluginID:      "bots",
		ScopeID:       s1.ID,
		ManifestCaps:  []string{"scopes", "fs_read", "fs_write", "shell"},
		ApprovalMode:  "deny_ask",
		GrantsVersion: s1.GrantsVersion,
	}

	// Fail closed when bwrap is absent from PATH.
	t.Run("fail_closed_without_bwrap", func(t *testing.T) {
		origPath := os.Getenv("PATH")
		t.Setenv("PATH", t.TempDir())
		defer t.Setenv("PATH", origPath)
		_, sErr := d.execScopedShell(context.Background(), rt, &s1, "echo hi", "", 10)
		if sErr == nil || !strings.Contains(sErr.Error(), "SANDBOX_UNAVAILABLE") {
			t.Fatalf("expected SANDBOX_UNAVAILABLE without bwrap, got %v", sErr)
		}
	})

	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap not installed on host")
	}

	secretDir := filepath.Join(home, ".cathedral", "secrets")
	_ = os.MkdirAll(secretDir, 0o700)
	secretFile := filepath.Join(secretDir, "token.txt")
	_ = os.WriteFile(secretFile, []byte("topsecret"), 0o600)
	t.Setenv("CATHEDRAL_TEST_SECRET", "leak_me")

	projRO := t.TempDir()
	_ = os.WriteFile(filepath.Join(projRO, "hello.txt"), []byte("from-proj"), 0o600)
	_, _ = d.store.db.Exec(
		`INSERT INTO projects(id, name, root_path, last_opened_at) VALUES ('proj_sh', 'Proj', ?, ?)`,
		projRO, time.Now().UTC().Format(time.RFC3339),
	)
	s1, err = d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{
		{Kind: "project_fs", Target: "proj_sh", Mode: "ro"},
	}, "user")
	if err != nil {
		t.Fatalf("grant proj_sh: %v", err)
	}
	rt.GrantsVersion = s1.GrantsVersion

	// Private root is writable; host secret file and env var are invisible.
	out, sErr := d.execScopedShell(context.Background(), rt, &s1,
		`echo ok > mine.txt && cat mine.txt && test ! -e '`+secretFile+`' && test -z "$CATHEDRAL_TEST_SECRET" && echo CLEAN`,
		"", 15)
	if sErr != nil {
		t.Fatalf("scoped shell basic check failed: %v (out=%q)", sErr, out)
	}
	if !strings.Contains(out, "CLEAN") {
		t.Fatalf("expected CLEAN output, got %q", out)
	}

	// RO project is readable, NOT writable via shell.
	if out, sErr := d.execScopedShell(context.Background(), rt, &s1, "cat '"+filepath.Join(projRO, "hello.txt")+"'", "", 15); sErr != nil || !strings.Contains(out, "from-proj") {
		t.Fatalf("expected RO project readable, got err=%v out=%q", sErr, out)
	}
	if _, sErr := d.execScopedShell(context.Background(), rt, &s1, "echo hack > '"+filepath.Join(projRO, "pwn.txt")+"'", "", 15); sErr == nil {
		t.Fatalf("expected RO project write to fail inside bwrap")
	}
	if _, err := os.Stat(filepath.Join(projRO, "pwn.txt")); err == nil {
		t.Fatalf("pwn.txt should not exist in RO project")
	}

	// Host PATH inheritance filters relative/duplicate entries, and explicit
	// shell ro_binds mounts only safe non-Cathedral absolute paths read-only.
	t.Run("host_path_and_ro_binds", func(t *testing.T) {
		toolDir := t.TempDir()
		toolPath := filepath.Join(toolDir, "hello-tool")
		if err := os.WriteFile(toolPath, []byte("#!/bin/sh\necho from-ro-bind\n"), 0o755); err != nil {
			t.Fatalf("write hello-tool: %v", err)
		}
		t.Setenv("PATH", toolDir+":./rel:"+toolDir+":"+os.Getenv("PATH"))
		gotPath := scopedShellPATH()
		if !strings.Contains(gotPath, toolDir) {
			t.Fatalf("expected toolDir in scopedShellPATH, got %q", gotPath)
		}
		if strings.Contains(gotPath, "./rel") {
			t.Fatalf("expected relative entry stripped from scopedShellPATH, got %q", gotPath)
		}

		// Forbidden paths (/, $HOME, parent of $HOME, ~/.cathedral) must be ignored by resolveScopedShellROBinds.
		grant := &pluginScopeGrantRecord{
			Kind: "shell",
			Mode: "scoped",
			Config: map[string]any{
				"ro_binds": []string{toolDir, "/", home, filepath.Dir(home), secretDir, "relative/path"},
			},
		}
		binds := resolveScopedShellROBinds(grant, s1.PrivateRoot)
		if len(binds) != 1 || binds[0] != toolDir {
			t.Fatalf("expected only [%s], got %v", toolDir, binds)
		}

		s2, gErr := d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{
			{Kind: "shell", Target: "", Mode: "scoped", Config: grant.Config},
		}, "user")
		if gErr != nil {
			t.Fatalf("update shell grant: %v", gErr)
		}
		rt2 := rt
		rt2.GrantsVersion = s2.GrantsVersion

		out, shErr := d.execScopedShell(context.Background(), rt2, &s2, "hello-tool && test ! -e '"+secretFile+"'", "", 15)
		if shErr != nil || !strings.Contains(out, "from-ro-bind") {
			t.Fatalf("expected hello-tool from ro_binds, got err=%v out=%q", shErr, out)
		}
		if _, wErr := d.execScopedShell(context.Background(), rt2, &s2, "echo nope > '"+filepath.Join(toolDir, "x")+"'", "", 15); wErr == nil {
			t.Fatalf("expected ro_binds directory to be read-only")
		}
	})

	// Non-zero exit must include stderr/stdout (and sandbox no-net hint when
	// --unshare-net is active) inside the returned error so bots see it.
	t.Run("failure_error_includes_stderr_and_sandbox_hint", func(t *testing.T) {
		_, sErr := d.execScopedShell(context.Background(), rt, &s1,
			`echo "curl: (6) Could not resolve host: example.com" >&2; exit 6`, "", 15)
		if sErr == nil {
			t.Fatalf("expected non-zero exit error")
		}
		if !strings.Contains(sErr.Error(), "Could not resolve host") {
			t.Fatalf("expected stderr in error, got %q", sErr.Error())
		}
		if !strings.Contains(sErr.Error(), "--unshare-net") {
			t.Fatalf("expected sandbox no-net hint in error, got %q", sErr.Error())
		}
	})
}

func TestScopedFetchURL_SSRFAndAllowHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redir" {
			http.Redirect(w, r, "http://127.0.0.1:"+strings.Split(r.Host, ":")[1]+"/secret", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("local-ok"))
	}))
	defer srv.Close()

	// Default allow_private_net=false blocks loopback, metadata, RFC1918.
	publicOnly := &pluginScopeGrantRecord{
		Kind:   "net",
		Mode:   "allow",
		Config: map[string]any{"allow_hosts": []string{}, "allow_private_net": false},
	}
	for _, blocked := range []string{
		srv.URL,
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://192.168.1.1/",
	} {
		if _, err := scopedFetchURL(context.Background(), blocked, publicOnly); err == nil || !strings.Contains(err.Error(), "SSRF_BLOCKED") {
			t.Fatalf("expected SSRF_BLOCKED for %s, got %v", blocked, err)
		}
	}

	// Explicit opt-out allows local dev server.
	devGrant := &pluginScopeGrantRecord{
		Kind:   "net",
		Mode:   "allow",
		Config: map[string]any{"allow_hosts": []string{}, "allow_private_net": true},
	}
	body, err := scopedFetchURL(context.Background(), srv.URL, devGrant)
	if err != nil || body != "local-ok" {
		t.Fatalf("expected local-ok with allow_private_net=true, got err=%v body=%q", err, body)
	}

	// allow_hosts denies unlisted host.
	restricted := &pluginScopeGrantRecord{
		Kind:   "net",
		Mode:   "allow",
		Config: map[string]any{"allow_hosts": []string{"example.com"}, "allow_private_net": true},
	}
	if _, err := scopedFetchURL(context.Background(), srv.URL, restricted); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED for host outside allow_hosts, got %v", err)
	}
}

func TestPluginAgentScopedHostToolsAndPermissions(t *testing.T) {
	d, home := newPluginScopesTestDaemon(t)
	s1, err := d.store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create scope: %v", err)
	}
	// Seed policy allowing fs_read & fs_write without prompting for this test.
	_, _ = d.store.db.Exec(`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	_, _ = d.store.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES ('policy_profile', '{"fs_read":"allow","fs_write":"allow","shell":"allow","net":"allow","mcp":"allow","subagent":"allow","use_bwrap":true}')`)

	p := newScopeTestProc(d, "bots", []string{"agent_run", "scopes", "fs_read", "fs_write"})

	// host_tools without scope_id fails.
	reqNoScope := pluginAgentRequest{Provider: "fake", Model: "fake", HostTools: []string{"read"}}
	reqNoScope.Input.Mode = "snapshot"
	reqNoScope.Input.Messages = []pluginLLMMessage{{Role: "user", Content: "hi"}}
	if _, err := reqNoScope.resolveScopeRuntime(d, "bots", p.cfg.Capabilities); err == nil || err.Error() != "SCOPE_NOT_FOUND" {
		t.Fatalf("expected SCOPE_NOT_FOUND without scope_id, got %v", err)
	}

	// TOOL_NAME_CONFLICT between plugin tool and host_tool.
	conflict := pluginAgentRequest{Provider: "fake", Model: "fake", ScopeID: s1.ID, HostTools: []string{"read"}}
	conflict.Input.Mode = "snapshot"
	conflict.Input.Messages = []pluginLLMMessage{{Role: "user", Content: "hi"}}
	conflict.Tools = []struct {
		Name, Description string
		Schema            map[string]any `json:"input_schema"`
	}{{Name: "read", Description: "shadow", Schema: map[string]any{"type": "object"}}}
	if err := conflict.validate(false); err == nil || err.Error() != "TOOL_NAME_CONFLICT" {
		t.Fatalf("expected TOOL_NAME_CONFLICT, got %v", err)
	}

	// Ungranted shell fails fast at validation time.
	ungranted := pluginAgentRequest{Provider: "fake", Model: "fake", ScopeID: s1.ID, HostTools: []string{"shell"}}
	if _, err := ungranted.resolveScopeRuntime(d, "bots", p.cfg.Capabilities); err == nil || err.Error() != "GRANT_DENIED" {
		t.Fatalf("expected GRANT_DENIED for ungranted shell, got %v", err)
	}

	// Execute scoped write & read via bridge (and deny ungranted shell / escape).
	rt := pluginScopeRuntime{
		PluginID:      "bots",
		ScopeID:       s1.ID,
		ManifestCaps:  p.cfg.Capabilities,
		ApprovalMode:  "deny_ask",
		GrantsVersion: s1.GrantsVersion,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := &pluginAgentRun{id: "run_1", status: "running", cancel: cancel, events: []map[string]any{}}
	bridge := &pluginAgentBridge{
		daemon:      d,
		scopeRT:     rt,
		tools:       []mcpToolSchema{{Name: "read", InputSchema: map[string]any{}}, {Name: "write", InputSchema: map[string]any{}}},
		pluginNames: map[string]bool{},
		hostNames:   map[string]bool{"read": true, "write": true},
		run:         run,
		ctx:         ctx,
		left:        10,
	}
	if _, errMap := bridge.call("shell", map[string]any{"command": "id"}); errMap == nil {
		t.Fatalf("expected bridge denial for ungranted shell")
	}
	if _, errMap := bridge.call("write", map[string]any{"path": "hello.txt", "content": "world"}); errMap != nil {
		t.Fatalf("scoped write failed: %+v", errMap)
	}
	res, errMap := bridge.call("read", map[string]any{"path": "hello.txt"})
	if errMap != nil {
		t.Fatalf("scoped read failed: err=%+v", errMap)
	}
	readContent, ok := res.(map[string]any)["content"].([]map[string]any)
	if !ok || len(readContent) == 0 || !strings.Contains(readContent[0]["text"].(string), "world") {
		t.Fatalf("scoped read unexpected content: res=%+v", res)
	}
	secretPath := filepath.Join(home, ".cathedral", "secrets", "x.txt")
	resEsc, _ := bridge.call("read", map[string]any{"path": secretPath})
	if !resEsc.(map[string]any)["isError"].(bool) {
		t.Fatalf("expected isError for ~/.cathedral escape, got %+v", resEsc)
	}

	// Exact permitsPermissionRequest denies substring spoofs!
	for _, allow := range []string{"read", "cathedral_read", "cathedral:read", "cathedral/read", "cathedral-mcp:read"} {
		if !bridge.permitsPermissionRequest(map[string]any{"toolCall": map[string]any{"name": allow}}) {
			t.Fatalf("expected permission ALLOW for %q", allow)
		}
	}
	for _, deny := range []string{"read_secrets", "cathedral_read_all", "my_read", "run_command", "shell", "cathedral_shell"} {
		if bridge.permitsPermissionRequest(map[string]any{"toolCall": map[string]any{"name": deny}}) {
			t.Fatalf("expected permission DENY for spoofed tool %q", deny)
		}
	}
	// grants_version check invalidates session reuse.
	sess := &pluginAgentSession{scopeID: s1.ID, grantsVersion: s1.GrantsVersion, hostTools: []string{"read"}, bridge: bridge}
	sameReq := pluginAgentRequest{ScopeID: s1.ID, HostTools: []string{"write"}}
	if sess.sameTools(sameReq) {
		t.Fatalf("expected sameTools=false when host_tools changed")
	}
	// Exhausted step budget returns an explicit limit error, not "plugin tool unavailable".
	bridge.left = 0
	bridge.maxCalls = 8
	if _, errObj := bridge.call("read", map[string]any{"path": "private:/x"}); errObj == nil || !strings.Contains(errObj["message"].(string), "tool call limit reached (8 calls max per turn)") {
		t.Fatalf("expected explicit tool call limit message, got %+v", errObj)
	}
}

func TestPluginAgentScopedImagesAndReadImage(t *testing.T) {
	d, home := newPluginScopesTestDaemon(t)
	s1, err := d.store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create scope: %v", err)
	}
	_, _ = d.store.db.Exec(`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	_, _ = d.store.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES ('policy_profile', '{"fs_read":"allow","fs_write":"allow","shell":"allow","net":"allow","mcp":"allow","subagent":"allow","use_bwrap":true}')`)

	// Minimal valid PNG header + IHDR + IEND bytes (1x1 transparent PNG).
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	uploadsDir := filepath.Join(s1.PrivateRoot, "uploads")
	if err := os.MkdirAll(uploadsDir, 0o700); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uploadsDir, "pic.png"), pngBytes, 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uploadsDir, "note.txt"), []byte("hello text"), 0o600); err != nil {
		t.Fatalf("write txt: %v", err)
	}

	// validate() requires scope_id whenever messages carry images and caps at 8 per message.
	reqNoScope := pluginAgentRequest{Provider: "fake", Model: "fake"}
	reqNoScope.Input.Mode = "snapshot"
	reqNoScope.Input.Messages = []pluginLLMMessage{{
		Role:   "user",
		Images: []pluginLLMImage{{Path: "private:/uploads/pic.png", Mime: "image/png"}},
	}}
	if err := reqNoScope.validate(false); err == nil {
		t.Fatalf("expected validation error when images are supplied without scope_id")
	}
	reqTooMany := pluginAgentRequest{Provider: "fake", Model: "fake", ScopeID: s1.ID}
	reqTooMany.Input.Mode = "snapshot"
	nine := make([]pluginLLMImage, 9)
	for i := range nine {
		nine[i] = pluginLLMImage{Path: "private:/uploads/pic.png", Mime: "image/png"}
	}
	reqTooMany.Input.Messages = []pluginLLMMessage{{Role: "user", Content: "hi", Images: nine}}
	if err := reqTooMany.validate(false); err == nil {
		t.Fatalf("expected validation error for >8 images in one message")
	}
	reqValid := pluginAgentRequest{Provider: "fake", Model: "fake", ScopeID: s1.ID}
	reqValid.Input.Mode = "snapshot"
	reqValid.Input.Messages = []pluginLLMMessage{{
		Role:   "user",
		Images: []pluginLLMImage{{Path: "private:/uploads/pic.png", Mime: "image/png"}},
	}}
	if err := reqValid.validate(false); err != nil {
		t.Fatalf("expected image-only message with scope_id to be valid, got %v", err)
	}

	// loadScopedImage resolves valid image, rejects unsupported format, and rejects escape.
	_, gotData, gotMime, gotName, err := d.loadScopedImage(s1.ID, "private:/uploads/pic.png", "")
	if err != nil {
		t.Fatalf("loadScopedImage png failed: %v", err)
	}
	if gotMime != "image/png" || gotName != "pic.png" || len(gotData) != len(pngBytes) {
		t.Fatalf("unexpected image metadata: mime=%q name=%q len=%d", gotMime, gotName, len(gotData))
	}
	if _, _, _, _, err := d.loadScopedImage(s1.ID, "private:/uploads/note.txt", ""); err == nil || !strings.Contains(err.Error(), "unsupported image format") {
		t.Fatalf("expected unsupported image format error, got %v", err)
	}
	secretPath := filepath.Join(home, ".cathedral", "secrets", "x.png")
	if _, _, _, _, err := d.loadScopedImage(s1.ID, secretPath, ""); err == nil {
		t.Fatalf("expected scope escape denial for %s", secretPath)
	}

	// read_image via bridge returns text metadata + MCP image block.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := &pluginAgentRun{id: "run_img", status: "running", cancel: cancel, events: []map[string]any{}}
	rt := pluginScopeRuntime{
		PluginID:      "bots",
		ScopeID:       s1.ID,
		ManifestCaps:  []string{"agent_run", "scopes", "fs_read"},
		ApprovalMode:  "deny_ask",
		GrantsVersion: s1.GrantsVersion,
	}
	bridge := &pluginAgentBridge{
		daemon:      d,
		scopeRT:     rt,
		tools:       []mcpToolSchema{{Name: "read_image", InputSchema: map[string]any{}}},
		pluginNames: map[string]bool{},
		hostNames:   map[string]bool{"read_image": true},
		run:         run,
		ctx:         ctx,
		left:        4,
		maxCalls:    4,
	}
	res, errMap := bridge.call("read_image", map[string]any{"path": "private:/uploads/pic.png"})
	if errMap != nil {
		t.Fatalf("bridge read_image failed: %+v", errMap)
	}
	m := res.(map[string]any)
	if m["isError"].(bool) {
		t.Fatalf("expected read_image ok, got %+v", m)
	}
	blocks := m["content"].([]map[string]any)
	if len(blocks) != 2 || blocks[0]["type"] != "text" || blocks[1]["type"] != "image" || blocks[1]["mimeType"] != "image/png" {
		t.Fatalf("expected [text, image] MCP blocks, got %+v", blocks)
	}
	resBad, _ := bridge.call("read_image", map[string]any{"path": "private:/uploads/note.txt"})
	if !resBad.(map[string]any)["isError"].(bool) {
		t.Fatalf("expected isError for non-image file, got %+v", resBad)
	}
}

func newPhase3TestDaemon(t *testing.T) (*cathedralDaemon, string) {
	t.Helper()
	d, home := newPluginScopesTestDaemon(t)
	d.store.ensurePluginScopeSchema()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY, workspace TEXT NOT NULL, title TEXT NOT NULL,
			provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
			thinking_by_model_json TEXT NOT NULL DEFAULT '{}', active_head_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, acp_session_id TEXT NOT NULL DEFAULT '',
			acp_synced_head_id TEXT NOT NULL DEFAULT '', source_workspace TEXT NOT NULL DEFAULT '',
			owner_plugin_id TEXT NOT NULL DEFAULT '', owner_scope_id TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS messages (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, parent_id TEXT NOT NULL DEFAULT '',
			author TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL, tool_calls_json TEXT NOT NULL DEFAULT '', attachments_json TEXT NOT NULL DEFAULT '',
			context_json TEXT NOT NULL DEFAULT '', parts_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, ttft_ms INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'done'
		)`,
		`CREATE TABLE IF NOT EXISTS session_compactions (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, covered_through_id TEXT NOT NULL,
			summary TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS subagent_tasks (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, role_snapshot_json TEXT NOT NULL,
			prompt TEXT NOT NULL, status TEXT NOT NULL, result_text TEXT NOT NULL DEFAULT '',
			error_text TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, started_at TEXT NOT NULL DEFAULT '',
			finished_at TEXT NOT NULL DEFAULT '', delivered INTEGER NOT NULL DEFAULT 0,
			notification_pending INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS roles (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL,
			system_prompt TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '',
			policy_overrides_json TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS tool_logs (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, tool_name TEXT NOT NULL,
			effect_kind TEXT NOT NULL, detail TEXT NOT NULL, output TEXT NOT NULL,
			status TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
	} {
		if _, err := d.store.db.Exec(ddl); err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	_, _ = d.store.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES ('policy_profile', '{"fs_read":"allow","fs_write":"allow","shell":"allow","net":"allow","mcp":"allow","subagent":"allow","use_bwrap":true}')`)
	d.subagentCancels = map[string]context.CancelFunc{}
	d.subagentWaits = map[string]int{}
	d.subagentLimit = 2
	d.fakeLLM = true
	return d, home
}

func TestPhase3_SessionPrivacyAndScopedReadSession(t *testing.T) {
	d, _ := newPhase3TestDaemon(t)
	now := time.Now().UTC().Format(time.RFC3339)
	projA := t.TempDir()
	projB := t.TempDir()
	_, _ = d.store.db.Exec(`INSERT INTO projects(id, name, root_path, last_opened_at) VALUES ('proj_a', 'A', ?, ?), ('proj_b', 'B', ?, ?)`, projA, now, projB, now)

	// Ordinary sessions in project A and B.
	_, _ = d.store.db.Exec(`INSERT INTO sessions(id, workspace, title, created_at) VALUES ('ses_a', ?, 'Chat A', ?), ('ses_b', ?, 'Chat B', ?)`, projA, now, projB, now)
	_, _ = d.store.db.Exec(`INSERT INTO messages(id, session_id, author, content, created_at) VALUES ('m1', 'ses_a', 'user', 'alpha secret', ?), ('m2', 'ses_b', 'user', 'beta secret', ?)`, now, now)

	s1, err := d.store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	s2, err := d.store.createPluginScope("bots", "Pip", "")
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}
	// Grant s1 read access to proj_a ONLY, and s2 wildcard "*" read access (must still NOT see s1's private session!).
	s1, err = d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{
		{Kind: "sessions", Target: "proj_a", Mode: "allow", Config: map[string]any{"read": true}},
	}, "user")
	if err != nil {
		t.Fatalf("grant s1: %v", err)
	}
	s2, err = d.store.upsertPluginScopeGrants(s2.ID, []pluginScopeGrantInput{
		{Kind: "sessions", Target: "*", Mode: "allow", Config: map[string]any{"read": true}},
	}, "user")
	if err != nil {
		t.Fatalf("grant s2: %v", err)
	}

	p := newScopeTestProc(d, "bots", []string{"scopes", "sessions_read", "sessions_write"})
	p.cfg.ProjectID = "proj_a"

	// Create private session owned by s1.
	created, rpcErr := callScopesRPC(t, p, "sessions/create", map[string]any{"scope_id": s1.ID, "title": "Reed Private"})
	if rpcErr != nil {
		t.Fatalf("sessions/create scoped: %+v", rpcErr)
	}
	privID := created["session"].(map[string]any)["id"].(string)

	// Unscoped sessions/list MUST hide private scope sessions.
	listedUnscoped, rpcErr := callScopesRPC(t, p, "sessions/list", nil)
	if rpcErr != nil {
		t.Fatalf("sessions/list unscoped: %+v", rpcErr)
	}
	for _, raw := range listedUnscoped["sessions"].([]any) {
		if raw.(map[string]any)["id"] == privID {
			t.Fatalf("private session leaked into unscoped sessions/list")
		}
	}

	// Unscoped sessions/get MUST deny private session.
	if _, rpcErr := callScopesRPC(t, p, "sessions/get", map[string]any{"session_id": privID}); rpcErr == nil || rpcErr.Code != -32001 {
		t.Fatalf("expected -32001 for unscoped sessions/get on private session, got %+v", rpcErr)
	}

	// s2 (even with target "*") MUST NOT access s1's private session.
	if _, rpcErr := callScopesRPC(t, p, "sessions/get", map[string]any{"scope_id": s2.ID, "session_id": privID}); rpcErr == nil || rpcErr.Code != -32001 {
		t.Fatalf("expected -32001 for s2 reading s1 private session, got %+v", rpcErr)
	}

	rt1 := pluginScopeRuntime{PluginID: "bots", ScopeID: s1.ID, ManifestCaps: p.cfg.Capabilities, ApprovalMode: "deny_ask", GrantsVersion: s1.GrantsVersion}
	rt2 := pluginScopeRuntime{PluginID: "bots", ScopeID: s2.ID, ManifestCaps: p.cfg.Capabilities, ApprovalMode: "deny_ask", GrantsVersion: s2.GrantsVersion}

	// s1 list_sessions sees ses_a + its own privID, hides ses_b.
	listS1, err := d.executeScopedHostTool(context.Background(), rt1, "list_sessions", map[string]any{"limit": 20})
	if err != nil {
		t.Fatalf("s1 list_sessions failed: %v", err)
	}
	if !strings.Contains(listS1, "ses_a") || !strings.Contains(listS1, privID) || strings.Contains(listS1, "ses_b") {
		t.Fatalf("unexpected s1 list_sessions result: %s", listS1)
	}
	// s2 list_sessions with "*" sees ses_a and ses_b, MUST NOT see s1's privID.
	listS2, err := d.executeScopedHostTool(context.Background(), rt2, "list_sessions", map[string]any{"query": "Chat"})
	if err != nil {
		t.Fatalf("s2 list_sessions failed: %v", err)
	}
	if !strings.Contains(listS2, "ses_a") || !strings.Contains(listS2, "ses_b") || strings.Contains(listS2, privID) {
		t.Fatalf("unexpected s2 list_sessions result: %s", listS2)
	}
	// s1 read_session allows ses_a and denies ses_b.
	outA, err := d.executeScopedHostTool(context.Background(), rt1, "read_session", map[string]any{"session_id": "ses_a"})
	if err != nil || !strings.Contains(outA, "alpha secret") {
		t.Fatalf("expected s1 read_session ses_a to succeed, got err=%v out=%q", err, outA)
	}
	if _, err := d.executeScopedHostTool(context.Background(), rt1, "read_session", map[string]any{"session_id": "ses_b"}); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED for s1 reading ses_b, got %v", err)
	}
	// s2 read_session with "*" still denies s1's private session.
	if _, err := d.executeScopedHostTool(context.Background(), rt2, "read_session", map[string]any{"session_id": privID}); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED for s2 read_session on s1 private session, got %v", err)
	}
}

func TestPhase3_SubagentScopeInheritanceAndIsolation(t *testing.T) {
	d, _ := newPhase3TestDaemon(t)
	now := time.Now().UTC().Format(time.RFC3339)
	projRO := t.TempDir()
	_ = os.WriteFile(filepath.Join(projRO, "readme.txt"), []byte("ro-data"), 0o600)
	_, _ = d.store.db.Exec(`INSERT INTO projects(id, name, root_path, last_opened_at) VALUES ('proj_ro', 'RO', ?, ?)`, projRO, now)
	_, _ = d.store.db.Exec(`INSERT INTO roles(id, name, provider, model, system_prompt, created_at) VALUES ('role_helper', 'helper', 'fake', 'fake', 'be helpful', ?)`, now)

	s1, _ := d.store.createPluginScope("bots", "Reed", "")
	s2, _ := d.store.createPluginScope("bots", "Pip", "")
	s1, _ = d.store.upsertPluginScopeGrants(s1.ID, []pluginScopeGrantInput{
		{Kind: "project_fs", Target: "proj_ro", Mode: "ro"},
		{Kind: "subagent", Target: "helper", Mode: "allow"},
	}, "user")
	s2, _ = d.store.upsertPluginScopeGrants(s2.ID, []pluginScopeGrantInput{
		{Kind: "subagent", Target: "*", Mode: "allow"},
	}, "user")

	rt1 := pluginScopeRuntime{
		PluginID: "bots", ScopeID: s1.ID,
		ManifestCaps:  []string{"scopes", "fs_read", "fs_write", "subagent"},
		ApprovalMode:  "ask", // must be forced to deny_ask in child!
		GrantsVersion: s1.GrantsVersion,
	}
	rt2 := pluginScopeRuntime{
		PluginID: "bots", ScopeID: s2.ID,
		ManifestCaps:  []string{"scopes", "fs_read", "subagent"},
		ApprovalMode:  "deny_ask",
		GrantsVersion: s2.GrantsVersion,
	}

	// Ungranted role rejected.
	if _, err := d.executeScopedHostTool(context.Background(), rt1, "subagent_spawn", map[string]any{"role": "other_role", "prompt": "hi"}); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected GRANT_DENIED for ungranted role, got %v", err)
	}

	// Grandchild spawn inside subagent runtime rejected (depth cap = 1).
	childCtx := context.WithValue(context.Background(), subagentContextKey{}, &subagentRuntime{
		taskID: "sub_parent", overrides: map[string]string{}, pluginScope: &rt1,
	})
	if err := d.enforcePolicy(childCtx, "scope:"+s1.ID, "subagent_spawn", "subagent", "helper"); err == nil || !strings.Contains(err.Error(), "SUBAGENT_DEPTH_EXCEEDED") {
		t.Fatalf("expected SUBAGENT_DEPTH_EXCEEDED in enforcePolicy, got %v", err)
	}
	// Child subagent inheriting RO project grant can read, CANNOT write!
	if out, err := d.executeToolWithCallID(childCtx, "scope:"+s1.ID, "c1", "read", map[string]string{"path": "project:proj_ro:/readme.txt"}); err != nil || !strings.Contains(out, "ro-data") {
		t.Fatalf("expected child subagent RO read allowed, got err=%v out=%q", err, out)
	}
	if _, err := d.executeToolWithCallID(childCtx, "scope:"+s1.ID, "c2", "write", map[string]string{"path": "project:proj_ro:/hack.txt", "content": "x"}); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected child subagent write to RO project DENIED, got %v", err)
	}

	// Cross-scope subagent task cancellation/status isolation.
	if err := d.store.createSubagentTask(subagentTaskRecord{
		ID: "sub_s1", SessionID: "scope:" + s1.ID, Status: "done", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if _, err := d.executeScopedHostTool(context.Background(), rt2, "subagent_cancel", map[string]any{"task_id": "sub_s1"}); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected cross-scope subagent_cancel DENIED, got %v", err)
	}
	if _, err := d.executeScopedHostTool(context.Background(), rt2, "subagent_wait", map[string]any{"task_ids": "sub_s1"}); err == nil || !strings.Contains(err.Error(), "GRANT_DENIED") {
		t.Fatalf("expected cross-scope subagent_wait DENIED, got %v", err)
	}
}

func TestPluginAgentIdleTimeoutAndUnlimitedSteps(t *testing.T) {
	if got := pluginAgentIdleTimeout(0, 0); got != 5*time.Minute {
		t.Fatalf("default idle timeout = %v, want 5m", got)
	}
	if got := pluginAgentIdleTimeout(-1, 0); got != 0 {
		t.Fatalf("disabled via timeout_ms = %v, want 0", got)
	}
	if got := pluginAgentIdleTimeout(90000, -1); got != 0 {
		t.Fatalf("disabled via idle_timeout_ms = %v, want 0", got)
	}
	if got := pluginAgentIdleTimeout(90000, 600000); got != 600*time.Second {
		t.Fatalf("idle_timeout_ms override = %v, want 10m", got)
	}

	makeReq := func(steps int) pluginAgentRequest {
		var req pluginAgentRequest
		req.Input.Mode = "snapshot"
		req.Input.Messages = []pluginLLMMessage{{Role: "user", Content: "hi"}}
		req.Limits.Steps = steps
		return req
	}
	r0 := makeReq(0)
	if err := r0.validate(false); err != nil || r0.Limits.Steps != 8 {
		t.Fatalf("steps=0 validate err=%v steps=%d, want nil, 8", err, r0.Limits.Steps)
	}
	rNeg := makeReq(-5)
	if err := rNeg.validate(false); err != nil || rNeg.Limits.Steps != -1 {
		t.Fatalf("steps=-5 validate err=%v steps=%d, want nil, -1", err, rNeg.Limits.Steps)
	}
	rHigh := makeReq(200)
	if err := rHigh.validate(false); err != nil || rHigh.Limits.Steps != 200 {
		t.Fatalf("steps=200 validate err=%v steps=%d, want nil, 200", err, rHigh.Limits.Steps)
	}

	// Idle timer resets on emitted activity, then fires when truly idle.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := &pluginAgentRun{id: "run_idle", status: "running", cancel: cancel}
	run.startIdle(80 * time.Millisecond)
	defer run.stopIdle()
	for i := 0; i < 3; i++ {
		time.Sleep(40 * time.Millisecond)
		run.delta("tick")
	}
	if ctx.Err() != nil {
		t.Fatalf("run cancelled while actively emitting deltas: %v", ctx.Err())
	}
	select {
	case <-ctx.Done():
	case <-time.After(300 * time.Millisecond):
		t.Fatalf("expected idle timer to cancel inactive run")
	}
	run.mu.Lock()
	timedOut := run.timedOut
	run.mu.Unlock()
	if !timedOut {
		t.Fatalf("expected timedOut=true when idle timer fired")
	}

	// Unlimited tool call budget on ACP bridge allows calls even with left=0.
	d, _ := newPluginScopesTestDaemon(t)
	s1, err := d.store.createPluginScope("bots", "Reed", "")
	if err != nil {
		t.Fatalf("create scope: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s1.PrivateRoot, "ok.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	rt := pluginScopeRuntime{PluginID: "bots", ScopeID: s1.ID, ManifestCaps: []string{"scopes", "fs_read"}, ApprovalMode: "deny_ask", GrantsVersion: s1.GrantsVersion}
	bridge := &pluginAgentBridge{
		daemon:    d,
		hostNames: map[string]bool{"read": true},
		run:       &pluginAgentRun{id: "run_unl", status: "running", cancel: cancel2},
		ctx:       ctx2,
		scopeRT:   rt,
		left:      0,
		maxCalls:  -1,
	}
	res, errObj := bridge.call("read", map[string]any{"path": "private:/ok.txt"})
	if errObj != nil || res == nil || res.(map[string]any)["isError"].(bool) {
		t.Fatalf("expected unlimited bridge call to succeed, got res=%+v err=%+v", res, errObj)
	}
}

func TestPluginNotifyAndEmitEvent(t *testing.T) {
	d, _ := newPluginScopesTestDaemon(t)
	pool := newPluginPool(d)
	d.plugins = pool

	makeProc := func(pluginID, projectID string, buf int) (*pluginProcess, chan []byte) {
		ch := make(chan []byte, buf)
		p := newPluginProcess(d, pluginLaunchConfig{PluginID: pluginID, ProjectID: projectID})
		p.status = "running"
		p.writeCh = ch
		p.done = make(chan struct{})
		return p, ch
	}

	botsA, chBotsA := makeProc("bots", "prj_a", 4)
	botsB, chBotsB := makeProc("bots", "prj_b", 4)
	other, chOther := makeProc("other", "prj_a", 4)
	pool.procs[botsA.cfg.key()] = botsA
	pool.procs[botsB.cfg.key()] = botsB
	pool.procs[other.cfg.key()] = other

	// Broadcast to all projects for "bots" (projectID == "")
	sent := pool.notifyPlugin("bots", "", "subagent_finished", json.RawMessage(`{"task_id":"t1","scope_id":"scp_1"}`))
	if sent != 2 {
		t.Fatalf("expected 2 bots procs notified, got %d", sent)
	}
	if len(chOther) != 0 {
		t.Fatalf("expected unrelated plugin not to receive event")
	}

	// Verify JSON-RPC 2.0 notification frame (no id field)
	frameBytes := <-chBotsA
	var env map[string]any
	if err := json.Unmarshal(frameBytes, &env); err != nil {
		t.Fatalf("unmarshal notification: %v", err)
	}
	if _, hasID := env["id"]; hasID {
		t.Fatalf("expected notification without id, got %+v", env)
	}
	if env["method"] != "event/notify" {
		t.Fatalf("expected method event/notify, got %v", env["method"])
	}
	params := env["params"].(map[string]any)
	if params["event"] != "subagent_finished" || params["plugin_id"] != "bots" || params["project_id"] != "prj_a" {
		t.Fatalf("unexpected params: %+v", params)
	}
	<-chBotsB

	// Project-filtered notify hits only prj_b
	sent = pool.notifyPlugin("bots", "prj_b", "cron_completed", json.RawMessage(`{"run_id":"cr_1"}`))
	if sent != 1 || len(chBotsA) != 0 || len(chBotsB) != 1 {
		t.Fatalf("expected only prj_b notified, sent=%d lenA=%d lenB=%d", sent, len(chBotsA), len(chBotsB))
	}
	<-chBotsB

	// Full queue must drop cleanly without killing the plugin process
	fullProc, chFull := makeProc("bots", "prj_full", 1)
	chFull <- []byte("{}\n")
	if err := fullProc.sendNotification("event/notify", map[string]any{"event": "subagent_finished"}); err == nil {
		t.Fatalf("expected error when stdin queue is full")
	}
	fullProc.mu.Lock()
	status := fullProc.status
	fullProc.mu.Unlock()
	if status != "running" {
		t.Fatalf("expected plugin process to remain running on full queue, got %q", status)
	}
}
