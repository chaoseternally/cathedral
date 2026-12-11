package main

import (
	"context"
	"database/sql"
	"errors"
	"flick.app/flickrt"
	"path/filepath"
	"sort"
	"time"
)

func sessionValue(s sessionRecord) flickrt.Value {
	thinking := make([]flickrt.Value, 0, len(s.ThinkingByModel))
	for _, choice := range s.ThinkingByModel {
		thinking = append(thinking, flatRecord(
			[]string{"model", "mode"},
			[]flickrt.Value{choice.Model, choice.Mode},
		))
	}
	return flatRecord(
		[]string{"id", "workspace", "title", "provider", "model", "thinking_by_model", "active_head_id", "created_at"},
		[]flickrt.Value{s.ID, s.Workspace, s.Title, s.Provider, s.Model, thinking, s.ActiveHeadID, s.CreatedAt},
	)
}

func sessionFromValue(value flickrt.Value) sessionRecord {
	rec := flickrt.AsRecord(value)
	thinking := []thinkingChoice{}
	if raw, ok := rec.Lookup("thinking_by_model"); ok {
		for _, item := range valuesFromList(raw) {
			choice := flickrt.AsRecord(item)
			thinking = append(thinking, thinkingChoice{
				Model: flickrt.FieldString(choice.Get("model")),
				Mode:  flickrt.FieldString(choice.Get("mode")),
			})
		}
	}
	return sessionRecord{
		ID:              flickrt.FieldString(rec.Get("id")),
		Workspace:       flickrt.FieldString(rec.Get("workspace")),
		Title:           flickrt.FieldString(rec.Get("title")),
		Provider:        flickrt.FieldString(rec.Get("provider")),
		Model:           flickrt.FieldString(rec.Get("model")),
		ThinkingByModel: thinking,
		ActiveHeadID:    flickrt.FieldString(rec.Get("active_head_id")),
		CreatedAt:       flickrt.FieldString(rec.Get("created_at")),
	}
}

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

func compactionValue(c compactionRecord) flickrt.Value {
	return flatRecord(
		[]string{"id", "session_id", "covered_through_id", "summary", "created_at"},
		[]flickrt.Value{c.ID, c.SessionID, c.CoveredThroughID, c.Summary, c.CreatedAt},
	)
}

func compactionFromValue(value flickrt.Value) compactionRecord {
	rec := flickrt.AsRecord(value)
	return compactionRecord{
		ID:               flickrt.FieldString(rec.Get("id")),
		SessionID:        flickrt.FieldString(rec.Get("session_id")),
		CoveredThroughID: flickrt.FieldString(rec.Get("covered_through_id")),
		Summary:          flickrt.FieldString(rec.Get("summary")),
		CreatedAt:        flickrt.FieldString(rec.Get("created_at")),
	}
}

func approvalValue(ap *pendingApproval) flickrt.Value {
	return flatRecord(
		[]string{"id", "session_id", "tool", "effect", "detail", "created_at"},
		[]flickrt.Value{ap.ID, ap.SessionID, ap.Tool, ap.Effect, ap.Detail, ap.CreatedAt},
	)
}

// ffiListSessions returns every session row, newest first.
func ffiListSessions(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessions, err := d.store.listSessions()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, sessionValue(sess))
	}
	return flickrt.Ok(out)
}

// ffiGetSession returns one row; a missing row is the domain error string.
func ffiGetSession(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sess, err := d.store.getSession(flickrt.AsString(idVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if sess == nil {
		return flickrt.Err("session not found")
	}
	return flickrt.Ok(sessionValue(*sess))
}

func ffiCreateSession(_ *flickrt.Fiber, daemonVal, sessionVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.createSession(sessionFromValue(sessionVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiRenameSession(_ *flickrt.Fiber, daemonVal, idVal, titleVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.renameSession(flickrt.AsString(idVal), flickrt.AsString(titleVal)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return flickrt.Err("session not found")
		}
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiUpdateSessionModel(_ *flickrt.Fiber, daemonVal, idVal, providerVal, modelVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(idVal)
	if err := d.store.updateSessionModel(sessionID, flickrt.AsString(providerVal), flickrt.AsString(modelVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	// ACP windows arrive from the agent, so start the process now and learn the
	// selected model's window before the first message is sent.
	d.warmACPSession(sessionID)
	return flickrt.Ok(flickrt.Unit)
}

func ffiSetSessionThinking(_ *flickrt.Fiber, daemonVal, idVal, modelVal, modeVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.setSessionThinking(flickrt.AsString(idVal), flickrt.AsString(modelVal), flickrt.AsString(modeVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteSession(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.deleteSession(flickrt.AsString(idVal)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return flickrt.Err("session not found")
		}
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiSessionMessages(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	messages, err := d.store.listMessages(flickrt.AsString(idVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(messages))
	for _, message := range messages {
		out = append(out, messageValue(message))
	}
	return flickrt.Ok(out)
}

func ffiSessionCompactions(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	compactions, err := d.store.listCompactions(flickrt.AsString(idVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(compactions))
	for _, compaction := range compactions {
		out = append(out, compactionValue(compaction))
	}
	return flickrt.Ok(out)
}

func ffiSetSessionHead(_ *flickrt.Fiber, daemonVal, idVal, headVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.setSessionHead(flickrt.AsString(idVal), flickrt.AsString(headVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

// ffiAdvanceSessionHead moves the head only when it still sits on the expected
// message: a turn whose user steered away must not pull the branch back to the
// reply it was cancelled in.
func ffiAdvanceSessionHead(_ *flickrt.Fiber, daemonVal, idVal, expectedVal, headVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	moved, err := d.store.advanceSessionHead(
		flickrt.AsString(idVal),
		flickrt.AsString(expectedVal),
		flickrt.AsString(headVal),
	)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(moved)
}

func ffiClearSessionUsage(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.clearSessionUsage(flickrt.AsString(idVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiCloseACPSession(_ *flickrt.Fiber, daemonVal, idVal, clearVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.closeACPSession(flickrt.AsString(idVal), flickrt.AsBool(clearVal))
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteSubagentTasks(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.deleteSubagentTasks(flickrt.AsString(idVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiCancelSubagents(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.cancelSubagentsForSession(flickrt.AsString(idVal))
	return flickrt.Ok(flickrt.Unit)
}

// ffiCancelTurn cancels the active turn; wait asks for its persistence window
// and steer records that a new user message, not the stop button, caused it.
func ffiCancelTurn(_ *flickrt.Fiber, daemonVal, idVal, waitVal, steerVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	turn, cancelled := d.cancelActiveTurn(flickrt.AsString(idVal), flickrt.AsBool(steerVal))
	if cancelled && flickrt.AsBool(waitVal) && turn != nil {
		select {
		case <-turn.done:
		case <-time.After(5 * time.Second):
		}
	}
	return cancelled
}

// ffiInsertFork persists a fully prepared fork in one transaction.
func forkAttachmentFromValue(value flickrt.Value) attachmentRow {
	rec := flickrt.AsRecord(value)
	return attachmentRow{
		Attachment: attachmentRecord{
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
		},
		StoragePath:   flickrt.FieldString(rec.Get("storage_path")),
		ThumbnailPath: flickrt.FieldString(rec.Get("thumbnail_path")),
	}
}

func ffiInsertFork(_ *flickrt.Fiber, daemonVal, sessionVal, messagesVal, compactionVal, attachmentsVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sess := sessionFromValue(sessionVal)
	messages := []messageRecord{}
	for _, item := range valuesFromList(messagesVal) {
		messages = append(messages, messageFromValue(item))
	}
	attachments := []attachmentRow{}
	for _, item := range valuesFromList(attachmentsVal) {
		attachments = append(attachments, forkAttachmentFromValue(item))
	}
	var compaction *compactionRecord
	if payload, some := optionPayload(compactionVal); some {
		record := compactionFromValue(payload)
		compaction = &record
	}
	if err := d.store.insertForkedSession(sess, messages, compaction, attachments); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiWorkspaceName(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	return filepath.Base(takeDaemon(daemonVal).workspaceDir)
}

// ffiCatalogModelInfo resolves one catalog row for Router.validation in Flick.
func ffiCatalogModelInfo(_ *flickrt.Fiber, daemonVal, providerVal, modelVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	info, found := d.findCatalogModel(context.Background(), flickrt.AsString(providerVal), flickrt.AsString(modelVal))
	modes := make([]flickrt.Value, 0, len(info.ThinkingModes))
	for _, mode := range info.ThinkingModes {
		modes = append(modes, mode)
	}
	supports := flickrt.None
	if info.SupportsImages != nil {
		supports = flickrt.Some(*info.SupportsImages)
	}
	return flatRecord(
		[]string{"found", "context_limit", "thinking_modes", "default_thinking", "supports_images"},
		[]flickrt.Value{found, int32(info.ContextLimit), modes, info.DefaultThinking, supports},
	)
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
func ffiResolveApproval(_ *flickrt.Fiber, daemonVal, idVal, allowVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	id := flickrt.AsString(idVal)
	allow := flickrt.AsBool(allowVal)
	d.approvalMu.Lock()
	ap, ok := d.approvals[id]
	if ok {
		delete(d.approvals, id)
	}
	d.approvalMu.Unlock()
	if !ok {
		return flickrt.Err("approval not found")
	}
	ap.ch <- allow
	d.hub.broadcast(map[string]any{"type": "approval_resolved", "id": id, "allow": allow, "reason": "user"})
	return flickrt.Ok(allow)
}

// ffiRequestApproval blocks this request (not the transport) until the user
// answers or five minutes pass.
func ffiRequestApproval(_ *flickrt.Fiber, daemonVal, sessionVal, toolVal, effectVal, detailVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	ap := &pendingApproval{
		ID:        newID("apr"),
		SessionID: flickrt.AsString(sessionVal),
		Tool:      flickrt.AsString(toolVal),
		Effect:    flickrt.AsString(effectVal),
		Detail:    flickrt.AsString(detailVal),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ch:        make(chan bool, 1),
	}
	allow, err := d.awaitApproval(context.Background(), ap)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(allow)
}

func ffiLogTool(_ *flickrt.Fiber, daemonVal, sessionVal, toolVal, effectVal, detailVal, outputVal, statusVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	d.store.logTool(
		flickrt.AsString(sessionVal),
		flickrt.AsString(toolVal),
		flickrt.AsString(effectVal),
		flickrt.AsString(detailVal),
		flickrt.AsString(outputVal),
		flickrt.AsString(statusVal),
	)
	return flickrt.Ok(flickrt.Unit)
}

func argsFromFlat(value flickrt.Value) map[string]string {
	flat := valuesFromList(value)
	args := map[string]string{}
	for i := 0; i+1 < len(flat); i += 2 {
		args[flickrt.AsString(flat[i])] = flickrt.AsString(flat[i+1])
	}
	return args
}

// ffiExecuteTool is the execution primitive: policy was already decided in
// Flick, so this only runs the tool, logs it and emits WS events.
func ffiExecuteTool(_ *flickrt.Fiber, daemonVal, sessionVal, callVal, nameVal, argsVal, effectVal, detailVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	callID := flickrt.AsString(callVal)
	name := flickrt.AsString(nameVal)
	effect := flickrt.AsString(effectVal)
	detail := flickrt.AsString(detailVal)
	started := time.Now()
	out, err := d.executeToolRaw(context.Background(), sessionID, callID, name, argsFromFlat(argsVal), effect, detail)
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
