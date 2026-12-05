package main

import (
	"context"
	"flick.app/flickrt"
	"strings"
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
		FinishedAt:   flickrt.FieldString(rec.Get("finished_at")),
	}
}

func subagentTaskValue(task subagentTaskRecord) flickrt.Value {
	return flatRecord(
		[]string{"id", "session_id", "role_snapshot", "prompt", "status", "result_text", "error_text", "created_at", "finished_at"},
		[]flickrt.Value{task.ID, task.SessionID, roleValue(task.RoleSnapshot), task.Prompt, task.Status, task.ResultText, task.ErrorText, task.CreatedAt, task.FinishedAt},
	)
}

func ffiListSubagentTasks(_ *flickrt.Fiber, daemonVal, sessionVal, limitVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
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
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, subagentTaskValue(task))
	}
	return flickrt.Ok(out)
}

func ffiGetSubagentTask(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	task, err := d.store.getSubagentTask(flickrt.AsString(idVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if task == nil {
		return flickrt.Err("task not found")
	}
	return flickrt.Ok(subagentTaskValue(*task))
}

// launchSubagent persists one prepared task and starts its background run.
func (d *cathedralDaemon) launchSubagent(task subagentTaskRecord) error {
	if err := d.store.createSubagentTask(task); err != nil {
		return err
	}
	ctxRun, cancel := context.WithCancel(context.Background())
	overrides := map[string]string{}
	for _, override := range task.RoleSnapshot.PolicyOverrides {
		if override.Effect != "" {
			overrides[override.Effect] = override.Level
		}
	}
	ctxRun = context.WithValue(ctxRun, subagentContextKey{}, &subagentRuntime{taskID: task.ID, overrides: overrides})
	d.subagentMu.Lock()
	d.subagentCancels[task.ID] = cancel
	d.subagentMu.Unlock()
	d.hub.broadcast(map[string]any{"type": "subagent_started", "task": task})
	go d.runSubagentTask(ctxRun, cancel, task)
	return nil
}

// ffiLaunchSubagent persists a Flick-prepared task and starts its run.
func ffiLaunchSubagent(_ *flickrt.Fiber, daemonVal, taskVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	task := subagentTaskFromValue(taskVal)
	if err := d.launchSubagent(task); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(subagentTaskValue(task))
}

func ffiCancelSubagent(_ *flickrt.Fiber, daemonVal, sessionVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	taskID := strings.TrimSpace(flickrt.AsString(idVal))
	if taskID == "" {
		return flickrt.Err("task_id is required")
	}
	sessionID := strings.TrimSpace(flickrt.AsString(sessionVal))
	task, err := d.store.getSubagentTask(taskID)
	if err != nil || task == nil || task.SessionID != sessionID {
		return flickrt.Err("subagent task not found: " + taskID)
	}
	if task.Status != "running" {
		return flickrt.Ok("subagent " + task.ID + " is already " + task.Status)
	}
	d.subagentMu.Lock()
	cancel := d.subagentCancels[taskID]
	d.subagentMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return flickrt.Ok("cancel requested for subagent " + taskID)
}
