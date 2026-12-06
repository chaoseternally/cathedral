package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flick.app/flickrt"
	"github.com/robfig/cron/v3"
	"io"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

// ffiNewID is the UUID primitive; id shapes stay in Flick.
func ffiNewID(_ *flickrt.Fiber, prefixVal flickrt.Value) flickrt.Value {
	return newID(flickrt.AsString(prefixVal))
}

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
		[]string{"id", "name", "provider", "model", "thinking", "policy_overrides"},
		[]flickrt.Value{role.ID, role.Name, role.Provider, role.Model, role.Thinking, overrides},
	)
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

// ffiCommandAvailable reports whether a CLI is on PATH.
func ffiCommandAvailable(_ *flickrt.Fiber, nameVal flickrt.Value) flickrt.Value {
	_, err := exec.LookPath(flickrt.AsString(nameVal))
	return err == nil
}

// ffiCodexOAuthStart creates and stores the PKCE verifier, returning the URL.
func ffiCodexOAuthStart(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	_ = d.store.setSetting("codex_pkce_verifier", verifier)
	return "https://auth.openai.com/oauth/authorize?" + url.Values{
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"scope":                 {"openid profile email offline_access"},
	}.Encode()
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

// ffiTerminalRequestAllowed is the terminal origin guard: loopback host only,
// and a browser Origin must match the request host.
func ffiTerminalRequestAllowed(_ *flickrt.Fiber, hostVal, originVal, tlsVal flickrt.Value) flickrt.Value {
	host := flickrt.AsString(hostVal)
	origin := flickrt.AsString(originVal)
	hostOnly, _, err := net.SplitHostPort(host)
	if err != nil {
		hostOnly = strings.Trim(host, "[]")
	}
	ip := net.ParseIP(hostOnly)
	if !strings.EqualFold(hostOnly, "localhost") && !ip.IsLoopback() {
		return false
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	scheme := "http"
	if flickrt.AsBool(tlsVal) {
		scheme = "https"
	}
	return err == nil && u.Scheme == scheme && strings.EqualFold(u.Host, host)
}

// ffiMCPToolsProbe runs the initialize + tools/list exchange for one server.
func ffiMCPToolsProbe(_ *flickrt.Fiber, commandVal, argsVal flickrt.Value) flickrt.Value {
	args := []string{}
	for _, item := range valuesFromList(argsVal) {
		args = append(args, flickrt.AsString(item))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, flickrt.AsString(commandVal), args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		return flickrt.Err(err.Error())
	}
	_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"cathedral","version":"0.2.0"}}}`+"\n")
	_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`+"\n")
	_ = stdin.Close()
	raw, _ := io.ReadAll(io.LimitReader(stdout, 128*1024))
	_ = cmd.Wait()
	return flickrt.Ok(string(raw))
}
