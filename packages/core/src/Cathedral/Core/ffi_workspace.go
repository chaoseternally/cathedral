package main

import (
	"bytes"
	"database/sql"
	"errors"
	"flick.app/flickrt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func projectValue(rec projectRecord) flickrt.Value {
	return flatRecord(
		[]string{"id", "name", "root_path", "layout_json", "last_opened_at", "exists", "is_git"},
		[]flickrt.Value{rec.ID, rec.Name, rec.RootPath, rec.LayoutJSON, rec.LastOpenedAt, rec.Exists, rec.IsGit},
	)
}

func ffiListProjects(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	rows, err := d.store.db.Query(
		"SELECT id, name, root_path, layout_json, last_opened_at FROM projects ORDER BY last_opened_at DESC",
	)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	defer rows.Close()
	projects := []flickrt.Value{}
	for rows.Next() {
		rec := projectRecord{}
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.RootPath, &rec.LayoutJSON, &rec.LastOpenedAt); err != nil {
			continue
		}
		if info, statErr := os.Stat(rec.RootPath); statErr == nil && info.IsDir() {
			rec.Exists = true
		}
		rec.IsGit = rec.Exists && isGitRepo(rec.RootPath)
		projects = append(projects, projectValue(rec))
	}
	return flickrt.Ok(projects)
}

func ffiOpenProject(_ *flickrt.Fiber, daemonVal, pathVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	root, err := canonicalProjectDir(flickrt.AsString(pathVal))
	if err != nil {
		return flickrt.Err(err.Error())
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
			return flickrt.Err(err.Error())
		}
	case err != nil:
		return flickrt.Err(err.Error())
	default:
		if _, err := d.store.db.Exec(
			"UPDATE projects SET name = ?, last_opened_at = ? WHERE id = ?",
			filepath.Base(root), now, id,
		); err != nil {
			return flickrt.Err(err.Error())
		}
	}
	rec, err := d.projectRecord(id)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(projectValue(rec))
}

func ffiDeleteProject(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	res, err := takeDaemon(daemonVal).store.db.Exec("DELETE FROM projects WHERE id = ?", flickrt.AsString(idVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return flickrt.Err("project not found")
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiSaveProjectLayout(_ *flickrt.Fiber, daemonVal, idVal, layoutVal flickrt.Value) flickrt.Value {
	res, err := takeDaemon(daemonVal).store.db.Exec(
		"UPDATE projects SET layout_json = ? WHERE id = ?",
		flickrt.AsString(layoutVal), flickrt.AsString(idVal),
	)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return flickrt.Err("project not found")
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiNormalizePath(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	return filepath.ToSlash(filepath.Clean(flickrt.AsString(pathVal)))
}

func ffiFSDirs(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	raw := strings.TrimSpace(flickrt.AsString(pathVal))
	home, _ := os.UserHomeDir()
	if raw == "" {
		raw = home
	}
	if raw == "" {
		return flickrt.Err("path is required")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return flickrt.Err("invalid path")
	}
	clean := filepath.Clean(abs)
	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return flickrt.Err("directory not found: " + clean)
		}
		return flickrt.Err("cannot access " + clean)
	}
	if !info.IsDir() {
		return flickrt.Err("not a directory: " + clean)
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	dirs := []flickrt.Value{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(clean, entry.Name())
		dirs = append(dirs, flatRecord(
			[]string{"name", "path", "is_git"},
			[]flickrt.Value{entry.Name(), full, isGitRepo(full)},
		))
	}
	parent := filepath.Dir(clean)
	if parent == clean {
		parent = ""
	}
	data := flatRecord(
		[]string{"path", "parent", "home", "dirs"},
		[]flickrt.Value{clean, parent, home, dirs},
	)
	return flickrt.Ok(data)
}

func ffiWorkspaceRoot(_ *flickrt.Fiber, daemonVal, projectVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	id := strings.TrimSpace(flickrt.AsString(projectVal))
	if id == "" {
		return flickrt.Ok(d.workspaceDir)
	}
	var root string
	if err := d.store.db.QueryRow("SELECT root_path FROM projects WHERE id = ?", id).Scan(&root); err != nil {
		return flickrt.Err("unknown project: " + id)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return flickrt.Err("project folder is unavailable: " + root)
	}
	return flickrt.Ok(root)
}

func ffiReadDir(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	path := flickrt.AsString(pathVal)
	entries, err := os.ReadDir(path)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(entries))
	for _, entry := range entries {
		kind := "file"
		hasChildren := false
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			kind = "symlink"
		case entry.IsDir():
			kind = "dir"
			if sub, err := os.ReadDir(filepath.Join(path, entry.Name())); err == nil && len(sub) > 0 {
				hasChildren = true
			}
		}
		out = append(out, flatRecord(
			[]string{"name", "entry_kind", "has_children"},
			[]flickrt.Value{entry.Name(), kind, hasChildren},
		))
	}
	return flickrt.Ok(out)
}

func ffiGitIgnored(_ *flickrt.Fiber, rootVal, relsVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	rels := stringsFromList(relsVal)
	ignored := gitIgnored(root, rels)
	out := make([]flickrt.Value, 0, len(ignored))
	keys := make([]string, 0, len(ignored))
	for key := range ignored {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key)
	}
	return flickrt.Ok(out)
}

func ffiWalkFiles(_ *flickrt.Fiber, rootVal, ignoresVal, limitVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	ignores := map[string]bool{}
	for _, name := range stringsFromList(ignoresVal) {
		ignores[name] = true
	}
	limit := int(flickrt.AsInt(limitVal))
	files := []flickrt.Value{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() && ignores[name] {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(rel))
			if limit > 0 && len(files) >= limit {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return flickrt.Ok(files)
}

func ffiResolveWorkspacePath(_ *flickrt.Fiber, rootVal, relVal flickrt.Value) flickrt.Value {
	abs, err := resolveSafePathIn(flickrt.AsString(rootVal), flickrt.AsString(relVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(abs)
}

// gitIgnored asks git which of the given workspace-relative paths are excluded
// by .gitignore. Outside a git repository nothing is ignored.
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

func ffiPathIsDir(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	info, err := os.Stat(flickrt.AsString(pathVal))
	return err == nil && info.IsDir()
}

func ffiReadTextFile(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	b, err := os.ReadFile(flickrt.AsString(pathVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(string(b))
}

func ffiIsGitRepo(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	return isGitRepo(flickrt.AsString(pathVal))
}

func ffiGitPorcelain(_ *flickrt.Fiber, rootVal flickrt.Value) flickrt.Value {
	out, _ := exec.Command("git", "-C", flickrt.AsString(rootVal), "status", "--porcelain").Output()
	return flickrt.Ok(string(out))
}

func ffiGitDiff(_ *flickrt.Fiber, rootVal, relVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	rel := strings.TrimSpace(flickrt.AsString(relVal))
	args := []string{"-C", root, "diff"}
	if rel != "" {
		args = append(args, "--", filepath.Clean(rel))
	}
	out, _ := exec.Command("git", args...).Output()
	return flickrt.Ok(string(out))
}
