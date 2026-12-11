package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"flick.app/flickrt"
)

// ---------------------------------------------------------------------------
// File checkpoints (hidden git trees under refs/cathedral/checkpoints/...).
//
// A snapshot fills a throwaway GIT_INDEX_FILE with the whole worktree
// (`git add -A`: tracked + untracked non-ignored files), writes it as a tree
// and pins that tree to a private ref. The user's real index, HEAD, branches
// and reflog are never touched: update-ref only creates the hidden ref.
// Restore materializes a tree's blobs back onto disk by hand and deletes
// files that exist now but not in the tree; ignored files are untouched.
// ---------------------------------------------------------------------------

func validCheckpointID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func checkpointRefName(sessionID, checkpointID string) string {
	return "refs/cathedral/checkpoints/" + sessionID + "/" + checkpointID
}

func validTreeSHA(sha string) bool {
	if len(sha) != 40 && len(sha) != 64 {
		return false
	}
	for _, r := range sha {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			continue
		}
		return false
	}
	return true
}

// checkpointGitRoot resolves the worktree top level for `root` (which may be
// the repo root, a subdirectory, or a linked worktree). ok=false outside a
// git work tree — checkpoints are simply disabled there.
func checkpointGitRoot(root string) (string, bool) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", false
	}
	out, err := runCheckpointGit(root, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", false
	}
	top := strings.TrimSpace(out)
	if top == "" {
		return "", false
	}
	if inside, err := runCheckpointGit(root, nil, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(inside) != "true" {
		return "", false
	}
	return top, true
}

func runCheckpointGit(dir string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	env := append([]string{}, os.Environ()...)
	env = append(env, "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	env = append(env, extraEnv...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

// checkpointCurrentTree snapshots the whole worktree into the object store
// through a temporary index and returns the resulting tree SHA. The real
// index file is never read or written.
func checkpointCurrentTree(gitRoot string) (string, error) {
	indexFile, err := os.CreateTemp("", "cathedral-checkpoint-index-*")
	if err != nil {
		return "", err
	}
	indexPath := indexFile.Name()
	_ = indexFile.Close()
	// git creates the index itself; starting from an existing empty file
	// would be read as an empty (valid) index too, but removing it keeps
	// `git add` semantics identical to a fresh index.
	_ = os.Remove(indexPath)
	defer func() {
		_ = os.Remove(indexPath)
		_ = os.Remove(indexPath + ".lock")
	}()
	env := []string{"GIT_INDEX_FILE=" + indexPath}
	if _, err := runCheckpointGit(gitRoot, env, "add", "-A"); err != nil {
		return "", err
	}
	out, err := runCheckpointGit(gitRoot, env, "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(out)
	if !validTreeSHA(tree) {
		return "", fmt.Errorf("unexpected tree sha %q", tree)
	}
	return tree, nil
}

// snapshotCheckpointTree creates tree+ref for one checkpoint id.
func snapshotCheckpointTree(root, sessionID, checkpointID string) (string, string, bool, error) {
	if !validCheckpointID(sessionID) || !validCheckpointID(checkpointID) {
		return "", "", false, errors.New("invalid checkpoint id")
	}
	gitRoot, ok := checkpointGitRoot(root)
	if !ok {
		return "", "", false, nil
	}
	tree, err := checkpointCurrentTree(gitRoot)
	if err != nil {
		return "", "", false, err
	}
	ref := checkpointRefName(sessionID, checkpointID)
	if _, err := runCheckpointGit(gitRoot, nil, "update-ref", ref, tree); err != nil {
		return "", "", false, err
	}
	return tree, ref, true, nil
}

type checkpointFileChange struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type checkpointPreviewJSON struct {
	GitAvailable bool                   `json:"git_available"`
	Files        []checkpointFileChange `json:"files"`
	Additions    int                    `json:"additions"`
	Deletions    int                    `json:"deletions"`
}

func previewCheckpointTree(root, treeSHA string) (checkpointPreviewJSON, error) {
	empty := checkpointPreviewJSON{Files: []checkpointFileChange{}}
	if !validTreeSHA(treeSHA) {
		return empty, errors.New("invalid checkpoint tree")
	}
	gitRoot, ok := checkpointGitRoot(root)
	if !ok {
		return empty, nil
	}
	current, err := checkpointCurrentTree(gitRoot)
	if err != nil {
		return empty, err
	}
	// Direction: current -> target, i.e. exactly what a rewind would apply.
	// A = restored by the rewind (added), D = removed by it (deleted).
	nsOut, err := runCheckpointGit(gitRoot, nil, "diff", "--name-status", "-z", "--no-renames", current, treeSHA)
	if err != nil {
		return empty, err
	}
	numOut, err := runCheckpointGit(gitRoot, nil, "diff", "--numstat", "-z", "--no-renames", current, treeSHA)
	if err != nil {
		return empty, err
	}
	counts := map[string][2]int{}
	for _, entry := range strings.Split(strings.TrimSuffix(numOut, "\u0000"), "\u0000") {
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		add, _ := strconv.Atoi(parts[0]) // "-" for binary files counts as 0
		del, _ := strconv.Atoi(parts[1])
		counts[parts[2]] = [2]int{add, del}
	}
	parts := strings.Split(nsOut, "\u0000")
	files := []checkpointFileChange{}
	totalAdd, totalDel := 0, 0
	for i := 0; i+1 < len(parts); i += 2 {
		code, path := parts[i], parts[i+1]
		if path == "" {
			continue
		}
		status := "modified"
		switch {
		case strings.HasPrefix(code, "A"):
			status = "added"
		case strings.HasPrefix(code, "D"):
			status = "deleted"
		}
		c := counts[path]
		files = append(files, checkpointFileChange{Path: path, Status: status, Additions: c[0], Deletions: c[1]})
		totalAdd += c[0]
		totalDel += c[1]
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return checkpointPreviewJSON{GitAvailable: true, Files: files, Additions: totalAdd, Deletions: totalDel}, nil
}

type treeEntry struct {
	Mode string
	SHA  string
}

func listTreeEntries(gitRoot, treeSHA string) (map[string]treeEntry, error) {
	out, err := runCheckpointGit(gitRoot, nil, "ls-tree", "-r", "-z", treeSHA)
	if err != nil {
		return nil, err
	}
	entries := map[string]treeEntry{}
	for _, record := range strings.Split(strings.TrimSuffix(out, "\u0000"), "\u0000") {
		if record == "" {
			continue
		}
		meta, path, found := strings.Cut(record, "\t")
		if !found {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			continue
		}
		entries[path] = treeEntry{Mode: fields[0], SHA: fields[2]}
	}
	return entries, nil
}

func checkpointDest(gitRoot, rel string) (string, error) {
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == "." {
		return "", fmt.Errorf("unsafe checkpoint path %q", rel)
	}
	dest := filepath.Join(gitRoot, clean)
	relCheck, err := filepath.Rel(gitRoot, dest)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("checkpoint path escapes the workspace: %q", rel)
	}
	return dest, nil
}

func pruneCheckpointEmptyDirs(gitRoot, dir string) {
	for dir != gitRoot && strings.HasPrefix(dir, gitRoot) {
		if err := os.Remove(dir); err != nil {
			return // not empty (or already gone): stop climbing
		}
		dir = filepath.Dir(dir)
	}
}

func writeCheckpointEntry(gitRoot, path string, entry treeEntry) error {
	dest, err := checkpointDest(gitRoot, path)
	if err != nil {
		return err
	}
	if entry.Mode == "160000" {
		return nil // submodule pointer: never materialized by a file rewind
	}
	if info, err := os.Lstat(dest); err == nil && info.IsDir() {
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	cmd := exec.Command("git", "cat-file", "-p", entry.SHA)
	cmd.Dir = gitRoot
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	if entry.Mode == "120000" {
		out, err := cmd.Output()
		if err != nil {
			return err
		}
		_ = os.Remove(dest)
		return os.Symlink(string(out), dest)
	}
	_ = os.Remove(dest)
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	cmd.Stdout = file
	runErr := cmd.Run()
	closeErr := file.Close()
	if runErr != nil {
		return runErr
	}
	if closeErr != nil {
		return closeErr
	}
	mode := os.FileMode(0o644)
	if entry.Mode == "100755" {
		mode = 0o755
	}
	return os.Chmod(dest, mode)
}

// restoreCheckpointTree puts the worktree files back to `treeSHA`: files
// present now but absent from the tree are deleted, files whose blob/mode
// differ (or that are missing) are rewritten. Ignored files, the real index
// and HEAD are never touched. Returns how many files changed.
func restoreCheckpointTree(root, treeSHA string) (int, bool, error) {
	if !validTreeSHA(treeSHA) {
		return 0, false, errors.New("invalid checkpoint tree")
	}
	gitRoot, ok := checkpointGitRoot(root)
	if !ok {
		return 0, false, nil
	}
	current, err := checkpointCurrentTree(gitRoot)
	if err != nil {
		return 0, false, err
	}
	currentEntries, err := listTreeEntries(gitRoot, current)
	if err != nil {
		return 0, false, err
	}
	targetEntries, err := listTreeEntries(gitRoot, treeSHA)
	if err != nil {
		return 0, false, err
	}
	changed := 0
	// Deletions first so a path that becomes a directory (or vice versa)
	// never has to fight a leftover file.
	for path := range currentEntries {
		if _, kept := targetEntries[path]; kept {
			continue
		}
		dest, err := checkpointDest(gitRoot, path)
		if err != nil {
			return changed, true, err
		}
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			return changed, true, err
		}
		changed++
		pruneCheckpointEmptyDirs(gitRoot, filepath.Dir(dest))
	}
	paths := make([]string, 0, len(targetEntries))
	for path := range targetEntries {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		target := targetEntries[path]
		if target.Mode == "160000" {
			continue
		}
		if existing, present := currentEntries[path]; present && existing.SHA == target.SHA && existing.Mode == target.Mode {
			continue
		}
		if err := writeCheckpointEntry(gitRoot, path, target); err != nil {
			return changed, true, err
		}
		changed++
	}
	return changed, true, nil
}

// deleteCheckpointRefs removes every hidden ref of one session (best effort).
func deleteCheckpointRefs(root, sessionID string) bool {
	if !validCheckpointID(sessionID) {
		return false
	}
	gitRoot, ok := checkpointGitRoot(root)
	if !ok {
		return false
	}
	prefix := "refs/cathedral/checkpoints/" + sessionID + "/"
	out, err := runCheckpointGit(gitRoot, nil, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return false
	}
	removed := true
	for _, ref := range strings.Split(strings.TrimSpace(out), "\n") {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		if _, err := runCheckpointGit(gitRoot, nil, "update-ref", "-d", ref); err != nil {
			removed = false
		}
	}
	return removed
}

func ffiCheckpointGitAvailable(_ *flickrt.Fiber, rootVal flickrt.Value) flickrt.Value {
	_, ok := checkpointGitRoot(flickrt.AsString(rootVal))
	return ok
}

func ffiCheckpointSnapshot(_ *flickrt.Fiber, rootVal, sessionVal, checkpointVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	sessionID := flickrt.AsString(sessionVal)
	checkpointID := flickrt.AsString(checkpointVal)
	tree, ref, available, err := snapshotCheckpointTree(root, sessionID, checkpointID)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	body, _ := json.Marshal(map[string]any{
		"git_available": available,
		"tree_sha":      tree,
		"ref_name":      ref,
	})
	return flickrt.Ok(string(body))
}

func ffiCheckpointPreview(_ *flickrt.Fiber, rootVal, treeVal flickrt.Value) flickrt.Value {
	preview, err := previewCheckpointTree(flickrt.AsString(rootVal), flickrt.AsString(treeVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	body, _ := json.Marshal(preview)
	return flickrt.Ok(string(body))
}

func ffiCheckpointRestore(_ *flickrt.Fiber, rootVal, treeVal flickrt.Value) flickrt.Value {
	changed, available, err := restoreCheckpointTree(flickrt.AsString(rootVal), flickrt.AsString(treeVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	body, _ := json.Marshal(map[string]any{
		"git_available": available,
		"files_changed": changed,
	})
	return flickrt.Ok(string(body))
}

func ffiCheckpointDeleteRefs(_ *flickrt.Fiber, rootVal, sessionVal flickrt.Value) flickrt.Value {
	return deleteCheckpointRefs(flickrt.AsString(rootVal), flickrt.AsString(sessionVal))
}
