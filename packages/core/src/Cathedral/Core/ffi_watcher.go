package main

import (
	"encoding/json"
	"flick.app/flickrt"
	"golang.org/x/sys/unix"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	maxWatchDirsPerSocket  = 256
	maxWatchFilesPerSocket = 256
	watchDebounceDelay     = 120 * time.Millisecond
	gitLockRetryDelay      = 150 * time.Millisecond
	maxGitLockRetries      = 4
)

type watchSub struct {
	projectID string
	root      string
	gitDir    string
	dirs      map[string]struct{}
	files     map[string]struct{}
}

type watchTarget struct {
	projectID string
	relDir    string
	isGit     bool
}

type watchEntry struct {
	wd      int
	targets []watchTarget
}

type pendingWorkspaceBatch struct {
	gitChanged  bool
	dirs        map[string]struct{}
	files       map[string]struct{}
	lockRetries int
	timer       *time.Timer
}

type workspaceWatcher struct {
	daemon  *cathedralDaemon
	mu      sync.Mutex
	fd      int
	wakeR   *os.File
	wakeW   *os.File
	subs    map[flickrt.Value]*watchSub
	watches map[string]*watchEntry
	byWD    map[int]string
	pending map[string]*pendingWorkspaceBatch
	closed  bool
	done    chan struct{}
}

func newWorkspaceWatcher(d *cathedralDaemon) *workspaceWatcher {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return nil
	}
	wakeR, wakeW, err := os.Pipe()
	if err != nil {
		_ = unix.Close(fd)
		return nil
	}
	w := &workspaceWatcher{
		daemon:  d,
		fd:      fd,
		wakeR:   wakeR,
		wakeW:   wakeW,
		subs:    map[flickrt.Value]*watchSub{},
		watches: map[string]*watchEntry{},
		byWD:    map[int]string{},
		pending: map[string]*pendingWorkspaceBatch{},
		done:    make(chan struct{}),
	}
	go w.loop()
	return w
}

func (w *workspaceWatcher) close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	for _, batch := range w.pending {
		if batch.timer != nil {
			batch.timer.Stop()
		}
	}
	w.pending = map[string]*pendingWorkspaceBatch{}
	for _, entry := range w.watches {
		_, _ = unix.InotifyRmWatch(w.fd, uint32(entry.wd))
	}
	w.watches = map[string]*watchEntry{}
	w.byWD = map[int]string{}
	w.subs = map[flickrt.Value]*watchSub{}
	w.mu.Unlock()

	_, _ = w.wakeW.Write([]byte{1})
	<-w.done
	_ = unix.Close(w.fd)
	_ = w.wakeR.Close()
	_ = w.wakeW.Close()
}

func (w *workspaceWatcher) setSubscription(sock flickrt.Value, projectID string, dirs, files []string) {
	if w == nil {
		return
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		w.removeSocket(sock)
		return
	}
	rec, err := w.daemon.projectRecord(projectID)
	if err != nil || !rec.Exists {
		w.removeSocket(sock)
		return
	}
	root := filepath.Clean(rec.RootPath)
	sub := &watchSub{
		projectID: projectID,
		root:      root,
		gitDir:    resolveGitDir(root),
		dirs:      map[string]struct{}{"": {}},
		files:     map[string]struct{}{},
	}
	for _, raw := range dirs {
		if len(sub.dirs) >= maxWatchDirsPerSocket {
			break
		}
		if clean, ok := normalizeWatchPath(raw); ok {
			sub.dirs[clean] = struct{}{}
		}
	}
	for _, raw := range files {
		if len(sub.files) >= maxWatchFilesPerSocket {
			break
		}
		if clean, ok := normalizeWatchPath(raw); ok && clean != "" {
			sub.files[clean] = struct{}{}
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.subs[sock] = sub
	w.reconcileWatchesLocked()
}

func (w *workspaceWatcher) removeSocket(sock flickrt.Value) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if _, ok := w.subs[sock]; !ok {
		return
	}
	delete(w.subs, sock)
	w.reconcileWatchesLocked()
}

func (w *workspaceWatcher) reconcileWatchesLocked() {
	desired := map[string][]watchTarget{}
	addTarget := func(absDir string, target watchTarget) {
		absDir = filepath.Clean(absDir)
		for _, existing := range desired[absDir] {
			if existing == target {
				return
			}
		}
		desired[absDir] = append(desired[absDir], target)
	}

	for _, sub := range w.subs {
		for relDir := range sub.dirs {
			absDir := sub.root
			if relDir != "" {
				absDir = filepath.Join(sub.root, filepath.FromSlash(relDir))
			}
			addTarget(absDir, watchTarget{projectID: sub.projectID, relDir: relDir})
		}
		for relFile := range sub.files {
			parent := path.Dir(relFile)
			if parent == "." {
				parent = ""
			}
			absDir := sub.root
			if parent != "" {
				absDir = filepath.Join(sub.root, filepath.FromSlash(parent))
			}
			addTarget(absDir, watchTarget{projectID: sub.projectID, relDir: parent})
		}
		if sub.gitDir != "" {
			addTarget(sub.gitDir, watchTarget{projectID: sub.projectID, isGit: true})
			addTarget(filepath.Join(sub.gitDir, "logs"), watchTarget{projectID: sub.projectID, isGit: true})
			addTarget(filepath.Join(sub.gitDir, "refs", "heads"), watchTarget{projectID: sub.projectID, isGit: true})
		}
	}

	for absDir, entry := range w.watches {
		if _, keep := desired[absDir]; !keep {
			_, _ = unix.InotifyRmWatch(w.fd, uint32(entry.wd))
			delete(w.byWD, entry.wd)
			delete(w.watches, absDir)
		}
	}

	const mask = unix.IN_MODIFY | unix.IN_CLOSE_WRITE | unix.IN_CREATE | unix.IN_DELETE |
		unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR

	for absDir, targets := range desired {
		if entry, ok := w.watches[absDir]; ok {
			entry.targets = targets
			continue
		}
		wd, err := unix.InotifyAddWatch(w.fd, absDir, mask)
		if err != nil {
			continue
		}
		w.watches[absDir] = &watchEntry{wd: wd, targets: targets}
		w.byWD[wd] = absDir
	}
}

func (w *workspaceWatcher) loop() {
	defer close(w.done)
	buf := make([]byte, 8192)
	pfds := []unix.PollFd{
		{Fd: int32(w.fd), Events: unix.POLLIN},
		{Fd: int32(w.wakeR.Fd()), Events: unix.POLLIN},
	}

	for {
		pfds[0].Revents = 0
		pfds[1].Revents = 0
		_, err := unix.Poll(pfds, -1)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		if pfds[1].Revents != 0 {
			return
		}
		if pfds[0].Revents&unix.POLLIN == 0 {
			continue
		}
		for {
			n, err := unix.Read(w.fd, buf)
			if err != nil {
				if err == unix.EAGAIN || err == unix.EWOULDBLOCK || err == unix.EINTR {
					break
				}
				return
			}
			if n <= 0 {
				break
			}
			w.handleRawEvents(buf[:n])
		}
	}
}

func (w *workspaceWatcher) handleRawEvents(buf []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}

	offset := 0
	for offset+unix.SizeofInotifyEvent <= len(buf) {
		ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
		offset += unix.SizeofInotifyEvent
		name := ""
		if ev.Len > 0 && offset+int(ev.Len) <= len(buf) {
			rawName := buf[offset : offset+int(ev.Len)]
			name = strings.TrimRight(string(rawName), "\x00")
		}
		offset += int(ev.Len)

		if ev.Mask&unix.IN_IGNORED != 0 {
			if absDir, ok := w.byWD[int(ev.Wd)]; ok {
				delete(w.byWD, int(ev.Wd))
				if entry, exists := w.watches[absDir]; exists && entry.wd == int(ev.Wd) {
					delete(w.watches, absDir)
				}
			}
			continue
		}
		if ev.Mask&unix.IN_Q_OVERFLOW != 0 {
			for _, sub := range w.subs {
				w.markDirtyLocked(sub.projectID, true, "", "")
			}
			continue
		}
		if isIgnoredWatchFilename(name) {
			continue
		}

		absDir, ok := w.byWD[int(ev.Wd)]
		if !ok {
			continue
		}
		entry, ok := w.watches[absDir]
		if !ok {
			continue
		}

		dirListingChanged := ev.Mask&(unix.IN_CREATE|unix.IN_DELETE|unix.IN_MOVED_FROM|unix.IN_MOVED_TO|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0
		for _, target := range entry.targets {
			if target.isGit {
				w.markDirtyLocked(target.projectID, true, "", "")
				continue
			}
			relFile := ""
			if name != "" {
				if target.relDir == "" {
					relFile = name
				} else {
					relFile = target.relDir + "/" + name
				}
			}
			dirToRefresh := ""
			hasDir := false
			if dirListingChanged {
				dirToRefresh = target.relDir
				hasDir = true
			}
			fileToRefresh := ""
			if relFile != "" && w.isFileWatchedLocked(target.projectID, relFile) {
				fileToRefresh = relFile
			}
			if hasDir {
				w.markDirtyLocked(target.projectID, true, dirToRefresh, fileToRefresh)
			} else if fileToRefresh != "" || name != "" {
				w.markDirtyNoDirLocked(target.projectID, true, fileToRefresh)
			}
		}
	}
}

func (w *workspaceWatcher) isFileWatchedLocked(projectID, relFile string) bool {
	for _, sub := range w.subs {
		if sub.projectID != projectID {
			continue
		}
		if _, ok := sub.files[relFile]; ok {
			return true
		}
	}
	return false
}

func (w *workspaceWatcher) ensureBatchLocked(projectID string) *pendingWorkspaceBatch {
	batch, ok := w.pending[projectID]
	if !ok {
		batch = &pendingWorkspaceBatch{
			dirs:  map[string]struct{}{},
			files: map[string]struct{}{},
		}
		w.pending[projectID] = batch
	}
	return batch
}

func (w *workspaceWatcher) markDirtyLocked(projectID string, gitChanged bool, relDir, relFile string) {
	batch := w.ensureBatchLocked(projectID)
	if gitChanged {
		batch.gitChanged = true
	}
	batch.dirs[relDir] = struct{}{}
	if relFile != "" {
		batch.files[relFile] = struct{}{}
	}
	w.resetBatchTimerLocked(projectID, batch, watchDebounceDelay)
}

func (w *workspaceWatcher) markDirtyNoDirLocked(projectID string, gitChanged bool, relFile string) {
	batch := w.ensureBatchLocked(projectID)
	if gitChanged {
		batch.gitChanged = true
	}
	if relFile != "" {
		batch.files[relFile] = struct{}{}
	}
	w.resetBatchTimerLocked(projectID, batch, watchDebounceDelay)
}

func (w *workspaceWatcher) resetBatchTimerLocked(projectID string, batch *pendingWorkspaceBatch, delay time.Duration) {
	if batch.timer != nil {
		batch.timer.Stop()
	}
	batch.timer = time.AfterFunc(delay, func() {
		w.flushProject(projectID)
	})
}

func (w *workspaceWatcher) flushProject(projectID string) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	batch, ok := w.pending[projectID]
	if !ok {
		w.mu.Unlock()
		return
	}

	var sockets []flickrt.Value
	gitDir := ""
	for sock, sub := range w.subs {
		if sub.projectID == projectID {
			sockets = append(sockets, sock)
			if gitDir == "" && sub.gitDir != "" {
				gitDir = sub.gitDir
			}
		}
	}
	if len(sockets) == 0 {
		delete(w.pending, projectID)
		w.mu.Unlock()
		return
	}

	if batch.gitChanged && gitDir != "" && batch.lockRetries < maxGitLockRetries {
		if _, err := os.Stat(filepath.Join(gitDir, "index.lock")); err == nil {
			batch.lockRetries++
			w.resetBatchTimerLocked(projectID, batch, gitLockRetryDelay)
			w.mu.Unlock()
			return
		}
	}

	delete(w.pending, projectID)
	dirs := make([]string, 0, len(batch.dirs))
	for d := range batch.dirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	files := make([]string, 0, len(batch.files))
	for f := range batch.files {
		files = append(files, f)
	}
	sort.Strings(files)
	gitChanged := batch.gitChanged
	w.mu.Unlock()

	payload := map[string]any{
		"type":        "workspace_changed",
		"project_id":  projectID,
		"git_changed": gitChanged,
	}
	if len(dirs) > 0 {
		payload["dirs"] = dirs
	}
	if len(files) > 0 {
		payload["files"] = files
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	text := string(encoded)
	for _, sock := range sockets {
		w.daemon.hub.sendText(sock, text)
	}
}

func resolveGitDir(root string) string {
	dotGit := filepath.Join(root, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(line), prefix) {
		return ""
	}
	target := strings.TrimSpace(line[len(prefix):])
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target = filepath.Clean(target)
	if targetInfo, err := os.Stat(target); err == nil && targetInfo.IsDir() {
		return target
	}
	return ""
}

func normalizeWatchPath(raw string) (string, bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	cleaned = strings.TrimPrefix(cleaned, "/")
	cleaned = path.Clean(cleaned)
	if cleaned == "." || cleaned == "" {
		return "", true
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", false
	}
	return cleaned, true
}

func isIgnoredWatchFilename(name string) bool {
	if name == "" || name == "index.lock" || name == ".DS_Store" || name == "4913" {
		return true
	}
	return strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, "~")
}

// ============================================================================
// FFI entry points
// ============================================================================

func ffiWatchWorkspace(_ *flickrt.Fiber, daemonVal, socketVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	projectIDVal := rec.Get("project_id")
	dirsVal := rec.Get("dirs")
	filesVal := rec.Get("files")
	d := takeDaemon(daemonVal)
	projectID := flickrt.AsString(projectIDVal)
	dirs := stringsFromList(dirsVal)
	files := stringsFromList(filesVal)
	d.watcher.setSubscription(socketVal, projectID, dirs, files)
	return flickrt.Unit
}

func ffiStopWatcher(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).watcher.close()
	return flickrt.Unit
}
