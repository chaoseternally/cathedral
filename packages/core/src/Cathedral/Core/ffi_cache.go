package main

import (
	"flick.app/flickrt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	runtimeCacheMaxEntries = 128
	runtimeCacheMaxBytes   = 8 << 20
)

type runtimeCacheEntry struct {
	value string
	bytes int
}

// runtimeStringCache is a small bounded string cache stored on the daemon so
// Flick-side discovery helpers (plugins, skills, prompts, instructions) can
// reuse their last result until a mtime/size/state fingerprint changes.
type runtimeStringCache struct {
	mu      sync.Mutex
	entries map[string]runtimeCacheEntry
	order   []string
	total   int
}

func (c *runtimeStringCache) get(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[key]; ok {
		return entry.value
	}
	return ""
}

func (c *runtimeStringCache) set(key, value string) {
	if key == "" || len(value) > runtimeCacheMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]runtimeCacheEntry{}
	}
	if old, ok := c.entries[key]; ok {
		c.total -= old.bytes
	} else {
		c.order = append(c.order, key)
	}
	c.entries[key] = runtimeCacheEntry{value: value, bytes: len(value)}
	c.total += len(value)
	for len(c.entries) > runtimeCacheMaxEntries || (c.total > runtimeCacheMaxBytes && len(c.order) > 0) {
		if len(c.order) == 0 {
			break
		}
		oldest := c.order[0]
		c.order = c.order[1:]
		if entry, ok := c.entries[oldest]; ok {
			delete(c.entries, oldest)
			c.total -= entry.bytes
		}
	}
}

func (c *runtimeStringCache) invalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if prefix == "" {
		c.entries = map[string]runtimeCacheEntry{}
		c.order = nil
		c.total = 0
		return
	}
	kept := make([]string, 0, len(c.order))
	for _, key := range c.order {
		if strings.HasPrefix(key, prefix) {
			if entry, ok := c.entries[key]; ok {
				c.total -= entry.bytes
				delete(c.entries, key)
			}
			continue
		}
		kept = append(kept, key)
	}
	c.order = kept
}

func ffiCacheGet(_ *flickrt.Fiber, daemonVal, keyVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).runtimeCache.get(flickrt.AsString(keyVal))
}

func ffiCacheSet(_ *flickrt.Fiber, daemonVal, keyVal, valueVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).runtimeCache.set(flickrt.AsString(keyVal), flickrt.AsString(valueVal))
	return flickrt.Unit
}

func ffiCacheInvalidatePrefix(_ *flickrt.Fiber, daemonVal, prefixVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).runtimeCache.invalidatePrefix(flickrt.AsString(prefixVal))
	return flickrt.Unit
}

// ffiPathsStamp fingerprints a set of files/directories by path, entry names
// and file sizes/mtimes (two levels below each directory root). Discovery
// caches key on it so creating, deleting or editing a manifest/SKILL/prompt
// file changes the cache key immediately without rereading contents.
func ffiPathsStamp(_ *flickrt.Fiber, pathsVal flickrt.Value) flickrt.Value {
	return pathsStamp(stringsFromList(pathsVal))
}

func pathsStamp(paths []string) string {
	var b strings.Builder
	for _, path := range paths {
		b.WriteString("P:")
		b.WriteString(path)
		b.WriteByte('\n')
		info, err := os.Stat(path)
		if err != nil {
			b.WriteString("missing\n")
			continue
		}
		if !info.IsDir() {
			writeStampFile(&b, "", info)
			continue
		}
		b.WriteString("D:")
		b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
		b.WriteByte('\n')
		writeStampDir(&b, path, "", 0)
	}
	return b.String()
}

func writeStampFile(b *strings.Builder, rel string, info os.FileInfo) {
	b.WriteString("F:")
	b.WriteString(rel)
	b.WriteByte('=')
	b.WriteString(strconv.FormatInt(info.Size(), 10))
	b.WriteByte('@')
	b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
	b.WriteByte('\n')
}

func writeStampDir(b *strings.Builder, root, rel string, depth int) {
	if depth >= 2 {
		return
	}
	dir := root
	if rel != "" {
		dir = filepath.Join(root, rel)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		b.WriteString("U:")
		b.WriteString(rel)
		b.WriteByte('\n')
		return
	}
	for _, entry := range entries {
		childRel := entry.Name()
		if rel != "" {
			childRel = rel + "/" + entry.Name()
		}
		full := filepath.Join(root, childRel)
		info, err := os.Stat(full)
		if err != nil {
			b.WriteString("X:")
			b.WriteString(childRel)
			b.WriteByte('\n')
			continue
		}
		if info.IsDir() {
			b.WriteString("D:")
			b.WriteString(childRel)
			b.WriteByte('=')
			b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
			b.WriteByte('\n')
			writeStampDir(b, root, childRel, depth+1)
		} else {
			writeStampFile(b, childRel, info)
		}
	}
}

// ---------------------------------------------------------------------------
// Bounded Go-side discovery caches for discoverSkills / projectInstructionsSection
// ---------------------------------------------------------------------------

const goDiscoveryCacheMaxEntries = 32

type goSkillsCacheEntry struct {
	skills []discoveredSkill
}

type goInstructionsCacheEntry struct {
	section string
}

var (
	goSkillsCacheMu       sync.Mutex
	goSkillsCache         = map[string]goSkillsCacheEntry{}
	goInstructionsCacheMu sync.Mutex
	goInstructionsCache   = map[string]goInstructionsCacheEntry{}
)

func cloneDiscoveredSkills(skills []discoveredSkill) []discoveredSkill {
	if skills == nil {
		return nil
	}
	out := make([]discoveredSkill, len(skills))
	copy(out, skills)
	return out
}

func skillRootsAndKey(workspace string) ([]string, string) {
	roots := []string{}
	home := ""
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		home = h
		roots = append(roots, filepath.Join(h, ".cathedral", "skills"))
		roots = append(roots, filepath.Join(h, ".agents", "skills"))
	}
	trimmed := strings.TrimSpace(workspace)
	if trimmed != "" {
		roots = append(roots,
			filepath.Join(workspace, ".cathedral", "skills"),
			filepath.Join(workspace, ".agents", "skills"),
		)
	}
	return roots, home + "\x00" + trimmed + "\x00" + pathsStamp(roots)
}

func skillsFromCache(key string) ([]discoveredSkill, bool) {
	goSkillsCacheMu.Lock()
	defer goSkillsCacheMu.Unlock()
	entry, ok := goSkillsCache[key]
	if !ok {
		return nil, false
	}
	return cloneDiscoveredSkills(entry.skills), true
}

func storeSkillsCache(key string, skills []discoveredSkill) {
	goSkillsCacheMu.Lock()
	defer goSkillsCacheMu.Unlock()
	if len(goSkillsCache) >= goDiscoveryCacheMaxEntries {
		goSkillsCache = map[string]goSkillsCacheEntry{}
	}
	goSkillsCache[key] = goSkillsCacheEntry{skills: cloneDiscoveredSkills(skills)}
}

func instructionsCacheKey(root string) string {
	paths := make([]string, 0, len(projectInstructionFiles))
	for _, name := range projectInstructionFiles {
		paths = append(paths, filepath.Join(root, name))
	}
	return root + "\x00" + pathsStamp(paths)
}

func instructionsFromCache(key string) (string, bool) {
	goInstructionsCacheMu.Lock()
	defer goInstructionsCacheMu.Unlock()
	entry, ok := goInstructionsCache[key]
	if !ok {
		return "", false
	}
	return entry.section, true
}

func storeInstructionsCache(key, section string) {
	goInstructionsCacheMu.Lock()
	defer goInstructionsCacheMu.Unlock()
	if len(goInstructionsCache) >= goDiscoveryCacheMaxEntries {
		goInstructionsCache = map[string]goInstructionsCacheEntry{}
	}
	goInstructionsCache[key] = goInstructionsCacheEntry{section: section}
}
