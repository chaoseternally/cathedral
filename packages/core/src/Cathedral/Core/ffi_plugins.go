package main

import (
	"errors"
	"flick.app/flickrt"
	"os"
	"path/filepath"
	"strings"
)

// Plugin enablement and key/value rows live in Flick (`Storage.Plugins`). The
// plugin RPC callbacks still validate their own scope here and Go keeps the one
// filesystem primitive that must reject symlink escapes.

const pluginKVMaxKeyBytes = 512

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
