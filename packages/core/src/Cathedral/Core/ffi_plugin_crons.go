package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flick.app/flickrt"
)

// ============================================================================
// Plugin `crons` host service (stdio JSON-RPC callbacks `crons/*`)
// ============================================================================
//
// Scheduling, validation, ownership checks, views, and CRUD live in
// `PluginCronsLogic.fl`. This Go file keeps the FFI entry (`ffiCronValid`),
// the OS workspace canonicalization check (`pluginCronWorkspace`), model
// catalog validation, and the live robfig/cron scheduler + runner seams.

// ffiCronValid reports whether schedule parses with the standard cron grammar.
// It lives here (not in ffi_misc.go) so the Flick build bundles this file:
// `flick build` copies only Go files named by a foreign declaration.
func ffiCronValid(_ *flickrt.Fiber, scheduleVal flickrt.Value) (flickrt.Value, error) {
	schedule := strings.TrimSpace(flickrt.AsString(scheduleVal))
	if msg := F_Cathedral_Core_PluginCronsLogic__cron_schedule_error(flickBridgeFiber(), schedule); msg != "" {
		return nil, errors.New(msg)
	}
	return flickrt.Unit, nil
}

const pluginCronCapability = "cron"

type cronBridgeResponse struct {
	OK         bool            `json:"ok"`
	Code       int             `json:"code"`
	Message    string          `json:"message"`
	Crons      json.RawMessage `json:"crons"`
	Cron       json.RawMessage `json:"cron"`
	Record     json.RawMessage `json:"record"`
	Runs       json.RawMessage `json:"runs"`
	Workspace  string          `json:"workspace"`
	CheckModel bool            `json:"check_model"`
	RunID      string          `json:"run_id"`
	Deleted    string          `json:"deleted"`
}

func cronBridgePayload(pluginID, now string, params json.RawMessage, extra map[string]any) string {
	body := map[string]any{
		"plugin_id": pluginID,
		"now":       now,
	}
	if len(strings.TrimSpace(string(params))) > 0 {
		body["params"] = json.RawMessage(params)
	} else {
		body["params"] = nil
	}
	for k, v := range extra {
		body[k] = v
	}
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

func decodeCronBridgeResponse(raw string) (cronBridgeResponse, *pluginRPCError) {
	var resp cronBridgeResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return resp, &pluginRPCError{Code: -32603, Message: fmt.Sprintf("invalid cron bridge response: %v", err)}
	}
	if !resp.OK {
		code := resp.Code
		if code == 0 {
			code = -32603
		}
		return resp, &pluginRPCError{Code: code, Message: resp.Message}
	}
	return resp, nil
}

func (p *pluginProcess) handleCronsCallback(method string, params json.RawMessage) (any, *pluginRPCError) {
	if !hasCapability(p.cfg.Capabilities, pluginCronCapability) {
		return nil, &pluginRPCError{Code: -32001, Message: "crons denied: cron capability is required"}
	}
	if p.daemon == nil || p.daemon.store == nil {
		return nil, &pluginRPCError{Code: -32603, Message: "cron store is not available"}
	}
	handle := flickStoreHandle(p.daemon.store)
	now := time.Now().UTC().Format(time.RFC3339)

	switch method {
	case "crons/list":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, nil)
		resp, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__list_plugin_crons_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"crons": json.RawMessage(resp.Crons)}, nil

	case "crons/create":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, map[string]any{
			"cron_id": newID("cron"),
		})
		resp, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__prepare_cron_create_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		var record cronRecord
		if err := json.Unmarshal(resp.Record, &record); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: fmt.Sprintf("invalid cron record: %v", err)}
		}
		if resp.CheckModel {
			if err := p.daemon.validateSessionModel(context.Background(), record.Provider, record.Model); err != nil {
				return nil, &pluginRPCError{Code: -32602, Message: err.Error()}
			}
			if record.Thinking != "" {
				if info, ok := p.daemon.findCatalogModel(context.Background(), record.Provider, record.Model); ok && len(info.ThinkingModes) > 0 && !containsString(info.ThinkingModes, record.Thinking) {
					return nil, &pluginRPCError{Code: -32602, Message: fmt.Sprintf("thinking mode %q is not supported by %s/%s", record.Thinking, record.Provider, record.Model)}
				}
			}
		}
		workspace, err := p.pluginCronWorkspace(strings.TrimSpace(resp.Workspace))
		if err != nil {
			return nil, &pluginRPCError{Code: -32602, Message: err.Error()}
		}
		record.Workspace = workspace
		recordJSON, err := json.Marshal(record)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		savePayload := cronBridgePayload(p.cfg.PluginID, now, nil, map[string]any{
			"record": string(recordJSON),
		})
		saved, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__upsert_cron_record_json(flickBridgeFiber(), handle, savePayload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if p.daemon.cronSched != nil {
			p.daemon.scheduleCron(record)
		}
		return map[string]any{"cron": json.RawMessage(saved.Cron)}, nil

	case "crons/update":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, nil)
		resp, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__update_plugin_cron_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if p.daemon.cronSched != nil {
			var updated cronRecord
			if err := json.Unmarshal(resp.Cron, &updated); err == nil {
				p.daemon.scheduleCron(updated)
			}
		}
		return map[string]any{"cron": json.RawMessage(resp.Cron)}, nil

	case "crons/pause", "crons/resume":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, map[string]any{
			"paused": method == "crons/pause",
		})
		resp, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__set_plugin_cron_paused_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if p.daemon.cronSched != nil {
			var updated cronRecord
			if err := json.Unmarshal(resp.Cron, &updated); err == nil {
				p.daemon.scheduleCron(updated)
			}
		}
		return map[string]any{"cron": json.RawMessage(resp.Cron)}, nil

	case "crons/runs":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, nil)
		resp, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__cron_runs_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"runs": json.RawMessage(resp.Runs)}, nil

	case "crons/cancel_run":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, nil)
		resp, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__prepare_cancel_cron_run_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		cancelled := p.daemon.cancelCronRunByID(resp.RunID)
		return map[string]any{"ok": true, "cancelled": cancelled, "run_id": resp.RunID}, nil

	case "crons/delete":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, nil)
		owned, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__owned_cron_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		var record cronRecord
		if err := json.Unmarshal(owned.Record, &record); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: fmt.Sprintf("invalid cron record: %v", err)}
		}
		p.daemon.unscheduleCron(record.ID)
		delPayload := cronBridgePayload(p.cfg.PluginID, now, nil, map[string]any{
			"id": record.ID,
		})
		if _, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__delete_cron_store_json(flickBridgeFiber(), handle, delPayload),
		); rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"ok": true, "deleted": record.ID}, nil

	case "crons/trigger":
		payload := cronBridgePayload(p.cfg.PluginID, now, params, nil)
		owned, rpcErr := decodeCronBridgeResponse(
			F_Cathedral_Core_PluginCronsLogic__owned_cron_json(flickBridgeFiber(), handle, payload),
		)
		if rpcErr != nil {
			return nil, rpcErr
		}
		var record cronRecord
		if err := json.Unmarshal(owned.Record, &record); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: fmt.Sprintf("invalid cron record: %v", err)}
		}
		runID, err := p.daemon.startCronRun(record, "manual")
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"run_id": runID, "cron_id": record.ID}, nil

	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

// pluginCronWorkspace scopes a plugin cron to the plugin's project workspace:
// an empty workspace is the project root, a relative one resolves inside it,
// and an absolute one must already be inside it. The result must be an
// existing directory, mirroring pluginWorkingDir's project check.
func (p *pluginProcess) pluginCronWorkspace(supplied string) (string, error) {
	root, err := p.daemon.pluginWorkingDir(p.cfg.ProjectID)
	if err != nil {
		return "", err
	}
	root = filepath.Clean(root)
	target := root
	if supplied != "" {
		if filepath.IsAbs(supplied) {
			target = filepath.Clean(supplied)
		} else {
			target = filepath.Clean(filepath.Join(root, supplied))
		}
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("workspace must be inside the plugin project workspace: %s", supplied)
		}
	}
	canonRoot, err := canonicalizePathWithAncestor(root)
	if err != nil {
		return "", fmt.Errorf("workspace is not an existing directory: %s", target)
	}
	canonTarget, err := canonicalizePathWithAncestor(target)
	if err != nil || !pathWithinRoot(canonTarget, canonRoot) {
		return "", fmt.Errorf("workspace must be inside the plugin project workspace: %s", supplied)
	}
	info, err := os.Stat(canonTarget)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("workspace is not an existing directory: %s", target)
	}
	return canonTarget, nil
}

// unscheduleCron removes one cron from the scheduler and cancels any active
// run of it, so no goroutine outlives its row (the deletion twin of
// scheduleCron; ffiUnscheduleCron shares this body).
func (d *cathedralDaemon) unscheduleCron(id string) {
	if d == nil {
		return
	}
	d.cronMu.Lock()
	if entryID, ok := d.cronEntries[id]; ok {
		if d.cronSched != nil {
			d.cronSched.Remove(entryID)
		}
		delete(d.cronEntries, id)
	}
	d.cronMu.Unlock()
	d.cancelCronRunsForCron(id)
}
