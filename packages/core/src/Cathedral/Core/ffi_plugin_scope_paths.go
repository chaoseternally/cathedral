package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"flick.app/flickrt"
)

// ============================================================================
// Plugin Scope Path Resolver, Strict Scoped Shell & SSRF-Safe Fetch
// ============================================================================
//
// Anchored in the Flick build by `revoke_plugin_scope` in Ffi.fl.

// --- multi-root path resolver -----------------------------------------------

func canonicalizePathWithAncestor(path string) (string, error) {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		abs, err := filepath.Abs(clean)
		if err != nil {
			return "", err
		}
		clean = filepath.Clean(abs)
	}
	var tail []string
	curr := clean
	for {
		resolved, err := filepath.EvalSymlinks(curr)
		if err == nil {
			out := resolved
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			return clean, nil
		}
		tail = append(tail, filepath.Base(curr))
		curr = parent
	}
}

func pathWithinRoot(candidate, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func isForbiddenCathedralPath(canonicalCandidate, canonicalPrivateRoot string) bool {
	// The scope's own private root lives under ~/.cathedral/plugin-data/<plugin>/scopes/<scope>/files.
	// Allow inside that exact private root, forbid everything else under ~/.cathedral.
	if pathWithinRoot(canonicalCandidate, canonicalPrivateRoot) {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	cathedralHome := filepath.Join(home, ".cathedral")
	if canonHome, err := canonicalizePathWithAncestor(cathedralHome); err == nil {
		if pathWithinRoot(canonicalCandidate, canonHome) {
			return true
		}
	} else if pathWithinRoot(canonicalCandidate, cathedralHome) {
		return true
	}
	return false
}

func hasRelativeParentTraversal(rel string) bool {
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func grantCoversMode(grantMode, needMode string) bool {
	if needMode == "rw" {
		return grantMode == "rw"
	}
	return grantMode == "ro" || grantMode == "rw"
}

// resolveScopedPath resolves rawPath strictly within scopeID's private_root or
// one of its active project_fs grants. Enforces symlink containment, mode
// checks ("ro" vs "rw"), and blocks Cathedral internal directories.
func (d *cathedralDaemon) resolveScopedPath(scopeID, rawPath, needMode string) (string, string, error) {
	if d == nil || d.store == nil {
		return "", "", &scopedPathError{Code: "SCOPE_NOT_FOUND", Message: "store unavailable"}
	}
	if needMode != "ro" && needMode != "rw" {
		return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: "invalid access mode"}
	}
	if strings.ContainsRune(rawPath, 0) {
		return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "path contains NUL byte"}
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "path is empty"}
	}
	scope, err := d.store.getPluginScope(scopeID)
	if err != nil {
		return "", "", &scopedPathError{Code: "SCOPE_NOT_FOUND", Message: err.Error()}
	}
	if scope == nil {
		return "", "", &scopedPathError{Code: "SCOPE_NOT_FOUND", Message: "scope not found"}
	}
	if scope.RevokedAt != "" {
		return "", "", &scopedPathError{Code: "SCOPE_REVOKED", Message: "scope is revoked"}
	}

	canonPrivate, err := canonicalizePathWithAncestor(scope.PrivateRoot)
	if err != nil {
		return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "private root unavailable"}
	}

	var privateGrant *pluginScopeGrantRecord
	projectGrants := map[string]pluginScopeGrantRecord{}
	for i := range scope.Grants {
		g := scope.Grants[i]
		if g.RevokedAt != "" {
			continue
		}
		if g.Kind == "private_fs" {
			gg := g
			privateGrant = &gg
		} else if g.Kind == "project_fs" && g.Target != "" {
			projectGrants[g.Target] = g
		}
	}

	checkRoot := func(rootDir, candidate, grantMode, rootKind string) (string, string, error) {
		canonRoot, err := canonicalizePathWithAncestor(rootDir)
		if err != nil {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "root unavailable"}
		}
		if !pathWithinRoot(candidate, rootDir) && !pathWithinRoot(candidate, canonRoot) {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "path escapes root"}
		}
		canonCand, err := canonicalizePathWithAncestor(candidate)
		if err != nil {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "cannot resolve path"}
		}
		if !pathWithinRoot(canonCand, canonRoot) {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "symlink escapes scope root"}
		}
		if isForbiddenCathedralPath(canonCand, canonPrivate) {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "access to cathedral internal path denied"}
		}
		if !grantCoversMode(grantMode, needMode) {
			return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: fmt.Sprintf("%s grant is %s, need %s", rootKind, grantMode, needMode)}
		}
		return canonCand, rootKind, nil
	}

	// Explicit virtual root: private:/...
	if strings.HasPrefix(trimmed, "private:") {
		rel := strings.TrimPrefix(strings.TrimPrefix(trimmed, "private:"), "/")
		if hasRelativeParentTraversal(rel) {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "parent traversal denied"}
		}
		if privateGrant == nil {
			return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: "private_fs grant missing or revoked"}
		}
		candidate := filepath.Join(scope.PrivateRoot, rel)
		return checkRoot(scope.PrivateRoot, candidate, privateGrant.Mode, "private_fs")
	}

	// Explicit virtual root: project:<project_id>:/...
	if strings.HasPrefix(trimmed, "project:") {
		rest := strings.TrimPrefix(trimmed, "project:")
		idx := strings.Index(rest, ":")
		if idx <= 0 {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "malformed project: path"}
		}
		projectID := rest[:idx]
		rel := strings.TrimPrefix(rest[idx+1:], "/")
		if hasRelativeParentTraversal(rel) {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "parent traversal denied"}
		}
		g, ok := projectGrants[projectID]
		if !ok {
			return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: "project_fs grant not found for " + projectID}
		}
		projRoot, err := d.pluginWorkingDir(projectID)
		if err != nil {
			return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: "project root unavailable: " + projectID}
		}
		candidate := filepath.Join(projRoot, rel)
		return checkRoot(projRoot, candidate, g.Mode, "project_fs:"+projectID)
	}

	// Relative path defaults inside private_root.
	if !filepath.IsAbs(trimmed) {
		if hasRelativeParentTraversal(trimmed) {
			return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "parent traversal denied"}
		}
		if privateGrant == nil {
			return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: "private_fs grant missing or revoked"}
		}
		candidate := filepath.Join(scope.PrivateRoot, trimmed)
		return checkRoot(scope.PrivateRoot, candidate, privateGrant.Mode, "private_fs")
	}

	// Absolute path: match private_root or one active project_fs grant.
	cleanAbs := filepath.Clean(trimmed)
	if pathWithinRoot(cleanAbs, scope.PrivateRoot) || pathWithinRoot(cleanAbs, canonPrivate) {
		if privateGrant == nil {
			return "", "", &scopedPathError{Code: "GRANT_DENIED", Message: "private_fs grant missing or revoked"}
		}
		return checkRoot(scope.PrivateRoot, cleanAbs, privateGrant.Mode, "private_fs")
	}
	for projectID, g := range projectGrants {
		projRoot, err := d.pluginWorkingDir(projectID)
		if err != nil {
			continue
		}
		canonProj, _ := canonicalizePathWithAncestor(projRoot)
		if pathWithinRoot(cleanAbs, projRoot) || (canonProj != "" && pathWithinRoot(cleanAbs, canonProj)) {
			return checkRoot(projRoot, cleanAbs, g.Mode, "project_fs:"+projectID)
		}
	}
	// Sync read-only file tools with shell ro_binds so scoped read/glob/grep
	// can inspect the same extra RO paths mounted into the scoped shell.
	if shellGrant, ok := activeGrantOf(scope, "shell", ""); ok && (shellGrant.Mode == "private_only" || shellGrant.Mode == "scoped") {
		for _, bindRoot := range resolveScopedShellROBinds(shellGrant, canonPrivate) {
			if pathWithinRoot(cleanAbs, bindRoot) {
				return checkRoot(bindRoot, cleanAbs, "ro", "shell_ro_bind")
			}
		}
	}
	return "", "", &scopedPathError{Code: "PATH_ESCAPES_SCOPE", Message: "absolute path is outside all granted roots"}
}

// --- strict scoped shell (runtime-only bwrap, fail-closed) ------------------

func bwrapAvailable() bool {
	_, err := exec.LookPath("bwrap")
	return err == nil
}

const defaultScopedShellPATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func scopedShellPATH() string {
	raw := os.Getenv("PATH")
	if strings.TrimSpace(raw) == "" {
		return defaultScopedShellPATH
	}
	seen := make(map[string]struct{})
	var kept []string
	for _, entry := range filepath.SplitList(raw) {
		p := strings.TrimSpace(entry)
		if p == "" || strings.ContainsRune(p, 0) || !filepath.IsAbs(p) {
			continue
		}
		clean := filepath.Clean(p)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		kept = append(kept, clean)
	}
	if len(kept) == 0 {
		return defaultScopedShellPATH
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func resolveScopedShellROBinds(shellGrant *pluginScopeGrantRecord, canonPriv string) []string {
	if shellGrant == nil || shellGrant.Config == nil {
		return nil
	}
	rawBinds, _ := asStringSlice(shellGrant.Config["ro_binds"])
	if len(rawBinds) == 0 {
		return nil
	}
	home, _ := os.UserHomeDir()
	canonHome := ""
	canonCathedral := ""
	if strings.TrimSpace(home) != "" {
		if ch, err := canonicalizePathWithAncestor(home); err == nil {
			canonHome = ch
		} else {
			canonHome = filepath.Clean(home)
		}
		cathedralHome := filepath.Join(home, ".cathedral")
		if cc, err := canonicalizePathWithAncestor(cathedralHome); err == nil {
			canonCathedral = cc
		} else {
			canonCathedral = filepath.Clean(cathedralHome)
		}
	}
	seen := make(map[string]struct{})
	var out []string
	for _, raw := range rawBinds {
		p := strings.TrimSpace(raw)
		if p == "" || strings.ContainsRune(p, 0) {
			continue
		}
		if strings.HasPrefix(p, "~/") && strings.TrimSpace(home) != "" {
			p = filepath.Join(home, p[2:])
		}
		if !filepath.IsAbs(p) {
			continue
		}
		canon, err := canonicalizePathWithAncestor(p)
		if err != nil {
			continue
		}
		if canon == "/" ||
			(canonHome != "" && pathWithinRoot(canonHome, canon)) ||
			(canonCathedral != "" && pathWithinRoot(canonCathedral, canon)) {
			continue
		}
		if isForbiddenCathedralPath(canon, canonPriv) {
			continue
		}
		if _, err := os.Stat(canon); err != nil {
			continue
		}
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		out = append(out, canon)
	}
	return out
}

func (d *cathedralDaemon) buildScopedShellArgs(scope *pluginScopeRecord, shellMode string, allowNet bool, cwd, cmdStr string, extraROBinds []string) ([]string, error) {
	bwrapArgs := []string{
		"--die-with-parent",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}
	// Runtime-only mounts: NEVER --ro-bind / /.
	for _, p := range []string{"/nix/store", "/usr", "/bin", "/sbin", "/lib", "/lib64"} {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			bwrapArgs = append(bwrapArgs, "--ro-bind", p, p)
		}
	}
	for _, p := range []string{
		"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/passwd",
		"/etc/group", "/etc/ssl", "/etc/ca-certificates", "/etc/ld.so.cache",
		"/etc/ld.so.conf", "/etc/ld.so.conf.d",
	} {
		if _, err := os.Stat(p); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", p, p)
		}
	}
	for _, p := range extraROBinds {
		bwrapArgs = append(bwrapArgs, "--ro-bind", p, p)
	}
	if !allowNet {
		bwrapArgs = append(bwrapArgs, "--unshare-net")
	}

	privateMode := "rw"
	if g, ok := activeGrantOf(scope, "private_fs", ""); ok {
		privateMode = g.Mode
	}
	canonPriv, err := canonicalizePathWithAncestor(scope.PrivateRoot)
	if err != nil {
		return nil, &scopedPathError{Code: "SANDBOX_UNAVAILABLE", Message: "private root unavailable"}
	}
	if err := os.MkdirAll(filepath.Join(canonPriv, "home"), 0o700); err != nil {
		return nil, &scopedPathError{Code: "SANDBOX_UNAVAILABLE", Message: "cannot create scoped home"}
	}
	privBind := "--ro-bind"
	if privateMode == "rw" {
		privBind = "--bind"
	}
	bwrapArgs = append(bwrapArgs, privBind, canonPriv, canonPriv)

	if shellMode == "scoped" {
		for _, g := range scope.Grants {
			if g.RevokedAt != "" || g.Kind != "project_fs" || g.Target == "" {
				continue
			}
			projRoot, pErr := d.pluginWorkingDir(g.Target)
			if pErr != nil {
				continue
			}
			canonProj, cErr := canonicalizePathWithAncestor(projRoot)
			if cErr != nil {
				continue
			}
			if isForbiddenCathedralPath(canonProj, canonPriv) {
				continue
			}
			bindFlag := "--ro-bind"
			if g.Mode == "rw" {
				bindFlag = "--bind"
			}
			bwrapArgs = append(bwrapArgs, bindFlag, canonProj, canonProj)
		}
	}

	selectedCwd := canonPriv
	if strings.TrimSpace(cwd) != "" {
		if resolved, _, rErr := d.resolveScopedPath(scope.ID, cwd, "ro"); rErr == nil {
			if info, stErr := os.Stat(resolved); stErr == nil && info.IsDir() {
				selectedCwd = resolved
			}
		}
	}
	bwrapArgs = append(bwrapArgs, "--chdir", selectedCwd, "--", "bash", "-c", cmdStr)
	return bwrapArgs, nil
}

func (d *cathedralDaemon) execScopedShell(ctx context.Context, rt pluginScopeRuntime, scope *pluginScopeRecord, cmdStr, cwd string, timeoutSec int) (string, error) {
	if strings.TrimSpace(cmdStr) == "" {
		return "", errors.New("command is required")
	}
	// Fail closed: scoped shell NEVER falls back to unsandboxed bash -c.
	bwrapBin, err := exec.LookPath("bwrap")
	if err != nil {
		return "", &scopedPathError{Code: "SANDBOX_UNAVAILABLE", Message: "bwrap is required for scoped shell"}
	}
	shellGrant, ok := activeGrantOf(scope, "shell", "")
	if !ok || (shellGrant.Mode != "private_only" && shellGrant.Mode != "scoped") {
		return "", &scopedPathError{Code: "GRANT_DENIED", Message: "shell grant missing"}
	}
	// Network namespace is all-or-nothing: keep --unshare-net unless either
	// shell.allow_net is explicitly enabled, or net: allow has unrestricted
	// allow_hosts with allow_private_net.
	allowNet := boolConfig(shellGrant.Config, "allow_net")
	if !allowNet {
		if ng, nOk := activeGrantOf(scope, "net", ""); nOk && ng.Mode == "allow" {
			hosts, _ := asStringSlice(ng.Config["allow_hosts"])
			if len(hosts) == 0 && boolConfig(ng.Config, "allow_private_net") {
				allowNet = true
			}
		}
	}
	maxTimeout := defaultShellTimeoutSeconds
	if v, ok := shellGrant.Config["timeout_max_s"].(float64); ok && v > 0 {
		maxTimeout = int(v)
	}
	if timeoutSec <= 0 || timeoutSec > maxTimeout {
		timeoutSec = maxTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	canonPriv, _ := canonicalizePathWithAncestor(scope.PrivateRoot)
	extraROBinds := resolveScopedShellROBinds(shellGrant, canonPriv)
	bwrapArgs, bErr := d.buildScopedShellArgs(scope, shellGrant.Mode, allowNet, cwd, cmdStr, extraROBinds)
	if bErr != nil {
		return "", bErr
	}
	cmd := exec.CommandContext(runCtx, bwrapBin, bwrapArgs...)
	// Scrubbed environment: inherit absolute PATH entries only; no daemon secrets, API keys, or Cathedral tokens.
	cmd.Env = []string{
		"PATH=" + scopedShellPATH(),
		"HOME=" + filepath.Join(canonPriv, "home"),
		"TMPDIR=/tmp",
		"LANG=C.UTF-8",
		"LC_ALL=C.UTF-8",
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if kErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); kErr != nil && kErr != syscall.ESRCH {
			return kErr
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var buf bytes.Buffer
	w := &limitedWriter{buf: &buf, max: maxShellStreamBytes}
	cmd.Stdout = w
	cmd.Stderr = w
	runErr := cmd.Run()
	out := buf.String()
	if runErr != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			if out != "" {
				return out, fmt.Errorf("command timed out after %ds\n%s", timeoutSec, out)
			}
			return "", fmt.Errorf("command timed out after %ds", timeoutSec)
		}
		if !allowNet {
			out += sandboxNoNetHint(out, true)
		}
		if out == "" {
			return runErr.Error(), runErr
		}
		return out, fmt.Errorf("%w\n%s", runErr, out)
	}
	return out, nil
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	rem := w.max - w.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

// --- SSRF-safe web_fetch ----------------------------------------------------

func isPrivateOrBlockedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified()
}

func hostAllowedByList(host string, allowHosts []string) bool {
	if len(allowHosts) == 0 {
		return true
	}
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, pat := range allowHosts {
		p := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pat), "."))
		if p == "" {
			continue
		}
		if p == "*" || h == p || (strings.HasPrefix(p, "*.") && strings.HasSuffix(h, p[1:])) || strings.HasSuffix(h, "."+p) {
			return true
		}
	}
	return false
}

func resolveAndValidateFetchTarget(ctx context.Context, rawURL string, allowHosts []string, allowPrivateNet bool) (*url.URL, netip.Addr, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, netip.Addr{}, &scopedPathError{Code: "INVALID_URL", Message: "only http(s) URLs with a host are allowed"}
	}
	host := u.Hostname()
	if !hostAllowedByList(host, allowHosts) {
		return nil, netip.Addr{}, &scopedPathError{Code: "GRANT_DENIED", Message: "host not in net.allow_hosts: " + host}
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !allowPrivateNet && isPrivateOrBlockedAddr(ip) {
			return nil, netip.Addr{}, &scopedPathError{Code: "SSRF_BLOCKED", Message: "blocked private/local IP: " + ip.String()}
		}
		return u, ip, nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, netip.Addr{}, fmt.Errorf("cannot resolve host: %s", host)
	}
	if !allowPrivateNet {
		for _, ip := range ips {
			if isPrivateOrBlockedAddr(ip) {
				return nil, netip.Addr{}, &scopedPathError{Code: "SSRF_BLOCKED", Message: "host resolves to blocked private/local IP: " + ip.String()}
			}
		}
	}
	return u, ips[0], nil
}

func scopedFetchURL(ctx context.Context, rawURL string, netGrant *pluginScopeGrantRecord) (string, error) {
	if netGrant == nil || netGrant.Mode != "allow" {
		return "", &scopedPathError{Code: "GRANT_DENIED", Message: "net grant missing"}
	}
	allowHosts, _ := asStringSlice(netGrant.Config["allow_hosts"])
	allowPrivateNet := boolConfig(netGrant.Config, "allow_private_net")

	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	targetURL, _, err := resolveAndValidateFetchTarget(fetchCtx, rawURL, allowHosts, allowPrivateNet)
	if err != nil {
		return "", err
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		DialContext: func(dCtx context.Context, network, address string) (net.Conn, error) {
			host, port, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return nil, splitErr
			}
			_, validatedIP, vErr := resolveAndValidateFetchTarget(dCtx, "http://"+net.JoinHostPort(host, port), allowHosts, allowPrivateNet)
			if vErr != nil {
				return nil, vErr
			}
			return dialer.DialContext(dCtx, network, net.JoinHostPort(validatedIP.String(), port))
		},
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			_, _, vErr := resolveAndValidateFetchTarget(req.Context(), req.URL.String(), allowHosts, allowPrivateNet)
			return vErr
		},
	}
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32768))
	return string(body), nil
}

// --- Flick FFI anchor (revoke_plugin_scope) ---------------------------------

func ffiRevokePluginScope(_ *flickrt.Fiber, daemonVal, pluginIDVal, scopeIDVal flickrt.Value) (flickrt.Value, error) {
	d := takeDaemon(daemonVal)
	pluginID := strings.TrimSpace(flickrt.AsString(pluginIDVal))
	scopeID := strings.TrimSpace(flickrt.AsString(scopeIDVal))
	if d == nil || d.store == nil {
		return nil, errors.New("plugin store is unavailable")
	}
	rec, err := d.store.getPluginScope(scopeID)
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.OwnerPluginID != pluginID {
		return nil, errors.New("SCOPE_NOT_FOUND")
	}
	d.cancelPluginGrantRequestsForScope(scopeID)
	updated, err := d.store.revokePluginScope(scopeID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(map[string]any{"scope": updated})
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}
