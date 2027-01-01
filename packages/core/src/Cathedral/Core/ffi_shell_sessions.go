package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"flick.app/flickrt"
)

const shellSandboxHome = "/cathedral-home"
const shellIdleTTL = 15 * time.Minute

// Only home/ and tmp/ are mounted. Their parent mtime is the durable turn
// boundary, so writes inside the sandbox cannot reset the idle clock.
type shellSessions struct {
	mu      sync.Mutex
	root    string
	entries map[string]*shellSession
}
type shellSession struct {
	path    string
	last    time.Time
	users   int
	deleted bool
}

func privateShellDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("unsafe shell session directory")
	}
	return nil
}

func (s *shellSessions) load(root string) error {
	s.root = root
	s.entries = make(map[string]*shellSession)
	if err := privateShellDir(root); err != nil {
		return err
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if dir.IsDir() && strings.HasPrefix(dir.Name(), "expired-") {
			// A shutdown may have interrupted a detached cleanup.
			removeShellDir(filepath.Join(root, dir.Name()))
			continue
		}
		id, err := hex.DecodeString(dir.Name())
		if err != nil || !dir.IsDir() || hex.EncodeToString(id) != dir.Name() {
			continue
		}
		st, err := dir.Info()
		if err != nil {
			return err
		}
		s.entries[string(id)] = &shellSession{path: filepath.Join(root, dir.Name()), last: st.ModTime()}
	}
	return nil
}

func (s *shellSessions) acquire(id string) (string, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" || s.root == "" {
		return "", nil, errors.New("shell session unavailable")
	}
	e := s.entries[id]
	if e == nil {
		e = &shellSession{path: filepath.Join(s.root, hex.EncodeToString([]byte(id))), last: time.Now()}
		s.entries[id] = e
	} else if !e.deleted {
		e.last = time.Now()
	}
	if e.deleted {
		return "", nil, errors.New("shell session deleted")
	}
	for _, path := range []string{e.path, filepath.Join(e.path, "home"), filepath.Join(e.path, "tmp")} {
		if err := privateShellDir(path); err != nil {
			return "", nil, err
		}
	}
	e.users++
	return e.path, func() {
		s.mu.Lock()
		e.users--
		var retired string
		if e.deleted {
			retired = s.detachLocked(id, e)
		}
		s.mu.Unlock()
		removeShellDir(retired)
	}, nil
}

func (s *shellSessions) finished(id string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[id]; e != nil && !e.deleted {
		e.last = now
		if err := os.Chtimes(e.path, now, now); err != nil {
			fmt.Fprintln(os.Stderr, "shell session timestamp:", err)
		}
	}
}

// Detach atomically so a new turn can start while a large cache is removed.
func (s *shellSessions) detachLocked(id string, e *shellSession) string {
	e.deleted = true
	if e.users != 0 {
		return ""
	}
	retired, err := os.MkdirTemp(s.root, "expired-")
	if err == nil {
		err = os.Rename(e.path, filepath.Join(retired, "data"))
		if err != nil {
			_ = os.Remove(retired)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "shell session detach:", err)
		return ""
	}
	delete(s.entries, id)
	return retired
}

// removeShellDir deletes a session or detached expired-* directory. Toolchains
// running inside the sandbox leave read-only trees behind (Go unpacks
// $HOME/go/pkg/mod with 0555 directories); unlinking inside such a directory
// fails with EACCES, so restore write permission on directories and retry.
func removeShellDir(path string) {
	if path == "" {
		return
	}
	err := os.RemoveAll(path)
	if err != nil && errors.Is(err, fs.ErrPermission) {
		makeTreeDeletable(path)
		err = os.RemoveAll(path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "shell session cleanup:", err)
	}
}

// makeTreeDeletable makes every directory in root writable so its children can
// be unlinked. Errors are ignored: heavily damaged trees are reported by the
// following RemoveAll.
func makeTreeDeletable(root string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			_ = os.Chmod(path, 0700)
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(path, 0700)
		} else {
			_ = os.Chmod(path, 0600)
		}
		return nil
	})
}

func (s *shellSessions) drop(id string) {
	s.mu.Lock()
	var retired string
	if e := s.entries[id]; e != nil {
		retired = s.detachLocked(id, e)
	}
	s.mu.Unlock()
	removeShellDir(retired)
}

func ffiDropShellSession(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).shells.drop(flickrt.AsString(idVal))
	return flickrt.Unit
}

// sessionSandboxDir returns the session's bwrap storage directory (containing
// tmp/ and home/) when bwrap is enabled and the session ID is non-empty,
// ensuring the directories exist so file tools and shell share the same
// isolated /tmp and /cathedral-home.
func (d *cathedralDaemon) sessionSandboxDir(sessionID string) string {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	if !d.activePolicyProfile().UseBwrap {
		return ""
	}
	dir, release, err := d.shells.acquire(sessionID)
	if err != nil {
		return ""
	}
	release()
	return dir
}

func ffiShellSessionDir(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).sessionSandboxDir(flickrt.AsString(idVal))
}

func (d *cathedralDaemon) reapShellSessions(now time.Time) {
	s := &d.shells
	s.mu.Lock()
	var ids []string
	for id, e := range s.entries {
		if e.users == 0 && now.Sub(e.last) >= shellIdleTTL {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		if d.acpSessionBusy(id) || d.cronRuntimeForSession(id) != nil {
			continue
		}
		var retired string
		d.turnsMu.Lock()
		s.mu.Lock()
		if e := s.entries[id]; e != nil && e.users == 0 && d.activeTurns[id] == nil && now.Sub(e.last) >= shellIdleTTL {
			retired = s.detachLocked(id, e)
		}
		s.mu.Unlock()
		d.turnsMu.Unlock()
		removeShellDir(retired)
	}
}

func (d *cathedralDaemon) startShellSessions(dbPath string) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return
	}
	db, err := filepath.Abs(dbPath)
	if err != nil {
		return
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return
	}
	cache, err = filepath.EvalSymlinks(cache)
	if err != nil {
		return
	}
	root := filepath.Join(cache, fmt.Sprintf("cathedral-shell-%x", sha256.Sum256([]byte(db))))
	if err := d.shells.load(root); err != nil {
		d.shells.root = ""
		fmt.Fprintln(os.Stderr, "shell session initialization:", err)
		return
	}
	d.reapShellSessions(time.Now())
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-d.idleCompactStop:
				return
			case now := <-tick.C:
				d.reapShellSessions(now)
			}
		}
	}()
}

// A workspace mount must never expose other sessions' private files.
func shellWorkspaceOverlaps(root, ws string) bool {
	root = filepath.Clean(root) + "/"
	ws = filepath.Clean(ws) + "/"
	return strings.HasPrefix(root, ws) || strings.HasPrefix(ws, root) || ws == "//"
}
