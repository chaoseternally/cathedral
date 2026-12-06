package main

import (
	"errors"
	"flick.app/flickrt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// plugin_states is the only persisted UI-plugin state in Phase 2. Discovery
// and manifest rules stay in Flick; this file owns the row shape and the one
// filesystem primitive that must reject symlink escapes.
type pluginStateRecord struct {
	PluginID string `json:"plugin_id"`
	Enabled  bool   `json:"enabled"`
}

func ffiListPluginStates(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	rows, err := d.store.db.Query(
		"SELECT plugin_id, enabled FROM plugin_states ORDER BY plugin_id ASC",
	)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	defer rows.Close()
	out := []flickrt.Value{}
	for rows.Next() {
		var id string
		var enabled int
		if err := rows.Scan(&id, &enabled); err != nil {
			return flickrt.Err(err.Error())
		}
		out = append(out, flatRecord(
			[]string{"plugin_id", "enabled"},
			[]flickrt.Value{id, enabled != 0},
		))
	}
	if err := rows.Err(); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(out)
}

func ffiSetPluginEnabled(_ *flickrt.Fiber, daemonVal, idVal, enabledVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	id := strings.TrimSpace(flickrt.AsString(idVal))
	if id == "" {
		return flickrt.Err("plugin id is required")
	}
	enabled := 0
	if flickrt.AsBool(enabledVal) {
		enabled = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := d.store.db.Exec(
		`INSERT INTO plugin_states(plugin_id, enabled, updated_at)
		 VALUES(?,?,?)
		 ON CONFLICT(plugin_id) DO UPDATE SET enabled=excluded.enabled, updated_at=excluded.updated_at`,
		id, enabled, now,
	)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

// ffiReadPluginAsset resolves one client-supplied relative path strictly
// inside the plugin directory. filepath.EvalSymlinks runs on both sides so a
// symlink inside the plugin cannot point outside it.
func ffiReadPluginAsset(_ *flickrt.Fiber, rootVal, relVal flickrt.Value) flickrt.Value {
	root := strings.TrimSpace(flickrt.AsString(rootVal))
	rel := strings.TrimSpace(flickrt.AsString(relVal))
	target, err := resolvePluginAsset(root, rel)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(string(data))
}

func resolvePluginAsset(root, rel string) (string, error) {
	if root == "" {
		return "", errors.New("plugin directory is missing")
	}
	if rel == "" || strings.ContainsRune(rel, 0) {
		return "", errors.New("asset path is empty")
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("asset path escapes the plugin directory")
	}
	rootAbs, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(rootAbs, clean)
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(rootAbs, resolved)
	if err != nil {
		return "", err
	}
	if relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", errors.New("asset path escapes the plugin directory")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("asset path is a directory")
	}
	return resolved, nil
}
