package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"flick.app/flickrt"
	"github.com/robfig/cron/v3"
)

// Headless cron execution: a run is a real multi-step agent loop (the same
// llmStep machinery a chat turn uses) addressed by its run id as an
// ephemeral session, under a cronRuntime that turns the policy check into
// the cron's permission mode. Progress is persisted to cron_runs and
// broadcast as `cron_run_updated` after every step/tool, so the UI follows
// the run live and a reload replays the same shape from the HTTP read.

type cronContextKey struct{}

type cronRuntime struct {
	runID          string
	cronID         string
	workspace      string
	permissionMode string
	overrides      map[string]string
}

func cronRuntimeOf(ctx context.Context) *cronRuntime {
	if ctx == nil {
		return nil
	}
	runtime, _ := ctx.Value(cronContextKey{}).(*cronRuntime)
	return runtime
}

// activeCronRun is one in-flight run: its cancel func stops the loop, and
// its workspace resolves tool calls that arrive without the run context
// (the ACP MCP path keys only by session id, which is the run id here).
type activeCronRun struct {
	id        string
	cronID    string
	workspace string
	ctx       context.Context
	cancel    context.CancelFunc
	runtime   *cronRuntime
}

const cronMaxSteps = 30

func (d *cathedralDaemon) ensureCronRunMapsLocked() {
	if d.activeCronRuns == nil {
		d.activeCronRuns = map[string]*activeCronRun{}
	}
}

// cronRuntimeForSession returns the cron runtime of the active run
// addressed by sessionID (a run id), or nil when no such run is active.
// MCP-routed cron tool calls may carry only the session id, so policy
// enforcement falls back to this registry.
func (d *cathedralDaemon) cronRuntimeForSession(sessionID string) *cronRuntime {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	d.cronRunMu.Lock()
	defer d.cronRunMu.Unlock()
	if run := d.activeCronRuns[sessionID]; run != nil {
		return run.runtime
	}
	return nil
}

// hasActiveCronRun reports whether the cron already has an active run.
func (d *cathedralDaemon) hasActiveCronRun(cronID string) bool {
	if d == nil || strings.TrimSpace(cronID) == "" {
		return false
	}
	d.cronRunMu.Lock()
	defer d.cronRunMu.Unlock()
	for _, run := range d.activeCronRuns {
		if run != nil && run.cronID == cronID {
			return true
		}
	}
	return false
}

// startScheduledCronRun starts a scheduled run unless the cron already
// has an active run. Manual runs go through startCronRun directly and
// are not skipped.
// cronExecutionAllowed checks live plugin enablement and scope/cron grant
// revocation at fire time. Ordinary user crons (empty owner/scope) always pass.
func (d *cathedralDaemon) cronExecutionAllowed(c cronRecord) bool {
	if c.OwnerPluginID != "" && d.store != nil {
		var enabled int
		if err := d.store.db.QueryRow("SELECT enabled FROM plugin_states WHERE plugin_id = ?", c.OwnerPluginID).Scan(&enabled); err == nil && enabled == 0 {
			return false
		}
	}
	if c.ScopeID != "" {
		if d.store == nil {
			return false
		}
		scope, err := d.store.getPluginScope(c.ScopeID)
		if err != nil || scope == nil || scope.RevokedAt != "" {
			return false
		}
		if c.OwnerPluginID != "" && scope.OwnerPluginID != c.OwnerPluginID {
			return false
		}
		g, ok := activeGrantOf(scope, "cron", "")
		if !ok || g.Mode != "allow" {
			return false
		}
	}
	return true
}

// latestMissedOccurrence computes at most one latest missed firing key <= now.
// For one-shot schedules, returns ("once:<run_at>", true) once due.
// For recurring crons, walks forward from max(last_run_at, created_at) and
// returns ("cron:<latest_rfc3339>", true) only if strictly after base.
func latestMissedOccurrence(c cronRecord, now time.Time) (string, bool) {
	if !c.Enabled || c.Paused {
		return "", false
	}
	now = now.UTC()
	if strings.TrimSpace(c.Kind) == "once" {
		runAt, err := time.Parse(time.RFC3339, strings.TrimSpace(c.RunAt))
		if err != nil {
			return "", false
		}
		runAt = runAt.UTC()
		if runAt.After(now) {
			return "", false
		}
		key := "once:" + runAt.Format(time.RFC3339)
		if c.LastClaimedOccurrence == key {
			return "", false
		}
		return key, true
	}
	sched, err := cron.ParseStandard(strings.TrimSpace(c.Schedule))
	if err != nil {
		return "", false
	}
	baseStr := strings.TrimSpace(c.LastRunAt)
	if baseStr == "" {
		baseStr = strings.TrimSpace(c.CreatedAt)
	}
	base, err := time.Parse(time.RFC3339, baseStr)
	if err != nil {
		return "", false
	}
	base = base.UTC()
	if !base.Before(now) {
		return "", false
	}
	var latest time.Time
	curr := base
	for i := 0; i < 4096; i++ {
		next := sched.Next(curr).UTC()
		if next.IsZero() || next.After(now) || !next.After(curr) {
			break
		}
		latest = next
		curr = next
	}
	if latest.IsZero() {
		return "", false
	}
	key := "cron:" + latest.Format(time.RFC3339)
	if c.LastClaimedOccurrence == key {
		return "", false
	}
	return key, true
}

// catchUpMissedCrons claims and triggers at most one latest missed occurrence
// per enabled, unpaused, non-revoked schedule on daemon startup.
func (d *cathedralDaemon) catchUpMissedCrons(now time.Time) int {
	if d == nil || d.store == nil {
		return 0
	}
	crons, err := d.store.listCrons()
	if err != nil {
		return 0
	}
	launched := 0
	for _, c := range crons {
		if !c.Enabled || c.Paused || !d.cronExecutionAllowed(c) {
			continue
		}
		key, ok := latestMissedOccurrence(c, now)
		if !ok {
			continue
		}
		claimed, err := d.store.claimCronOccurrence(c.ID, key)
		if err != nil || !claimed {
			continue
		}
		c.LastClaimedOccurrence = key
		if _, started := d.startScheduledCronRun(c); started {
			launched++
		}
	}
	return launched
}

func (d *cathedralDaemon) startScheduledCronRun(c cronRecord) (string, bool) {
	if d.store != nil {
		if fresh, err := d.store.getCron(c.ID); err == nil && fresh != nil {
			c = *fresh
		}
	}
	if !c.Enabled || c.Paused || !d.cronExecutionAllowed(c) {
		return "", false
	}
	if d.hasActiveCronRun(c.ID) {
		return "", false
	}
	if strings.TrimSpace(c.Kind) == "once" && d.store != nil {
		c.Enabled = false
		_ = d.store.upsertCron(c)
	}
	runID, err := d.startCronRun(c, "schedule")
	if err != nil {
		return "", false
	}
	return runID, true
}

// accumulateCronUsage folds one step's usage into the run totals:
// InputTokens tracks the latest step's context size, OutputTokens sums
// across steps (mirroring AgentRun's gen_output_tokens accumulation).
func accumulateCronUsage(run *cronRunRecord, usage providerUsage) {
	if usage.InputTokens > 0 {
		run.InputTokens = usage.InputTokens
	}
	if usage.OutputTokens > 0 {
		run.OutputTokens += usage.OutputTokens
	}
}

// cronWorkspace returns the workspace of the active run addressed by
// sessionID (a run id), or "" when no such run is active.
func (d *cathedralDaemon) cronWorkspace(sessionID string) string {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	d.cronRunMu.Lock()
	defer d.cronRunMu.Unlock()
	if run := d.activeCronRuns[sessionID]; run != nil {
		return run.workspace
	}
	return ""
}

// resolveCronWorkspace: the cron's own workspace (relative paths resolve
// against the daemon workspace), falling back to the daemon workspace.
func (d *cathedralDaemon) resolveCronWorkspace(c cronRecord) string {
	ws := strings.TrimSpace(c.Workspace)
	if ws == "" {
		return d.workspaceDir
	}
	if filepath.IsAbs(ws) {
		return filepath.Clean(ws)
	}
	return filepath.Join(d.workspaceDir, ws)
}

type cronExecutor struct {
	provider   string
	model      string
	thinking   string
	rolePrompt string
	overrides  map[string]string
	roleErr    error
}

// resolveCronExecutor picks who runs the cron: its role when one is set
// (provider/model/thinking/prompt/policy overrides from the role row),
// otherwise the cron's own fields, then the configured default
// provider/model, then fake/fake-default.
func (d *cathedralDaemon) resolveCronExecutor(c cronRecord) cronExecutor {
	exec := cronExecutor{overrides: map[string]string{}}
	if strings.TrimSpace(c.RoleID) != "" {
		if d.store == nil {
			exec.roleErr = fmt.Errorf("role not found: %s", strings.TrimSpace(c.RoleID))
			return exec
		}
		role, err := d.findRoleByIDOrName(c.RoleID)
		if err != nil || role == nil {
			if err == nil {
				err = fmt.Errorf("role not found: %s", strings.TrimSpace(c.RoleID))
			}
			exec.roleErr = err
			return exec
		}
		exec.provider = role.Provider
		exec.model = role.Model
		exec.thinking = role.Thinking
		if exec.thinking == "" {
			if resolved, rErr := d.resolvedRoleThinking(context.Background(), *role); rErr == nil {
				exec.thinking = resolved
			}
		}
		exec.rolePrompt = role.Prompt
		for _, override := range role.PolicyOverrides {
			if override.Effect != "" {
				exec.overrides[override.Effect] = override.Level
			}
		}
	} else {
		exec.provider = strings.TrimSpace(c.Provider)
		exec.model = strings.TrimSpace(c.Model)
		exec.thinking = strings.TrimSpace(c.Thinking)
	}
	if d.store != nil {
		settings, _ := d.store.getSettings()
		if exec.provider == "" {
			exec.provider = strings.TrimSpace(settings["default_provider"])
		}
		if exec.model == "" {
			exec.model = strings.TrimSpace(settings["default_model"])
		}
	}
	if exec.provider == "" {
		exec.provider = "fake"
	}
	if exec.model == "" {
		exec.model = "fake-default"
	}
	return exec
}

// startCronRun records a new running run, stamps the cron's last_run_at,
// announces the run, and launches its agent loop on a goroutine. It
// returns the run id; the row is already persisted when it returns.
func (d *cathedralDaemon) startCronRun(c cronRecord, trigger string) (string, error) {
	if trigger != "schedule" && trigger != "manual" {
		trigger = "manual"
	}
	runID := newID("cronrun")
	startedAt := time.Now()
	mode := normalizePermissionMode(c.PermissionMode)
	ws := d.resolveCronWorkspace(c)
	exec := d.resolveCronExecutor(c)

	run := cronRunRecord{
		ID:             runID,
		CronID:         c.ID,
		Status:         "running",
		Trigger:        trigger,
		Workspace:      ws,
		Provider:       exec.provider,
		Model:          exec.model,
		Thinking:       exec.thinking,
		PermissionMode: mode,
		Prompt:         c.Prompt,
		ToolCalls:      []toolCallLog{},
		Parts:          []messagePartRecord{},
		StartedAt:      startedAt.UTC().Format(time.RFC3339),
	}

	ctxBase, cancel := context.WithCancel(context.Background())
	runtime := &cronRuntime{
		runID:          runID,
		cronID:         c.ID,
		workspace:      ws,
		permissionMode: mode,
		overrides:      exec.overrides,
	}
	ctx := context.WithValue(ctxBase, cronContextKey{}, runtime)
	d.cronRunMu.Lock()
	d.ensureCronRunMapsLocked()
	d.activeCronRuns[runID] = &activeCronRun{id: runID, cronID: c.ID, workspace: ws, ctx: ctx, cancel: cancel, runtime: runtime}
	d.cronRunMu.Unlock()

	if d.store != nil {
		if err := d.store.upsertCronRun(run); err != nil {
			d.unregisterCronRun(runID)
			cancel()
			return "", err
		}
		_ = d.store.touchCronLastRun(c.ID, run.StartedAt)
	}
	d.broadcastCronRun(run)
	go d.runCronRun(ctx, cancel, run, exec, startedAt)
	return runID, nil
}

func (d *cathedralDaemon) unregisterCronRun(runID string) {
	d.cronRunMu.Lock()
	delete(d.activeCronRuns, runID)
	d.cronRunMu.Unlock()
}

// persistCronRun writes the run's current progress and broadcasts it; the
// HTTP read and the WS frame therefore always carry the same shape.
func (d *cathedralDaemon) persistCronRun(run cronRunRecord) {
	if run.ToolCalls == nil {
		run.ToolCalls = []toolCallLog{}
	}
	run.Parts = normalizedParts(run.Parts)
	if d.store != nil {
		_ = d.store.upsertCronRun(run)
	}
	d.broadcastCronRun(run)
}

func (d *cathedralDaemon) broadcastCronRun(run cronRunRecord) {
	if d == nil || d.hub == nil {
		return
	}
	if run.ToolCalls == nil {
		run.ToolCalls = []toolCallLog{}
	}
	run.Parts = normalizedParts(run.Parts)
	d.hub.broadcast(map[string]any{
		"type": "cron_run_updated",
		"run":  run,
	})
}

// cancelCronRunByID cancels one active run. The row is marked cancelled
// right away (the loop's final persist rewrites the same terminal state
// with the accumulated output), so a read right after the cancel already
// shows the terminal status.
func (d *cathedralDaemon) cancelCronRunByID(runID string) bool {
	d.cronRunMu.Lock()
	active := d.activeCronRuns[runID]
	d.cronRunMu.Unlock()
	if active == nil {
		return false
	}
	active.cancel()
	if d.store != nil {
		_ = d.store.cancelCronRunRow(runID, time.Now().UTC().Format(time.RFC3339))
		if rec, ok, err := d.store.getCronRun(runID); err == nil && ok {
			d.broadcastCronRun(rec)
		}
	}
	return true
}

// cancelCronRunsForCron cancels every active run of one cron (used when
// the cron is unscheduled/deleted under a running execution).
func (d *cathedralDaemon) cancelCronRunsForCron(cronID string) {
	d.cronRunMu.Lock()
	ids := []string{}
	for id, run := range d.activeCronRuns {
		if run.cronID == cronID {
			ids = append(ids, id)
		}
	}
	d.cronRunMu.Unlock()
	for _, id := range ids {
		d.cancelCronRunByID(id)
	}
}

func (d *cathedralDaemon) runCronRun(ctx context.Context, cancel context.CancelFunc, run cronRunRecord, exec cronExecutor, startedAt time.Time) {
	defer func() {
		if recovered := recover(); recovered != nil {
			run.Status = "failed"
			run.ErrorText = fmt.Sprintf("cron run crashed: %v", recovered)
			run.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			run.DurationMs = time.Since(startedAt).Milliseconds()
			d.persistCronRun(run)
		}
		d.unregisterCronRun(run.ID)
		cancel()
	}()

	// finalize settles the run terminally: stamp, persist, broadcast, and
	// emit a plugin completion event when owned by a plugin.
	finalize := func(status, errorText string) {
		run.Status = status
		run.ErrorText = errorText
		run.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		run.DurationMs = time.Since(startedAt).Milliseconds()
		d.persistCronRun(run)
		if d.store != nil && d.hub != nil {
			if c, err := d.store.getCron(run.CronID); err == nil && c != nil && c.OwnerPluginID != "" {
				payload, _ := json.Marshal(map[string]any{
					"cron_id":         c.ID,
					"run_id":          run.ID,
					"scope_id":        c.ScopeID,
					"delivery_target": c.DeliveryTarget,
					"status":          run.Status,
					"content":         run.Content,
					"error_text":      run.ErrorText,
					"finished_at":     run.FinishedAt,
				})
				_ = d.hub.broadcastPluginEvent(c.OwnerPluginID, "", "cron_completed", payload)
			}
		}
	}

	if exec.roleErr != nil {
		finalize("failed", exec.roleErr.Error())
		return
	}

	// System prompt layers mirror a subagent run: role prompt, configured
	// global prompt, project instructions, then the skill catalog.
	settings := map[string]string{}
	if d.store != nil {
		settings, _ = d.store.getSettings()
	}
	layers := []string{
		exec.rolePrompt,
		d.configuredSystemPrompt(settings, run.Workspace),
	}
	if !isACPProvider(exec.provider) {
		layers = append(layers, d.projectInstructionsSection(run.Workspace))
		if d.skillsPluginEnabled() {
			layers = append(layers, skillCatalogSection(discoverSkills(run.Workspace)))
		}
	}
	sysPrompt := joinPromptLayers(layers...)

	history := []messageRecord{{Author: "user", Content: run.Prompt}}
	for stepIndex := 0; ; stepIndex++ {
		if ctx.Err() != nil {
			finalize("cancelled", "cancelled")
			return
		}
		step := d.llmStep(
			ctx, run.ID, run.ID,
			exec.provider, exec.model, exec.thinking, sysPrompt,
			true, history, nil, false, "",
		)
		run.ThinkingText = appendTurnText(run.ThinkingText, step.Thinking)
		run.Content = appendTurnText(run.Content, step.Content)
		accumulateCronUsage(&run, step.Usage)
		// ACP steps arrive with their own parts and tool logs already
		// executed; native steps get thinking/text parts here and a tools
		// part per executed batch below (AgentRun.step_parts parity).
		nativeParts := len(step.Parts) == 0
		if nativeParts {
			run.Parts = append(run.Parts, stepPartRecords(step.Thinking, step.Content)...)
		} else {
			run.Parts = append(run.Parts, normalizedParts(step.Parts)...)
			run.ToolCalls = append(run.ToolCalls, step.ToolLogs...)
		}
		// Terminal checks come before the intermediate persist so a
		// cancelled/failed step never briefly overwrites the terminal
		// status (written by cancelCronRunByID / finalize) as "running".
		if step.Cancelled || ctx.Err() != nil {
			finalize("cancelled", "cancelled")
			return
		}
		if step.ErrorMessage != "" {
			finalize("failed", step.ErrorMessage)
			return
		}
		run.DurationMs = time.Since(startedAt).Milliseconds()
		d.persistCronRun(run)
		if len(step.Calls) == 0 {
			finalize("done", "")
			return
		}
		if stepIndex+1 >= cronMaxSteps {
			finalize("failed", fmt.Sprintf("cron run exceeded maximum agent steps (%d)", cronMaxSteps))
			return
		}

		batchLogs := []toolCallLog{}
		batchPartIndex := -1
		for _, call := range step.Calls {
			if ctx.Err() != nil {
				finalize("cancelled", "cancelled")
				return
			}
			log := d.executeCronToolCall(ctx, call)
			batchLogs = append(batchLogs, log)
			run.ToolCalls = append(run.ToolCalls, log)
			if nativeParts {
				if batchPartIndex < 0 {
					run.Parts = append(run.Parts, messagePartRecord{PartType: "tools", ToolCalls: []toolCallLog{}})
					batchPartIndex = len(run.Parts) - 1
				}
				run.Parts[batchPartIndex].ToolCalls = append(run.Parts[batchPartIndex].ToolCalls, log)
			}
			run.DurationMs = time.Since(startedAt).Milliseconds()
			d.persistCronRun(run)
			if ctx.Err() != nil {
				finalize("cancelled", "cancelled")
				return
			}
		}
		// The transcript the next step reads: an assistant step message
		// carrying the batch's tool logs (the `step_` id prefix is what
		// buildOpenAIMessages keys the tool-group rendering on).
		history = append(history, messageRecord{
			ID: newID("step"), Author: "assistant",
			Content: step.Content, Thinking: step.Thinking, ToolCalls: batchLogs,
		})
	}
}

// executeCronToolCall runs one model-requested tool under the run context
// (headless policy, cron workspace) and shapes its log like the legacy Go
// tool loop: ok/error status, error text as output on failure.
func (d *cathedralDaemon) executeCronToolCall(ctx context.Context, call openAIToolCall) toolCallLog {
	started := time.Now()
	detail := call.Function.Arguments
	out := ""
	status := "ok"
	args, parseErr := parseToolArgs(call.Function.Arguments)
	if parseErr != nil {
		// Just return the error log: cron progress is broadcast via
		// cron_run_updated, not the chat tool_started/tool_finished frames.
		status = "error"
		out = "invalid tool arguments JSON: " + parseErr.Error()
	} else {
		_, detail = toolEffectAndDetail(call.Function.Name, args)
		var tErr error
		out, tErr = d.executeToolWithCallID(ctx, ctxRunID(ctx), call.ID, call.Function.Name, args)
		if tErr != nil {
			status = "error"
			if out == "" {
				out = tErr.Error()
			}
		}
	}
	return toolCallLog{
		CallID:     call.ID,
		Tool:       call.Function.Name,
		Detail:     detail,
		Arguments:  call.Function.Arguments,
		Status:     status,
		Output:     truncateRunes(out, 32768),
		DurationMs: time.Since(started).Milliseconds(),
	}
}

func ctxRunID(ctx context.Context) string {
	if runtime := cronRuntimeOf(ctx); runtime != nil {
		return runtime.runID
	}
	return ""
}

// cronNextRun is the next fire time of a standard schedule: robfig/cron's
// parser (the same one the scheduler uses), formatted RFC 3339 UTC.
func cronNextRun(schedule string) (string, bool) {
	parsed, err := cron.ParseStandard(strings.TrimSpace(schedule))
	if err != nil {
		return "", false
	}
	return parsed.Next(time.Now()).UTC().Format(time.RFC3339), true
}

func ffiCronNextRun(_ *flickrt.Fiber, scheduleVal flickrt.Value) flickrt.Value {
	if next, ok := cronNextRun(flickrt.AsString(scheduleVal)); ok {
		return flickrt.Some(next)
	}
	return flickrt.None
}

func ffiTriggerCronRun(ctx context.Context, daemonVal, recordVal, triggerVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	// The run itself is detached (it outlives this call), so it keeps its
	// own daemon-owned context in startCronRun; the fiber context only
	// gates whether the launch starts at all.
	if err := ffiCallContext(ctx).Err(); err != nil {
		return nil, err
	}
	runID, err := d.startCronRun(cronFromValue(recordVal), flickrt.AsString(triggerVal))
	if err != nil {
		return nil, err
	}
	return runID, nil
}

func ffiCancelCronRun(_ *flickrt.Fiber, daemonVal, runVal flickrt.Value) flickrt.Value {
	return takeDaemon(daemonVal).cancelCronRunByID(flickrt.AsString(runVal))
}
