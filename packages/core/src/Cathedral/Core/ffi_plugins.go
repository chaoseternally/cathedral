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

// ============================================================================
// plugin_kv
// ============================================================================

const (
	pluginKVMaxKeyBytes   = 512
	pluginKVMaxValueBytes = 4 << 20
)

// validPluginID mirrors the manifest rule: lower-case ASCII letters, digits,
// `_` and `-`, at most 80 bytes. A callback never chooses this id; it comes
// from the configured process.
func validPluginID(id string) bool {
	if id == "" || len(id) > 80 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validatePluginKVScope(pluginID, key string) error {
	if !validPluginID(pluginID) {
		return errors.New("invalid plugin id")
	}
	if key == "" {
		return errors.New("plugin kv key is required")
	}
	if len(key) > pluginKVMaxKeyBytes {
		return errors.New("plugin kv key is too long")
	}
	if strings.ContainsRune(key, 0) {
		return errors.New("plugin kv key contains a NUL byte")
	}
	return nil
}

func pluginKVValue(rec pluginKVRecord) flickrt.Value {
	return flatRecord(
		[]string{"plugin_id", "key", "value", "updated_at"},
		[]flickrt.Value{rec.PluginID, rec.Key, rec.Value, rec.UpdatedAt},
	)
}

func ffiPluginKVGet(_ *flickrt.Fiber, daemonVal, pluginVal, keyVal flickrt.Value) flickrt.Value {
	pluginID := strings.TrimSpace(flickrt.AsString(pluginVal))
	key := flickrt.AsString(keyVal)
	if err := validatePluginKVScope(pluginID, key); err != nil {
		return flickrt.Err(err.Error())
	}
	value, ok, err := takeDaemon(daemonVal).store.pluginKVGet(pluginID, key)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if !ok {
		return flickrt.Ok(flickrt.None)
	}
	return flickrt.Ok(flickrt.Some(value))
}

func ffiPluginKVSet(_ *flickrt.Fiber, daemonVal, pluginVal, keyVal, valueVal flickrt.Value) flickrt.Value {
	pluginID := strings.TrimSpace(flickrt.AsString(pluginVal))
	key := flickrt.AsString(keyVal)
	value := flickrt.AsString(valueVal)
	if err := validatePluginKVScope(pluginID, key); err != nil {
		return flickrt.Err(err.Error())
	}
	if len(value) > pluginKVMaxValueBytes {
		return flickrt.Err("plugin kv value is too large")
	}
	if err := takeDaemon(daemonVal).store.pluginKVSetAt(pluginID, key, value, ""); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

// ffiSetPluginKVAt is the Import path: the exported timestamp is preserved.
func ffiSetPluginKVAt(_ *flickrt.Fiber, daemonVal, pluginVal, keyVal, valueVal, updatedVal flickrt.Value) flickrt.Value {
	pluginID := strings.TrimSpace(flickrt.AsString(pluginVal))
	key := flickrt.AsString(keyVal)
	value := flickrt.AsString(valueVal)
	updatedAt := flickrt.AsString(updatedVal)
	if err := validatePluginKVScope(pluginID, key); err != nil {
		return flickrt.Err(err.Error())
	}
	if len(value) > pluginKVMaxValueBytes {
		return flickrt.Err("plugin kv value is too large")
	}
	if err := takeDaemon(daemonVal).store.pluginKVSetAt(pluginID, key, value, updatedAt); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiPluginKVDelete(_ *flickrt.Fiber, daemonVal, pluginVal, keyVal flickrt.Value) flickrt.Value {
	pluginID := strings.TrimSpace(flickrt.AsString(pluginVal))
	key := flickrt.AsString(keyVal)
	if err := validatePluginKVScope(pluginID, key); err != nil {
		return flickrt.Err(err.Error())
	}
	if err := takeDaemon(daemonVal).store.pluginKVDelete(pluginID, key); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func pluginKVListValue(rows []pluginKVRecord) []flickrt.Value {
	out := make([]flickrt.Value, 0, len(rows))
	for _, rec := range rows {
		out = append(out, pluginKVValue(rec))
	}
	return out
}

func ffiPluginKVList(_ *flickrt.Fiber, daemonVal, pluginVal flickrt.Value) flickrt.Value {
	pluginID := strings.TrimSpace(flickrt.AsString(pluginVal))
	if !validPluginID(pluginID) {
		return flickrt.Err("invalid plugin id")
	}
	rows, err := takeDaemon(daemonVal).store.pluginKVList(pluginID)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(pluginKVListValue(rows))
}

func ffiListAllPluginKV(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	rows, err := takeDaemon(daemonVal).store.pluginKVListAll()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(pluginKVListValue(rows))
}
