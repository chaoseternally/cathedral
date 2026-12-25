package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flick.app/flickrt"
	"github.com/robfig/cron/v3"
)

// ============================================================================
// Plugin `crons` host service (stdio JSON-RPC callbacks `crons/*`)
// ============================================================================
//
// A plugin may manage crons only when its manifest declares the `cron`
// capability; every method here is gated on it (`-32001`). The host owns the
// cron id (a client-supplied one is ignored) and tags the stored name with
// `[plugin:<pluginID>] `, which is the ownership record: `crons/list` returns
// only the caller's own crons and `crons/delete`/`crons/trigger` refuse a cron
// tagged for another plugin (or a user cron) with `-32001`. There is no owner
// column to migrate — the tag prefix is exact (plugin ids cannot contain
// `]`), and the host always prepends its own tag, so a plugin cannot spoof
// another plugin's tag through the name it supplies.
//
// Validation mirrors the HTTP cron API (`Api/Crons.fl`) and the Go scheduler
// invariants: a standard robfig/cron schedule that `cron.ParseStandard`
// accepts, a non-empty prompt, `permission_mode` in
// {read_only, workspace_auto}, and — when no role is given — either no
// provider/model (the executor's settings/fake defaults apply at run time) or
// a provider+model pair the catalog validates. The workspace is scoped to
// the plugin's project workspace: a supplied path must resolve to an
// existing directory inside it.

// ffiCronValid reports whether schedule parses with the scheduler's own
// parser. It lives here (not in ffi_misc.go) so the Flick build bundles this
// file: `flick build` copies only Go files named by a foreign declaration.
func ffiCronValid(_ *flickrt.Fiber, scheduleVal flickrt.Value) (flickrt.Value, error) {
	schedule := strings.TrimSpace(flickrt.AsString(scheduleVal))
	if _, err := cron.ParseStandard(schedule); err != nil {
		return nil, err
	}
	return flickrt.Unit, nil
}

const pluginCronCapability = "cron"

func pluginCronTag(pluginID string) string {
	return "[plugin:" + pluginID + "] "
}

func pluginOwnsCron(pluginID string, c cronRecord) bool {
	if c.OwnerPluginID != "" {
		return c.OwnerPluginID == pluginID
	}
	return strings.HasPrefix(c.Name, pluginCronTag(pluginID))
}

// pluginCronView is one stored cron as a plugin sees it: the stored row plus
// the computed next fire time (empty when disabled, like the HTTP CronJob)
// and the owning plugin id.
type pluginCronView struct {
	cronRecord
	NextRunAt string `json:"next_run_at"`
	PluginID  string `json:"plugin_id"`
}

func pluginCronViewOf(pluginID string, c cronRecord) pluginCronView {
	next := ""
	if c.Enabled {
		next, _ = cronNextRun(c.Schedule)
	}
	return pluginCronView{cronRecord: c, NextRunAt: next, PluginID: pluginID}
}

type pluginCronCreateParams struct {
	Name           string `json:"name"`
	Schedule       string `json:"schedule"`
	Expression     string `json:"expression"`
	Kind           string `json:"kind"`
	RunAt          string `json:"run_at"`
	ScopeID        string `json:"scope_id"`
	DeliveryTarget string `json:"delivery_target"`
	Paused         *bool  `json:"paused"`
	Prompt         string `json:"prompt"`
	RoleID         string `json:"role_id"`
	Workspace      string `json:"workspace"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	Thinking       string `json:"thinking"`
	PermissionMode string `json:"permission_mode"`
	Enabled        *bool  `json:"enabled"`
}

type pluginCronUpdateParams struct {
	ID             string  `json:"id"`
	CronID         string  `json:"cron_id"`
	Name           *string `json:"name"`
	Schedule       *string `json:"schedule"`
	Expression     *string `json:"expression"`
	RunAt          *string `json:"run_at"`
	DeliveryTarget *string `json:"delivery_target"`
	Prompt         *string `json:"prompt"`
	PermissionMode *string `json:"permission_mode"`
	Enabled        *bool   `json:"enabled"`
	Paused         *bool   `json:"paused"`
}

func (in pluginCronUpdateParams) cronID() string {
	if strings.TrimSpace(in.ID) != "" {
		return strings.TrimSpace(in.ID)
	}
	return strings.TrimSpace(in.CronID)
}

type pluginCronIDParams struct {
	ID     string `json:"id"`
	CronID string `json:"cron_id"`
}

func (in pluginCronIDParams) cronID() string {
	if strings.TrimSpace(in.ID) != "" {
		return strings.TrimSpace(in.ID)
	}
	return strings.TrimSpace(in.CronID)
}

func (p *pluginProcess) handleCronsCallback(method string, params json.RawMessage) (any, *pluginRPCError) {
	badParams := func(message string) *pluginRPCError {
		return &pluginRPCError{Code: -32602, Message: message}
	}
	if !hasCapability(p.cfg.Capabilities, pluginCronCapability) {
		return nil, &pluginRPCError{Code: -32001, Message: "crons denied: cron capability is required"}
	}
	if p.daemon == nil || p.daemon.store == nil {
		return nil, &pluginRPCError{Code: -32603, Message: "cron store is not available"}
	}
	switch method {
	case "crons/list":
		crons, err := p.daemon.store.listCrons()
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		views := []pluginCronView{}
		for _, c := range crons {
			if pluginOwnsCron(p.cfg.PluginID, c) {
				views = append(views, pluginCronViewOf(p.cfg.PluginID, c))
			}
		}
		return map[string]any{"crons": views}, nil
	case "crons/create":
		var in pluginCronCreateParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid crons/create params")
		}
		record, err := p.buildPluginCron(in)
		if err != nil {
			return nil, badParams(err.Error())
		}
		if err := p.daemon.store.upsertCron(record); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		if p.daemon.cronSched != nil {
			p.daemon.scheduleCron(record)
		}
		return map[string]any{"cron": pluginCronViewOf(p.cfg.PluginID, record)}, nil
	case "crons/update":
		var in pluginCronUpdateParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid crons/update params")
		}
		idRaw, _ := json.Marshal(pluginCronIDParams{ID: in.cronID()})
		record, rpcErr := p.ownedPluginCron(idRaw, badParams)
		if rpcErr != nil {
			return nil, rpcErr
		}
		updated := *record
		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if name == "" {
				return nil, badParams("name cannot be empty")
			}
			updated.Name = pluginCronTag(p.cfg.PluginID) + name
		}
		if in.Prompt != nil {
			prompt := strings.TrimSpace(*in.Prompt)
			if prompt == "" {
				return nil, badParams("prompt cannot be empty")
			}
			updated.Prompt = prompt
		}
		if in.Schedule != nil || in.Expression != nil {
			sched := ""
			if in.Schedule != nil {
				sched = strings.TrimSpace(*in.Schedule)
			}
			if sched == "" && in.Expression != nil {
				sched = strings.TrimSpace(*in.Expression)
			}
			if sched == "" {
				return nil, badParams("schedule cannot be empty")
			}
			if _, err := cron.ParseStandard(sched); err != nil {
				return nil, badParams(fmt.Sprintf("invalid cron schedule: %v", err))
			}
			updated.Schedule = sched
		}
		if in.RunAt != nil {
			ra := strings.TrimSpace(*in.RunAt)
			if ra != "" {
				if _, err := time.Parse(time.RFC3339, ra); err != nil {
					return nil, badParams("invalid run_at (RFC3339 required)")
				}
			}
			updated.RunAt = ra
		}
		if in.PermissionMode != nil {
			pm := normalizePermissionMode(*in.PermissionMode)
			if pm != "read_only" && pm != "workspace_auto" {
				return nil, badParams("invalid permission_mode: " + pm)
			}
			updated.PermissionMode = pm
		}
		if in.DeliveryTarget != nil {
			updated.DeliveryTarget = strings.TrimSpace(*in.DeliveryTarget)
		}
		if in.Enabled != nil {
			updated.Enabled = *in.Enabled
		}
		if in.Paused != nil {
			updated.Paused = *in.Paused
		}
		if err := p.daemon.store.upsertCron(updated); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		if p.daemon.cronSched != nil {
			p.daemon.scheduleCron(updated)
		}
		return map[string]any{"cron": pluginCronViewOf(p.cfg.PluginID, updated)}, nil
	case "crons/pause", "crons/resume":
		record, rpcErr := p.ownedPluginCron(params, badParams)
		if rpcErr != nil {
			return nil, rpcErr
		}
		updated := *record
		updated.Paused = method == "crons/pause"
		if err := p.daemon.store.upsertCron(updated); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		if p.daemon.cronSched != nil {
			p.daemon.scheduleCron(updated)
		}
		return map[string]any{"cron": pluginCronViewOf(p.cfg.PluginID, updated)}, nil
	case "crons/runs":
		record, rpcErr := p.ownedPluginCron(params, badParams)
		if rpcErr != nil {
			return nil, rpcErr
		}
		runs, err := p.daemon.store.listCronRuns(record.ID, 50)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"runs": runs}, nil
	case "crons/cancel_run":
		var in struct {
			ID     string `json:"id"`
			CronID string `json:"cron_id"`
			RunID  string `json:"run_id"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid crons/cancel_run params")
		}
		idRaw, _ := json.Marshal(pluginCronIDParams{ID: in.ID, CronID: in.CronID})
		record, rpcErr := p.ownedPluginCron(idRaw, badParams)
		if rpcErr != nil {
			return nil, rpcErr
		}
		runID := strings.TrimSpace(in.RunID)
		if runID == "" {
			return nil, badParams("run_id is required")
		}
		runs, err := p.daemon.store.listCronRuns(record.ID, 200)
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		found := false
		for _, r := range runs {
			if r.ID == runID {
				found = true
				break
			}
		}
		if !found {
			return nil, &pluginRPCError{Code: -32001, Message: "crons denied: run does not belong to this cron"}
		}
		cancelled := p.daemon.cancelCronRunByID(runID)
		return map[string]any{"ok": true, "cancelled": cancelled, "run_id": runID}, nil
	case "crons/delete":
		record, rpcErr := p.ownedPluginCron(params, badParams)
		if rpcErr != nil {
			return nil, rpcErr
		}
		p.daemon.unscheduleCron(record.ID)
		if err := p.daemon.store.deleteCron(record.ID); err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"ok": true, "deleted": record.ID}, nil
	case "crons/trigger":
		record, rpcErr := p.ownedPluginCron(params, badParams)
		if rpcErr != nil {
			return nil, rpcErr
		}
		runID, err := p.daemon.startCronRun(*record, "manual")
		if err != nil {
			return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
		}
		return map[string]any{"run_id": runID, "cron_id": record.ID}, nil
	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

// ownedPluginCron resolves the `{id}`/`{cron_id}` param to a stored cron the
// caller owns. A missing id or unknown cron is a bad-params error; a cron
// owned by another plugin (or by the user) is a capability denial, so one
// plugin can never delete or trigger another's crons.
func (p *pluginProcess) ownedPluginCron(params json.RawMessage, badParams func(string) *pluginRPCError) (*cronRecord, *pluginRPCError) {
	var in pluginCronIDParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, badParams("invalid crons params")
		}
	}
	id := in.cronID()
	if id == "" {
		return nil, badParams("cron id is required")
	}
	record, err := p.daemon.store.getCron(id)
	if err != nil {
		return nil, &pluginRPCError{Code: -32603, Message: err.Error()}
	}
	if record == nil {
		return nil, badParams("cron not found: " + id)
	}
	if !pluginOwnsCron(p.cfg.PluginID, *record) {
		return nil, &pluginRPCError{Code: -32001, Message: "crons denied: cron does not belong to this plugin"}
	}
	return record, nil
}

// buildPluginCron validates one create request and shapes the stored row.
// The id is host-generated and the name host-tagged; see the file header.
func (p *pluginProcess) buildPluginCron(in pluginCronCreateParams) (cronRecord, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return cronRecord{}, fmt.Errorf("name is required")
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = "cron"
	}
	if kind != "cron" && kind != "once" {
		return cronRecord{}, fmt.Errorf("invalid cron kind: %s", kind)
	}
	schedule := strings.TrimSpace(in.Schedule)
	if schedule == "" {
		schedule = strings.TrimSpace(in.Expression)
	}
	runAt := strings.TrimSpace(in.RunAt)
	if kind == "once" {
		if runAt == "" {
			return cronRecord{}, fmt.Errorf("run_at is required for kind=once")
		}
		parsedAt, err := time.Parse(time.RFC3339, runAt)
		if err != nil {
			return cronRecord{}, fmt.Errorf("invalid run_at (RFC3339 required): %v", err)
		}
		runAt = parsedAt.UTC().Format(time.RFC3339)
		if schedule == "" {
			schedule = "@once"
		}
	} else {
		if schedule == "" {
			return cronRecord{}, fmt.Errorf("schedule is required")
		}
		if _, err := cron.ParseStandard(schedule); err != nil {
			return cronRecord{}, fmt.Errorf("invalid cron schedule: %v", err)
		}
	}
	scopeID := strings.TrimSpace(in.ScopeID)
	if scopeID != "" {
		scope, rpcErr := p.ownedPluginScope(scopeID)
		if rpcErr != nil {
			return cronRecord{}, fmt.Errorf("%s", rpcErr.Message)
		}
		if scope.RevokedAt != "" {
			return cronRecord{}, fmt.Errorf("SCOPE_REVOKED")
		}
		g, ok := activeGrantOf(scope, "cron", "")
		if !ok || g.Mode != "allow" {
			return cronRecord{}, fmt.Errorf("GRANT_DENIED: cron grant required on scope %s", scopeID)
		}
		if kind == "once" {
			if allow, exists := g.Config["one_shot"].(bool); exists && !allow {
				return cronRecord{}, fmt.Errorf("GRANT_DENIED: one_shot crons not allowed on scope")
			}
		} else {
			if allow, exists := g.Config["recurring"].(bool); exists && !allow {
				return cronRecord{}, fmt.Errorf("GRANT_DENIED: recurring crons not allowed on scope")
			}
		}
		if maxF, exists := g.Config["max_active"].(float64); exists && maxF > 0 {
			all, _ := p.daemon.store.listCrons()
			active := 0
			for _, existing := range all {
				if existing.ScopeID == scopeID && existing.Enabled && !existing.Paused {
					active++
				}
			}
			if active >= int(maxF) {
				return cronRecord{}, fmt.Errorf("GRANT_DENIED: scope max_active cron limit reached (%d)", int(maxF))
			}
		}
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return cronRecord{}, fmt.Errorf("prompt is required")
	}
	permissionMode := normalizePermissionMode(in.PermissionMode)
	if permissionMode != "read_only" && permissionMode != "workspace_auto" {
		return cronRecord{}, fmt.Errorf("invalid permission_mode: %s", permissionMode)
	}
	provider := strings.TrimSpace(in.Provider)
	model := strings.TrimSpace(in.Model)
	thinking := strings.TrimSpace(in.Thinking)
	roleID := strings.TrimSpace(in.RoleID)
	if roleID != "" {
		// The executor takes provider/model/thinking from the role row, so a
		// supplied pair is ignored rather than validated against the catalog.
		if _, err := p.daemon.findRoleByIDOrName(roleID); err != nil {
			return cronRecord{}, fmt.Errorf("unknown role_id: %s", roleID)
		}
	} else if provider == "" && model == "" {
		// No pair: the executor falls back to the configured defaults (or the
		// fake provider) at run time, exactly like an HTTP-created cron.
	} else if provider == "" || model == "" {
		return cronRecord{}, fmt.Errorf("provider and model must be provided together")
	} else {
		if err := p.daemon.validateSessionModel(context.Background(), provider, model); err != nil {
			return cronRecord{}, err
		}
		if thinking != "" {
			if info, ok := p.daemon.findCatalogModel(context.Background(), provider, model); ok && len(info.ThinkingModes) > 0 && !containsString(info.ThinkingModes, thinking) {
				return cronRecord{}, fmt.Errorf("thinking mode %q is not supported by %s/%s", thinking, provider, model)
			}
		}
	}
	workspace, err := p.pluginCronWorkspace(strings.TrimSpace(in.Workspace))
	if err != nil {
		return cronRecord{}, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	paused := false
	if in.Paused != nil {
		paused = *in.Paused
	}
	return cronRecord{
		ID:             newID("cron"),
		Name:           pluginCronTag(p.cfg.PluginID) + name,
		Schedule:       schedule,
		Prompt:         prompt,
		RoleID:         roleID,
		Workspace:      workspace,
		Provider:       provider,
		Model:          model,
		Thinking:       thinking,
		PermissionMode: permissionMode,
		Enabled:        enabled,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		OwnerPluginID:  p.cfg.PluginID,
		ScopeID:        scopeID,
		Kind:           kind,
		RunAt:          runAt,
		Paused:         paused,
		DeliveryTarget: strings.TrimSpace(in.DeliveryTarget),
	}, nil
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

// deleteCron removes a cron's runs first, then the cron row, in one
// transaction (the Go twin of Storage.Crons.delete_cron).
func (s *sqliteStore) deleteCron(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("DELETE FROM cron_runs WHERE cron_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM crons WHERE id = ?", id); err != nil {
		return err
	}
	return tx.Commit()
}
