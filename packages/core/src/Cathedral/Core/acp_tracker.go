package main

import (
	"encoding/json"
	"flick.app/flickrt"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type acpToolState struct {
	log       toolCallLog
	startedAt time.Time
	finished  bool
	truncated bool
	// backgroundShell marks a detached shell command (rawInput
	// background=true with a command): it outlives the turn by design, so it
	// is not blocking open work and finishAll notes that it keeps running.
	backgroundShell bool
	outputBuf       strings.Builder
}

func (s *acpToolState) setOutput(text string) {
	s.outputBuf.Reset()
	s.outputBuf.WriteString(text)
	s.log.Output = text
}

func (s *acpToolState) appendOutput(text string) {
	if text == "" {
		return
	}
	if s.outputBuf.Len() == 0 && s.log.Output != "" {
		s.outputBuf.WriteString(s.log.Output)
	}
	s.outputBuf.WriteString(text)
	s.log.Output = s.outputBuf.String()
}

// acpBackgroundShellMarker is appended to a background shell tool's output
// when the turn ends with the command still running.
const acpBackgroundShellMarker = "[фоновая shell-команда продолжается вне хода]"

// acpBackgroundShell reports whether a tool frame launches a detached shell
// command: rawInput (map or JSON string) with background==true and a
// non-empty command/cmd.
func acpBackgroundShell(upd map[string]any) bool {
	if upd == nil {
		return false
	}
	var raw map[string]any
	switch v := upd["rawInput"].(type) {
	case map[string]any:
		raw = v
	case string:
		if strings.TrimSpace(v) == "" {
			return false
		}
		if err := json.Unmarshal([]byte(v), &raw); err != nil {
			return false
		}
	default:
		return false
	}
	if raw == nil {
		return false
	}
	if bg, _ := raw["background"].(bool); !bg {
		return false
	}
	for _, key := range []string{"command", "cmd"} {
		if cmd, _ := raw[key].(string); strings.TrimSpace(cmd) != "" {
			return true
		}
	}
	return false
}

// truncateBytesUTF8 truncates s to at most maxBytes without splitting a multi-byte
// UTF-8 rune, reporting whether truncation occurred.
func truncateBytesUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// acpChildToolState is one tool call inside a child (subagent) session.
type acpChildToolState struct {
	CallID string
	Title  string
	Status string
}

// acpChildEventCap bounds the persisted child event log (oldest dropped).
const acpChildEventCap = 50

// acpChildEvent is one entry of a child's capped event log: a tool start or
// finish, a terminal tool error, or a child status transition. Text chunks
// are deliberately not events — tools + status describe the work compactly
// for the parent timeline widget.
type acpChildEvent struct {
	Kind   string `json:"kind"` // tool | status | error
	Title  string `json:"title"`
	Status string `json:"status"`
	At     string `json:"at"`
}

// addChildEvent appends one event to the child's log, dropping the oldest
// entries past acpChildEventCap.
func addChildEvent(child *acpChildRuntime, kind, title, status string) {
	if child == nil {
		return
	}
	child.Events = append(child.Events, acpChildEvent{
		Kind:   strings.TrimSpace(kind),
		Title:  strings.TrimSpace(title),
		Status: strings.TrimSpace(status),
		At:     time.Now().UTC().Format(time.RFC3339),
	})
	if len(child.Events) > acpChildEventCap {
		excess := len(child.Events) - acpChildEventCap
		copy(child.Events, child.Events[excess:])
		child.Events = child.Events[:acpChildEventCap]
	}
}

// acpChildEventKind maps a normalized child tool status onto an event kind.
func acpChildEventKind(status string) string {
	if status == "error" {
		return "error"
	}
	return "tool"
}

// acpChildRuntime is the live runtime model of one child ACP session: the
// subagent's own stream (text and thinking kept separate), its tools, and
// its token usage, linked to the parent task call that launched it.
type acpChildRuntime struct {
	SessionID       string // child ACP session id
	ParentSessionID string // root ACP session id
	CallID          string // parent task call id
	Title           string
	Agent           string
	Prompt          string
	Status          string // running|completed|failed|cancelled|interrupted
	Text            string // cumulative assistant text
	Thinking        string // cumulative thinking (separate from Text)
	Tools           map[string]*acpChildToolState
	ToolOrder       []string
	Events          []acpChildEvent // capped at acpChildEventCap, oldest dropped
	UsedTokens      int
	ContextSize     int
	StartedAt       time.Time
	EndedAt         time.Time // zero while running
	lastBroadcast   time.Time
	textBuf         strings.Builder
	thinkingBuf     strings.Builder
}

func (c *acpChildRuntime) appendText(text string) {
	if text == "" {
		return
	}
	if c.textBuf.Len() == 0 && c.Text != "" {
		c.textBuf.WriteString(c.Text)
	}
	c.textBuf.WriteString(text)
	c.Text = c.textBuf.String()
}

func (c *acpChildRuntime) setText(text string) {
	c.textBuf.Reset()
	c.textBuf.WriteString(text)
	c.Text = text
}

func (c *acpChildRuntime) appendThinking(text string) {
	if text == "" {
		return
	}
	if c.thinkingBuf.Len() == 0 && c.Thinking != "" {
		c.thinkingBuf.WriteString(c.Thinking)
	}
	c.thinkingBuf.WriteString(text)
	c.Thinking = c.thinkingBuf.String()
}

func isTerminalChildStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

// childEndStatus maps endTask's ok/error vocabulary (and pass-through
// runtime statuses) onto a child runtime status.
func childEndStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "completed", "complete", "done", "success":
		return "completed"
	case "error", "failed", "failure":
		return "failed"
	case "cancelled", "canceled":
		return "cancelled"
	case "interrupted":
		return "interrupted"
	default:
		return "cancelled"
	}
}

type acpChildToolSnapshot struct {
	CallID string `json:"call_id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// acpChildSnapshot is the wire shape of an acp_child_* broadcast payload.
type acpChildSnapshot struct {
	ID              string                 `json:"id"`
	ParentSessionID string                 `json:"parent_session_id"`
	CallID          string                 `json:"call_id"`
	Title           string                 `json:"title"`
	Agent           string                 `json:"agent"`
	Prompt          string                 `json:"prompt"`
	Status          string                 `json:"status"`
	Text            string                 `json:"text"`
	Thinking        string                 `json:"thinking"`
	Tools           []acpChildToolSnapshot `json:"tools"`
	Events          []acpChildEvent        `json:"events"`
	UsedTokens      int                    `json:"used_tokens"`
	ContextSize     int                    `json:"context_size"`
	StartedAt       string                 `json:"started_at"`
	EndedAt         string                 `json:"ended_at"`
}

func (c *acpChildRuntime) snapshot() acpChildSnapshot {
	snap := acpChildSnapshot{
		ID:              c.SessionID,
		ParentSessionID: c.ParentSessionID,
		CallID:          c.CallID,
		Title:           c.Title,
		Agent:           c.Agent,
		Prompt:          c.Prompt,
		Status:          c.Status,
		Text:            c.Text,
		Thinking:        c.Thinking,
		Tools:           []acpChildToolSnapshot{},
		Events:          []acpChildEvent{},
		UsedTokens:      c.UsedTokens,
		ContextSize:     c.ContextSize,
	}
	if !c.StartedAt.IsZero() {
		snap.StartedAt = c.StartedAt.UTC().Format(time.RFC3339)
	}
	if !c.EndedAt.IsZero() {
		snap.EndedAt = c.EndedAt.UTC().Format(time.RFC3339)
	}
	for _, callID := range c.ToolOrder {
		if tool := c.Tools[callID]; tool != nil {
			snap.Tools = append(snap.Tools, acpChildToolSnapshot{
				CallID: tool.CallID,
				Title:  tool.Title,
				Status: tool.Status,
			})
		}
	}
	// Copy so a handed-out snapshot never aliases the live log.
	snap.Events = append(snap.Events, c.Events...)
	return snap
}

type acpToolTracker struct {
	daemon           *cathedralDaemon
	sessionID        string // Cathedral session id
	assistantID      string // active assistant message id for WS event correlation
	rootACPSessionID string // root ACP session id, set by streamACP
	order            []string
	byID             map[string]*acpToolState
	parts            []messagePartRecord
	tasks            []*acpTaskState
	taskByCall       map[string]*acpTaskState
	taskBySession    map[string]*acpTaskState
	orphanText       map[string]string
	children         map[string]*acpChildRuntime
	childOrder       []string
	dialect          acpDialect
	partTextBuf      strings.Builder
}

func newACPToolTracker(d *cathedralDaemon, sessionID string) *acpToolTracker {
	return &acpToolTracker{
		daemon:        d,
		dialect:       acpOpencodeDialect{},
		sessionID:     sessionID,
		byID:          map[string]*acpToolState{},
		taskByCall:    map[string]*acpTaskState{},
		taskBySession: map[string]*acpTaskState{},
		orphanText:    map[string]string{},
		children:      map[string]*acpChildRuntime{},
	}
}

// ensureChild returns the runtime model for a child session, creating it
// (running, started broadcast) on first sight. Missing link fields are
// filled from the call arguments or from the bound parent task, whose
// summary fields are its call id and title.
func (t *acpToolTracker) ensureChild(childSessionID, callID, title, agent, prompt string) *acpChildRuntime {
	childSessionID = strings.TrimSpace(childSessionID)
	if childSessionID == "" {
		return nil
	}
	if t.children == nil {
		t.children = map[string]*acpChildRuntime{}
	}
	if child, ok := t.children[childSessionID]; ok {
		if child.CallID == "" {
			child.CallID = callID
		}
		if child.Title == "" {
			child.Title = title
		}
		if child.Agent == "" {
			child.Agent = agent
		}
		if child.Prompt == "" {
			child.Prompt = prompt
		}
		if task := t.taskBySession[childSessionID]; task != nil {
			// Late ensureChild calls (usage, child tools) pass empty link
			// fields; the bound task is the authoritative source for any
			// still-missing agent/prompt/title/call id.
			if child.CallID == "" {
				child.CallID = task.callID
			}
			if child.Title == "" {
				child.Title = task.title
			}
			if child.Agent == "" {
				child.Agent = task.agent
			}
			if child.Prompt == "" {
				child.Prompt = task.prompt
			}
		}
		if child.ParentSessionID == "" {
			child.ParentSessionID = t.rootACPSessionID
		}
		return child
	}
	if task := t.taskBySession[childSessionID]; task != nil {
		if callID == "" {
			callID = task.callID
		}
		if title == "" {
			title = task.title
		}
		if agent == "" {
			agent = task.agent
		}
		if prompt == "" {
			prompt = task.prompt
		}
	}
	child := &acpChildRuntime{
		SessionID:       childSessionID,
		ParentSessionID: t.rootACPSessionID,
		CallID:          callID,
		Title:           title,
		Agent:           agent,
		Prompt:          prompt,
		Status:          "running",
		Tools:           map[string]*acpChildToolState{},
		StartedAt:       time.Now(),
	}
	t.children[childSessionID] = child
	t.childOrder = append(t.childOrder, childSessionID)
	t.broadcastChild(child, false)
	return child
}

// assignChildSnapshot replaces (never mutates) the Child pointer on the
// parent task's tool log and upserts the log into the parts, so the next
// checkpoint persists the snapshot into the DB JSON columns. Replacement is
// the contract: snapshots already handed out (checkpoint clones, live
// drafts) share the previous pointer and must keep reading the old value
// (cloneMessageRecord copies logs shallowly), and snapshot() builds a fresh
// Tools slice each call so no aliasing leaks the other way either.
func (t *acpToolTracker) assignChildSnapshot(child *acpChildRuntime, snap *acpChildSnapshot) {
	if child == nil || snap == nil || strings.TrimSpace(child.CallID) == "" {
		return
	}
	state := t.byID[child.CallID]
	if state == nil {
		return
	}
	state.log.Child = snap
	t.upsertToolAnywhere(state.log)
}

// syncChildToToolLog stores a fresh snapshot of the child on its parent
// task's tool log. Cheap (map lookup + snapshot build); called on every
// broadcast (even throttled ones) and on finish, so checkpoint-time state
// is always current.
func (t *acpToolTracker) syncChildToToolLog(child *acpChildRuntime) {
	if child == nil {
		return
	}
	snap := child.snapshot()
	t.assignChildSnapshot(child, &snap)
}

// broadcastChild publishes a child snapshot: acp_child_started on the first
// broadcast, acp_child_finished once terminal, acp_child_updated otherwise.
// Non-force broadcasts are throttled to one per 250ms per child. The sync
// into the parent tool log runs unconditionally (before the throttle and
// the hub guard), so persistence never depends on WS delivery.
func (t *acpToolTracker) broadcastTurnEvent(payload map[string]any) {
	if t.daemon == nil || t.daemon.hub == nil || t.sessionID == "" {
		return
	}
	if t.assistantID != "" {
		if _, exists := payload["message_id"]; !exists {
			payload["message_id"] = t.assistantID
		}
	}
	t.daemon.hub.broadcast(payload)
}

func (t *acpToolTracker) broadcastChild(child *acpChildRuntime, force bool) {
	if child == nil {
		return
	}
	snap := child.snapshot()
	t.assignChildSnapshot(child, &snap)
	if t.daemon == nil || t.daemon.hub == nil || t.sessionID == "" {
		return
	}
	now := time.Now()
	if !force && !child.lastBroadcast.IsZero() && now.Sub(child.lastBroadcast) < 250*time.Millisecond {
		return
	}
	eventType := "acp_child_updated"
	switch {
	case isTerminalChildStatus(child.Status):
		eventType = "acp_child_finished"
	case child.lastBroadcast.IsZero():
		eventType = "acp_child_started"
	}
	child.lastBroadcast = now
	t.broadcastTurnEvent(map[string]any{
		"type":       eventType,
		"session_id": t.sessionID,
		"child":      snap,
	})
}

// finishChild closes a child runtime once: terminal status, EndedAt, and a
// forced finished broadcast. Later calls are no-ops.
func (t *acpToolTracker) finishChild(child *acpChildRuntime, status string) {
	if child == nil || isTerminalChildStatus(child.Status) {
		return
	}
	t.trackerDialect().hydrateChild(child)
	child.Status = childEndStatus(status)
	child.EndedAt = time.Now()
	addChildEvent(child, "status", firstNonEmpty(child.Title, child.Agent, child.SessionID), child.Status)
	// Terminal sync is explicit (not just via the forced broadcast) so the
	// persisted snapshot carries the terminal status/ended_at even when no
	// checkpoint happens to follow on this path.
	t.syncChildToToolLog(child)
	t.broadcastChild(child, true)
}

// finishChildSession finishes the runtime for a child session if one exists.
func (t *acpToolTracker) finishChildSession(childSessionID, status string) {
	if child := t.children[strings.TrimSpace(childSessionID)]; child != nil {
		t.finishChild(child, status)
	}
}

// acpReleaseNoteText is the bracketed synthetic note releaseBackground
// appends to a released task's summary. It is Cathedral bookkeeping, never
// part of the child's own answer, so seeded text must not carry it.
const acpReleaseNoteText = "[no completion notify; released after inactivity]"

// cleanACPSeedText strips Cathedral's own bookkeeping from a parent tool
// output before it is seeded into the child runtime: the synthetic release
// note and any background launch receipt JSON.
func cleanACPSeedText(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, acpReleaseNoteText, "")
	s = acpReceiptJSONPattern.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// seedChildTextFromOutput folds a terminal parent tool output into the
// child runtime's Text. OpenCode often relays the child's final answer only
// through the parent Task tool's terminal output (the child stream's own
// last chunk never arrives, or arrives after the task closed), so without
// this the child snapshot keeps only its preamble/tool lines. The parent
// output usually repeats lines already streamed into the child, so only
// lines not already present are appended (order preserved); an empty
// child Text takes the whole cleaned output.
func seedChildTextFromOutput(child *acpChildRuntime, output string) {
	if child == nil {
		return
	}
	cleaned := cleanACPSeedText(output)
	if cleaned == "" {
		return
	}
	if strings.TrimSpace(child.Text) == "" {
		child.setText(cleaned)
		return
	}
	if strings.Contains(child.Text, cleaned) {
		return
	}
	existing := map[string]bool{}
	for _, line := range strings.Split(child.Text, "\n") {
		existing[strings.TrimSpace(line)] = true
	}
	missing := []string{}
	for _, line := range strings.Split(cleaned, "\n") {
		line = strings.TrimRight(line, " \t\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || existing[trimmed] || strings.Contains(child.Text, trimmed) {
			continue
		}
		missing = append(missing, line)
		existing[trimmed] = true
	}
	if len(missing) == 0 {
		return
	}
	if !strings.HasSuffix(child.Text, "\n") {
		child.appendText("\n")
	}
	child.appendText(strings.Join(missing, "\n"))
}

// recordChildUsage folds a child usage_update into its runtime model.
// Binds the child session to its parent task first so an early usage_update
// never creates an orphan child with an empty CallID.
func (t *acpToolTracker) recordChildUsage(childSessionID string, upd map[string]any) {
	childSessionID = strings.TrimSpace(childSessionID)
	if childSessionID == "" {
		return
	}
	task := t.taskBySession[childSessionID]
	if task == nil {
		task = t.bindChildSession(childSessionID)
	}
	callID, title, agent, prompt := "", "", "", ""
	if task != nil {
		callID, title, agent, prompt = task.callID, task.title, task.agent, task.prompt
	}
	child := t.ensureChild(childSessionID, callID, title, agent, prompt)
	if child == nil {
		return
	}
	used, size := acpUsageNumbers(upd)
	if used > 0 {
		child.UsedTokens = used
	}
	if size > 0 {
		child.ContextSize = size
	}
	t.broadcastChild(child, false)
}

// acpTaskState tracks a provider-native subagent call. A background subagent
// answers at once but keeps working on the same ACP connection, so its tool
// call stays open after the prompt response.
type acpTaskState struct {
	callID     string
	sessionID  string
	title      string
	agent      string
	prompt     string
	background bool
	ended      bool
	status     string
	summary    strings.Builder
}

func (t *acpToolTracker) taskForCall(callID string) *acpTaskState {
	return t.taskByCall[callID]
}

func (t *acpToolTracker) startTask(callID, title string, background bool) *acpTaskState {
	task := &acpTaskState{callID: callID, title: title, background: background}
	t.tasks = append(t.tasks, task)
	t.taskByCall[callID] = task
	return task
}

func (t *acpToolTracker) bindTaskSession(task *acpTaskState, sessionID string) {
	if task == nil || sessionID == "" || task.sessionID == sessionID {
		return
	}
	task.sessionID = sessionID
	t.taskBySession[sessionID] = task
	t.ensureChild(sessionID, task.callID, task.title, task.agent, task.prompt)
	if orphan := t.orphanText[sessionID]; orphan != "" {
		delete(t.orphanText, sessionID)
		task.summary.WriteString(orphan)
		// The backlog accumulated before binding is already on the wire in
		// later chunks only — replay it as one output chunk so the live row
		// matches the summary the checkpoints carry.
		if state := t.byID[task.callID]; state != nil && !state.finished {
			state.setOutput(task.summary.String())
			t.upsertToolAnywhere(state.log)
			if t.sessionID != "" && t.daemon != nil {
				t.daemon.hub.broadcast(map[string]any{
					"type":       "tool_output",
					"session_id": t.sessionID,
					"call_id":    state.log.CallID,
					"tool":       state.log.Tool,
					"chunk":      orphan,
				})
			}
		}
	}
}

func (t *acpToolTracker) hasOpenBackground() bool {
	for _, task := range t.tasks {
		if task.background && !task.ended {
			return true
		}
	}
	return false
}

func (t *acpToolTracker) hadTasks() bool {
	return len(t.tasks) > 0
}

// hasOpenWork reports whether anything is still running at prompt end: an
// open subagent task (background or not) or any tool call that never got a
// terminal update. The prompt response alone does not prove the work is
// done — opencode ends the prompt for background tasks and detached
// commands while they keep running on the same connection.
func (t *acpToolTracker) hasOpenWork() bool {
	if t.hasOpenBackground() {
		return true
	}
	for _, task := range t.tasks {
		if !task.ended {
			return true
		}
	}
	for _, state := range t.byID {
		if !state.finished {
			return true
		}
	}
	return false
}

// hasOpenTasks reports whether any provider-native subagent task is still
// unended, regardless of its background flag. The background-settle idle
// cap consults it: subagents are proven done by notify/poll, never by
// wire silence, so only plain unfinished tools get the silence release.
func (t *acpToolTracker) hasOpenTasks() bool {
	for _, task := range t.tasks {
		if !task.ended {
			return true
		}
	}
	return false
}

// hasBlockingOpenWork is hasOpenWork without the work that legitimately
// outlives the turn: unfinished background shell commands do not hold the
// prompt open, while any unended task or other unfinished tool does.
func (t *acpToolTracker) hasBlockingOpenWork() bool {
	for _, task := range t.tasks {
		if !task.ended {
			return true
		}
	}
	for _, state := range t.byID {
		if !state.finished && !state.backgroundShell {
			return true
		}
	}
	return false
}

// earliestOpenUnboundTask returns the oldest unended task with no child
// session bound yet (FIFO), so parallel subagents bind in spawn order.
func (t *acpToolTracker) latestOpenUnboundTask() *acpTaskState {
	for i := 0; i < len(t.tasks); i++ {
		if task := t.tasks[i]; !task.ended && task.sessionID == "" {
			return task
		}
	}
	return nil
}

// bindChildSession attaches a child session to its parent task: the latest
// open unbound task if there is one, otherwise a synthetic task row so the
// child's steps have somewhere to land (the parent tool_call frame that
// would have created the task was missed).
func (t *acpToolTracker) bindChildSession(childSession string) *acpTaskState {
	if task := t.taskBySession[childSession]; task != nil {
		return task
	}
	if task := t.latestOpenUnboundTask(); task != nil {
		t.bindTaskSession(task, childSession)
		return task
	}
	callID := "subagent_" + childSession
	if _, exists := t.byID[callID]; !exists {
		t.newToolState(callID, "agent", "subagent", "{}")
	}
	task := t.startTask(callID, "subagent", true)
	t.bindTaskSession(task, childSession)
	return task
}

// noteBackgroundReceipt records a background launch receipt naming its child
// session: upgrade the open unbound task (or open a synthetic one) to a
// background task bound to that session, so the prompt-end hold keeps
// consuming the child's stream.
func (t *acpToolTracker) noteBackgroundReceipt(childSession string) {
	if task := t.taskBySession[childSession]; task != nil {
		task.background = true
		return
	}
	if task := t.latestOpenUnboundTask(); task != nil {
		task.background = true
		t.bindTaskSession(task, childSession)
		return
	}
	callID := "subagent_" + childSession
	if _, exists := t.byID[callID]; !exists {
		t.newToolState(callID, "agent", "subagent", "{}")
	}
	task := t.startTask(callID, "subagent", true)
	t.bindTaskSession(task, childSession)
}

func (t *acpToolTracker) releaseBackground(status, note string) {
	for _, task := range t.tasks {
		if !task.background || task.ended {
			continue
		}
		if note != "" {
			task.summary.WriteString("\n[" + note + "]")
		}
		t.endTask(task, status)
	}
}

// endTask closes a provider-native subagent call once, with the child's
// summary as the tool output.
func (t *acpToolTracker) endTask(task *acpTaskState, status string) {
	if task == nil || task.ended {
		return
	}
	task.ended = true
	task.status = status
	if task.sessionID != "" {
		if child := t.ensureChild(task.sessionID, task.callID, task.title, task.agent, task.prompt); child != nil {
			t.finishChild(child, status)
		}
	}
	state := t.byID[task.callID]
	if state == nil || state.finished {
		return
	}
	state.finished = true
	state.log.Status = status
	state.setOutput(task.summary.String())
	state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
	t.upsertToolAnywhere(state.log)
	t.broadcastTurnEvent(map[string]any{
		"type":        "tool_finished",
		"session_id":  t.sessionID,
		"call_id":     state.log.CallID,
		"tool":        state.log.Tool,
		"detail":      state.log.Detail,
		"status":      state.log.Status,
		"output":      state.log.Output,
		"arguments":   state.log.Arguments,
		"duration_ms": state.log.DurationMs,
	})
}

// appendChildText routes a subagent's own stream into its task summary instead
// of the parent answer.
func (t *acpToolTracker) appendChildText(sessionID, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	task := t.taskBySession[sessionID]
	if task == nil {
		// No receipt bound this child session (foreground subagents never
		// get one): bind it to the open task instead of orphaning its steps.
		task = t.bindChildSession(sessionID)
	}
	if task == nil {
		return
	}
	if task.ended {
		// Late chunk after the task closed (e.g. a final child line that
		// arrived after the terminal tool update): keep it in the child
		// runtime only. The parent task row (summary/output) is frozen;
		// without a runtime there is nowhere to land it, so drop it.
		if child := t.children[sessionID]; child != nil {
			child.appendText(text)
			t.broadcastChild(child, false)
		}
		return
	}
	if child := t.ensureChild(sessionID, task.callID, task.title, task.agent, task.prompt); child != nil {
		child.appendText(text)
		t.broadcastChild(child, false)
	}
	task.summary.WriteString(text)
	state := t.byID[task.callID]
	if state == nil {
		return
	}
	state.setOutput(task.summary.String())
	t.upsertToolAnywhere(state.log)
	t.broadcastTurnEvent(map[string]any{
		"type":       "tool_output",
		"session_id": t.sessionID,
		"call_id":    state.log.CallID,
		"tool":       state.log.Tool,
		"chunk":      text,
	})
}

// appendChildThinking routes a subagent's thinking into its runtime model
// only: it never touches the parent task summary that child text feeds.
func (t *acpToolTracker) appendChildThinking(sessionID, text string) {
	if strings.TrimSpace(text) == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	task := t.taskBySession[sessionID]
	if task == nil {
		task = t.bindChildSession(sessionID)
	}
	if task != nil && task.ended {
		// Same late-chunk rule as appendChildText: runtime-only update.
		if child := t.children[sessionID]; child != nil {
			child.appendThinking(text)
			t.broadcastChild(child, false)
		}
		return
	}
	callID, title, agent, prompt := "", "", "", ""
	if task != nil {
		callID, title, agent, prompt = task.callID, task.title, task.agent, task.prompt
	}
	child := t.ensureChild(sessionID, callID, title, agent, prompt)
	if child == nil {
		return
	}
	child.appendThinking(text)
	t.broadcastChild(child, false)
}

func (t *acpToolTracker) handleChildToolUpdate(sessionID string, upd map[string]any) {
	// Bind first (latest open unbound task, else a synthetic task) so a
	// tool-only child stream is linked to its parent even when no text
	// chunk preceded it. A child whose task already ended still records
	// below: the tool lands in the runtime/events only, and the summary
	// line goes through appendChildText's late-chunk path, which leaves
	// the frozen parent row untouched.
	task := t.taskBySession[sessionID]
	if task == nil {
		task = t.bindChildSession(sessionID)
	}
	title, _ := upd["title"].(string)
	status, _ := upd["status"].(string)
	callID, taskTitle, agent, prompt := "", "", "", ""
	if task != nil {
		callID, taskTitle, agent, prompt = task.callID, task.title, task.agent, task.prompt
	}
	// Record the tool in the child runtime model (status normalized like
	// the parent tracker), in addition to the summary line below.
	if child := t.ensureChild(sessionID, callID, taskTitle, agent, prompt); child != nil {
		toolCallID, _ := upd["toolCallId"].(string)
		toolCallID = strings.TrimSpace(toolCallID)
		if toolCallID == "" {
			toolCallID = fmt.Sprintf("child_tool_%d", len(child.ToolOrder)+1)
			for child.Tools[toolCallID] != nil {
				toolCallID += "_x"
			}
		}
		kind, _ := upd["kind"].(string)
		toolTitle := firstNonEmpty(strings.TrimSpace(title), strings.TrimSpace(kind), "tool")
		mappedStatus, _ := normalizeACPToolStatus(status)
		if tool, ok := child.Tools[toolCallID]; ok {
			if strings.TrimSpace(title) != "" {
				tool.Title = strings.TrimSpace(title)
			}
			terminalChange := mappedStatus != tool.Status && (mappedStatus == "ok" || mappedStatus == "error")
			tool.Status = mappedStatus
			if terminalChange {
				addChildEvent(child, acpChildEventKind(mappedStatus), tool.Title, mappedStatus)
			}
		} else {
			child.Tools[toolCallID] = &acpChildToolState{
				CallID: toolCallID,
				Title:  toolTitle,
				Status: mappedStatus,
			}
			child.ToolOrder = append(child.ToolOrder, toolCallID)
			addChildEvent(child, acpChildEventKind(mappedStatus), toolTitle, mappedStatus)
		}
		t.broadcastChild(child, false)
	}
	// Record the tool status line in the parent task's flat summary without
	// polluting child.Text (the child's clean assistant Markdown reply).
	line := strings.TrimSpace(title)
	if line == "" || task == nil || task.ended {
		return
	}
	if strings.TrimSpace(status) != "" {
		line += " (" + strings.TrimSpace(status) + ")"
	}
	chunk := "\n→ " + line
	task.summary.WriteString(chunk)
	if state := t.byID[task.callID]; state != nil {
		state.setOutput(task.summary.String())
		t.upsertToolAnywhere(state.log)
		t.broadcastTurnEvent(map[string]any{
			"type":       "tool_output",
			"session_id": t.sessionID,
			"call_id":    state.log.CallID,
			"tool":       state.log.Tool,
			"chunk":      chunk,
		})
	}
}

// broadcastCompaction publishes one acp_compaction event. The summary text
// rides along only on completion.
func (t *acpToolTracker) broadcastCompaction(compactionID, status, childSessionID, summary string) {
	if t.daemon == nil || t.daemon.hub == nil || t.sessionID == "" {
		return
	}
	payload := map[string]any{
		"type":             "acp_compaction",
		"session_id":       t.sessionID,
		"compaction_id":    compactionID,
		"status":           status,
		"child_session_id": childSessionID,
	}
	if status == "completed" {
		payload["summary"] = summary
	}
	t.broadcastTurnEvent(payload)
}

func acpCompactionID(upd map[string]any) string {
	if id, _ := upd["compactionId"].(string); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return "run"
}

// handleCompactionUpdate folds one compaction_update frame. Root-session
// compactions also drive a synthetic "Compact context" tool row; a child's
// compaction is broadcast-only. It reports checkpoint-worthiness like
// handleToolUpdate: true for root updates.
func (t *acpToolTracker) handleCompactionUpdate(upd map[string]any, childSession string) bool {
	if upd == nil {
		return false
	}
	if kind, _ := upd["sessionUpdate"].(string); kind == "compaction_summary_chunk" {
		return t.handleCompactionSummaryChunk(upd, childSession)
	}
	compactionID := acpCompactionID(upd)
	rawStatus, _ := upd["status"].(string)
	status := normalizeACPCompactionStatus(rawStatus)
	summary := acpCompactionText(upd["summary"])
	if summary == "" {
		summary = acpCompactionText(upd["content"])
	}
	if childSession != "" {
		t.broadcastCompaction(compactionID, status, childSession, summary)
		return false
	}
	callID := "acp-compaction:" + compactionID
	state, exists := t.byID[callID]
	if !exists {
		state = t.newToolState(callID, "think", "Compact context", "{}")
	}
	terminal := status == "completed" || status == "failed" || status == "cancelled"
	newlyFinished := false
	if summary != "" {
		state.setOutput(summary)
	}
	if terminal && !state.finished {
		newlyFinished = true
		state.finished = true
		if status == "completed" {
			state.log.Status = "ok"
		} else {
			state.log.Status = "error"
			if state.log.Output == "" {
				state.setOutput(acpCompactionText(upd["error"]))
			}
		}
		state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
	}
	t.upsertToolAnywhere(state.log)
	if newlyFinished && t.sessionID != "" && t.daemon != nil && t.daemon.hub != nil {
		t.daemon.hub.broadcast(map[string]any{
			"type":        "tool_finished",
			"session_id":  t.sessionID,
			"call_id":     state.log.CallID,
			"tool":        state.log.Tool,
			"detail":      state.log.Detail,
			"status":      state.log.Status,
			"output":      state.log.Output,
			"arguments":   state.log.Arguments,
			"duration_ms": state.log.DurationMs,
		})
	}
	t.broadcastCompaction(compactionID, status, "", summary)
	return true
}

// handleCompactionSummaryChunk appends one streamed summary chunk to the
// synthetic compaction tool's output (creating it still running), and
// broadcasts it like other incremental tool output.
func (t *acpToolTracker) handleCompactionSummaryChunk(upd map[string]any, childSession string) bool {
	if upd == nil {
		return false
	}
	compactionID := acpCompactionID(upd)
	text := acpCompactionText(upd["content"])
	if text == "" {
		text = acpCompactionText(upd["summary"])
	}
	if text == "" {
		if s, ok := upd["text"].(string); ok {
			text = s
		}
	}
	if childSession != "" {
		t.broadcastCompaction(compactionID, "started", childSession, "")
		return false
	}
	callID := "acp-compaction:" + compactionID
	state, exists := t.byID[callID]
	if !exists {
		state = t.newToolState(callID, "think", "Compact context", "{}")
	}
	if state.finished || text == "" {
		t.broadcastCompaction(compactionID, "started", "", "")
		return false
	}
	state.appendOutput(text)
	t.upsertToolAnywhere(state.log)
	if t.sessionID != "" && t.daemon != nil && t.daemon.hub != nil {
		t.daemon.hub.broadcast(map[string]any{
			"type":       "tool_output",
			"session_id": t.sessionID,
			"call_id":    state.log.CallID,
			"tool":       state.log.Tool,
			"chunk":      text,
		})
	}
	t.broadcastCompaction(compactionID, "started", "", "")
	return false
}

// upsertToolAnywhere updates a call's part wherever it sits: child output can
// arrive after a text part was appended.
func (t *acpToolTracker) upsertToolAnywhere(log toolCallLog) {
	for i := range t.parts {
		if t.parts[i].PartType != "tools" {
			continue
		}
		for j := range t.parts[i].ToolCalls {
			if t.parts[i].ToolCalls[j].CallID == log.CallID {
				t.parts[i].ToolCalls[j] = log
				return
			}
		}
	}
	t.upsertToolPart(log)
}

func (t *acpToolTracker) appendTextPart(partType, delta string) {
	if delta == "" {
		return
	}
	if n := len(t.parts); n > 0 && t.parts[n-1].PartType == partType {
		if t.partTextBuf.Len() == 0 && t.parts[n-1].Text != "" {
			t.partTextBuf.WriteString(t.parts[n-1].Text)
		}
		t.partTextBuf.WriteString(delta)
		t.parts[n-1].Text = t.partTextBuf.String()
		return
	}
	t.partTextBuf.Reset()
	t.partTextBuf.WriteString(delta)
	t.parts = append(t.parts, messagePartRecord{
		PartType: partType,
		Text:     t.partTextBuf.String(),
	})
}

func (t *acpToolTracker) upsertToolPart(log toolCallLog) {
	if n := len(t.parts); n > 0 && t.parts[n-1].PartType == "tools" {
		calls := t.parts[n-1].ToolCalls
		for i := range calls {
			if calls[i].CallID == log.CallID {
				calls[i] = log
				return
			}
		}
		t.parts[n-1].ToolCalls = append(calls, log)
		return
	}
	t.parts = append(t.parts, messagePartRecord{
		PartType:  "tools",
		ToolCalls: []toolCallLog{log},
	})
}

func extractACPToolLocation(upd map[string]any) string {
	locs, ok := upd["locations"].([]any)
	if !ok || len(locs) == 0 {
		return ""
	}
	first, ok := locs[0].(map[string]any)
	if !ok {
		return ""
	}
	p, _ := first["path"].(string)
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if line, ok := first["line"].(float64); ok && int(line) > 0 {
		return fmt.Sprintf("%s:%d", p, int(line))
	}
	return p
}

func extractACPToolArgs(upd map[string]any) string {
	rawIn, ok := upd["rawInput"]
	if !ok || rawIn == nil {
		return ""
	}
	if s, ok := rawIn.(string); ok {
		return strings.TrimSpace(s)
	}
	b, err := json.Marshal(rawIn)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return ""
	}
	return string(b)
}

func formatACPDiffBlock(path, oldText, newText string) string {
	var b strings.Builder
	if path != "" {
		b.WriteString("--- " + path + "\n+++ " + path)
	}
	if oldText == "" && newText == "" {
		if path != "" {
			return "diff: " + path
		}
		return ""
	}
	const maxLines = 200
	written := 0
	writePrefixed := func(prefix, text string) {
		if text == "" {
			return
		}
		for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
			if written >= maxLines {
				b.WriteString("\n... [diff truncated]")
				return
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(prefix)
			b.WriteString(line)
			written++
		}
	}
	writePrefixed("- ", oldText)
	writePrefixed("+ ", newText)
	return b.String()
}

func extractACPToolOutput(upd map[string]any) string {
	var out strings.Builder
	if blocks, ok := upd["content"].([]any); ok {
		for _, raw := range blocks {
			blk, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			bType, _ := blk["type"].(string)
			switch bType {
			case "content":
				if inner, ok := blk["content"].(map[string]any); ok {
					if txt, ok := inner["text"].(string); ok && txt != "" {
						if out.Len() > 0 {
							out.WriteString("\n")
						}
						out.WriteString(txt)
					}
				}
			case "diff":
				p, _ := blk["path"].(string)
				oldText, _ := blk["oldText"].(string)
				newText, _ := blk["newText"].(string)
				if rendered := formatACPDiffBlock(strings.TrimSpace(p), oldText, newText); rendered != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString(rendered)
				}
			case "terminal":
				// Some agents inline the snapshot instead of leaving a bare
				// terminalId reference (which we cannot resolve: Cathedral
				// does not advertise client terminals). Prefer real output.
				if txt, ok := blk["output"].(string); ok && txt != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString(txt)
				} else if tid, _ := blk["terminalId"].(string); tid != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString("terminal: " + tid)
				}
			default:
				if txt, ok := blk["text"].(string); ok && txt != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString(txt)
				}
			}
		}
	}
	// Codex streams live terminal chunks under _meta.terminal_output_delta.data.
	if meta, ok := upd["_meta"].(map[string]any); ok {
		if delta, ok := meta["terminal_output_delta"].(map[string]any); ok {
			if data, ok := delta["data"].(string); ok && data != "" {
				if out.Len() > 0 {
					out.WriteString("\n")
				}
				out.WriteString(data)
			}
		}
	}
	if rawOut, ok := upd["rawOutput"]; ok && rawOut != nil && out.Len() == 0 {
		switch v := rawOut.(type) {
		case string:
			out.WriteString(v)
		default:
			// Pretty-print structured raw output so the tool card shows
			// readable JSON instead of one opaque single-line blob.
			if b, err := json.MarshalIndent(v, "", "  "); err == nil && len(b) > 0 && string(b) != "null" && string(b) != "{}" {
				out.Write(b)
			}
		}
	}
	return out.String()
}

func normalizeACPToolStatus(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "ok", "done", "success":
		return "ok", true
	case "failed", "error", "cancelled", "canceled":
		return "error", true
	default:
		return "running", false
	}
}

// newToolState opens a running tool call: registers it, upserts its part,
// and broadcasts tool_started. Shared by real tool_call frames and by
// synthetic rows for child sessions whose parent frame was missed.
func (t *acpToolTracker) newToolState(callID, tool, detail, args string) *acpToolState {
	if args == "" {
		args = "{}"
	}
	state := &acpToolState{
		log: toolCallLog{
			CallID:    callID,
			Tool:      firstNonEmpty(tool, "acp"),
			Detail:    firstNonEmpty(detail, tool, "acp"),
			Arguments: args,
			Status:    "running",
		},
		startedAt: time.Now(),
	}
	t.byID[callID] = state
	t.order = append(t.order, callID)
	t.upsertToolAnywhere(state.log)
	t.broadcastTurnEvent(map[string]any{
		"type":       "tool_started",
		"session_id": t.sessionID,
		"call_id":    state.log.CallID,
		"tool":       state.log.Tool,
		"detail":     state.log.Detail,
		"arguments":  state.log.Arguments,
	})
	return state
}

// handleToolUpdate folds one tool_call/tool_call_update frame into the
// tracker. It reports whether the frame is a checkpoint-worthy milestone —
// a call starting, finishing, or a subagent task closing — as opposed to an
// intermediate output chunk, which the caller only checkpoints throttled.
func (t *acpToolTracker) handleToolUpdate(upd map[string]any, childSession string) bool {
	if childSession != "" {
		t.handleChildToolUpdate(childSession, upd)
		return false
	}
	significant := false
	callID, _ := upd["toolCallId"].(string)
	callID = strings.TrimSpace(callID)
	if callID == "" {
		callID = fmt.Sprintf("acp_tool_%d", len(t.order)+1)
	}
	kind, _ := upd["kind"].(string)
	kind = strings.TrimSpace(kind)
	title, _ := upd["title"].(string)
	title = strings.TrimSpace(title)
	loc := extractACPToolLocation(upd)
	argsJSON := extractACPToolArgs(upd)
	rawStatus, _ := upd["status"].(string)
	mappedStatus, isTerminal := normalizeACPToolStatus(rawStatus)
	newOutput := extractACPToolOutput(upd)

	state, exists := t.byID[callID]
	if !exists {
		metaTool := ""
		if meta, ok := upd["_meta"].(map[string]any); ok {
			for _, k := range []string{"toolName", "tool", "name"} {
				if v, ok := meta[k].(string); ok && strings.TrimSpace(v) != "" {
					metaTool = strings.TrimSpace(v)
					break
				}
			}
		}
		toolName := firstNonEmpty(kind, metaTool, "acp")
		if toolName == "other" && metaTool != "" {
			toolName = metaTool
		}
		detail := firstNonEmpty(title, loc, toolName)
		state = t.newToolState(callID, toolName, detail, argsJSON)
		significant = true
	} else {
		metaChanged := false
		if kind != "" && (state.log.Tool == "" || state.log.Tool == "acp") {
			state.log.Tool = kind
			metaChanged = true
		}
		if title != "" && title != state.log.Detail {
			state.log.Detail = title
			metaChanged = true
		} else if state.log.Detail == "" && loc != "" {
			state.log.Detail = loc
			metaChanged = true
		}
		if argsJSON != "" && (state.log.Arguments == "" || state.log.Arguments == "{}") {
			state.log.Arguments = argsJSON
			metaChanged = true
		}
		if metaChanged && !isTerminal {
			t.broadcastTurnEvent(map[string]any{
				"type":       "tool_started",
				"session_id": t.sessionID,
				"call_id":    state.log.CallID,
				"tool":       state.log.Tool,
				"detail":     state.log.Detail,
				"arguments":  state.log.Arguments,
			})
		}
	}

	// A detached shell command is tracked as a plain tool state (never a
	// subagent task): it keeps running past the turn without holding it open.
	if acpBackgroundShell(upd) {
		state.backgroundShell = true
	}

	task := t.taskForCall(callID)
	if agent, description, prompt, background := t.trackerDialect().subagentInputDetail(upd); agent != "" {
		if task == nil {
			task = t.startTask(callID, firstNonEmpty(description, title, agent), background)
			task.agent = agent
			task.prompt = prompt
			significant = true
		} else {
			if background {
				task.background = true
			}
			if task.agent == "" {
				task.agent = agent
			}
			if task.prompt == "" {
				task.prompt = prompt
			}
			// A later frame may be the first to carry agent/prompt after
			// the child session already bound: backfill the runtime.
			if task.sessionID != "" && (agent != "" || prompt != "") {
				if child := t.ensureChild(task.sessionID, task.callID, task.title, task.agent, task.prompt); child != nil {
					t.syncChildToToolLog(child)
				}
			}
		}
	} else if (kind == "agent" || strings.EqualFold(title, "task") || strings.EqualFold(title, "subagent")) && task == nil {
		// Agent-kind calls (and Task/subagent tool calls before rawInput
		// arrives) are subagent launches; background-ness is upgraded by the
		// input or receipt on later frames.
		task = t.startTask(callID, firstNonEmpty(title, "subagent"), false)
		significant = true
	}
	if session := t.trackerDialect().backgroundSession(newOutput); session != "" {
		if task == nil {
			task = t.startTask(callID, firstNonEmpty(title, "subagent"), true)
			significant = true
		}
		task.background = true
		t.bindTaskSession(task, session)
		// The receipt is protocol metadata, not the subagent's answer.
		newOutput = ""
	}
	for _, end := range t.trackerDialect().subagentEnds(newOutput) {
		if ended := t.taskBySession[end.Session]; ended != nil && !ended.ended {
			significant = true
			t.endTask(ended, end.Status)
		}
	}
	if task != nil && task.background && !task.ended {
		// A background subagent answers at once and keeps working: the receipt
		// is not the end of the task.
		isTerminal = false
	}

	if newOutput != "" {
		const maxOutputBytes = 32768
		const truncMarker = "\n...[truncated]"
		prev := state.log.Output
		clipped, wasTrunc := truncateBytesUTF8(newOutput, maxOutputBytes)
		if wasTrunc {
			newOutput = clipped + truncMarker
		}
		if prev == "" || strings.HasPrefix(newOutput, prev) {
			delta := strings.TrimPrefix(newOutput, prev)
			state.setOutput(newOutput)
			state.truncated = state.truncated || wasTrunc
			if !isTerminal && delta != "" {
				t.broadcastTurnEvent(map[string]any{
					"type":       "tool_output",
					"session_id": t.sessionID,
					"call_id":    state.log.CallID,
					"tool":       state.log.Tool,
					"chunk":      delta,
				})
			}
		} else if newOutput != prev {
			if isTerminal {
				state.setOutput(newOutput)
				state.truncated = wasTrunc
			} else if state.truncated {
				// Buffer already reached the cap; ignore further cumulative updates
				// so we never duplicate the 32KB output into itself.
			} else {
				// Incremental chunk, not a cumulative snapshot: append and
				// broadcast instead of silently replacing (and losing) the
				// output accumulated so far.
				combined, combTrunc := truncateBytesUTF8(prev+newOutput, maxOutputBytes)
				if combTrunc {
					state.setOutput(combined + truncMarker)
					state.truncated = true
				} else {
					state.setOutput(combined)
				}
				delta := strings.TrimPrefix(state.log.Output, prev)
				if delta != "" {
					t.broadcastTurnEvent(map[string]any{
						"type":       "tool_output",
						"session_id": t.sessionID,
						"call_id":    state.log.CallID,
						"tool":       state.log.Tool,
						"chunk":      delta,
					})
				}
			}
		}
	}

	if isTerminal && !state.finished {
		significant = true
		state.finished = true
		if task != nil {
			task.ended = true
			task.status = mappedStatus
			var child *acpChildRuntime
			if task.sessionID != "" {
				child = t.ensureChild(task.sessionID, task.callID, task.title, task.agent, task.prompt)
			} else {
				// The child stream may have created/linked its runtime by
				// call id before any session bound to the task.
				for _, childID := range t.childOrder {
					if c := t.children[childID]; c != nil && c.CallID == task.callID {
						child = c
						break
					}
				}
			}
			if child != nil {
				// The terminal output (state.log.Output after the receipt
				// stripping above) is often the only place the child's
				// final answer surfaces. Seed it into the child before
				// finishing (finishChild adds the status event), with
				// line-wise dedupe against what already streamed.
				seedChildTextFromOutput(child, state.log.Output)
				t.syncChildToToolLog(child)
				t.finishChild(child, mappedStatus)
			}
		}
		state.log.Status = mappedStatus
		state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
		t.upsertToolAnywhere(state.log)
		t.broadcastTurnEvent(map[string]any{
			"type":        "tool_finished",
			"session_id":  t.sessionID,
			"call_id":     state.log.CallID,
			"tool":        state.log.Tool,
			"detail":      state.log.Detail,
			"status":      state.log.Status,
			"output":      state.log.Output,
			"arguments":   state.log.Arguments,
			"duration_ms": state.log.DurationMs,
		})
	} else {
		t.upsertToolAnywhere(state.log)
	}
	return significant
}

// snapshotLogs returns the calls in start order without closing any of them,
// for a streaming checkpoint mid-turn.
func (t *acpToolTracker) snapshotLogs() []toolCallLog {
	out := make([]toolCallLog, 0, len(t.order))
	for _, callID := range t.order {
		if state := t.byID[callID]; state != nil {
			out = append(out, state.log)
		}
	}
	return out
}

func (t *acpToolTracker) finishAll(failed bool) []toolCallLog {
	for _, childSessionID := range t.childOrder {
		if child := t.children[childSessionID]; child != nil && !isTerminalChildStatus(child.Status) {
			t.finishChild(child, "interrupted")
		}
	}
	// Re-sync every child (terminal ones included) so the logs returned
	// here — and the checkpoint streamACP forces right after finishAll —
	// carry each child's terminal snapshot.
	for _, childSessionID := range t.childOrder {
		if child := t.children[childSessionID]; child != nil {
			t.syncChildToToolLog(child)
		}
	}
	out := make([]toolCallLog, 0, len(t.order))
	fallbackStatus := "ok"
	if failed {
		fallbackStatus = "error"
	}
	for _, callID := range t.order {
		state := t.byID[callID]
		if state == nil {
			continue
		}
		if !state.finished {
			state.finished = true
			state.log.Status = fallbackStatus
			if state.backgroundShell && !failed && !strings.Contains(state.log.Output, acpBackgroundShellMarker) {
				state.appendOutput("\n" + acpBackgroundShellMarker)
			}
			state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
			t.upsertToolAnywhere(state.log)
			t.broadcastTurnEvent(map[string]any{
				"type":        "tool_finished",
				"session_id":  t.sessionID,
				"call_id":     state.log.CallID,
				"tool":        state.log.Tool,
				"detail":      state.log.Detail,
				"status":      state.log.Status,
				"output":      state.log.Output,
				"arguments":   state.log.Arguments,
				"duration_ms": state.log.DurationMs,
			})
		}
		out = append(out, state.log)
	}
	return out
}

// pollIdleOutcomes asks the tracker dialect whether any background child
// session already finished behind the agent's back (OpenCode's
// idle_outcome side channel) and ends those tasks. It reports whether
// anything ended, so the caller can checkpoint. The dialect vocabulary
// "stopped" maps onto "error", matching how a cancelled subagent notify
// already closes a task (see acpSubagentEnds). Dialects without a side
// channel return nothing and this is a no-op.
func (t *acpToolTracker) pollIdleOutcomes() bool {
	ids := make([]string, 0, len(t.tasks))
	for _, task := range t.tasks {
		if task.background && !task.ended && task.sessionID != "" {
			ids = append(ids, task.sessionID)
		}
	}
	if len(ids) == 0 {
		return false
	}
	dialect := t.trackerDialect()
	changed := false
	for _, task := range t.tasks {
		if task.background && !task.ended && task.sessionID != "" {
			if child := t.children[task.sessionID]; child != nil && dialect.hydrateChild(child) {
				t.broadcastChild(child, false)
				changed = true
			}
		}
	}
	outcomes := dialect.pollIdleOutcomes(ids)
	if len(outcomes) == 0 {
		return changed
	}
	ended := changed
	for _, task := range t.tasks {
		if task.background && !task.ended {
			if status, ok := outcomes[task.sessionID]; ok && status != "" {
				if status == "stopped" {
					status = "error"
				}
				t.endTask(task, status)
				ended = true
			}
		}
	}
	return ended
}

// ffiPluginBroadcastToolStarted announces a plugin tool invocation before the
// call runs, so the UI shows the same running state as a built-in tool.
func ffiPluginBroadcastToolStarted(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	callVal := rec.Get("call_id")
	toolVal := rec.Get("tool")
	detailVal := rec.Get("detail")
	argumentsVal := rec.Get("arguments")
	d := takeDaemon(daemonVal)
	d.hub.broadcast(map[string]any{
		"type":       "tool_started",
		"session_id": flickrt.AsString(sessionVal),
		"call_id":    flickrt.AsString(callVal),
		"tool":       flickrt.AsString(toolVal),
		"detail":     flickrt.AsString(detailVal),
		"arguments":  flickrt.AsString(argumentsVal),
	})
	return flickrt.Unit
}
