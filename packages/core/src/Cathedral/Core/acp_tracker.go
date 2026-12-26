package main

import (
	"encoding/json"
	"flick.app/flickrt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Thin Go seam for the ACP tool tracker. State, child/task/compaction/tool
// folding, text/output parsing, snapshots and broadcast payloads live in
// `Cathedral.Core.AcpTrackerState.fl`; Go only forwards frames to that state
// machine, hands its payloads to the daemon hub, mirrors the state for the
// checkpoint/parts callers, and reads OpenCode's side-channel SQLite store.

const acpChildEventCap = 50

const acpBackgroundShellMarker = "[фоновая shell-команда продолжается вне хода]"

const acpReleaseNoteText = "[no completion notify; released after inactivity]"

type acpToolState struct {
	log             toolCallLog
	startedAt       time.Time
	finished        bool
	truncated       bool
	backgroundShell bool
}

type acpChildToolState struct {
	CallID string
	Title  string
	Status string
}

type acpChildEvent struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Status string `json:"status"`
	At     string `json:"at"`
}

type acpChildRuntime struct {
	SessionID       string
	ParentSessionID string
	CallID          string
	Title           string
	Agent           string
	Prompt          string
	Status          string
	Text            string
	Thinking        string
	Tools           map[string]*acpChildToolState
	ToolOrder       []string
	Events          []acpChildEvent
	UsedTokens      int
	ContextSize     int
	StartedAt       time.Time
	EndedAt         time.Time
	lastBroadcast   time.Time
}

type acpChildToolSnapshot struct {
	CallID string `json:"call_id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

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

type acpToolTracker struct {
	daemon           *cathedralDaemon
	sessionID        string
	assistantID      string
	rootACPSessionID string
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
	stateJSON        string
}

// --- Wire shapes mirrored from AcpTrackerState.fl -------------------------

type flickChildEventWire struct {
	EventKind string `json:"event_kind"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	At        string `json:"at"`
}

type flickChildSnapshotWire struct {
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
	Events          []flickChildEventWire  `json:"events"`
	UsedTokens      int                    `json:"used_tokens"`
	ContextSize     int                    `json:"context_size"`
	StartedAt       string                 `json:"started_at"`
	EndedAt         string                 `json:"ended_at"`
}

type flickToolLogWire struct {
	CallID     string                  `json:"call_id"`
	Tool       string                  `json:"tool"`
	Detail     string                  `json:"detail"`
	Arguments  string                  `json:"arguments"`
	Status     string                  `json:"status"`
	Output     string                  `json:"output"`
	DurationMs int64                   `json:"duration_ms"`
	Child      *flickChildSnapshotWire `json:"child"`
}

type flickToolStateWire struct {
	Log             flickToolLogWire `json:"log"`
	StartedAt       float64          `json:"started_at"`
	Finished        bool             `json:"finished"`
	Truncated       bool             `json:"truncated"`
	BackgroundShell bool             `json:"background_shell"`
}

type flickPartWire struct {
	PartType  string             `json:"part_type"`
	Text      string             `json:"text"`
	ToolCalls []flickToolLogWire `json:"tool_calls"`
}

type flickTaskWire struct {
	CallID     string `json:"call_id"`
	SessionID  string `json:"session_id"`
	Title      string `json:"title"`
	Agent      string `json:"agent"`
	Prompt     string `json:"prompt"`
	Background bool   `json:"background"`
	Ended      bool   `json:"ended"`
	Status     string `json:"status"`
	Summary    string `json:"summary"`
}

type flickChildToolWire struct {
	CallID string `json:"call_id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type flickChildRuntimeWire struct {
	SessionID       string                `json:"session_id"`
	ParentSessionID string                `json:"parent_session_id"`
	CallID          string                `json:"call_id"`
	Title           string                `json:"title"`
	Agent           string                `json:"agent"`
	Prompt          string                `json:"prompt"`
	Status          string                `json:"status"`
	Text            string                `json:"text"`
	Thinking        string                `json:"thinking"`
	Tools           []flickChildToolWire  `json:"tools"`
	ToolOrder       []string              `json:"tool_order"`
	Events          []flickChildEventWire `json:"events"`
	UsedTokens      int                   `json:"used_tokens"`
	ContextSize     int                   `json:"context_size"`
	StartedAt       float64               `json:"started_at"`
	EndedAt         float64               `json:"ended_at"`
	LastBroadcast   float64               `json:"last_broadcast"`
}

type flickOrphanEntryWire struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

type flickTrackerStateWire struct {
	Order      []string                `json:"order"`
	Tools      []flickToolStateWire    `json:"tools"`
	Parts      []flickPartWire         `json:"parts"`
	Tasks      []flickTaskWire         `json:"tasks"`
	OrphanText []flickOrphanEntryWire  `json:"orphan_text"`
	Children   []flickChildRuntimeWire `json:"children"`
	ChildOrder []string                `json:"child_order"`
}

type flickOpResultWire struct {
	State       json.RawMessage `json:"state"`
	Broadcasts  []string        `json:"broadcasts"`
	Significant bool            `json:"significant"`
}

type flickDialectEnd struct {
	Session string `json:"session"`
	Status  string `json:"status"`
}

type flickOpContext struct {
	NowMs              string                  `json:"now_ms"`
	SessionID          string                  `json:"session_id"`
	AssistantID        string                  `json:"assistant_id"`
	RootSessionID      string                  `json:"root_session_id"`
	Agent              string                  `json:"agent"`
	Description        string                  `json:"description"`
	Prompt             string                  `json:"prompt"`
	SubagentBackground bool                    `json:"subagent_background"`
	BackgroundSession  string                  `json:"background_session"`
	SubagentEnds       []flickDialectEnd       `json:"subagent_ends"`
	Hydrate            []flickChildRuntimeWire `json:"hydrate"`
}

type flickChildLink struct {
	CallID string `json:"call_id"`
	Title  string `json:"title"`
	Agent  string `json:"agent"`
	Prompt string `json:"prompt"`
}

type flickTruncateResult struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// --- Wire conversions ------------------------------------------------------

func flickMillisToTime(ms float64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(ms))
}

func goTimeToFlickMillis(value time.Time) float64 {
	if value.IsZero() {
		return 0
	}
	return float64(value.UnixMilli())
}

func convertChildEvent(w flickChildEventWire) acpChildEvent {
	return acpChildEvent{Kind: w.EventKind, Title: w.Title, Status: w.Status, At: w.At}
}

func flickChildSnapshotFromWire(wire *flickChildSnapshotWire) *acpChildSnapshot {
	if wire == nil {
		return nil
	}
	snap := &acpChildSnapshot{
		ID:              wire.ID,
		ParentSessionID: wire.ParentSessionID,
		CallID:          wire.CallID,
		Title:           wire.Title,
		Agent:           wire.Agent,
		Prompt:          wire.Prompt,
		Status:          wire.Status,
		Text:            wire.Text,
		Thinking:        wire.Thinking,
		Tools:           []acpChildToolSnapshot{},
		Events:          make([]acpChildEvent, 0, len(wire.Events)),
		UsedTokens:      wire.UsedTokens,
		ContextSize:     wire.ContextSize,
		StartedAt:       wire.StartedAt,
		EndedAt:         wire.EndedAt,
	}
	if wire.Tools != nil {
		snap.Tools = append(snap.Tools, wire.Tools...)
	}
	for _, event := range wire.Events {
		snap.Events = append(snap.Events, convertChildEvent(event))
	}
	return snap
}

func flickToolLogFromWire(wire flickToolLogWire) toolCallLog {
	return toolCallLog{
		CallID:     wire.CallID,
		Tool:       wire.Tool,
		Detail:     wire.Detail,
		Arguments:  wire.Arguments,
		Status:     wire.Status,
		Output:     wire.Output,
		DurationMs: wire.DurationMs,
		Child:      flickChildSnapshotFromWire(wire.Child),
	}
}

func childWireOf(child *acpChildRuntime) flickChildRuntimeWire {
	if child == nil {
		return flickChildRuntimeWire{
			Tools:     []flickChildToolWire{},
			ToolOrder: []string{},
			Events:    []flickChildEventWire{},
		}
	}
	tools := []flickChildToolWire{}
	seen := map[string]bool{}
	for _, callID := range child.ToolOrder {
		if tool := child.Tools[callID]; tool != nil {
			tools = append(tools, flickChildToolWire{CallID: tool.CallID, Title: tool.Title, Status: tool.Status})
			seen[callID] = true
		}
	}
	if len(seen) < len(child.Tools) {
		extra := make([]string, 0, len(child.Tools)-len(seen))
		for callID := range child.Tools {
			if !seen[callID] {
				extra = append(extra, callID)
			}
		}
		sort.Strings(extra)
		for _, callID := range extra {
			tool := child.Tools[callID]
			if tool != nil {
				tools = append(tools, flickChildToolWire{CallID: tool.CallID, Title: tool.Title, Status: tool.Status})
			}
		}
	}
	events := make([]flickChildEventWire, 0, len(child.Events))
	for _, event := range child.Events {
		events = append(events, flickChildEventWire{EventKind: event.Kind, Title: event.Title, Status: event.Status, At: event.At})
	}
	return flickChildRuntimeWire{
		SessionID:       child.SessionID,
		ParentSessionID: child.ParentSessionID,
		CallID:          child.CallID,
		Title:           child.Title,
		Agent:           child.Agent,
		Prompt:          child.Prompt,
		Status:          child.Status,
		Text:            child.Text,
		Thinking:        child.Thinking,
		Tools:           tools,
		ToolOrder:       append([]string{}, child.ToolOrder...),
		Events:          events,
		UsedTokens:      child.UsedTokens,
		ContextSize:     child.ContextSize,
		StartedAt:       goTimeToFlickMillis(child.StartedAt),
		EndedAt:         goTimeToFlickMillis(child.EndedAt),
		LastBroadcast:   goTimeToFlickMillis(child.lastBroadcast),
	}
}

func marshalBridgeValue(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(encoded)
}

// --- Context / result plumbing --------------------------------------------

func (t *acpToolTracker) flickContext(hydrate []flickChildRuntimeWire) string {
	if hydrate == nil {
		hydrate = []flickChildRuntimeWire{}
	}
	return marshalBridgeValue(flickOpContext{
		NowMs:         strconv.FormatInt(time.Now().UnixMilli(), 10),
		SessionID:     t.sessionID,
		AssistantID:   t.assistantID,
		RootSessionID: t.rootACPSessionID,
		SubagentEnds:  []flickDialectEnd{},
		Hydrate:       hydrate,
	})
}

func (t *acpToolTracker) broadcastRawPayloads(payloads []string) {
	if t.daemon == nil || t.daemon.hub == nil {
		return
	}
	for _, raw := range payloads {
		if raw == "" {
			continue
		}
		var payload map[string]any
		if json.Unmarshal([]byte(raw), &payload) != nil || payload == nil {
			continue
		}
		t.daemon.hub.broadcast(payload)
	}
}

func (t *acpToolTracker) applyFlickResult(raw string) flickOpResultWire {
	var result flickOpResultWire
	if json.Unmarshal([]byte(raw), &result) != nil {
		return result
	}
	if len(result.State) > 0 && string(result.State) != "null" {
		var wire flickTrackerStateWire
		if json.Unmarshal(result.State, &wire) == nil {
			t.stateJSON = string(result.State)
			t.applyStateWire(wire)
		}
	}
	t.broadcastRawPayloads(result.Broadcasts)
	return result
}

func (t *acpToolTracker) applyStateWire(wire flickTrackerStateWire) {
	t.order = append([]string{}, wire.Order...)

	oldTools := t.byID
	if oldTools == nil {
		oldTools = map[string]*acpToolState{}
	}
	nextTools := make(map[string]*acpToolState, len(wire.Tools))
	for _, wt := range wire.Tools {
		log := flickToolLogFromWire(wt.Log)
		state := oldTools[log.CallID]
		if state == nil {
			state = &acpToolState{}
		}
		state.log = log
		state.startedAt = flickMillisToTime(wt.StartedAt)
		state.finished = wt.Finished
		state.truncated = wt.Truncated
		state.backgroundShell = wt.BackgroundShell
		nextTools[log.CallID] = state
	}
	t.byID = nextTools

	oldTasks := t.taskByCall
	if oldTasks == nil {
		oldTasks = map[string]*acpTaskState{}
	}
	nextTasks := make([]*acpTaskState, 0, len(wire.Tasks))
	nextByCall := make(map[string]*acpTaskState, len(wire.Tasks))
	nextBySession := map[string]*acpTaskState{}
	for _, wt := range wire.Tasks {
		task := oldTasks[wt.CallID]
		if task == nil {
			task = &acpTaskState{}
		}
		task.callID = wt.CallID
		task.sessionID = wt.SessionID
		task.title = wt.Title
		task.agent = wt.Agent
		task.prompt = wt.Prompt
		task.background = wt.Background
		task.ended = wt.Ended
		task.status = wt.Status
		task.summary.Reset()
		task.summary.WriteString(wt.Summary)
		nextTasks = append(nextTasks, task)
		nextByCall[task.callID] = task
		if task.sessionID != "" {
			nextBySession[task.sessionID] = task
		}
	}
	t.tasks = nextTasks
	t.taskByCall = nextByCall
	t.taskBySession = nextBySession

	oldChildren := t.children
	if oldChildren == nil {
		oldChildren = map[string]*acpChildRuntime{}
	}
	nextChildren := make(map[string]*acpChildRuntime, len(wire.Children))
	for _, wc := range wire.Children {
		child := oldChildren[wc.SessionID]
		if child == nil {
			child = &acpChildRuntime{}
		}
		child.SessionID = wc.SessionID
		child.ParentSessionID = wc.ParentSessionID
		child.CallID = wc.CallID
		child.Title = wc.Title
		child.Agent = wc.Agent
		child.Prompt = wc.Prompt
		child.Status = wc.Status
		child.Text = wc.Text
		child.Thinking = wc.Thinking
		child.UsedTokens = wc.UsedTokens
		child.ContextSize = wc.ContextSize
		child.StartedAt = flickMillisToTime(wc.StartedAt)
		child.EndedAt = flickMillisToTime(wc.EndedAt)
		child.lastBroadcast = flickMillisToTime(wc.LastBroadcast)
		oldChildTools := child.Tools
		if oldChildTools == nil {
			oldChildTools = map[string]*acpChildToolState{}
		}
		nextChildTools := make(map[string]*acpChildToolState, len(wc.Tools))
		for _, wt := range wc.Tools {
			tool := oldChildTools[wt.CallID]
			if tool == nil {
				tool = &acpChildToolState{}
			}
			tool.CallID = wt.CallID
			tool.Title = wt.Title
			tool.Status = wt.Status
			nextChildTools[wt.CallID] = tool
		}
		child.Tools = nextChildTools
		child.ToolOrder = append([]string{}, wc.ToolOrder...)
		events := make([]acpChildEvent, 0, len(wc.Events))
		for _, event := range wc.Events {
			events = append(events, convertChildEvent(event))
		}
		child.Events = events
		nextChildren[wc.SessionID] = child
	}
	t.children = nextChildren
	t.childOrder = append([]string{}, wire.ChildOrder...)

	t.orphanText = map[string]string{}
	for _, entry := range wire.OrphanText {
		if entry.SessionID != "" {
			t.orphanText[entry.SessionID] = entry.Text
		}
	}

	parts := make([]messagePartRecord, 0, len(wire.Parts))
	for _, wp := range wire.Parts {
		calls := make([]toolCallLog, 0, len(wp.ToolCalls))
		for _, call := range wp.ToolCalls {
			calls = append(calls, flickToolLogFromWire(call))
		}
		parts = append(parts, messagePartRecord{
			PartType:  wp.PartType,
			Text:      wp.Text,
			ToolCalls: calls,
		})
	}
	t.parts = parts
}

// --- Helpers / hydration ---------------------------------------------------

func newACPToolTracker(d *cathedralDaemon, sessionID string) *acpToolTracker {
	tracker := &acpToolTracker{
		daemon:        d,
		dialect:       acpOpencodeDialect{},
		sessionID:     sessionID,
		byID:          map[string]*acpToolState{},
		taskByCall:    map[string]*acpTaskState{},
		taskBySession: map[string]*acpTaskState{},
		orphanText:    map[string]string{},
		children:      map[string]*acpChildRuntime{},
	}
	tracker.stateJSON = F_Cathedral_Core_AcpTrackerState__init_state(flickBridgeFiber(), "")
	return tracker
}

func (t *acpToolTracker) hydrateChildWires(sessions []string, dialect acpDialect) []flickChildRuntimeWire {
	hydrated := []flickChildRuntimeWire{}
	seen := map[string]bool{}
	for _, rawSession := range sessions {
		sessionID := strings.TrimSpace(rawSession)
		if sessionID == "" || seen[sessionID] {
			continue
		}
		seen[sessionID] = true
		child := t.children[sessionID]
		if child == nil || isTerminalChildStatus(child.Status) {
			continue
		}
		if dialect.hydrateChild(child) {
			hydrated = append(hydrated, childWireOf(child))
		}
	}
	return hydrated
}

func (t *acpToolTracker) hydrateWiresForToolUpdate(upd map[string]any, ctx *flickOpContext, dialect acpDialect) []flickChildRuntimeWire {
	sessions := []string{}
	for _, ending := range ctx.SubagentEnds {
		sessions = append(sessions, ending.Session)
	}
	callID, _ := upd["toolCallId"].(string)
	callID = strings.TrimSpace(callID)
	rawStatus, _ := upd["status"].(string)
	_, terminal := normalizeACPToolStatus(rawStatus)
	workItem := t.taskByCall[callID]
	backgroundActive := workItem != nil && workItem.background && !workItem.ended
	if terminal && ctx.BackgroundSession == "" && !ctx.SubagentBackground && !backgroundActive {
		if workItem != nil {
			if workItem.sessionID != "" {
				sessions = append(sessions, workItem.sessionID)
			} else {
				for _, id := range t.childOrder {
					if child := t.children[id]; child != nil && child.CallID == workItem.callID {
						sessions = append(sessions, id)
						break
					}
				}
			}
		}
	}
	return t.hydrateChildWires(sessions, dialect)
}

// --- Tracker operations (thin bridge to AcpTrackerState.fl) ----------------

func (t *acpToolTracker) ensureChild(childSessionID, callID, title, agent, prompt string) *acpChildRuntime {
	sessionID := strings.TrimSpace(childSessionID)
	if sessionID == "" {
		return nil
	}
	link := flickChildLink{CallID: callID, Title: title, Agent: agent, Prompt: prompt}
	raw := F_Cathedral_Core_AcpTrackerState__ensure_child(
		flickBridgeFiber(), t.stateJSON, childSessionID, marshalBridgeValue(link), t.flickContext(nil),
	)
	t.applyFlickResult(raw)
	return t.children[sessionID]
}

func (t *acpToolTracker) taskForCall(callID string) *acpTaskState {
	return t.taskByCall[callID]
}

func (t *acpToolTracker) bindTaskSession(task *acpTaskState, sessionID string) {
	if task == nil {
		return
	}
	raw := F_Cathedral_Core_AcpTrackerState__bind_task_session(
		flickBridgeFiber(), t.stateJSON, task.callID, sessionID, t.flickContext(nil),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) endTask(task *acpTaskState, status string) {
	if task == nil {
		return
	}
	hydrate := t.hydrateChildWires([]string{task.sessionID}, t.trackerDialect())
	raw := F_Cathedral_Core_AcpTrackerState__end_task(
		flickBridgeFiber(), t.stateJSON, task.callID, status, t.flickContext(hydrate),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) releaseBackground(status, note string) {
	sessions := []string{}
	for _, task := range t.tasks {
		if task.background && !task.ended && task.sessionID != "" {
			sessions = append(sessions, task.sessionID)
		}
	}
	hydrate := t.hydrateChildWires(sessions, t.trackerDialect())
	raw := F_Cathedral_Core_AcpTrackerState__release_background(
		flickBridgeFiber(), t.stateJSON, status, note, t.flickContext(hydrate),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) noteBackgroundReceipt(childSession string) {
	raw := F_Cathedral_Core_AcpTrackerState__note_background_receipt(
		flickBridgeFiber(), t.stateJSON, childSession, t.flickContext(nil),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) finishChild(child *acpChildRuntime, status string) {
	if child == nil {
		return
	}
	hydrate := t.hydrateChildWires([]string{child.SessionID}, t.trackerDialect())
	raw := F_Cathedral_Core_AcpTrackerState__finish_child(
		flickBridgeFiber(), t.stateJSON, child.SessionID, status, t.flickContext(hydrate),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) finishChildSession(childSessionID, status string) {
	if child := t.children[strings.TrimSpace(childSessionID)]; child != nil {
		t.finishChild(child, status)
	}
}

func (t *acpToolTracker) appendChildText(sessionID, text string) {
	raw := F_Cathedral_Core_AcpTrackerState__append_child_text(
		flickBridgeFiber(), t.stateJSON, sessionID, text, t.flickContext(nil),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) appendChildThinking(sessionID, text string) {
	raw := F_Cathedral_Core_AcpTrackerState__append_child_thinking(
		flickBridgeFiber(), t.stateJSON, sessionID, text, t.flickContext(nil),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) recordChildUsage(childSessionID string, upd map[string]any) {
	raw := F_Cathedral_Core_AcpTrackerState__record_child_usage(
		flickBridgeFiber(), t.stateJSON, childSessionID, marshalBridgeValue(upd), t.flickContext(nil),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) handleChildToolUpdate(sessionID string, upd map[string]any) {
	raw := F_Cathedral_Core_AcpTrackerState__handle_child_tool_update(
		flickBridgeFiber(), t.stateJSON, sessionID, marshalBridgeValue(upd), t.flickContext(nil),
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) handleToolUpdate(upd map[string]any, childSession string) bool {
	updJSON := marshalBridgeValue(upd)
	ctx := &flickOpContext{
		NowMs:         strconv.FormatInt(time.Now().UnixMilli(), 10),
		SessionID:     t.sessionID,
		AssistantID:   t.assistantID,
		RootSessionID: t.rootACPSessionID,
		SubagentEnds:  []flickDialectEnd{},
		Hydrate:       []flickChildRuntimeWire{},
	}
	if childSession == "" {
		dialect := t.trackerDialect()
		output := F_Cathedral_Core_AcpTrackerState__extract_tool_output_json(flickBridgeFiber(), updJSON)
		agent, description, prompt, background := dialect.subagentInputDetail(upd)
		ctx.Agent = agent
		ctx.Description = description
		ctx.Prompt = prompt
		ctx.SubagentBackground = background
		backgroundSession := dialect.backgroundSession(output)
		ctx.BackgroundSession = backgroundSession
		if backgroundSession != "" {
			output = ""
		}
		for _, ending := range dialect.subagentEnds(output) {
			ctx.SubagentEnds = append(ctx.SubagentEnds, flickDialectEnd{Session: ending.Session, Status: ending.Status})
		}
		ctx.Hydrate = t.hydrateWiresForToolUpdate(upd, ctx, dialect)
	}
	raw := F_Cathedral_Core_AcpTrackerState__handle_tool_update(
		flickBridgeFiber(), t.stateJSON, updJSON, childSession, marshalBridgeValue(ctx),
	)
	return t.applyFlickResult(raw).Significant
}

func (t *acpToolTracker) appendTextPart(partType, delta string) {
	raw := F_Cathedral_Core_AcpTrackerState__append_text_part(
		flickBridgeFiber(), t.stateJSON, partType, delta,
	)
	t.applyFlickResult(raw)
}

func (t *acpToolTracker) handleCompactionUpdate(upd map[string]any, childSession string) bool {
	raw := F_Cathedral_Core_AcpTrackerState__handle_compaction_update(
		flickBridgeFiber(), t.stateJSON, marshalBridgeValue(upd), childSession, t.flickContext(nil),
	)
	return t.applyFlickResult(raw).Significant
}

func (t *acpToolTracker) handleCompactionSummaryChunk(upd map[string]any, childSession string) bool {
	raw := F_Cathedral_Core_AcpTrackerState__handle_compaction_summary_chunk(
		flickBridgeFiber(), t.stateJSON, marshalBridgeValue(upd), childSession, t.flickContext(nil),
	)
	return t.applyFlickResult(raw).Significant
}

func (t *acpToolTracker) snapshotLogs() []toolCallLog {
	raw := F_Cathedral_Core_AcpTrackerState__snapshot_logs(flickBridgeFiber(), t.stateJSON)
	var logs []toolCallLog
	if json.Unmarshal([]byte(raw), &logs) != nil || logs == nil {
		return []toolCallLog{}
	}
	return logs
}

func (t *acpToolTracker) finishAll(failed bool) []toolCallLog {
	hydrate := t.hydrateChildWires(append([]string{}, t.childOrder...), t.trackerDialect())
	raw := F_Cathedral_Core_AcpTrackerState__finish_all(
		flickBridgeFiber(), t.stateJSON, strconv.FormatBool(failed), t.flickContext(hydrate),
	)
	t.applyFlickResult(raw)
	return t.snapshotLogs()
}

func (t *acpToolTracker) pollIdleOutcomes() bool {
	idsRaw := F_Cathedral_Core_AcpTrackerState__poll_idle_ids(flickBridgeFiber(), t.stateJSON)
	var ids []string
	if json.Unmarshal([]byte(idsRaw), &ids) != nil || len(ids) == 0 {
		return false
	}
	dialect := t.trackerDialect()
	changed := false
	for _, task := range t.tasks {
		if !task.background || task.ended || task.sessionID == "" {
			continue
		}
		child := t.children[task.sessionID]
		if child == nil || !dialect.hydrateChild(child) {
			continue
		}
		raw := F_Cathedral_Core_AcpTrackerState__overlay_child(
			flickBridgeFiber(), t.stateJSON, marshalBridgeValue(childWireOf(child)), t.flickContext(nil),
		)
		t.applyFlickResult(raw)
		changed = true
	}
	outcomes := dialect.pollIdleOutcomes(ids)
	if len(outcomes) == 0 {
		return changed
	}
	raw := F_Cathedral_Core_AcpTrackerState__poll_idle_apply(
		flickBridgeFiber(), t.stateJSON, marshalBridgeValue(outcomes), t.flickContext(nil),
	)
	result := t.applyFlickResult(raw)
	return changed || result.Significant
}

func (t *acpToolTracker) hasOpenWork() bool {
	return F_Cathedral_Core_AcpTrackerState__has_open_work(flickBridgeFiber(), t.stateJSON)
}

func (t *acpToolTracker) hasOpenTasks() bool {
	return F_Cathedral_Core_AcpTrackerState__has_open_tasks(flickBridgeFiber(), t.stateJSON)
}

func (t *acpToolTracker) hasBlockingOpenWork() bool {
	return F_Cathedral_Core_AcpTrackerState__has_blocking_open_work(flickBridgeFiber(), t.stateJSON)
}

func (t *acpToolTracker) hasOpenBackground() bool {
	return F_Cathedral_Core_AcpTrackerState__has_open_background(flickBridgeFiber(), t.stateJSON)
}

func (t *acpToolTracker) hadTasks() bool {
	return F_Cathedral_Core_AcpTrackerState__had_tasks(flickBridgeFiber(), t.stateJSON)
}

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

// --- Child view helpers backed by Flick ------------------------------------

func (c *acpChildRuntime) snapshot() acpChildSnapshot {
	if c == nil {
		return acpChildSnapshot{Tools: []acpChildToolSnapshot{}, Events: []acpChildEvent{}}
	}
	raw := F_Cathedral_Core_AcpTrackerState__snapshot_child(
		flickBridgeFiber(), marshalBridgeValue(childWireOf(c)),
	)
	var snap acpChildSnapshot
	if json.Unmarshal([]byte(raw), &snap) != nil {
		return acpChildSnapshot{Tools: []acpChildToolSnapshot{}, Events: []acpChildEvent{}}
	}
	if snap.Tools == nil {
		snap.Tools = []acpChildToolSnapshot{}
	}
	if snap.Events == nil {
		snap.Events = []acpChildEvent{}
	}
	return snap
}

func addChildEvent(child *acpChildRuntime, kind, title, status string) {
	if child == nil {
		return
	}
	eventJSON := marshalBridgeValue(map[string]any{"kind": kind, "title": title, "status": status})
	ctxJSON := marshalBridgeValue(flickOpContext{
		NowMs:        strconv.FormatInt(time.Now().UnixMilli(), 10),
		SubagentEnds: []flickDialectEnd{},
		Hydrate:      []flickChildRuntimeWire{},
	})
	raw := F_Cathedral_Core_AcpTrackerState__child_add_event(
		flickBridgeFiber(), marshalBridgeValue(childWireOf(child)), eventJSON, ctxJSON,
	)
	var wire flickChildRuntimeWire
	if json.Unmarshal([]byte(raw), &wire) != nil {
		return
	}
	events := make([]acpChildEvent, 0, len(wire.Events))
	for _, event := range wire.Events {
		events = append(events, convertChildEvent(event))
	}
	child.Events = events
}

func seedChildTextFromOutput(child *acpChildRuntime, output string) {
	if child == nil {
		return
	}
	raw := F_Cathedral_Core_AcpTrackerState__seed_child_text(
		flickBridgeFiber(), marshalBridgeValue(childWireOf(child)), output,
	)
	var wire flickChildRuntimeWire
	if json.Unmarshal([]byte(raw), &wire) != nil {
		return
	}
	child.Text = wire.Text
}

func cleanACPSeedText(text string) string {
	return F_Cathedral_Core_AcpTrackerState__clean_seed_text(flickBridgeFiber(), text)
}

func extractACPToolLocation(upd map[string]any) string {
	return F_Cathedral_Core_AcpTrackerState__extract_tool_location_json(
		flickBridgeFiber(), marshalBridgeValue(upd),
	)
}

func extractACPToolArgs(upd map[string]any) string {
	return F_Cathedral_Core_AcpTrackerState__extract_tool_args_json(
		flickBridgeFiber(), marshalBridgeValue(upd),
	)
}

func extractACPToolOutput(upd map[string]any) string {
	return F_Cathedral_Core_AcpTrackerState__extract_tool_output_json(
		flickBridgeFiber(), marshalBridgeValue(upd),
	)
}

func acpBackgroundShell(upd map[string]any) bool {
	return F_Cathedral_Core_AcpTrackerState__is_background_shell_json(
		flickBridgeFiber(), marshalBridgeValue(upd),
	)
}

func acpCompactionID(upd map[string]any) string {
	return F_Cathedral_Core_AcpTrackerState__compaction_id_json(
		flickBridgeFiber(), marshalBridgeValue(upd),
	)
}

func truncateBytesUTF8(s string, maxBytes int) (string, bool) {
	raw := F_Cathedral_Core_AcpTrackerState__truncate_utf8_json(
		flickBridgeFiber(), s, int32(maxBytes),
	)
	var result flickTruncateResult
	if json.Unmarshal([]byte(raw), &result) != nil {
		return s, false
	}
	return result.Text, result.Truncated
}

func acpChildEventKind(status string) string {
	return callACPChildEventKindFlick(status)
}

func isTerminalChildStatus(status string) bool {
	return callACPIsTerminalChildStatusFlick(status)
}

func childEndStatus(status string) string {
	return callACPChildEndStatusFlick(status)
}

func formatACPDiffBlock(path, oldText, newText string) string {
	return callACPFormatDiffBlockFlick(path, oldText, newText)
}

func normalizeACPToolStatus(raw string) (string, bool) {
	return callACPNormalizeToolStatusFlick(raw)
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
