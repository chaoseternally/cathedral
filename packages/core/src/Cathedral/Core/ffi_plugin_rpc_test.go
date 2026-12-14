package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func pluginDataTestConfig(t *testing.T) (pluginLaunchConfig, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "run.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := pluginLaunchConfig{
		PluginID:  "demo-plugin",
		Root:      root,
		Command:   []string{"./run.sh"},
		TimeoutMS: pluginRPCDefaultTimeoutMS,
	}
	return cfg, root, filepath.Join(home, ".cathedral", "plugin-data", "demo-plugin")
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		if strings.HasPrefix(entry, key+"=") {
			return strings.TrimPrefix(entry, key+"=")
		}
	}
	return ""
}

func assertDataDir0700(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("data dir %s: %v", dir, err)
	}
	if !info.IsDir() {
		t.Fatalf("data dir %s is not a directory", dir)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("data dir perm = %04o, want 0700", perm)
	}
}

func TestPluginDataDirCreatedAndExportedInEnv(t *testing.T) {
	cfg, _, dataDir := pluginDataTestConfig(t)

	got, err := ensurePluginDataDir(cfg.PluginID)
	if err != nil {
		t.Fatal(err)
	}
	if got != dataDir {
		t.Fatalf("ensurePluginDataDir = %q, want %q", got, dataDir)
	}
	assertDataDir0700(t, dataDir)

	// Tightens a pre-existing permissive directory.
	if err := os.Chmod(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ensurePluginDataDir(cfg.PluginID); err != nil {
		t.Fatal(err)
	}
	assertDataDir0700(t, dataDir)

	if value := envValue(pluginProcessEnv(cfg, cfg.Root), "CATHEDRAL_PLUGIN_DATA_DIR"); value != dataDir {
		t.Fatalf("CATHEDRAL_PLUGIN_DATA_DIR = %q, want %q", value, dataDir)
	}
}

func TestPluginDataDirRejectsTraversal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, id := range []string{"", "../evil", "..", "a/b", "a\\b", ".hidden", "Bad Id", "UPPER"} {
		if _, err := pluginDataDir(id); err == nil {
			t.Fatalf("pluginDataDir(%q) succeeded, want error", id)
		}
		if _, err := ensurePluginDataDir(id); err == nil {
			t.Fatalf("ensurePluginDataDir(%q) succeeded, want error", id)
		}
	}
}

func TestBuildPluginCommandBindMountsDataDirUnderBwrap(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap not available")
	}
	t.Setenv("CATHEDRAL_PLUGIN_BWRAP", "1")
	cfg, _, dataDir := pluginDataTestConfig(t)

	cmd, err := buildPluginCommand(cfg, cfg.Root)
	if err != nil {
		t.Fatal(err)
	}
	assertDataDir0700(t, dataDir)

	args := cmd.Args
	bindAt := -1
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "--bind" && args[i+1] == dataDir && args[i+2] == dataDir {
			bindAt = i
			break
		}
	}
	if bindAt < 0 {
		t.Fatalf("bwrap args %v, want --bind %s %s", args, dataDir, dataDir)
	}
	roRootAt, chdirAt := -1, -1
	for i, arg := range args {
		if arg == "--ro-bind" && i+1 < len(args) && args[i+1] == cfg.Root && roRootAt < 0 {
			roRootAt = i
		}
		if arg == "--chdir" && chdirAt < 0 {
			chdirAt = i
		}
	}
	if roRootAt < 0 || chdirAt < 0 {
		t.Fatalf("bwrap args %v, want --ro-bind root and --chdir", args)
	}
	if !(bindAt < roRootAt && bindAt < chdirAt) {
		t.Fatalf("--bind data dir at %d, want before --ro-bind root at %d and --chdir at %d: %v", bindAt, roRootAt, chdirAt, args)
	}
	if value := envValue(cmd.Env, "CATHEDRAL_PLUGIN_DATA_DIR"); value != dataDir {
		t.Fatalf("cmd CATHEDRAL_PLUGIN_DATA_DIR = %q, want %q", value, dataDir)
	}
	if value := envValue(pluginProcessEnv(cfg, cfg.Root), "CATHEDRAL_PLUGIN_DATA_DIR"); value != dataDir {
		t.Fatalf("pluginProcessEnv CATHEDRAL_PLUGIN_DATA_DIR = %q, want %q", value, dataDir)
	}
}

func TestBuildPluginCommandPlainCreatesDataDir(t *testing.T) {
	t.Setenv("CATHEDRAL_PLUGIN_BWRAP", "0")
	cfg, _, dataDir := pluginDataTestConfig(t)

	cmd, err := buildPluginCommand(cfg, cfg.Root)
	if err != nil {
		t.Fatal(err)
	}
	assertDataDir0700(t, dataDir)
	if cmd.Args[0] == "bwrap" || strings.Contains(strings.Join(cmd.Args, " "), "--bind") {
		t.Fatalf("plain exec args = %v, want no bwrap/--bind", cmd.Args)
	}
	if value := envValue(cmd.Env, "CATHEDRAL_PLUGIN_DATA_DIR"); value != dataDir {
		t.Fatalf("cmd CATHEDRAL_PLUGIN_DATA_DIR = %q, want %q", value, dataDir)
	}
}
