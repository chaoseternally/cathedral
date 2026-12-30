package main

import (
	"context"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"strings"
	"time"
)

func subagentTaskFromValue(value flickrt.Value) subagentTaskRecord {
	rec := flickrt.AsRecord(value)
	var role roleRecord
	if raw, ok := rec.Lookup("role_snapshot"); ok {
		role = roleFromValue(raw)
	}
	return subagentTaskRecord{
		ID:           flickrt.FieldString(rec.Get("id")),
		SessionID:    flickrt.FieldString(rec.Get("session_id")),
		RoleSnapshot: role,
		Prompt:       flickrt.FieldString(rec.Get("prompt")),
		Status:       flickrt.FieldString(rec.Get("status")),
		ResultText:   flickrt.FieldString(rec.Get("result_text")),
		ErrorText:    flickrt.FieldString(rec.Get("error_text")),
		CreatedAt:    flickrt.FieldString(rec.Get("created_at")),
		StartedAt:    flickrt.FieldString(rec.Get("started_at")),
		FinishedAt:   flickrt.FieldString(rec.Get("finished_at")),
	}
}

func subagentTaskValue(task subagentTaskRecord) flickrt.Value {
	return flatRecord(
		[]string{"id", "session_id", "role_snapshot", "prompt", "status", "result_text", "error_text", "created_at", "started_at", "finished_at"},
		[]flickrt.Value{task.ID, task.SessionID, roleValue(task.RoleSnapshot), task.Prompt, task.Status, task.ResultText, task.ErrorText, task.CreatedAt, task.StartedAt, task.FinishedAt},
	)
}

func ffiListSubagentTasks(_ *flickrt.Fiber, daemonVal, sessionVal, limitVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	sessionID := strings.TrimSpace(flickrt.AsString(sessionVal))
	limit := int(flickrt.AsInt(limitVal))
	var (
		tasks []subagentTaskRecord
		err   error
	)
	if sessionID != "" {
		tasks, err = d.store.listSubagentTasks(sessionID)
	} else {
		tasks, err = d.store.listAllSubagentTasks(limit)
	}
	if err != nil {
		return nil, err
	}
	out := make([]flickrt.Value, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, subagentTaskValue(task))
	}
	return out, nil
}

func ffiGetSubagentTask(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	task, err := d.store.getSubagentTask(flickrt.AsString(idVal))
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, errors.New("task not found")
	}
	return subagentTaskValue(*task), nil
}

// launchSubagent persists one prepared task and either starts it or leaves it
// queued until an execution slot frees. The limit keeps a burst of subagents
// from opening unbounded provider streams.
func (d *cathedralDaemon) launchSubagent(task subagentTaskRecord) (subagentTaskRecord, error) {
	return d.launchSubagentWithScope(task, nil)
}

func (d *cathedralDaemon) launchSubagentWithScope(task subagentTaskRecord, scopeRT *pluginScopeRuntime) (subagentTaskRecord, error) {
	ctxRun, cancel := context.WithCancel(context.Background())
	overrides := map[string]string{}
	for _, override := range task.RoleSnapshot.PolicyOverrides {
		if override.Effect != "" {
			overrides[override.Effect] = override.Level
		}
	}
	var childScope *pluginScopeRuntime
	if scopeRT != nil {
		cp := *scopeRT
		cp.ApprovalMode = "deny_ask"
		cp.ManifestCaps = append([]string(nil), scopeRT.ManifestCaps...)
		childScope = &cp
	}
	ctxRun = context.WithValue(ctxRun, subagentContextKey{}, &subagentRuntime{taskID: task.ID, parentSession: task.SessionID, overrides: overrides, pluginScope: childScope})

	d.subagentMu.Lock()
	queued := d.subagentActive >= d.subagentLimit
	if queued {
		task.Status = "queued"
	} else {
		task.Status = "running"
		task.StartedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := d.store.createSubagentTask(task); err != nil {
		d.subagentMu.Unlock()
		cancel()
		return task, err
	}
	d.subagentCancels[task.ID] = cancel
	if queued {
		d.subagentQueue = append(d.subagentQueue, queuedSubagent{task: task, ctx: ctxRun, cancel: cancel})
	} else {
		d.subagentActive++
	}
	d.subagentMu.Unlock()

	d.hub.broadcast(map[string]any{"type": "subagent_started", "task": task})
	if !queued {
		go d.runSubagentTask(ctxRun, cancel, task)
	}
	return task, nil
}

// startQueuedSubagents admits queued runs in order until the limit is full.
// Admission and the status transition happen under one lock so a concurrent
// cancel cannot be overwritten.
func (d *cathedralDaemon) startQueuedSubagents() {
	for {
		d.subagentMu.Lock()
		if d.subagentActive >= d.subagentLimit || len(d.subagentQueue) == 0 {
			d.subagentMu.Unlock()
			return
		}
		next := d.subagentQueue[0]
		d.subagentQueue[0] = queuedSubagent{}
		d.subagentQueue = d.subagentQueue[1:]
		if len(d.subagentQueue) == 0 {
			d.subagentQueue = nil
		}
		current, err := d.store.getSubagentTask(next.task.ID)
		if err != nil {
			d.subagentQueue = append([]queuedSubagent{next}, d.subagentQueue...)
			d.subagentMu.Unlock()
			return
		}
		if current == nil || current.Status != "queued" {
			next.cancel()
			delete(d.subagentCancels, next.task.ID)
			d.subagentMu.Unlock()
			continue
		}
		current.Status = "running"
		current.StartedAt = time.Now().UTC().Format(time.RFC3339)
		if err := d.store.updateSubagentTask(*current); err != nil {
			d.subagentQueue = append([]queuedSubagent{next}, d.subagentQueue...)
			d.subagentMu.Unlock()
			return
		}
		d.subagentActive++
		next.task = *current
		d.subagentMu.Unlock()

		d.hub.broadcast(map[string]any{"type": "subagent_updated", "task": next.task})
		go d.runSubagentTask(next.ctx, next.cancel, next.task)
	}
}

// removeQueuedLocked drops a task from the admission line. The caller holds
// subagentMu.
func (d *cathedralDaemon) removeQueuedLocked(taskID string) {
	queue := d.subagentQueue
	out := queue[:0]
	for _, queued := range queue {
		if queued.task.ID != taskID {
			out = append(out, queued)
		}
	}
	for i := len(out); i < len(queue); i++ {
		queue[i] = queuedSubagent{}
	}
	if len(out) == 0 {
		d.subagentQueue = nil
	} else {
		d.subagentQueue = out
	}
}

// requestSubagentCancel stops a running run or cancels a queued one. It is the
// single cancellation path for the HTTP and tool callers.
func (d *cathedralDaemon) requestSubagentCancel(taskID string) (string, error) {
	d.subagentMu.Lock()
	task, err := d.store.getSubagentTask(taskID)
	if err != nil {
		d.subagentMu.Unlock()
		return "", err
	}
	if task == nil {
		d.subagentMu.Unlock()
		return "", fmt.Errorf("subagent task not found: %s", taskID)
	}
	switch task.Status {
	case "queued":
		cancel := d.subagentCancels[taskID]
		task.Status = "cancelled"
		task.ErrorText = "cancelled by user"
		task.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		task.NotificationPending = !task.Delivered
		if err := d.store.updateSubagentTask(*task); err != nil {
			d.subagentMu.Unlock()
			return "", err
		}
		d.removeQueuedLocked(taskID)
		delete(d.subagentCancels, taskID)
		d.subagentMu.Unlock()
		if cancel != nil {
			cancel()
		}
		d.hub.broadcast(map[string]any{"type": "subagent_updated", "task": *task})
		d.hub.broadcast(map[string]any{"type": "subagent_finished", "task": *task})
		d.maybeDeliverSubagentResults(task.SessionID)
		return "subagent " + taskID + " cancelled", nil
	case "running":
		cancel := d.subagentCancels[taskID]
		d.subagentMu.Unlock()
		if cancel != nil {
			cancel()
		}
		return "cancel requested for subagent " + taskID, nil
	default:
		status := task.Status
		d.subagentMu.Unlock()
		return "subagent " + taskID + " is already " + status, nil
	}
}

// ffiLaunchSubagent persists a Flick-prepared task and starts its run.
func ffiLaunchSubagent(_ *flickrt.Fiber, daemonVal, taskVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	task, err := d.launchSubagent(subagentTaskFromValue(taskVal))
	if err != nil {
		return nil, err
	}
	return subagentTaskValue(task), nil
}

func ffiCancelSubagent(_ *flickrt.Fiber, daemonVal, sessionVal, idVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	taskID := strings.TrimSpace(flickrt.AsString(idVal))
	if taskID == "" {
		return nil, errors.New("task_id is required")
	}
	sessionID := strings.TrimSpace(flickrt.AsString(sessionVal))
	task, err := d.store.getSubagentTask(taskID)
	if err != nil || task == nil || task.SessionID != sessionID {
		return nil, errors.New("subagent task not found: " + taskID)
	}
	message, err := d.requestSubagentCancel(taskID)
	if err != nil {
		return nil, err
	}
	return message, nil
}
