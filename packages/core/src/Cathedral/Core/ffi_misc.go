package main

import (
	"encoding/json"
	"flick.app/flickrt"
	"github.com/robfig/cron/v3"
	"strings"
)

func mcpValue(record mcpRecord) flickrt.Value {
	args := make([]flickrt.Value, 0, len(record.Args))
	for _, arg := range record.Args {
		args = append(args, arg)
	}
	return flatRecord(
		[]string{"id", "name", "command", "args", "url"},
		[]flickrt.Value{record.ID, record.Name, record.Command, args, record.URL},
	)
}

func mcpFromValue(value flickrt.Value) mcpRecord {
	rec := flickrt.AsRecord(value)
	args := []string{}
	if raw, ok := rec.Lookup("args"); ok {
		for _, item := range valuesFromList(raw) {
			args = append(args, flickrt.AsString(item))
		}
	}
	return mcpRecord{
		ID:      flickrt.FieldString(rec.Get("id")),
		Name:    flickrt.FieldString(rec.Get("name")),
		Command: flickrt.FieldString(rec.Get("command")),
		Args:    args,
		URL:     flickrt.FieldString(rec.Get("url")),
	}
}

func cronValue(record cronRecord) flickrt.Value {
	return flatRecord(
		[]string{"id", "name", "schedule", "prompt", "role_id", "enabled", "last_run_at", "created_at"},
		[]flickrt.Value{record.ID, record.Name, record.Schedule, record.Prompt, record.RoleID, record.Enabled, record.LastRunAt, record.CreatedAt},
	)
}

func cronFromValue(value flickrt.Value) cronRecord {
	rec := flickrt.AsRecord(value)
	return cronRecord{
		ID:        flickrt.FieldString(rec.Get("id")),
		Name:      flickrt.FieldString(rec.Get("name")),
		Schedule:  flickrt.FieldString(rec.Get("schedule")),
		Prompt:    flickrt.FieldString(rec.Get("prompt")),
		RoleID:    flickrt.FieldString(rec.Get("role_id")),
		Enabled:   flickrt.AsBool(rec.Get("enabled")),
		LastRunAt: flickrt.FieldString(rec.Get("last_run_at")),
		CreatedAt: flickrt.FieldString(rec.Get("created_at")),
	}
}

func ffiListMCP(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	list, err := d.store.listMCP()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(list))
	for _, record := range list {
		out = append(out, mcpValue(record))
	}
	return flickrt.Ok(out)
}

func ffiUpsertMCP(_ *flickrt.Fiber, daemonVal, recordVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.upsertMCP(mcpFromValue(recordVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteMCP(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if err := d.store.deleteMCP(flickrt.AsString(idVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiJSONStringList(_ *flickrt.Fiber, rawVal flickrt.Value) flickrt.Value {
	out := []string{}
	if err := json.Unmarshal([]byte(flickrt.AsString(rawVal)), &out); err != nil {
		return flickrt.Err(err.Error())
	}
	values := make([]flickrt.Value, 0, len(out))
	for _, item := range out {
		values = append(values, item)
	}
	return flickrt.Ok(values)
}

func ffiListCrons(_ *flickrt.Fiber, daemonVal, refreshVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	_ = refreshVal
	list, err := d.store.listCrons()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(list))
	for _, record := range list {
		out = append(out, cronValue(record))
	}
	return flickrt.Ok(out)
}

// ffiUpsertCron persists the row and (re)schedules it when enabled.
func ffiUpsertCron(_ *flickrt.Fiber, daemonVal, recordVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	record := cronFromValue(recordVal)
	if err := d.store.upsertCron(record); err != nil {
		return flickrt.Err(err.Error())
	}
	d.scheduleCron(record)
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteCron(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	id := flickrt.AsString(idVal)
	d.cronMu.Lock()
	if entryID, ok := d.cronEntries[id]; ok {
		d.cronSched.Remove(entryID)
		delete(d.cronEntries, id)
	}
	d.cronMu.Unlock()
	if err := d.store.deleteCron(id); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiCronValid(_ *flickrt.Fiber, scheduleVal flickrt.Value) flickrt.Value {
	schedule := strings.TrimSpace(flickrt.AsString(scheduleVal))
	if _, err := cron.ParseStandard(schedule); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}
