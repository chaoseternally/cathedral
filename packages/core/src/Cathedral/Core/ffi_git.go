package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func projectFileValue(view projectFileView) flickrt.Value {
	return flatRecord(
		[]string{"path", "content", "is_binary", "size", "truncated"},
		[]flickrt.Value{view.Path, view.Content, view.IsBinary, int32(view.Size), view.Truncated},
	)
}

func gitChangeValue(change gitFileChange) flickrt.Value {
	return flatRecord(
		[]string{"status", "path", "old_path", "untracked"},
		[]flickrt.Value{change.Status, change.Path, change.OldPath, change.Untracked},
	)
}

func gitStatusValue(head string, staged, unstaged []gitFileChange) flickrt.Value {
	stagedValues := make([]flickrt.Value, 0, len(staged))
	for _, change := range staged {
		stagedValues = append(stagedValues, gitChangeValue(change))
	}
	unstagedValues := make([]flickrt.Value, 0, len(unstaged))
	for _, change := range unstaged {
		unstagedValues = append(unstagedValues, gitChangeValue(change))
	}
	return flatRecord(
		[]string{"head", "staged", "unstaged"},
		[]flickrt.Value{head, stagedValues, unstagedValues},
	)
}

func diffHunkValue(hunk diffHunk) flickrt.Value {
	lines := make([]flickrt.Value, 0, len(hunk.Lines))
	for _, line := range hunk.Lines {
		lines = append(lines, line)
	}
	return flatRecord(
		[]string{"index", "header", "hunk_hash", "lines"},
		[]flickrt.Value{int32(hunk.Index), hunk.Header, hunk.HunkHash, lines},
	)
}

func diffFileValue(file diffFile) flickrt.Value {
	preamble := make([]flickrt.Value, 0, len(file.Preamble))
	for _, line := range file.Preamble {
		preamble = append(preamble, line)
	}
	hunks := make([]flickrt.Value, 0, len(file.Hunks))
	for _, hunk := range file.Hunks {
		hunks = append(hunks, diffHunkValue(hunk))
	}
	return flatRecord(
		[]string{"path", "old_path", "diff_scope", "is_binary", "size", "truncated", "preamble", "hunks"},
		[]flickrt.Value{
			file.Path, file.OldPath, file.Scope, file.IsBinary, int32(file.Size),
			file.Truncated, preamble, hunks,
		},
	)
}

func ffiProjectRoot(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	rec, err := takeDaemon(daemonVal).projectRecord(flickrt.AsString(idVal))
	if err != nil {
		return flickrt.Err("project not found")
	}
	if !rec.Exists {
		return flickrt.Err("project folder is unavailable: " + rec.RootPath)
	}
	return flickrt.Ok(rec.RootPath)
}

func ffiReadProjectFile(_ *flickrt.Fiber, rootVal, relVal flickrt.Value) flickrt.Value {
	view, err := readProjectFile(flickrt.AsString(rootVal), flickrt.AsString(relVal))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return flickrt.Err("not_found:" + err.Error())
		}
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(projectFileValue(view))
}

// ffiReadContextFile is the `@file`/`@dir` reader: the same symlink-checked,
// binary-detecting path rule as the project viewer, but with an explicit byte
// cap so a directory walk can hold many excerpts without reading whole files.
func ffiReadContextFile(_ *flickrt.Fiber, rootVal, relVal, limitVal flickrt.Value) flickrt.Value {
	limit := int64(flickrt.AsInt(limitVal))
	view, err := readCappedFile(flickrt.AsString(rootVal), flickrt.AsString(relVal), limit)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return flickrt.Err("not_found:" + err.Error())
		}
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(projectFileValue(view))
}

func ffiGitStatus(_ *flickrt.Fiber, rootVal flickrt.Value) flickrt.Value {
	head, staged, unstaged := readGitStatusAt(flickrt.AsString(rootVal))
	return flickrt.Ok(gitStatusValue(head, staged, unstaged))
}

func ffiGitIndex(_ *flickrt.Fiber, rootVal, actionVal, pathVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	rel := flickrt.AsString(pathVal)
	action := flickrt.AsString(actionVal)
	var gitErr error
	if action == "stage" {
		_, _, gitErr = runGit(root, 1<<20, "add", "--", rel)
	} else {
		_, _, gitErr = runGit(root, 1<<20, "restore", "--staged", "--", rel)
		if gitErr != nil {
			if head, _, _ := runGit(root, 1024, "rev-parse", "--verify", "HEAD"); strings.TrimSpace(head) == "" {
				_, _, gitErr = runGit(root, 1<<20, "rm", "--cached", "--ignore-unmatch", "--", rel)
			} else {
				_, _, gitErr = runGit(root, 1<<20, "reset", "-q", "HEAD", "--", rel)
			}
		}
	}
	if gitErr != nil {
		return flickrt.Err(gitErr.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiProjectDiff(_ *flickrt.Fiber, rootVal, scopeVal, relVal flickrt.Value) flickrt.Value {
	files, truncated := projectDiffAt(
		flickrt.AsString(rootVal),
		flickrt.AsString(scopeVal),
		flickrt.AsString(relVal),
	)
	values := make([]flickrt.Value, 0, len(files))
	for _, file := range files {
		values = append(values, diffFileValue(file))
	}
	return flickrt.Ok(flatRecord(
		[]string{"truncated", "files"},
		[]flickrt.Value{truncated, values},
	))
}

func ffiGitCommit(_ *flickrt.Fiber, rootVal, messageVal flickrt.Value) flickrt.Value {
	root := flickrt.AsString(rootVal)
	message := flickrt.AsString(messageVal)
	out, cut, err := runGit(root, 1<<20, "commit", "-m", message)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	sha, _, _ := runGit(root, 1024, "rev-parse", "--short", "HEAD")
	output := strings.TrimSpace(out)
	if cut {
		output = output + "\n[output truncated]"
	}
	return flickrt.Ok(flatRecord(
		[]string{"commit", "output"},
		[]flickrt.Value{strings.TrimSpace(sha), output},
	))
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
	return readCappedFile(root, rel, projectFileLimit)
}

// readCappedFile reads at most `limit` bytes of one regular file inside root.
// The caller sees `truncated` and `is_binary` instead of a silent cut, so a
// `@file` reference can report exactly what happened to the model.
func readCappedFile(root, rel string, limit int64) (projectFileView, error) {
	if limit <= 0 || limit > projectFileLimit {
		limit = projectFileLimit
	}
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
	buf := make([]byte, limit)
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

// readGitStatusAt is the store-free status read shared by the primitive and the
// remaining Go subroutes.
func readGitStatusAt(root string) (string, []gitFileChange, []gitFileChange) {
	head, _, _ := runGit(root, 4096, "rev-parse", "--verify", "--short", "HEAD")
	out, _, _ := runGit(root, 8<<20, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	staged, unstaged := parseGitStatusZ(out)
	return strings.TrimSpace(head), staged, unstaged
}

// projectDiffAt is the store-free diff read.
func projectDiffAt(root, scope, rel string) ([]diffFile, bool) {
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
		_, _, unstaged := readGitStatusAt(root)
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
