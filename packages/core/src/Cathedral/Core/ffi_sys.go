package main

import (
	"errors"
	"flick.app/flickrt"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// handleProjectSubroutes is the remaining Go fallback: terminals need the
// request Origin/headers, so only that action still lives here.
func (d *cathedralDaemon) handleProjectSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project id is required"})
		return
	}
	if len(parts) == 2 && parts[1] == "terminals" {
		d.handleProjectTerminals(w, r, id)
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

// ffiLoadCrons is the FFI entry point for cron startup after the daemon
// exists; the scheduler itself stays in this file.
func ffiLoadCrons(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).loadAndStartCrons()
	return flickrt.Unit
}
