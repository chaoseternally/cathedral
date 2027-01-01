package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestShellSessionTurnTTL(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	d := &cathedralDaemon{activeTurns: map[string]*activeTurn{}}
	if err := d.shells.load(root); err != nil {
		t.Fatal(err)
	}
	path, release, err := d.shells.acquire("one")
	if err != nil {
		t.Fatal(err)
	}
	release()
	end := time.Now().Add(time.Hour)
	d.shells.finished("one", end)
	// A later turn without tools must reset the durable clock as well.
	end = end.Add(14 * time.Minute)
	d.shells.finished("one", end)
	if err := d.shells.load(root); err != nil {
		t.Fatal(err)
	}
	check := func(now time.Time, want bool) {
		t.Helper()
		d.reapShellSessions(now)
		_, err := os.Stat(path)
		if (err == nil) != want {
			t.Fatalf("at %s: wanted exists=%t, stat: %v", now, want, err)
		}
	}
	check(end.Add(14*time.Minute), true)
	d.activeTurns["one"] = &activeTurn{}
	check(end.Add(16*time.Minute), true)
	delete(d.activeTurns, "one")
	check(end.Add(16*time.Minute), false)
}

func TestRemoveShellDirReadOnlyTree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "expired-1")
	mod := filepath.Join(root, "data", "home", "go", "pkg", "mod", "example.org", "pkg@v1.0.0")
	if err := os.MkdirAll(mod, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, "go.sum"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	// Go unpacks module directories and files read-only.
	if err := os.Chmod(filepath.Join(mod, "go.sum"), 0444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(mod, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(mod, 0700)
		_ = os.Chmod(filepath.Dir(mod), 0700)
	})
	removeShellDir(root)
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("read-only tree survived cleanup: %v", err)
	}
}

func TestShellSessionIsolation(t *testing.T) {
	var s shellSessions
	if err := s.load(filepath.Join(t.TempDir(), "sessions")); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	pol := defaultPolicyProfile()
	run := func(id, command string) {
		t.Helper()
		dir, release, err := s.acquire(id)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		args := daemonShellBwrapArgs(ws, pol, command, dir)
		if slices.Contains(args, "--unshare-net") != (pol.Net != "allow") {
			t.Fatal("wrong network policy")
		}
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("no bwrap")
		}
		cmd := exec.Command("bwrap", args...)
		cmd.Env = daemonShellEnv(shellSandboxHome)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	run("one", `echo a > /tmp/verify && echo b > "$HOME/test" && export FRESH=1`)
	run("one", `test "$(cat /tmp/verify)" = a && test "$(cat "$HOME/test")" = b && test -z "$FRESH"`)
	pol.Net = "ask"
	run("two", `test ! -e /tmp/verify && test ! -e "$HOME/test"`)
	path, release, err := s.acquire("one")
	if err != nil {
		t.Fatal(err)
	}
	s.drop("one")
	if _, err := os.Stat(path); err != nil {
		t.Fatal("deleted active mount")
	}
	release()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("mount still present")
	}
	pol.Net = "allow"
	run("one", `test ! -e /tmp/verify && test ! -e "$HOME/test"`)
}
