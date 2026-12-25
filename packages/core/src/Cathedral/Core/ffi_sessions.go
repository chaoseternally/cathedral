package main

import (
	"context"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"path/filepath"
	"sort"
	"time"
)

// acpChildValue encodes the persisted child snapshot as the schema's
// Option AcpChildData (None on every non-subagent call).
func acpChildValue(child *acpChildSnapshot) flickrt.Value {
	if child == nil {
		return flickrt.None
	}
	tools := make([]flickrt.Value, 0, len(child.Tools))
	for _, tool := range child.Tools {
		tools = append(tools, flatRecord(
			[]string{"call_id", "title", "status"},
			[]flickrt.Value{tool.CallID, tool.Title, tool.Status},
		))
	}
	events := make([]flickrt.Value, 0, len(child.Events))
	for _, event := range child.Events {
		events = append(events, flatRecord(
			[]string{"event_kind", "title", "status", "at"},
			[]flickrt.Value{event.Kind, event.Title, event.Status, event.At},
		))
	}
	return flickrt.Some(flatRecord(
		[]string{"id", "parent_session_id", "call_id", "title", "agent", "prompt", "status", "text", "thinking", "tools", "events", "used_tokens", "context_size", "started_at", "ended_at"},
		[]flickrt.Value{child.ID, child.ParentSessionID, child.CallID, child.Title, child.Agent, child.Prompt, child.Status, child.Text, child.Thinking, tools, events, int32(child.UsedTokens), int32(child.ContextSize), child.StartedAt, child.EndedAt},
	))
}

// acpChildFromValue decodes an Option AcpChildData back into a snapshot;
// a missing/None child (every non-subagent call) decodes to nil.
func acpChildFromValue(value flickrt.Value) *acpChildSnapshot {
	payload, ok := optionPayload(value)
	if !ok || payload == nil {
		return nil
	}
	rec := flickrt.AsRecord(payload)
	child := &acpChildSnapshot{
		ID:              flickrt.FieldString(rec.Get("id")),
		ParentSessionID: flickrt.FieldString(rec.Get("parent_session_id")),
		CallID:          flickrt.FieldString(rec.Get("call_id")),
		Title:           flickrt.FieldString(rec.Get("title")),
		Agent:           flickrt.FieldString(rec.Get("agent")),
		Prompt:          flickrt.FieldString(rec.Get("prompt")),
		Status:          flickrt.FieldString(rec.Get("status")),
		Text:            flickrt.FieldString(rec.Get("text")),
		Thinking:        flickrt.FieldString(rec.Get("thinking")),
		Tools:           []acpChildToolSnapshot{},
		Events:          []acpChildEvent{},
		UsedTokens:      int(flickrt.FieldInt(rec.Get("used_tokens"))),
		ContextSize:     int(flickrt.FieldInt(rec.Get("context_size"))),
		StartedAt:       flickrt.FieldString(rec.Get("started_at")),
		EndedAt:         flickrt.FieldString(rec.Get("ended_at")),
	}
	if raw, ok := rec.Lookup("tools"); ok {
		for _, item := range valuesFromList(raw) {
			tool := flickrt.AsRecord(item)
			child.Tools = append(child.Tools, acpChildToolSnapshot{
				CallID: flickrt.FieldString(tool.Get("call_id")),
				Title:  flickrt.FieldString(tool.Get("title")),
				Status: flickrt.FieldString(tool.Get("status")),
			})
		}
	}
	if raw, ok := rec.Lookup("events"); ok {
		for _, item := range valuesFromList(raw) {
			event := flickrt.AsRecord(item)
			child.Events = append(child.Events, acpChildEvent{
				Kind:   flickrt.FieldString(event.Get("event_kind")),
				Title:  flickrt.FieldString(event.Get("title")),
				Status: flickrt.FieldString(event.Get("status")),
				At:     flickrt.FieldString(event.Get("at")),
			})
		}
	}
	return child
}

func toolCallValue(call toolCallLog) flickrt.Value {
	return flatRecord(
		[]string{"call_id", "tool", "detail", "arguments", "status", "output", "duration_ms", "child"},
		[]flickrt.Value{call.CallID, call.Tool, call.Detail, call.Arguments, call.Status, call.Output, int32(call.DurationMs), acpChildValue(call.Child)},
	)
}

func toolCallFromValue(value flickrt.Value) toolCallLog {
	rec := flickrt.AsRecord(value)
	log := toolCallLog{
		CallID:     flickrt.FieldString(rec.Get("call_id")),
		Tool:       flickrt.FieldString(rec.Get("tool")),
		Detail:     flickrt.FieldString(rec.Get("detail")),
		Arguments:  flickrt.FieldString(rec.Get("arguments")),
		Status:     flickrt.FieldString(rec.Get("status")),
		Output:     flickrt.FieldString(rec.Get("output")),
		DurationMs: int64(flickrt.AsInt(rec.Get("duration_ms"))),
	}
	if raw, ok := rec.Lookup("child"); ok {
		log.Child = acpChildFromValue(raw)
	}
	return log
}

func attachmentValue(a attachmentRecord) flickrt.Value {
	return flatRecord(
		[]string{"id", "session_id", "name", "mime", "size", "width", "height", "has_thumbnail", "created_at", "attachment_kind", "line_count"},
		[]flickrt.Value{a.ID, a.SessionID, a.Name, a.Mime, int32(a.Size), int32(a.Width), int32(a.Height), a.HasThumbnail, a.CreatedAt, a.Kind, int32(a.LineCount)},
	)
}

func attachmentFromValue(value flickrt.Value) attachmentRecord {
	rec := flickrt.AsRecord(value)
	return attachmentRecord{
		ID:           flickrt.FieldString(rec.Get("id")),
		SessionID:    flickrt.FieldString(rec.Get("session_id")),
		Name:         flickrt.FieldString(rec.Get("name")),
		Mime:         flickrt.FieldString(rec.Get("mime")),
		Size:         int64(flickrt.FieldInt(rec.Get("size"))),
		Width:        int(flickrt.FieldInt(rec.Get("width"))),
		Height:       int(flickrt.FieldInt(rec.Get("height"))),
		HasThumbnail: flickrt.AsBool(rec.Get("has_thumbnail")),
		CreatedAt:    flickrt.FieldString(rec.Get("created_at")),
		Kind:         flickrt.FieldString(rec.Get("attachment_kind")),
		LineCount:    int(flickrt.FieldInt(rec.Get("line_count"))),
	}
}

func messagePartValue(p messagePartRecord) flickrt.Value {
	calls := make([]flickrt.Value, 0, len(p.ToolCalls))
	for _, call := range p.ToolCalls {
		calls = append(calls, toolCallValue(call))
	}
	return flatRecord(
		[]string{"part_type", "text", "tool_calls"},
		[]flickrt.Value{p.PartType, p.Text, calls},
	)
}

func messagePartFromValue(value flickrt.Value) messagePartRecord {
	rec := flickrt.AsRecord(value)
	calls := []toolCallLog{}
	if raw, ok := rec.Lookup("tool_calls"); ok {
		for _, item := range valuesFromList(raw) {
			calls = append(calls, toolCallFromValue(item))
		}
	}
	return messagePartRecord{
		PartType:  flickrt.FieldString(rec.Get("part_type")),
		Text:      flickrt.FieldString(rec.Get("text")),
		ToolCalls: calls,
	}
}

func messageContextValue(ctx *messageContext) flickrt.Value {
	if ctx.isEmpty() {
		return flickrt.None
	}
	skills := make([]flickrt.Value, 0, len(ctx.Skills))
	for _, skill := range ctx.Skills {
		skills = append(skills, flatRecord(
			[]string{"name", "source", "location", "bytes", "content"},
			[]flickrt.Value{skill.Name, skill.Source, skill.Location, int32(skill.Bytes), skill.Content},
		))
	}
	references := make([]flickrt.Value, 0, len(ctx.References))
	for _, ref := range ctx.References {
		references = append(references, flatRecord(
			[]string{"reference_kind", "target", "status", "bytes", "content"},
			[]flickrt.Value{ref.Kind, ref.Target, ref.Status, int32(ref.Bytes), ref.Content},
		))
	}
	return flickrt.Some(flatRecord(
		[]string{"skills", "references"},
		[]flickrt.Value{skills, references},
	))
}

func messageContextFromValue(value flickrt.Value) *messageContext {
	if flickrt.IsNone(value) {
		return nil
	}
	if !flickrt.IsSome(value) {
		return nil
	}
	rec := flickrt.AsRecord(flickrt.UnwrapSome(value))
	ctx := &messageContext{}
	if raw, ok := rec.Lookup("skills"); ok {
		for _, item := range valuesFromList(raw) {
			skill := flickrt.AsRecord(item)
			ctx.Skills = append(ctx.Skills, skillSnapshot{
				Name:     flickrt.FieldString(skill.Get("name")),
				Source:   flickrt.FieldString(skill.Get("source")),
				Location: flickrt.FieldString(skill.Get("location")),
				Bytes:    int64(flickrt.FieldInt(skill.Get("bytes"))),
				Content:  flickrt.FieldString(skill.Get("content")),
			})
		}
	}
	if raw, ok := rec.Lookup("references"); ok {
		for _, item := range valuesFromList(raw) {
			ref := flickrt.AsRecord(item)
			ctx.References = append(ctx.References, referenceSnapshot{
				Kind:    flickrt.FieldString(ref.Get("reference_kind")),
				Target:  flickrt.FieldString(ref.Get("target")),
				Status:  flickrt.FieldString(ref.Get("status")),
				Bytes:   int64(flickrt.FieldInt(ref.Get("bytes"))),
				Content: flickrt.FieldString(ref.Get("content")),
			})
		}
	}
	if ctx.isEmpty() {
		return nil
	}
	return ctx
}

func messageValue(m messageRecord) flickrt.Value {
	calls := make([]flickrt.Value, 0, len(m.ToolCalls))
	for _, call := range m.ToolCalls {
		calls = append(calls, toolCallValue(call))
	}
	attachments := make([]flickrt.Value, 0, len(m.Attachments))
	for _, item := range m.Attachments {
		attachments = append(attachments, attachmentValue(item))
	}
	parts := make([]flickrt.Value, 0, len(m.Parts))
	for _, part := range m.Parts {
		parts = append(parts, messagePartValue(part))
	}
	return flatRecord(
		[]string{"id", "session_id", "parent_id", "author", "model", "thinking", "content", "tool_calls", "attachments", "context", "parts", "created_at", "ttft_ms", "duration_ms", "output_tokens", "status"},
		[]flickrt.Value{m.ID, m.SessionID, m.ParentID, m.Author, m.Model, m.Thinking, m.Content, calls, attachments, messageContextValue(m.Context), parts, m.CreatedAt, int32(m.TtftMs), int32(m.DurationMs), int32(m.OutputTokens), normalizeMessageStatus(m.Status)},
	)
}

func messageFromValue(value flickrt.Value) messageRecord {
	rec := flickrt.AsRecord(value)
	calls := []toolCallLog{}
	if raw, ok := rec.Lookup("tool_calls"); ok {
		for _, item := range valuesFromList(raw) {
			calls = append(calls, toolCallFromValue(item))
		}
	}
	attachments := []attachmentRecord{}
	if raw, ok := rec.Lookup("attachments"); ok {
		for _, item := range valuesFromList(raw) {
			attachments = append(attachments, attachmentFromValue(item))
		}
	}
	parts := []messagePartRecord{}
	if raw, ok := rec.Lookup("parts"); ok {
		for _, item := range valuesFromList(raw) {
			parts = append(parts, messagePartFromValue(item))
		}
	}
	context := (*messageContext)(nil)
	if raw, ok := rec.Lookup("context"); ok {
		context = messageContextFromValue(raw)
	}
	status := ""
	if raw, ok := rec.Lookup("status"); ok {
		status = flickrt.FieldString(raw)
	}
	return messageRecord{
		ID:           flickrt.FieldString(rec.Get("id")),
		SessionID:    flickrt.FieldString(rec.Get("session_id")),
		ParentID:     flickrt.FieldString(rec.Get("parent_id")),
		Author:       flickrt.FieldString(rec.Get("author")),
		Model:        flickrt.FieldString(rec.Get("model")),
		Thinking:     flickrt.FieldString(rec.Get("thinking")),
		Content:      flickrt.FieldString(rec.Get("content")),
		ToolCalls:    calls,
		Attachments:  attachments,
		Context:      context,
		Parts:        parts,
		CreatedAt:    flickrt.FieldString(rec.Get("created_at")),
		TtftMs:       int(flickrt.FieldInt(rec.Get("ttft_ms"))),
		DurationMs:   int(flickrt.FieldInt(rec.Get("duration_ms"))),
		OutputTokens: int(flickrt.FieldInt(rec.Get("output_tokens"))),
		Status:       status,
	}
}

func approvalValue(ap *pendingApproval) flickrt.Value {
	return flatRecord(
		[]string{"id", "session_id", "tool", "effect", "detail", "created_at"},
		[]flickrt.Value{ap.ID, ap.SessionID, ap.Tool, ap.Effect, ap.Detail, ap.CreatedAt},
	)
}

func ffiCancelSubagents(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	d.cancelSubagentsForSession(flickrt.AsString(idVal))
	return flickrt.Unit, nil
}

// cancelTurnWaitTimeout bounds how long a cancelling caller waits for the
// interrupted turn to finalize (persist its assistant row and advance the
// active head). It must comfortably cover an ACP cancel drain (2s) plus
// finish_turn persistence; starting the next turn before that deadline
// would orphan the cancelled reply off the active branch.
const cancelTurnWaitTimeout = 20 * time.Second

// ffiCancelTurn cancels the active turn; wait asks for its persistence window
// and steer records that a new user message, not the stop button, caused it.
func ffiCancelTurn(_ *flickrt.Fiber, daemonVal, idVal, waitVal, steerVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	turn, cancelled := d.cancelActiveTurn(flickrt.AsString(idVal), flickrt.AsBool(steerVal))
	if cancelled && flickrt.AsBool(waitVal) && turn != nil {
		select {
		case <-turn.done:
		case <-time.After(cancelTurnWaitTimeout):
		}
	}
	return cancelled
}

func ffiWorkspaceName(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return filepath.Base(takeDaemon(daemonVal).workspaceDir)
}

func ffiListApprovals(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.approvalMu.Lock()
	waiting := make([]*pendingApproval, 0, len(d.approvals))
	for _, ap := range d.approvals {
		waiting = append(waiting, ap)
	}
	d.approvalMu.Unlock()
	sort.Slice(waiting, func(i, j int) bool {
		if waiting[i].CreatedAt != waiting[j].CreatedAt {
			return waiting[i].CreatedAt < waiting[j].CreatedAt
		}
		return waiting[i].ID < waiting[j].ID
	})
	list := make([]flickrt.Value, 0, len(waiting))
	for _, ap := range waiting {
		list = append(list, approvalValue(ap))
	}
	return list
}

// ffiResolveApproval fans the user's decision back into the waiting turn. The
// row is removed under the lock, so a double click or a second client gets
// "approval not found" instead of resolving the same request twice.
func ffiResolveApproval(_ *flickrt.Fiber, daemonVal, idVal, allowVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	id := flickrt.AsString(idVal)
	allow := flickrt.AsBool(allowVal)
	d.approvalMu.Lock()
	ap, ok := d.approvals[id]
	if ok {
		delete(d.approvals, id)
	}
	d.approvalMu.Unlock()
	if !ok {
		return nil, errors.New("approval not found")
	}
	ap.ch <- allow
	d.hub.broadcast(map[string]any{"type": "approval_resolved", "id": id, "allow": allow, "reason": "user"})
	return allow, nil
}

// ffiRequestApproval blocks this request (not the transport) until the user
// answers or five minutes pass.
func ffiRequestApproval(ctx context.Context, daemonVal, dataVal flickrt.Value) (flickrt.Value, error) {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	toolVal := rec.Get("tool")
	effectVal := rec.Get("effect")
	detailVal := rec.Get("detail")
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	sessionID := flickrt.AsString(sessionVal)
	ap := &pendingApproval{
		ID:        newID("apr"),
		SessionID: sessionID,
		Tool:      flickrt.AsString(toolVal),
		Effect:    flickrt.AsString(effectVal),
		Detail:    flickrt.AsString(detailVal),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ch:        make(chan bool, 1),
	}
	// Fiber cancellation and turn stop/steer both unblock the wait.
	approvalCtx, cancelApproval := d.fiberTurnContext(ctx, sessionID)
	defer cancelApproval()
	allow, err := d.awaitApproval(approvalCtx, ap)
	if err != nil {
		return nil, err
	}
	if allow {
		effect, _ := toolEffectAndDetail(ap.Tool, map[string]string{})
		if effect != "" {
			d.recordApprovalGrant(sessionID, ap.Tool, effect, ap.Detail)
		}
	}
	return allow, nil
}

// approvalGrant remembers a user approval for the Go execution primitive. It
// is keyed by the derived (not caller-supplied) effect and consumed once so a
// single approved prompt cannot authorize a different or repeated call.
type approvalGrant struct {
	count     int
	expiresAt time.Time
}

const approvalGrantTTL = 5 * time.Minute

func approvalGrantKey(sessionID, tool, effect, detail string) string {
	return sessionID + "\x00" + tool + "\x00" + effect + "\x00" + detail
}

func (d *cathedralDaemon) recordApprovalGrant(sessionID, tool, effect, detail string) {
	if d == nil || effect == "" {
		return
	}
	now := time.Now()
	d.approvalMu.Lock()
	defer d.approvalMu.Unlock()
	if d.approvalGrants == nil {
		d.approvalGrants = map[string]approvalGrant{}
	}
	for key, grant := range d.approvalGrants {
		if !grant.expiresAt.After(now) {
			delete(d.approvalGrants, key)
		}
	}
	key := approvalGrantKey(sessionID, tool, effect, detail)
	grant := d.approvalGrants[key]
	grant.count++
	grant.expiresAt = now.Add(approvalGrantTTL)
	d.approvalGrants[key] = grant
}

func (d *cathedralDaemon) consumeApprovalGrant(sessionID, tool, effect, detail string) bool {
	if d == nil {
		return false
	}
	key := approvalGrantKey(sessionID, tool, effect, detail)
	d.approvalMu.Lock()
	defer d.approvalMu.Unlock()
	grant, ok := d.approvalGrants[key]
	if !ok || !grant.expiresAt.After(time.Now()) || grant.count <= 0 {
		delete(d.approvalGrants, key)
		return false
	}
	if grant.count == 1 {
		delete(d.approvalGrants, key)
	} else {
		grant.count--
		d.approvalGrants[key] = grant
	}
	return true
}

func policyRuleForEffect(pol policyProfile, effect string) string {
	switch effect {
	case "fs_read":
		return pol.FsRead
	case "fs_write":
		return pol.FsWrite
	case "shell":
		return pol.Shell
	case "net":
		return pol.Net
	case "mcp":
		return pol.Mcp
	case "subagent":
		return pol.Subagent
	default:
		return "deny"
	}
}

func argsFromFlat(value flickrt.Value) map[string]string {
	flat := valuesFromList(value)
	args := map[string]string{}
	for i := 0; i+1 < len(flat); i += 2 {
		args[flickrt.AsString(flat[i])] = flickrt.AsString(flat[i+1])
	}
	return args
}

// ffiExecuteTool is the execution primitive. Flick already ran its policy and
// approval prompt, but Go re-derives the effect/detail from the tool name and
// arguments and re-checks the active policy profile so a forged request cannot
// bypass a deny or an unanswered ask. Approvals resolved through
// ffiRequestApproval are recorded as single-use grants for the derived call.
func ffiExecuteTool(ctx context.Context, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	callVal := rec.Get("call_id")
	nameVal := rec.Get("tool")
	argsVal := rec.Get("args")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	callID := flickrt.AsString(callVal)
	name := flickrt.AsString(nameVal)
	args := argsFromFlat(argsVal)
	effect, detail := toolEffectAndDetail(name, args)
	started := time.Now()
	reject := func(err error) flickrt.Value {
		if d.store != nil {
			d.store.logTool(sessionID, name, effect, detail, err.Error(), "denied")
		}
		if d.hub != nil {
			d.hub.broadcast(map[string]any{
				"type": "tool_finished", "session_id": sessionID, "call_id": callID, "tool": name, "detail": detail, "status": "error", "output": err.Error(),
			})
		}
		return flatRecord(
			[]string{"ok", "output", "message", "duration_ms"},
			[]flickrt.Value{false, err.Error(), err.Error(), int32(time.Since(started).Milliseconds())},
		)
	}
	if effect == "" {
		return reject(fmt.Errorf("unknown tool: %s", name))
	}
	if d.store != nil {
		rule := policyRuleForEffect(d.activePolicyProfile(), effect)
		granted := d.consumeApprovalGrant(sessionID, name, effect, detail)
		switch {
		case rule == "allow":
		case rule == "ask" && !granted:
			return reject(fmt.Errorf("approval required (%s): %s", effect, detail))
		case rule != "allow" && rule != "ask":
			return reject(fmt.Errorf("denied by policy (%s): %s", effect, detail))
		}
	}
	// Mark the tool in flight on its turn so a native steer can defer its
	// cancellation until the tool finishes (see steerRequest modes).
	d.turnsMu.Lock()
	if turn := d.activeTurns[sessionID]; turn != nil {
		turn.toolsRunning.Add(1)
		defer turn.toolsRunning.Add(-1)
	}
	d.turnsMu.Unlock()
	toolCtx, cancelTool := d.fiberTurnContext(ctx, sessionID)
	defer cancelTool()
	out, err := d.executeToolRaw(toolCtx, sessionID, callID, name, args, effect, detail)
	durationMs := time.Since(started).Milliseconds()
	message := ""
	if err != nil {
		message = err.Error()
	}
	return flatRecord(
		[]string{"ok", "output", "message", "duration_ms"},
		[]flickrt.Value{err == nil, out, message, int32(durationMs)},
	)
}
