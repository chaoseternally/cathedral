package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func worktreeTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func worktreeTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	worktreeTestGit(t, dir, "-c", "init.defaultBranch=main", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreeTestGit(t, dir, "add", "-A")
	worktreeTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "base")
	return dir
}

// serviceCallTestDaemon builds a daemon over a real SQLite store and a git
// repo workspace, with the caller's plugin process configured to declare
// `requires`.
func serviceCallTestDaemon(t *testing.T, requires []string, disableGit bool) (*pluginProcess, string) {
	t.Helper()
	repo := worktreeTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS plugin_states ( plugin_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL )`); err != nil {
		t.Fatalf("create plugin_states: %v", err)
	}
	if disableGit {
		if _, err := store.db.Exec(`INSERT INTO plugin_states(plugin_id, enabled) VALUES('cathedral-git', 0)`); err != nil {
			t.Fatalf("disable cathedral-git: %v", err)
		}
	}
	d := &cathedralDaemon{store: store, hub: newWSHub(), workspaceDir: repo}
	d.plugins = newPluginPool(d)
	proc := &pluginProcess{
		daemon: d,
		cfg: pluginLaunchConfig{
			PluginID: "caller-plugin",
			Requires: requires,
		},
	}
	return proc, repo
}

func serviceCallParams(target, method string) json.RawMessage {
	return json.RawMessage(`{"target":"` + target + `","method":"` + method + `","params":{}}`)
}

func TestServiceCallDeniedWhenTargetNotInRequires(t *testing.T) {
	proc, _ := serviceCallTestDaemon(t, []string{}, false)
	result, rpcErr := proc.handleCallback("service/call", serviceCallParams("cathedral-git", "status"))
	if result != nil || rpcErr == nil {
		t.Fatalf("result=%v err=%v, want denial", result, rpcErr)
	}
	if !strings.Contains(rpcErr.Message, "service/call denied: target not in requires") {
		t.Fatalf("message=%q, want requires denial", rpcErr.Message)
	}
}

func TestServiceCallDeniedWhenTargetDisabled(t *testing.T) {
	proc, _ := serviceCallTestDaemon(t, []string{"cathedral-git"}, true)
	result, rpcErr := proc.handleCallback("service/call", serviceCallParams("cathedral-git", "status"))
	if result != nil || rpcErr == nil {
		t.Fatalf("result=%v err=%v, want denial", result, rpcErr)
	}
	if !strings.Contains(rpcErr.Message, "service/call denied: target plugin is disabled or unavailable") {
		t.Fatalf("message=%q, want disabled denial", rpcErr.Message)
	}
	// The dependency edge follows the target's own effective state.
	if proc.daemon.pluginEffectivelyEnabled("", "cathedral-worktree") {
		t.Fatal("cathedral-worktree must be effectively disabled while cathedral-git is disabled")
	}
}

func TestServiceCallGitStatusBranchesDiffSucceed(t *testing.T) {
	proc, repo := serviceCallTestDaemon(t, []string{"cathedral-git"}, false)

	result, rpcErr := proc.handleCallback("service/call", serviceCallParams("cathedral-git", "status"))
	if rpcErr != nil {
		t.Fatalf("status: %v", rpcErr)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		Root     string `json:"root"`
		IsGit    bool   `json:"is_git"`
		Head     string `json:"head"`
		Unstaged []struct {
			Status    string `json:"status"`
			Path      string `json:"path"`
			Untracked bool   `json:"untracked"`
		} `json:"unstaged"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatalf("decode status %s: %v", raw, err)
	}
	if !status.IsGit || status.Root != repo || status.Head == "" {
		t.Fatalf("status = %+v, want git repo %s with head", status, repo)
	}
	found := false
	for _, change := range status.Unstaged {
		if change.Path == "app.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("status unstaged = %+v, want app.txt change", status.Unstaged)
	}

	result, rpcErr = proc.handleCallback("service/call", serviceCallParams("cathedral-git", "branches"))
	if rpcErr != nil {
		t.Fatalf("branches: %v", rpcErr)
	}
	raw, _ = json.Marshal(result)
	var branches struct {
		Branches []string `json:"branches"`
		Current  string   `json:"current"`
	}
	if err := json.Unmarshal(raw, &branches); err != nil {
		t.Fatalf("decode branches %s: %v", raw, err)
	}
	if branches.Current != "main" || len(branches.Branches) != 1 || branches.Branches[0] != "main" {
		t.Fatalf("branches = %+v, want [main] current main", branches)
	}

	result, rpcErr = proc.handleCallback(
		"service/call",
		json.RawMessage(`{"target":"cathedral-git","method":"diff","params":{"scope":"unstaged","path":"app.txt"}}`),
	)
	if rpcErr != nil {
		t.Fatalf("diff: %v", rpcErr)
	}
	raw, _ = json.Marshal(result)
	var diff struct {
		IsGit bool `json:"is_git"`
		Files []struct {
			Path  string `json:"path"`
			Hunks []struct {
				Lines []string `json:"lines"`
				Hash  string   `json:"hunk_hash"`
			} `json:"hunks"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &diff); err != nil {
		t.Fatalf("decode diff %s: %v", raw, err)
	}
	if !diff.IsGit || len(diff.Files) != 1 || diff.Files[0].Path != "app.txt" {
		t.Fatalf("diff = %s, want one app.txt file", raw)
	}
	lines := diff.Files[0].Hunks[0].Lines
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "+changed") || !strings.Contains(joined, "-base") {
		t.Fatalf("diff lines = %q, want -base/+changed", joined)
	}
	if len(diff.Files[0].Hunks[0].Hash) != 64 {
		t.Fatalf("hunk hash = %q, want 64 hex chars", diff.Files[0].Hunks[0].Hash)
	}
}

func TestServiceCallUnknownGitMethodErrors(t *testing.T) {
	proc, _ := serviceCallTestDaemon(t, []string{"cathedral-git"}, false)
	_, rpcErr := proc.handleCallback("service/call", serviceCallParams("cathedral-git", "nope"))
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "unknown method for cathedral-git") {
		t.Fatalf("err=%v, want unknown method", rpcErr)
	}
}

func TestPluginEffectivelyEnabledBuiltinCascade(t *testing.T) {
	proc, _ := serviceCallTestDaemon(t, []string{"cathedral-git"}, false)
	if !proc.daemon.pluginEffectivelyEnabled("", "cathedral-git") {
		t.Fatal("cathedral-git must be effectively enabled by default")
	}
	if !proc.daemon.pluginEffectivelyEnabled("", "cathedral-worktree") {
		t.Fatal("cathedral-worktree must be effectively enabled while cathedral-git is enabled")
	}
}
