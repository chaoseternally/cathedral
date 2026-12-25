package main

import (
	"flick.app/flickrt"
	"os"
	"path/filepath"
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

func isGitRepo(path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil && (info.IsDir() || info.Mode().IsRegular())
}

func (d *cathedralDaemon) projectRecord(id string) (projectRecord, error) {
	rec := projectRecord{ID: id}
	err := d.store.reader().QueryRow(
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

// handleProjectSubroutes is gone: terminals are served by the Flick router now.

// ffiLoadCrons is the FFI entry point for cron startup after the daemon
// exists; the scheduler itself stays in this file.
func ffiLoadCrons(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).loadAndStartCrons()
	return flickrt.Unit
}
