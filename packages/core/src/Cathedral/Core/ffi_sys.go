package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Projects: recent project registry, folder browser, per-project layout
// ============================================================================

// projectRecord is one entry of GET /api/projects. root_path is canonical
// (absolute, symlinks resolved) and unique, so opening the same folder twice
// never duplicates the recent list.
type projectRecord struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	RootPath     string `json:"root_path"`
	LayoutJSON   string `json:"layout_json"`
	LastOpenedAt string `json:"last_opened_at"`
	Exists       bool   `json:"exists"`
	IsGit        bool   `json:"is_git"`
}

// canonicalProjectDir normalizes a user-supplied folder path and rejects
// anything that is not an existing directory, with an error suitable to show.
func canonicalProjectDir(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" {
		return "", errors.New("path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("invalid path %q", path)
	}
	clean := filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("directory not found: %s", clean)
		}
		return "", fmt.Errorf("cannot access %s: %v", clean, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", clean)
	}
	return clean, nil
}

func isGitRepo(path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil && (info.IsDir() || info.Mode().IsRegular())
}

func (d *cathedralDaemon) projectRecord(id string) (projectRecord, error) {
	rec := projectRecord{ID: id}
	err := d.store.db.QueryRow(
		"SELECT name, root_path, layout_json, last_opened_at FROM projects WHERE id = ?", id,
	).Scan(&rec.Name, &rec.RootPath, &rec.LayoutJSON, &rec.LastOpenedAt)
	if err != nil {
		return rec, err
	}
	if info, statErr := os.Stat(rec.RootPath); statErr == nil && info.IsDir() {
		rec.Exists = true
	}
	rec.IsGit = rec.Exists && isGitRepo(rec.RootPath)
	return rec, nil
}

// handleProjects serves GET /api/projects: recent projects, newest first.
func (d *cathedralDaemon) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rows, err := d.store.db.Query(
		"SELECT id, name, root_path, layout_json, last_opened_at FROM projects ORDER BY last_opened_at DESC",
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	projects := []projectRecord{}
	for rows.Next() {
		rec := projectRecord{}
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.RootPath, &rec.LayoutJSON, &rec.LastOpenedAt); err != nil {
			continue
		}
		if info, statErr := os.Stat(rec.RootPath); statErr == nil && info.IsDir() {
			rec.Exists = true
		}
		rec.IsGit = rec.Exists && isGitRepo(rec.RootPath)
		projects = append(projects, rec)
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

// handleProjectOpen serves POST /api/projects/open {path}: registers the folder
// in the recent list (or refreshes an existing entry) and returns it.
func (d *cathedralDaemon) handleProjectOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	root, err := canonicalProjectDir(req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var id string
	err = d.store.db.QueryRow("SELECT id FROM projects WHERE root_path = ?", root).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id = newID("prj")
		if _, err := d.store.db.Exec(
			"INSERT INTO projects (id, name, root_path, layout_json, last_opened_at) VALUES (?, ?, ?, '', ?)",
			id, filepath.Base(root), root, now,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	default:
		if _, err := d.store.db.Exec(
			"UPDATE projects SET name = ?, last_opened_at = ? WHERE id = ?",
			filepath.Base(root), now, id,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// handleProjectSubroutes serves DELETE /api/projects/:id and
// PUT /api/projects/:id/layout. Nothing is deleted from disk.
func (d *cathedralDaemon) handleProjectSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project id is required"})
		return
	}
	isLayout := len(parts) == 2 && parts[1] == "layout"
	isTerminals := len(parts) == 2 && parts[1] == "terminals"
	isFile := len(parts) == 2 && parts[1] == "file"
	isGitStatus := len(parts) == 2 && parts[1] == "git/status"
	isGitDiff := len(parts) == 2 && parts[1] == "git/diff"
	isGitStage := len(parts) == 2 && (parts[1] == "git/stage" || parts[1] == "git/unstage")
	isGitCommit := len(parts) == 2 && parts[1] == "git/commit"
	switch {
	case isLayout && r.Method == http.MethodPut:
		d.saveProjectLayout(w, r, id)
	case isTerminals:
		d.handleProjectTerminals(w, r, id)
	case isFile:
		d.handleProjectFile(w, r, id)
	case isGitStatus:
		d.handleProjectGitStatus(w, r, id)
	case isGitDiff:
		d.handleProjectGitDiff(w, r, id)
	case isGitStage:
		d.handleProjectGitIndex(w, r, id, strings.TrimPrefix(parts[1], "git/"))
	case isGitCommit:
		d.handleProjectGitCommit(w, r, id)
	case len(parts) == 1 && r.Method == http.MethodDelete:
		res, err := d.store.db.Exec("DELETE FROM projects WHERE id = ?", id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// saveProjectLayout stores the pane layout and open tabs of one project.
func (d *cathedralDaemon) saveProjectLayout(w http.ResponseWriter, r *http.Request, id string) {
	var req struct {
		LayoutJSON string          `json:"layout_json"`
		Layout     json.RawMessage `json:"layout"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	raw := strings.TrimSpace(req.LayoutJSON)
	if raw == "" && len(req.Layout) > 0 {
		raw = string(req.Layout)
	}
	if raw != "" && !json.Valid([]byte(raw)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "layout must be valid JSON"})
		return
	}
	if len(raw) > 512*1024 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "layout is too large"})
		return
	}
	res, err := d.store.db.Exec("UPDATE projects SET layout_json = ? WHERE id = ?", raw, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": id, "size": len(raw)})
}

// fsDir is one subdirectory offered by the folder picker.
type fsDir struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsGit bool   `json:"is_git"`
}

// handleFSDirs serves GET /api/fs/dirs?path=<dir> for the project picker:
// one level of subdirectories, ".." via parent, home as the default root.
func (d *cathedralDaemon) handleFSDirs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("path"))
	home, _ := os.UserHomeDir()
	if raw == "" {
		raw = home
	}
	if raw == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	clean := filepath.Clean(abs)
	info, err := os.Stat(clean)
	if err != nil {
		msg := "cannot access " + clean
		if os.IsNotExist(err) {
			msg = "directory not found: " + clean
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if !info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "not a directory: " + clean})
		return
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	dirs := []fsDir{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(clean, entry.Name())
		dirs = append(dirs, fsDir{Name: entry.Name(), Path: full, IsGit: isGitRepo(full)})
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	parent := filepath.Dir(clean)
	if parent == clean {
		parent = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":   clean,
		"parent": parent,
		"home":   home,
		"dirs":   dirs,
	})
}

// workspaceRoot resolves the workspace of a request: ?project=<id> from the
// projects table, falling back to the daemon's default workspace.
func (d *cathedralDaemon) workspaceRoot(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.TrimSpace(r.URL.Query().Get("project"))
	if id == "" {
		return d.workspaceDir, true
	}
	var root string
	if err := d.store.db.QueryRow("SELECT root_path FROM projects WHERE id = ?", id).Scan(&root); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown project: " + id})
		return "", false
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + root})
		return "", false
	}
	return root, true
}

func (d *cathedralDaemon) handleWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	root, ok := d.workspaceRoot(w, r)
	if !ok {
		return
	}
	files := []string{}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() && (name == ".git" || name == "node_modules" || name == "dist" || name == ".flick" || name == ".cathedral") {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, rel)
			if len(files) >= 300 {
				return filepath.SkipAll
			}
		}
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// treeNode is one lazily-loaded entry of the workspace file tree.
// Paths are slash-separated and always relative to the workspace root.
type treeNode struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Kind        string `json:"kind"` // dir | file | symlink
	Ignored     bool   `json:"ignored"`
	HasChildren bool   `json:"has_children"`
}

// handleWorkspaceTree lists one directory level of the workspace:
// GET /api/workspace/tree?path=<rel> (rel omitted or "." -> workspace root).
// Hidden entries are shown; symlinks are never followed, so directory
// cycles cannot make the tree descend forever.
func (d *cathedralDaemon) handleWorkspaceTree(w http.ResponseWriter, r *http.Request) {
	root, ok := d.workspaceRoot(w, r)
	if !ok {
		return
	}
	rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Query().Get("path"))), "./")
	if rel == "." {
		rel = ""
	}
	if rel != "" {
		if _, err := resolveSafePathIn(root, rel); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path escapes workspace"})
			return
		}
	}
	abs := root
	if rel != "" {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !info.IsDir() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "not a directory"})
			return
		}
		abs = filepath.Join(root, filepath.FromSlash(rel))
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}

	rels := make([]string, 0, len(entries))
	for _, e := range entries {
		childRel := e.Name()
		if rel != "" {
			childRel = rel + "/" + e.Name()
		}
		rels = append(rels, childRel)
	}
	ignored := gitIgnored(root, rels)

	dirs := []treeNode{}
	rest := []treeNode{}
	for i, e := range entries {
		node := treeNode{Name: e.Name(), Path: rels[i]}
		switch {
		case e.Type()&os.ModeSymlink != 0:
			node.Kind = "symlink"
		case e.IsDir():
			node.Kind = "dir"
			if sub, err := os.ReadDir(filepath.Join(abs, e.Name())); err == nil && len(sub) > 0 {
				node.HasChildren = true
			}
		default:
			node.Kind = "file"
		}
		if node.Kind == "dir" && (e.Name() == ".git" || ignored[rels[i]]) {
			node.Ignored = true
		} else if node.Kind != "dir" {
			node.Ignored = ignored[rels[i]]
		}
		if node.Kind == "dir" {
			dirs = append(dirs, node)
		} else {
			rest = append(rest, node)
		}
	}
	sortDirsByName(dirs)
	sortDirsByName(rest)
	nodes := append(dirs, rest...)
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "nodes": nodes})
}

func sortDirsByName(nodes []treeNode) {
	sort.Slice(nodes, func(i, j int) bool {
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
}

// gitIgnored asks git which of the given workspace-relative paths are
// excluded by .gitignore. Outside a git repository nothing is ignored.
func gitIgnored(root string, rels []string) map[string]bool {
	out := map[string]bool{}
	if len(rels) == 0 {
		return out
	}
	stdout := &bytes.Buffer{}
	cmd := exec.Command("git", "-C", root, "check-ignore", "--stdin")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return out
	}
	cmd.Stdout = stdout
	if err := cmd.Start(); err != nil {
		return out
	}
	_, _ = io.WriteString(stdin, strings.Join(rels, "\n"))
	_ = stdin.Close()
	_ = cmd.Wait()
	for _, line := range strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n") {
		if line != "" {
			out[line] = true
		}
	}
	return out
}

func (d *cathedralDaemon) handleWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	root, ok := d.workspaceRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	clean := filepath.Clean(rel)
	if rel == "" || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	b, err := os.ReadFile(filepath.Join(root, clean))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": clean, "content": string(b)})
}

func (d *cathedralDaemon) handleWorkspaceGit(w http.ResponseWriter, r *http.Request) {
	root, ok := d.workspaceRoot(w, r)
	if !ok {
		return
	}
	isGit := isGitRepo(root)
	cmd := exec.Command("git", "-C", root, "status", "--porcelain")
	out, _ := cmd.Output()
	type gitFile struct {
		Status string `json:"status"`
		Path   string `json:"path"`
	}
	items := []gitFile{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		st := strings.TrimSpace(line[:2])
		p := strings.TrimSpace(line[3:])
		items = append(items, gitFile{Status: st, Path: p})
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": root, "is_git": isGit, "changes": items})
}

func (d *cathedralDaemon) handleWorkspaceDiff(w http.ResponseWriter, r *http.Request) {
	root, ok := d.workspaceRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	args := []string{"-C", root, "diff"}
	if rel != "" {
		args = append(args, "--", filepath.Clean(rel))
	}
	out, _ := exec.Command("git", args...).Output()
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "diff": string(out)})
}

// ============================================================================
// Project files, Git status/diff and staging (FILES-GIT-DIFF-SPEC)
// ============================================================================

const (
	// projectFileLimit caps a text file read so a huge or minified file cannot
	// stall the daemon or the browser's main thread.
	projectFileLimit = 1 << 20
	// projectDiffLimit caps one concrete diff command's output for the same
	// reason; the response tells the UI when the diff was cut.
	projectDiffLimit = 4 << 20
)

type projectFileView struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	IsBinary  bool   `json:"is_binary"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

type gitFileChange struct {
	Status    string `json:"status"`
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Untracked bool   `json:"untracked,omitempty"`
}

type diffHunk struct {
	Index    int      `json:"index"`
	Header   string   `json:"header"`
	HunkHash string   `json:"hunk_hash"`
	Lines    []string `json:"lines"`
}

type diffFile struct {
	Path      string     `json:"path"`
	OldPath   string     `json:"old_path,omitempty"`
	Scope     string     `json:"diff_scope"`
	IsBinary  bool       `json:"is_binary"`
	Size      int64      `json:"size"`
	Truncated bool       `json:"truncated"`
	Preamble  []string   `json:"preamble"`
	Hunks     []diffHunk `json:"hunks"`
}

// cappedBuffer keeps the first max bytes of a command's stdout and records
// whether anything was dropped, so a malformed tail never hides the header.
type cappedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.max <= 0 {
		return len(p), nil
	}
	remaining := b.max - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *cappedBuffer) String() string { return b.buf.String() }

// runGit executes git inside root and returns stdout, capped stdout truncation
// and, on failure, the stderr text suitable to show in the Git panel.
func runGit(root string, maxOut int, args ...string) (string, bool, error) {
	full := append([]string{"-C", root}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
	stdout := &cappedBuffer{max: maxOut}
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), stdout.truncated, errors.New(msg)
	}
	return stdout.String(), stdout.truncated, nil
}

// resolveProjectFile validates a workspace-relative path and resolves symlinks,
// refusing anything that leaves the project root.
func resolveProjectFile(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", errors.New("path is required")
	}
	abs, err := resolveSafePathIn(root, rel)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	base := filepath.Clean(root)
	if resolved != base && !strings.HasPrefix(resolved, base+string(os.PathSeparator)) {
		return "", errors.New("path escapes workspace")
	}
	return resolved, nil
}

func readProjectFile(root, rel string) (projectFileView, error) {
	view := projectFileView{Path: filepath.ToSlash(filepath.Clean(rel))}
	abs, err := resolveProjectFile(root, rel)
	if err != nil {
		return view, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return view, err
	}
	if !info.Mode().IsRegular() {
		return view, errors.New("not a regular file")
	}
	view.Size = info.Size()
	f, err := os.Open(abs)
	if err != nil {
		return view, err
	}
	defer f.Close()
	buf := make([]byte, projectFileLimit)
	n, readErr := io.ReadFull(f, buf)
	if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) && !errors.Is(readErr, io.EOF) {
		return view, readErr
	}
	data := buf[:n]
	view.Truncated = info.Size() > int64(n)
	if bytes.IndexByte(data, 0) >= 0 {
		view.IsBinary = true
		return view, nil
	}
	view.Content = string(data)
	return view, nil
}

// handleProjectFile serves GET /api/projects/:id/file?path=<rel>.
func (d *cathedralDaemon) handleProjectFile(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	if !rec.Exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + rec.RootPath})
		return
	}
	view, err := readProjectFile(rec.RootPath, r.URL.Query().Get("path"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func unquoteGitPath(token string) string {
	token = strings.TrimSpace(token)
	if len(token) >= 2 && token[0] == '"' {
		if v, err := strconv.Unquote(token); err == nil {
			return v
		}
	}
	return token
}

// splitGitTokens splits the two path tokens of a `diff --git` line while
// honouring git's C-style quoting.
func splitGitTokens(s string) []string {
	tokens := []string{}
	for i := 0; i < len(s); {
		for i < len(s) && s[i] == ' ' {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		if s[i] == '"' {
			i++
			for i < len(s) {
				if s[i] == '\\' {
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					break
				}
				i++
			}
		} else {
			for i < len(s) && s[i] != ' ' {
				i++
			}
		}
		if i > len(s) {
			i = len(s)
		}
		tokens = append(tokens, s[start:i])
	}
	return tokens
}

func diffSidePath(side string) string {
	side = unquoteGitPath(side)
	if side == "" || side == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(side, "a/") || strings.HasPrefix(side, "b/") {
		return side[2:]
	}
	return side
}

func hashHunk(path, header string, lines []string) string {
	sum := sha256.Sum256([]byte(path + "\x00" + header + "\x00" + strings.Join(lines, "\n")))
	return fmt.Sprintf("%x", sum[:])
}

// parseUnifiedDiff turns raw `git diff` output into per-file hunks with stable
// content hashes. It is intentionally line-based: diff bodies are not JSON and
// every byte here is display-only.
func parseUnifiedDiff(raw, scope string) []diffFile {
	files := []diffFile{}
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), projectDiffLimit)
	var cur *diffFile
	var oldSide, newSide string
	var hunk *diffHunk
	flushHunk := func() {
		if cur == nil || hunk == nil {
			return
		}
		hunk.HunkHash = hashHunk(cur.Path, hunk.Header, hunk.Lines)
		cur.Hunks = append(cur.Hunks, *hunk)
		hunk = nil
	}
	flushFile := func() {
		flushHunk()
		if cur == nil {
			return
		}
		if cur.Path == "" {
			cur.Path = newSide
		}
		if cur.Path == "" {
			cur.Path = oldSide
		}
		if cur.OldPath == "" && oldSide != "" && oldSide != cur.Path {
			cur.OldPath = oldSide
		}
		files = append(files, *cur)
		cur = nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "diff --git ") {
			flushFile()
			cur = &diffFile{Scope: scope, Preamble: []string{}, Hunks: []diffHunk{}}
			tokens := splitGitTokens(strings.TrimPrefix(line, "diff --git "))
			if len(tokens) == 2 {
				oldSide = diffSidePath(tokens[0])
				newSide = diffSidePath(tokens[1])
			} else {
				oldSide, newSide = "", ""
			}
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasPrefix(line, "@@") {
			flushHunk()
			hunk = &diffHunk{Index: len(cur.Hunks), Header: line, Lines: []string{}}
			continue
		}
		if hunk != nil {
			hunk.Lines = append(hunk.Lines, line)
			continue
		}
		cur.Preamble = append(cur.Preamble, line)
		switch {
		case strings.HasPrefix(line, "rename from "):
			cur.OldPath = unquoteGitPath(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			cur.Path = unquoteGitPath(strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "--- "):
			if p := diffSidePath(strings.TrimPrefix(line, "--- ")); p != "" {
				oldSide = p
			}
		case strings.HasPrefix(line, "+++ "):
			if p := diffSidePath(strings.TrimPrefix(line, "+++ ")); p != "" {
				newSide = p
			}
		case strings.HasPrefix(line, "Binary files "), strings.HasPrefix(line, "GIT binary patch"):
			cur.IsBinary = true
		}
	}
	flushFile()
	return files
}

// parseGitStatusZ understands `git status --porcelain=v1 -z`. An entry is
// "XY <new-path>\0<old-path>\0" for renames and copies.
func parseGitStatusZ(raw string) (staged, unstaged []gitFileChange) {
	parts := strings.Split(raw, "\x00")
	staged = []gitFileChange{}
	unstaged = []gitFileChange{}
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 3 {
			continue
		}
		x, y := entry[0], entry[1]
		path := entry[3:]
		oldPath := ""
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(parts) {
				oldPath = parts[i+1]
				i++
			}
		}
		untracked := x == '?' && y == '?'
		if x != ' ' && x != '?' && x != '!' {
			staged = append(staged, gitFileChange{Status: string(x), Path: path, OldPath: oldPath})
		}
		if untracked {
			unstaged = append(unstaged, gitFileChange{Status: "??", Path: path, Untracked: true})
		} else if y != ' ' && y != '!' {
			unstaged = append(unstaged, gitFileChange{Status: string(y), Path: path, OldPath: oldPath})
		}
	}
	return staged, unstaged
}

func (d *cathedralDaemon) readGitStatus(root string) (string, []gitFileChange, []gitFileChange) {
	head, _, _ := runGit(root, 4096, "rev-parse", "--verify", "--short", "HEAD")
	out, _, _ := runGit(root, 8<<20, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	staged, unstaged := parseGitStatusZ(out)
	return strings.TrimSpace(head), staged, unstaged
}

// syntheticUntrackedDiff renders an untracked file as an added file without
// mutating the index (git add -N would).
func syntheticUntrackedDiff(root, rel string) diffFile {
	view, err := readProjectFile(root, rel)
	file := diffFile{
		Path:      filepath.ToSlash(rel),
		Scope:     "unstaged",
		Size:      view.Size,
		Truncated: view.Truncated,
		Preamble:  []string{"new file mode 100644"},
		Hunks:     []diffHunk{},
	}
	if err != nil {
		return file
	}
	if view.IsBinary {
		file.IsBinary = true
		file.Preamble = append(file.Preamble, "Binary files /dev/null and b/"+file.Path+" differ")
		return file
	}
	lines := strings.Split(view.Content, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return file
	}
	body := make([]string, 0, len(lines))
	for _, line := range lines {
		body = append(body, "+"+line)
	}
	header := fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines))
	file.Hunks = append(file.Hunks, diffHunk{
		Index:    0,
		Header:   header,
		HunkHash: hashHunk(file.Path, header, body),
		Lines:    body,
	})
	return file
}

func (d *cathedralDaemon) projectDiff(root, scope, rel string) ([]diffFile, bool) {
	files := []diffFile{}
	truncated := false
	pathArgs := []string{}
	if rel != "" {
		pathArgs = []string{"--", rel}
	}
	collect := func(gitScope string, extra ...string) {
		args := []string{"diff", "--no-color", "--no-ext-diff"}
		args = append(args, extra...)
		args = append(args, pathArgs...)
		out, cut, err := runGit(root, projectDiffLimit, args...)
		if err != nil {
			return
		}
		truncated = truncated || cut
		parsed := parseUnifiedDiff(out, gitScope)
		if cut && len(parsed) > 0 {
			parsed[len(parsed)-1].Truncated = true
		}
		files = append(files, parsed...)
	}
	if scope == "staged" || scope == "all" {
		collect("staged", "--cached")
	}
	if scope == "unstaged" || scope == "all" {
		collect("unstaged")
		_, _, unstaged := d.readGitStatus(root)
		for _, change := range unstaged {
			if !change.Untracked {
				continue
			}
			if rel != "" && change.Path != rel {
				continue
			}
			file := syntheticUntrackedDiff(root, change.Path)
			truncated = truncated || file.Truncated
			files = append(files, file)
		}
	}
	for i := range files {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(files[i].Path))); err == nil {
			files[i].Size = info.Size()
		}
	}
	return files, truncated
}

// handleProjectGitStatus serves GET /api/projects/:id/git/status.
func (d *cathedralDaemon) handleProjectGitStatus(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	if !rec.Exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + rec.RootPath})
		return
	}
	isGit := isGitRepo(rec.RootPath)
	head := ""
	staged := []gitFileChange{}
	unstaged := []gitFileChange{}
	if isGit {
		head, staged, unstaged = d.readGitStatus(rec.RootPath)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"root":     rec.RootPath,
		"is_git":   isGit,
		"head":     head,
		"staged":   staged,
		"unstaged": unstaged,
	})
}

// handleProjectGitDiff serves GET /api/projects/:id/git/diff?scope=&path=.
func (d *cathedralDaemon) handleProjectGitDiff(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	if !rec.Exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + rec.RootPath})
		return
	}
	isGit := isGitRepo(rec.RootPath)
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	switch scope {
	case "", "unstaged":
		scope = "unstaged"
	case "staged", "all":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "scope must be staged, unstaged or all"})
		return
	}
	rel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(r.URL.Query().Get("path"))))
	if rel == "." {
		rel = ""
	}
	if rel != "" {
		if _, err := resolveSafePathIn(rec.RootPath, rel); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path escapes workspace"})
			return
		}
	}
	files := []diffFile{}
	truncated := false
	if isGit {
		files, truncated = d.projectDiff(rec.RootPath, scope, rel)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"root":       rec.RootPath,
		"is_git":     isGit,
		"diff_scope": scope,
		"truncated":  truncated,
		"files":      files,
	})
}

// handleProjectGitIndex serves POST /api/projects/:id/git/{stage,unstage}.
func (d *cathedralDaemon) handleProjectGitIndex(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	if !rec.Exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + rec.RootPath})
		return
	}
	if !isGitRepo(rec.RootPath) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project is not a git repository"})
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	rel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(req.Path)))
	if rel == "" || rel == "." {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}
	if _, err := resolveSafePathIn(rec.RootPath, rel); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path escapes workspace"})
		return
	}
	var gitErr error
	if action == "stage" {
		_, _, gitErr = runGit(rec.RootPath, 1<<20, "add", "--", rel)
	} else {
		_, _, gitErr = runGit(rec.RootPath, 1<<20, "restore", "--staged", "--", rel)
		if gitErr != nil {
			if head, _, _ := runGit(rec.RootPath, 1024, "rev-parse", "--verify", "HEAD"); strings.TrimSpace(head) == "" {
				_, _, gitErr = runGit(rec.RootPath, 1<<20, "rm", "--cached", "--ignore-unmatch", "--", rel)
			} else {
				_, _, gitErr = runGit(rec.RootPath, 1<<20, "reset", "-q", "HEAD", "--", rel)
			}
		}
	}
	if gitErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": gitErr.Error()})
		return
	}
	head, staged, unstaged := d.readGitStatus(rec.RootPath)
	writeJSON(w, http.StatusOK, map[string]any{
		"path":     rel,
		"action":   action,
		"head":     head,
		"staged":   staged,
		"unstaged": unstaged,
	})
}

// handleProjectGitCommit serves POST /api/projects/:id/git/commit. It commits
// exactly the index: staged files are never amended automatically.
func (d *cathedralDaemon) handleProjectGitCommit(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	if !rec.Exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project folder is unavailable: " + rec.RootPath})
		return
	}
	if !isGitRepo(rec.RootPath) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project is not a git repository"})
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "commit message is required"})
		return
	}
	_, staged, _ := d.readGitStatus(rec.RootPath)
	if len(staged) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nothing staged"})
		return
	}
	out, cut, gitErr := runGit(rec.RootPath, 1<<20, "commit", "-m", req.Message)
	if gitErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": gitErr.Error()})
		return
	}
	sha, _, _ := runGit(rec.RootPath, 1024, "rev-parse", "--short", "HEAD")
	head := strings.TrimSpace(sha)
	message := strings.TrimSpace(out)
	if cut {
		message = message + "\n[output truncated]"
	}
	writeJSON(w, http.StatusOK, map[string]any{"commit": head, "output": message})
}

// ffiLoadCrons is the FFI entry point for cron startup after the daemon
// exists; the scheduler itself stays in this file.
func ffiLoadCrons(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).loadAndStartCrons()
	return flickrt.Unit
}
