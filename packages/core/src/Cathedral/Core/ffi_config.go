package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"flick.app/flickrt"
	"sort"
	"strings"
)

// ffiNewID is the UUID primitive; id shapes stay in Flick.
func ffiNewID(_ *flickrt.Fiber, prefixVal flickrt.Value) flickrt.Value {
	return newID(flickrt.AsString(prefixVal))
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

func pairsFromFlat(flat []string) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(flat); i += 2 {
		out[flat[i]] = flat[i+1]
	}
	return out
}

func flatFromPairs(pairs map[string]string) []flickrt.Value {
	keys := make([]string, 0, len(pairs))
	for key := range pairs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]flickrt.Value, 0, len(keys)*2)
	for _, key := range keys {
		out = append(out, key, pairs[key])
	}
	return out
}

func ffiListRoles(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	roles, err := takeDaemon(daemonVal).store.listRoles()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	out := make([]flickrt.Value, 0, len(roles))
	for _, role := range roles {
		out = append(out, roleValue(role))
	}
	return flickrt.Ok(out)
}

func ffiUpsertRole(_ *flickrt.Fiber, daemonVal, roleVal flickrt.Value) flickrt.Value {
	if err := takeDaemon(daemonVal).store.upsertRole(roleFromValue(roleVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteRole(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) flickrt.Value {
	if err := takeDaemon(daemonVal).store.deleteRole(flickrt.AsString(idVal)); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiListSettings(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	settings, err := takeDaemon(daemonVal).store.getSettings()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(flatFromPairs(settings))
}

func ffiInvalidateModelCache(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).invalidateModelCache()
	return flickrt.Unit
}

// exportPayload is the stable cath1_ bundle shape shared with older clients.
type exportPayload struct {
	Version      int                 `json:"version"`
	DefaultModel string              `json:"default_model"`
	Theme        string              `json:"theme"`
	Roles        []roleRecord        `json:"roles"`
	Hooks        []hookRecord        `json:"hooks,omitempty"`
	Settings     map[string]string   `json:"settings,omitempty"`
	Secrets      map[string]string   `json:"secrets,omitempty"`
	PluginStates []pluginStateRecord `json:"plugin_states"`
	PluginKV     []pluginKVRecord    `json:"plugin_kv"`
}

func exportPayloadFromValue(value flickrt.Value) exportPayload {
	rec := flickrt.AsRecord(value)
	roles := []roleRecord{}
	for _, item := range valuesFromList(rec.Get("roles")) {
		roles = append(roles, roleFromValue(item))
	}
	hooks := []hookRecord{}
	if raw, ok := rec.Lookup("hooks"); ok {
		for _, item := range valuesFromList(raw) {
			hooks = append(hooks, hookFromValue(item))
		}
	}
	states := []pluginStateRecord{}
	if raw, ok := rec.Lookup("plugin_states"); ok {
		for _, item := range valuesFromList(raw) {
			row := flickrt.AsRecord(item)
			states = append(states, pluginStateRecord{
				PluginID: flickrt.FieldString(row.Get("plugin_id")),
				Enabled:  flickrt.AsBool(row.Get("enabled")),
			})
		}
	}
	kv := []pluginKVRecord{}
	if raw, ok := rec.Lookup("plugin_kv"); ok {
		for _, item := range valuesFromList(raw) {
			row := flickrt.AsRecord(item)
			kv = append(kv, pluginKVRecord{
				PluginID:  flickrt.FieldString(row.Get("plugin_id")),
				Key:       flickrt.FieldString(row.Get("key")),
				Value:     flickrt.FieldString(row.Get("value")),
				UpdatedAt: flickrt.FieldString(row.Get("updated_at")),
			})
		}
	}
	return exportPayload{
		Version:      int(flickrt.FieldInt(rec.Get("version"))),
		DefaultModel: flickrt.FieldString(rec.Get("default_model")),
		Theme:        flickrt.FieldString(rec.Get("theme")),
		Roles:        roles,
		Hooks:        hooks,
		Settings:     pairsFromFlat(stringsFromList(rec.Get("settings"))),
		Secrets:      pairsFromFlat(stringsFromList(rec.Get("secrets"))),
		PluginStates: states,
		PluginKV:     kv,
	}
}

func ffiEncodeExportBundle(_ *flickrt.Fiber, payloadVal flickrt.Value) flickrt.Value {
	payload := exportPayloadFromValue(payloadVal)
	raw, err := json.Marshal(payload)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(raw); err != nil {
		return flickrt.Err(err.Error())
	}
	if err := writer.Close(); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok("cath1_" + base64.RawURLEncoding.EncodeToString(compressed.Bytes()))
}

func ffiDecodeImportBundle(_ *flickrt.Fiber, bundleVal flickrt.Value) flickrt.Value {
	raw := strings.TrimSpace(flickrt.AsString(bundleVal))
	if !strings.HasPrefix(raw, "cath1_") {
		return flickrt.Err("bundle must start with cath1_")
	}
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(raw, "cath1_"))
	if err != nil {
		return flickrt.Err("invalid base64url")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return flickrt.Err("invalid gzip stream")
	}
	defer reader.Close()
	var payload exportPayload
	if err := json.NewDecoder(reader).Decode(&payload); err != nil {
		return flickrt.Err("invalid bundle json")
	}
	roles := make([]flickrt.Value, 0, len(payload.Roles))
	for _, role := range payload.Roles {
		roles = append(roles, roleValue(role))
	}
	hooks := make([]flickrt.Value, 0, len(payload.Hooks))
	for _, hook := range payload.Hooks {
		hook.Source = "global"
		hooks = append(hooks, hookValue(hook))
	}
	states := make([]flickrt.Value, 0, len(payload.PluginStates))
	for _, state := range payload.PluginStates {
		states = append(states, flatRecord(
			[]string{"plugin_id", "enabled"},
			[]flickrt.Value{state.PluginID, state.Enabled},
		))
	}
	kv := make([]flickrt.Value, 0, len(payload.PluginKV))
	for _, row := range payload.PluginKV {
		kv = append(kv, flatRecord(
			[]string{"plugin_id", "key", "value", "updated_at"},
			[]flickrt.Value{row.PluginID, row.Key, row.Value, row.UpdatedAt},
		))
	}
	out := flatRecord(
		[]string{"version", "default_model", "theme", "roles", "hooks", "settings", "secrets", "plugin_states", "plugin_kv"},
		[]flickrt.Value{
			int32(payload.Version),
			payload.DefaultModel,
			payload.Theme,
			roles,
			hooks,
			flatFromPairs(payload.Settings),
			flatFromPairs(payload.Secrets),
			states,
			kv,
		},
	)
	return flickrt.Ok(out)
}
