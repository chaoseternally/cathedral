package main

import (
	"context"
	"encoding/json"
	"flick.app/flickrt"
	"github.com/robfig/cron/v3"
	"os/exec"
	"strings"
)

func ffiInvalidateModelCache(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).invalidateModelCache()
	return flickrt.Unit
}

func valuesFromList(value flickrt.Value) []flickrt.Value {
	switch list := value.(type) {
	case []flickrt.Value:
		return list
	case nil:
		return nil
	}
	return nil
}

func stringsFromList(value flickrt.Value) []string {
	switch list := value.(type) {
	case []string:
		return list
	case []flickrt.Value:
		out := make([]string, 0, len(list))
		for _, item := range list {
			out = append(out, flickrt.AsString(item))
		}
		return out
	}
	return nil
}

func roleFromValue(value flickrt.Value) roleRecord {
	rec := flickrt.AsRecord(value)
	overrides := []roleOverride{}
	if raw, ok := rec.Lookup("policy_overrides"); ok {
		for _, item := range valuesFromList(raw) {
			override := flickrt.AsRecord(item)
			overrides = append(overrides, roleOverride{
				Effect: flickrt.FieldString(override.Get("effect")),
				Level:  flickrt.FieldString(override.Get("level")),
			})
		}
	}
	return roleRecord{
		ID:              flickrt.FieldString(rec.Get("id")),
		Name:            flickrt.FieldString(rec.Get("name")),
		Provider:        flickrt.FieldString(rec.Get("provider")),
		Model:           flickrt.FieldString(rec.Get("model")),
		Thinking:        flickrt.FieldString(rec.Get("thinking")),
		PolicyOverrides: overrides,
		Prompt:          flickrt.FieldString(rec.Get("prompt")),
	}
}

func roleValue(role roleRecord) flickrt.Value {
	overrides := make([]flickrt.Value, 0, len(role.PolicyOverrides))
	for _, override := range role.PolicyOverrides {
		overrides = append(overrides, flatRecord(
			[]string{"effect", "level"},
			[]flickrt.Value{override.Effect, override.Level},
		))
	}
	return flatRecord(
		[]string{"id", "name", "provider", "model", "thinking", "policy_overrides", "prompt"},
		[]flickrt.Value{role.ID, role.Name, role.Provider, role.Model, role.Thinking, overrides, role.Prompt},
	)
}

func cronFromValue(value flickrt.Value) cronRecord {
	rec := flickrt.AsRecord(value)
	return cronRecord{
		ID:             flickrt.FieldString(rec.Get("id")),
		Name:           flickrt.FieldString(rec.Get("name")),
		Schedule:       flickrt.FieldString(rec.Get("schedule")),
		Prompt:         flickrt.FieldString(rec.Get("prompt")),
		RoleID:         flickrt.FieldString(rec.Get("role_id")),
		Workspace:      flickrt.FieldString(rec.Get("workspace")),
		Provider:       flickrt.FieldString(rec.Get("provider")),
		Model:          flickrt.FieldString(rec.Get("model")),
		Thinking:       flickrt.FieldString(rec.Get("thinking")),
		PermissionMode: flickrt.FieldString(rec.Get("permission_mode")),
		Enabled:        flickrt.AsBool(rec.Get("enabled")),
		LastRunAt:      flickrt.FieldString(rec.Get("last_run_at")),
		CreatedAt:      flickrt.FieldString(rec.Get("created_at")),
	}
}

// ffiScheduleCron (re)schedules one stored cron row. Storage is Flick's
// (Storage.Crons); the scheduler itself stays Go.
func ffiScheduleCron(_ *flickrt.Fiber, daemonVal, recordVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).scheduleCron(cronFromValue(recordVal))
	return flickrt.Unit
}

// ffiUnscheduleCron removes one cron from the scheduler before its row is
// deleted by Flick (Storage.Crons); any run still active for the cron is
// cancelled so no goroutine outlives its row.
func ffiUnscheduleCron(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	id := flickrt.AsString(idVal)
	d.cronMu.Lock()
	if entryID, ok := d.cronEntries[id]; ok {
		d.cronSched.Remove(entryID)
		delete(d.cronEntries, id)
	}
	d.cronMu.Unlock()
	d.cancelCronRunsForCron(id)
	return flickrt.Unit
}

func ffiCronValid(_ *flickrt.Fiber, scheduleVal flickrt.Value) flickrt.Value {
	schedule := strings.TrimSpace(flickrt.AsString(scheduleVal))
	if _, err := cron.ParseStandard(schedule); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

// ffiCommandAvailable reports whether a CLI is on PATH.
func ffiCommandAvailable(_ *flickrt.Fiber, nameVal flickrt.Value) flickrt.Value {
	_, err := exec.LookPath(flickrt.AsString(nameVal))
	return err == nil
}

// ffiModelCatalogJSON returns the catalog pieces as JSON text: `errors` is a
// provider map, which Schema cannot represent, so the route assembles the body.
func ffiModelCatalogJSON(_ *flickrt.Fiber, daemonVal, refreshVal, includeLiveVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	refresh := flickrt.AsBool(refreshVal)
	includeLive := flickrt.AsBool(includeLiveVal)
	modelsJSON := "[]"
	errorsJSON := "{}"
	cached := false
	if d.fakeLLM && !includeLive {
		models, _ := json.Marshal(fakeModels())
		modelsJSON = string(models)
	} else {
		d.modelsMu.Lock()
		if !refresh && d.modelCatalogFreshLocked() {
			cachedModels := append([]modelInfo(nil), d.cachedModels...)
			errs := map[string]string{}
			for key, value := range d.cachedModErrs {
				errs[key] = value
			}
			d.modelsMu.Unlock()
			models, _ := json.Marshal(cachedModels)
			errsJSON, _ := json.Marshal(errs)
			return flatRecord(
				[]string{"models_json", "errors_json", "cached"},
				[]flickrt.Value{string(models), string(errsJSON), true},
			)
		}
		d.modelsMu.Unlock()
		d.modelsFetchMu.Lock()
		models, errs := d.refreshModelCatalog(context.Background())
		d.modelsFetchMu.Unlock()
		modelsJSONBytes, _ := json.Marshal(models)
		errsJSONBytes, _ := json.Marshal(errs)
		modelsJSON = string(modelsJSONBytes)
		errorsJSON = string(errsJSONBytes)
	}
	return flatRecord(
		[]string{"models_json", "errors_json", "cached"},
		[]flickrt.Value{modelsJSON, errorsJSON, cached},
	)
}
