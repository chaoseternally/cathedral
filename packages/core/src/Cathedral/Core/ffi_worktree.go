package main

import (
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"flick.app/flickrt"
)

// Git worktree primitives for isolated chat sessions. The rules that decide
// paths, branch names and HTTP shapes live in Flick (Worktree.fl,
// Api/SessionWorktree.fl); this file only runs git and reports structured
// outcomes the API maps to status/merge/discard responses.

type worktreeStatusInfo struct {
	Enabled         bool
	WorktreePath    string
	WorktreeBranch  string
	BaseBranch      string
	SourceWorkspace string
	DirtyFiles      int
	DirtyFilePaths  []string
	AheadCommits    int
	Hint            string
}

type worktreeMergeInfo struct {
	OK               bool
	Message          string
	Dirty            bool
	DirtyFiles       int
	AheadCommits     int
	SourceDirtyFiles int
	ConflictFiles    []string
	Hint             string
	AutoCommitted    bool
}

func runWorktreeGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			return "", err
		}
		return text, errWithText(text)
	}
	return text, nil
}

type worktreeError string

func (e worktreeError) Error() string { return string(e) }
func errWithText(text string) error   { return worktreeError(text) }

func worktreeDirtyPaths(dir string) []string {
	out, err := runWorktreeGit(dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil || out == "" {
		// runWorktreeGit trims; re-read raw is unnecessary for counting here
		// because porcelain -z entries survive trimming except a trailing NUL.
		if out == "" {
			return []string{}
		}
	}
	parts := strings.Split(out, "\x00")
	seen := map[string]bool{}
	paths := []string{}
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 3 {
			continue
		}
		x, y := entry[0], entry[1]
		path := entry[3:]
		if (x == 'R' || x == 'C' || y == 'R' || y == 'C') && i+1 < len(parts) {
			i++ // consume the old-path NUL part
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

func worktreeAhead(dir, base, branch string) int {
	if base == "" || branch == "" {
		return 0
	}
	out, err := runWorktreeGit(dir, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func worktreeConflictPaths(dir string) []string {
	out, err := runWorktreeGit(dir, "diff", "--name-only", "--diff-filter=U")
	if err == nil && out != "" {
		paths := []string{}
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				paths = append(paths, line)
			}
		}
		sort.Strings(paths)
		return paths
	}
	// Fallback: unmerged entries in porcelain output.
	raw, err := runWorktreeGit(dir, "status", "--porcelain=v1", "-z")
	if err != nil {
		return []string{}
	}
	paths := []string{}
	for i, entry := range strings.Split(raw, "\x00") {
		if len(entry) < 3 {
			continue
		}
		if entry[0] == 'U' || entry[1] == 'U' || (entry[0] == 'A' && entry[1] == 'A') || (entry[0] == 'D' && entry[1] == 'D') {
			_ = i
			paths = append(paths, entry[3:])
		}
	}
	sort.Strings(paths)
	return paths
}

func worktreeIsRepo(root string) bool {
	_, err := runWorktreeGit(root, "rev-parse", "--git-dir")
	return err == nil
}

func worktreeBranches(root string) ([]string, error) {
	if !worktreeIsRepo(root) {
		return nil, worktreeError("not a git repository")
	}
	out, err := runWorktreeGit(root, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return []string{}, nil
	}
	branches := []string{}
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			branches = append(branches, line)
		}
	}
	return branches, nil
}

func worktreeCurrentBranch(root string) string {
	out, err := runWorktreeGit(root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(out)
	if branch == "HEAD" {
		// Detached HEAD: the merge base is HEAD itself.
		return "HEAD"
	}
	return branch
}

func worktreeCreate(source, dest, branch, base string) error {
	if !worktreeIsRepo(source) {
		return worktreeError("project is not a git repository")
	}
	ref := strings.TrimSpace(base)
	if ref == "" {
		ref = worktreeCurrentBranch(source)
	}
	if ref == "" {
		ref = "HEAD"
	}
	if _, err := runWorktreeGit(source, "worktree", "add", "-b", branch, dest, ref); err != nil {
		return err
	}
	return nil
}

func worktreeStatus(source, wtPath, branch, base string) worktreeStatusInfo {
	info := worktreeStatusInfo{
		Enabled:         wtPath != "",
		WorktreePath:    wtPath,
		WorktreeBranch:  branch,
		BaseBranch:      base,
		SourceWorkspace: source,
		DirtyFilePaths:  []string{},
		Hint:            "",
	}
	if wtPath == "" {
		return info
	}
	info.DirtyFilePaths = worktreeDirtyPaths(wtPath)
	info.DirtyFiles = len(info.DirtyFilePaths)
	dir := source
	if dir == "" {
		dir = wtPath
	}
	info.AheadCommits = worktreeAhead(dir, base, branch)
	return info
}

func worktreeAutoCommit(wtPath, message string) error {
	if _, err := runWorktreeGit(wtPath, "add", "-A"); err != nil {
		return err
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "Cathedral: auto-commit worktree changes"
	}
	if _, err := runWorktreeGit(wtPath, "commit", "-m", msg); err != nil {
		return err
	}
	return nil
}

func worktreeMerge(source, wtPath, branch, base, strategy, commitMessage string, autoCommit bool) worktreeMergeInfo {
	info := worktreeMergeInfo{ConflictFiles: []string{}}
	strategy = strings.ToLower(strings.TrimSpace(strategy))
	if strategy != "squash" {
		strategy = "merge"
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = worktreeCurrentBranch(source)
	}
	if base == "" {
		base = "HEAD"
	}
	status := worktreeStatus(source, wtPath, branch, base)
	info.DirtyFiles = status.DirtyFiles
	info.AheadCommits = status.AheadCommits
	if status.DirtyFiles > 0 {
		info.Dirty = true
		if !autoCommit {
			info.Message = "worktree has uncommitted changes"
			info.Hint = "Commit the changes in the worktree, or enable auto-commit and merge again."
			return info
		}
		if err := worktreeAutoCommit(wtPath, commitMessage); err != nil {
			info.Message = err.Error()
			info.Hint = "Auto-commit failed; commit the changes manually (check git user.name/user.email) and merge again."
			return info
		}
		info.AutoCommitted = true
		info.Dirty = false
		info.DirtyFiles = 0
		info.AheadCommits = worktreeAhead(source, base, branch)
	}
	sourceDirty := worktreeDirtyPaths(source)
	info.SourceDirtyFiles = len(sourceDirty)
	if len(sourceDirty) > 0 {
		info.Message = "source workspace has uncommitted changes: " + strings.Join(sourceDirty, ", ")
		info.Hint = "Commit or stash the changes in the main workspace before merging."
		return info
	}
	if _, err := runWorktreeGit(source, "checkout", base); err != nil {
		info.Message = err.Error()
		info.Hint = "Could not switch the main workspace to the base branch."
		return info
	}
	if info.AheadCommits == 0 {
		info.OK = true
		info.Message = "already up to date"
		return info
	}
	abort := func() {
		_, _ = runWorktreeGit(source, "merge", "--abort")
		_, _ = runWorktreeGit(source, "reset", "--hard", "HEAD")
	}
	if strategy == "squash" {
		if _, err := runWorktreeGit(source, "merge", "--squash", branch); err != nil {
			info.ConflictFiles = worktreeConflictPaths(source)
			abort()
			info.Message = "squash merge conflict"
			info.Hint = "Merge was aborted and the base branch restored. Resolve the conflict in the worktree, commit, and merge again."
			return info
		}
		msg := strings.TrimSpace(commitMessage)
		if msg == "" {
			msg = "Merge worktree branch " + branch + " (squash)"
		}
		if _, err := runWorktreeGit(source, "commit", "-m", msg); err != nil {
			abort()
			info.Message = err.Error()
			info.Hint = "Squash commit failed; the base branch was restored."
			return info
		}
		info.OK = true
		info.Message = "squash merged " + branch + " into " + base
		return info
	}
	args := []string{"merge", "--no-edit", branch}
	if msg := strings.TrimSpace(commitMessage); msg != "" {
		args = []string{"merge", "-m", msg, branch}
	}
	if out, err := runWorktreeGit(source, args...); err != nil {
		info.ConflictFiles = worktreeConflictPaths(source)
		abort()
		info.Message = "merge conflict"
		if out != "" && len(info.ConflictFiles) == 0 {
			info.Message = out
		}
		info.Hint = "Merge was aborted and the base branch restored. Resolve the conflict in the worktree, commit, and merge again."
		return info
	}
	info.OK = true
	info.Message = "merged " + branch + " into " + base
	return info
}

func worktreeRemove(source, wtPath, branch string) error {
	var removeErr error
	if wtPath != "" && source != "" {
		if _, err := runWorktreeGit(source, "worktree", "remove", "--force", wtPath); err != nil {
			removeErr = err
		}
	}
	if branch != "" && source != "" {
		_, _ = runWorktreeGit(source, "branch", "-D", branch)
	}
	return removeErr
}

func stringListValue(items []string) []flickrt.Value {
	out := make([]flickrt.Value, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func ffiWorktreeBranches(_ *flickrt.Fiber, rootVal flickrt.Value) flickrt.Value {
	branches, err := worktreeBranches(flickrt.AsString(rootVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(stringListValue(branches))
}

func ffiWorktreeCurrentBranch(_ *flickrt.Fiber, rootVal flickrt.Value) flickrt.Value {
	return worktreeCurrentBranch(flickrt.AsString(rootVal))
}

func ffiWorktreeCreate(_ *flickrt.Fiber, sourceVal, destVal, branchVal, baseVal flickrt.Value) flickrt.Value {
	if err := worktreeCreate(
		flickrt.AsString(sourceVal), flickrt.AsString(destVal),
		flickrt.AsString(branchVal), flickrt.AsString(baseVal),
	); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiWorktreeStatus(_ *flickrt.Fiber, sourceVal, wtPathVal, branchVal, baseVal flickrt.Value) flickrt.Value {
	st := worktreeStatus(
		flickrt.AsString(sourceVal), flickrt.AsString(wtPathVal),
		flickrt.AsString(branchVal), flickrt.AsString(baseVal),
	)
	hint := flickrt.None
	if st.Hint != "" {
		hint = flickrt.Some(st.Hint)
	}
	return flatRecord(
		[]string{"enabled", "worktree_path", "worktree_branch", "base_branch", "source_workspace", "dirty_files", "dirty_file_paths", "ahead_commits", "conflicts_hint"},
		[]flickrt.Value{st.Enabled, st.WorktreePath, st.WorktreeBranch, st.BaseBranch, st.SourceWorkspace, int32(st.DirtyFiles), stringListValue(st.DirtyFilePaths), int32(st.AheadCommits), hint},
	)
}

func ffiWorktreeMerge(_ *flickrt.Fiber, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sourceVal := rec.Get("source_workspace")
	wtPathVal := rec.Get("worktree_path")
	branchVal := rec.Get("worktree_branch")
	baseVal := rec.Get("base_branch")
	strategyVal := rec.Get("strategy")
	messageVal := rec.Get("message")
	autoCommitVal := rec.Get("auto_commit")
	info := worktreeMerge(flickrt.AsString(sourceVal),
		flickrt.AsString(wtPathVal), flickrt.AsString(branchVal), flickrt.AsString(baseVal),
		flickrt.AsString(strategyVal), flickrt.AsString(messageVal), flickrt.AsBool(autoCommitVal),
	)
	hint := flickrt.None
	if info.Hint != "" {
		hint = flickrt.Some(info.Hint)
	}
	return flatRecord(
		[]string{"ok", "message", "dirty", "dirty_files", "ahead_commits", "source_dirty_files", "conflict_files", "conflicts_hint", "auto_committed"},
		[]flickrt.Value{info.OK, info.Message, info.Dirty, int32(info.DirtyFiles), int32(info.AheadCommits), int32(info.SourceDirtyFiles), stringListValue(info.ConflictFiles), hint, info.AutoCommitted},
	)
}

func ffiWorktreeRemove(_ *flickrt.Fiber, sourceVal, wtPathVal, branchVal flickrt.Value) flickrt.Value {
	if err := worktreeRemove(flickrt.AsString(sourceVal), flickrt.AsString(wtPathVal), flickrt.AsString(branchVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}
