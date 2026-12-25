package main

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"flick.app/flickrt"
)

// ============================================================================
// Plugin background jobs (`jobs/*`) and the `ui/ask` host callback
// ============================================================================
//
// Jobs are host-tracked records owned by the plugin that started them
// (`cfg.PluginID`): `jobs/list` and every mutation are scoped to that owner,
// and a mutation aimed at another plugin's job is a capability denial
// (-32001). Records live only in memory; every change is broadcast as
// `plugin_job_updated` so the UI Jobs surface (SubagentMonitor) updates live,
// and the same list is served over HTTP (`GET /api/plugin-jobs`,
// `POST /api/plugin-jobs/:id/cancel`) for the UI to (re)load and cancel.
//
// `ui/ask` is strictly gated on the `ui_ask` capability (-32001). The host
// registers a pending ask, broadcasts `plugin_ask_requested`, and this plugin
// call blocks until the UI answers over `POST /api/plugin-asks/:ask_id`, the
// (clamped) timeout expires, or the plugin process stops — mirroring the
// approval gate's claim-under-lock resolution so an answer is delivered once.
//
// This file is anchored in the Flick build by the used foreign declarations
// `list_plugin_jobs` / `cancel_plugin_job` / `resolve_plugin_ask` in Ffi.fl
// (see ffi_plugin_crons.go for why the anchor is needed at all).

const (
	pluginAskCapability       = "ui_ask"
	pluginAskDefaultTimeoutMS = 60000
	pluginAskMinTimeoutMS     = 5000
	pluginAskMaxTimeoutMS     = 120000
	pluginJobsMaxRetained     = 200
)

func clampPluginAskTimeoutMS(ms int) int {
	if ms <= 0 {
		return pluginAskDefaultTimeoutMS
	}
	if ms < pluginAskMinTimeoutMS {
		return pluginAskMinTimeoutMS
	}
	if ms > pluginAskMaxTimeoutMS {
		return pluginAskMaxTimeoutMS
	}
	return ms
}

// --- plugin job records -----------------------------------------------------

type pluginJobRecord struct {
	ID        string  `json:"id"`
	JobID     string  `json:"job_id"`
	PluginID  string  `json:"plugin_id"`
	ProjectID string  `json:"project_id"`
	ScopeID   string  `json:"scope_id,omitempty"`
	Title     string  `json:"title"`
	Detail    string  `json:"detail,omitempty"`
	Error     string  `json:"error,omitempty"`
	Status    string  `json:"status"`
	Progress  float64 `json:"progress"`

	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	DurationMs int64  `json:"duration_ms"`

	createdAt  time.Time `json:"-"`
	finishedAt time.Time `json:"-"`
}

func isTerminalPluginJobStatus(status string) bool {
	switch status {
	case "done", "failed", "cancelled":
		return true
	}
	return false
}

// normalizePluginJobStatus maps plugin spellings onto the host vocabulary;
// "" reports an unknown status.
func normalizePluginJobStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "queued":
		return strings.ToLower(strings.TrimSpace(raw))
	case "done", "completed", "complete", "success", "succeeded", "ok":
		return "done"
	case "failed", "failure", "error":
		return "failed"
	case "cancelled", "canceled", "cancel":
		return "cancelled"
	}
	return ""
}

// normalizePluginJobProgress accepts a percentage (0-100) or a fraction
// (0-1, scaled to a percentage) and clamps it into [0, 100].
func normalizePluginJobProgress(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v > 0 && v <= 1 {
		v *= 100
	}
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func (job *pluginJobRecord) view() pluginJobRecord {
	out := *job
	end := time.Now()
	if !job.finishedAt.IsZero() {
		end = job.finishedAt
	}
	if !job.createdAt.IsZero() && end.After(job.createdAt) {
		out.DurationMs = end.Sub(job.createdAt).Milliseconds()
	}
	return out
}

func (s *sqliteStore) ensurePluginJobsSchema() {
	if s == nil || s.db == nil {
		return
	}
	s.pluginJobsOnce.Do(func() {
		for _, ddl := range []string{
			`CREATE TABLE IF NOT EXISTS plugin_jobs (
				id TEXT PRIMARY KEY,
				plugin_id TEXT NOT NULL,
				project_id TEXT NOT NULL DEFAULT '',
				scope_id TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL,
				detail TEXT NOT NULL DEFAULT '',
				error TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL,
				progress REAL NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				started_at TEXT NOT NULL,
				finished_at TEXT NOT NULL DEFAULT '',
				duration_ms INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plugin_jobs_plugin ON plugin_jobs(plugin_id, created_at DESC)`,
		} {
			_, _ = s.db.Exec(ddl)
		}
	})
}

func (s *sqliteStore) upsertPluginJob(job pluginJobRecord) {
	if s == nil || s.db == nil {
		return
	}
	s.ensurePluginJobsSchema()
	_, _ = s.db.Exec(
		`INSERT INTO plugin_jobs(id, plugin_id, project_id, scope_id, title, detail, error, status, progress, created_at, updated_at, started_at, finished_at, duration_ms)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   scope_id=excluded.scope_id,
		   title=excluded.title,
		   detail=excluded.detail,
		   error=excluded.error,
		   status=excluded.status,
		   progress=excluded.progress,
		   updated_at=excluded.updated_at,
		   finished_at=excluded.finished_at,
		   duration_ms=excluded.duration_ms`,
		job.ID, job.PluginID, job.ProjectID, job.ScopeID, job.Title, job.Detail, job.Error, job.Status, job.Progress,
		job.CreatedAt, job.UpdatedAt, job.StartedAt, job.FinishedAt, job.DurationMs,
	)
}

func (d *cathedralDaemon) loadPluginJobsLocked() {
	if d.pluginJobsLoaded || d.store == nil || d.store.db == nil {
		return
	}
	d.pluginJobsLoaded = true
	d.store.ensurePluginJobsSchema()
	rows, err := d.store.reader().Query(
		`SELECT id, plugin_id, project_id, COALESCE(scope_id, ''), title, detail, error, status, progress, created_at, updated_at, started_at, finished_at, duration_ms
		 FROM plugin_jobs ORDER BY created_at DESC LIMIT ?`,
		pluginJobsMaxRetained,
	)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var j pluginJobRecord
		if err := rows.Scan(&j.ID, &j.PluginID, &j.ProjectID, &j.ScopeID, &j.Title, &j.Detail, &j.Error, &j.Status, &j.Progress, &j.CreatedAt, &j.UpdatedAt, &j.StartedAt, &j.FinishedAt, &j.DurationMs); err != nil {
			continue
		}
		j.JobID = j.ID
		if t, err := time.Parse(time.RFC3339, j.CreatedAt); err == nil {
			j.createdAt = t
		}
		if j.FinishedAt != "" {
			if t, err := time.Parse(time.RFC3339, j.FinishedAt); err == nil {
				j.finishedAt = t
			}
		}
		if _, exists := d.pluginJobs[j.ID]; !exists {
			cp := j
			d.pluginJobs[j.ID] = &cp
		}
	}
}

func (d *cathedralDaemon) ensurePluginJobMapsLocked() {
	if d.pluginJobs == nil {
		d.pluginJobs = map[string]*pluginJobRecord{}
	}
	if d.pluginAsks == nil {
		d.pluginAsks = map[string]*pendingPluginAsk{}
	}
	d.loadPluginJobsLocked()
}

func (d *cathedralDaemon) broadcastPluginJob(job pluginJobRecord) {
	if d == nil || d.hub == nil {
		return
	}
	d.hub.broadcast(map[string]any{
		"type":       "plugin_job_updated",
		"plugin_job": job,
		"job_id":     job.ID,
		"plugin_id":  job.PluginID,
	})
}

func (d *cathedralDaemon) createPluginJob(pluginID, projectID, title, detail string, progress *float64) pluginJobRecord {
	return d.createPluginJobWithScope(pluginID, projectID, "", title, detail, progress)
}

func (d *cathedralDaemon) createPluginJobWithScope(pluginID, projectID, scopeID, title, detail string, progress *float64) pluginJobRecord {
	now := time.Now().UTC()
	job := &pluginJobRecord{
		ID:        newID("job"),
		PluginID:  pluginID,
		ProjectID: projectID,
		ScopeID:   scopeID,
		Title:     title,
		Detail:    detail,
		Status:    "running",
		CreatedAt: now.Format(time.RFC3339),
		UpdatedAt: now.Format(time.RFC3339),
		StartedAt: now.Format(time.RFC3339),
		createdAt: now,
	}
	job.JobID = job.ID
	if progress != nil {
		job.Progress = normalizePluginJobProgress(*progress)
	}

	d.pluginJobsMu.Lock()
	d.ensurePluginJobMapsLocked()
	d.pluginJobs[job.ID] = job
	d.prunePluginJobsLocked()
	view := job.view()
	d.pluginJobsMu.Unlock()
	if d.store != nil {
		d.store.upsertPluginJob(view)
	}
	d.broadcastPluginJob(view)
	return view
}

// prunePluginJobsLocked drops the oldest terminal jobs once the retained
// window overflows; running jobs are never pruned.
func (d *cathedralDaemon) prunePluginJobsLocked() {
	if len(d.pluginJobs) <= pluginJobsMaxRetained {
		return
	}
	terminal := make([]*pluginJobRecord, 0)
	for _, job := range d.pluginJobs {
		if isTerminalPluginJobStatus(job.Status) {
			terminal = append(terminal, job)
		}
	}
	sort.Slice(terminal, func(i, j int) bool {
		return terminal[i].createdAt.Before(terminal[j].createdAt)
	})
	for len(d.pluginJobs) > pluginJobsMaxRetained && len(terminal) > 0 {
		delete(d.pluginJobs, terminal[0].ID)
		terminal = terminal[1:]
	}
}

func (d *cathedralDaemon) listPluginJobs(pluginID string) []pluginJobRecord {
	if d == nil {
		return []pluginJobRecord{}
	}
	d.pluginJobsMu.Lock()
	defer d.pluginJobsMu.Unlock()
	d.ensurePluginJobMapsLocked()
	jobs := make([]pluginJobRecord, 0, len(d.pluginJobs))
	for _, job := range d.pluginJobs {
		if pluginID == "" || job.PluginID == pluginID {
			jobs = append(jobs, job.view())
		}
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].CreatedAt != jobs[j].CreatedAt {
			return jobs[i].CreatedAt > jobs[j].CreatedAt
		}
		return jobs[i].ID > jobs[j].ID
	})
	return jobs
}

// ownedPluginJobLocked resolves a job under pluginJobsMu. found=false means
// no such job; owned=false means it belongs to a different plugin.
func (d *cathedralDaemon) ownedPluginJobLocked(pluginID, id string) (*pluginJobRecord, bool, bool) {
	job, ok := d.pluginJobs[id]
	if !ok {
		return nil, false, false
	}
	if pluginID != "" && job.PluginID != pluginID {
		return job, true, false
	}
	return job, true, true
}

func settlePluginJob(job *pluginJobRecord, status string, now time.Time) {
	job.Status = status
	job.UpdatedAt = now.Format(time.RFC3339)
	if isTerminalPluginJobStatus(status) {
		if job.finishedAt.IsZero() {
			job.finishedAt = now
			job.FinishedAt = now.Format(time.RFC3339)
		}
		if status == "done" {
			job.Progress = 100
		}
	}
}

// updatePluginJob applies one jobs/update mutation. An empty pluginID means
// the host itself (HTTP), which may touch any plugin's job.
func (d *cathedralDaemon) updatePluginJob(pluginID, id string, status *string, detail *string, progress *float64) (pluginJobRecord, bool, bool) {
	d.pluginJobsMu.Lock()
	d.ensurePluginJobMapsLocked()
	job, found, owned := d.ownedPluginJobLocked(pluginID, id)
	if !found || !owned {
		d.pluginJobsMu.Unlock()
		return pluginJobRecord{}, found, owned
	}
	if !isTerminalPluginJobStatus(job.Status) {
		now := time.Now().UTC()
		if detail != nil {
			job.Detail = *detail
		}
		if progress != nil {
			job.Progress = normalizePluginJobProgress(*progress)
		}
		if status != nil {
			settlePluginJob(job, *status, now)
		} else {
			job.UpdatedAt = now.Format(time.RFC3339)
		}
	}
	view := job.view()
	d.pluginJobsMu.Unlock()
	if d.store != nil {
		d.store.upsertPluginJob(view)
	}
	d.broadcastPluginJob(view)
	return view, true, true
}

func (d *cathedralDaemon) finishPluginJob(pluginID, id string, ok bool, detail, errText string) (pluginJobRecord, bool, bool) {
	d.pluginJobsMu.Lock()
	d.ensurePluginJobMapsLocked()
	job, found, owned := d.ownedPluginJobLocked(pluginID, id)
	if !found || !owned {
		d.pluginJobsMu.Unlock()
		return pluginJobRecord{}, found, owned
	}
	if !isTerminalPluginJobStatus(job.Status) {
		now := time.Now().UTC()
		if strings.TrimSpace(detail) != "" {
			job.Detail = detail
		}
		status := "done"
		if !ok {
			status = "failed"
			if strings.TrimSpace(errText) != "" {
				job.Error = errText
			}
		}
		settlePluginJob(job, status, now)
	}
	view := job.view()
	d.pluginJobsMu.Unlock()
	if d.store != nil {
		d.store.upsertPluginJob(view)
	}
	d.broadcastPluginJob(view)
	return view, true, true
}

func (d *cathedralDaemon) cancelPluginJob(pluginID, id string) (pluginJobRecord, bool, bool) {
	d.pluginJobsMu.Lock()
	d.ensurePluginJobMapsLocked()
	job, found, owned := d.ownedPluginJobLocked(pluginID, id)
	if !found || !owned {
		d.pluginJobsMu.Unlock()
		return pluginJobRecord{}, found, owned
	}
	if !isTerminalPluginJobStatus(job.Status) {
		settlePluginJob(job, "cancelled", time.Now().UTC())
	}
	view := job.view()
	d.pluginJobsMu.Unlock()
	if d.store != nil {
		d.store.upsertPluginJob(view)
	}
	d.broadcastPluginJob(view)
	return view, true, true
}

// cancelPluginArtifacts settles everything a stopped/exited plugin left
// behind: its running jobs are cancelled and its pending asks answered as
// cancelled, so no UI surface keeps a dead job spinning.
func (d *cathedralDaemon) cancelPluginArtifacts(pluginID string) {
	if d == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	for _, job := range d.listPluginJobs(pluginID) {
		if !isTerminalPluginJobStatus(job.Status) {
			_, _, _ = d.cancelPluginJob(pluginID, job.ID)
		}
	}
	d.cancelPluginAsksForPlugin(pluginID)
	d.cancelPluginGrantRequestsForPlugin(pluginID)
}

// --- jobs/* callbacks --------------------------------------------------------

type pluginJobStartParams struct {
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	ScopeID  string   `json:"scope_id"`
	Progress *float64 `json:"progress"`
}

type pluginJobUpdateParams struct {
	JobID    string   `json:"job_id"`
	ID       string   `json:"id"`
	Status   *string  `json:"status"`
	Detail   *string  `json:"detail"`
	Progress *float64 `json:"progress"`
}

func (in pluginJobUpdateParams) jobID() string {
	if id := strings.TrimSpace(in.JobID); id != "" {
		return id
	}
	return strings.TrimSpace(in.ID)
}

type pluginJobFinishParams struct {
	JobID     string  `json:"job_id"`
	ID        string  `json:"id"`
	Ok        *bool   `json:"ok"`
	Detail    *string `json:"detail"`
	Error     *string `json:"error"`
	ErrorText *string `json:"error_text"`
}

type pluginJobIDParams struct {
	JobID string `json:"job_id"`
	ID    string `json:"id"`
}

func (in pluginJobIDParams) jobID() string {
	if id := strings.TrimSpace(in.JobID); id != "" {
		return id
	}
	return strings.TrimSpace(in.ID)
}

func pluginJobErrText(in pluginJobFinishParams) string {
	if in.Error != nil && strings.TrimSpace(*in.Error) != "" {
		return *in.Error
	}
	if in.ErrorText != nil {
		return *in.ErrorText
	}
	return ""
}

func (p *pluginProcess) handlePluginJobs(method string, params json.RawMessage) (any, *pluginRPCError) {
	if p.daemon == nil {
		return nil, pluginRPCInternal(errors.New("plugin daemon is unavailable"))
	}
	switch method {
	case "jobs/start":
		var in pluginJobStartParams
		if len(params) > 0 {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, pluginRPCBadParams("invalid jobs/start params")
			}
		}
		title := strings.TrimSpace(in.Title)
		if title == "" {
			return nil, pluginRPCBadParams("title is required")
		}
		scopeID := strings.TrimSpace(in.ScopeID)
		if scopeID != "" {
			if _, rpcErr := p.ownedPluginScope(scopeID); rpcErr != nil {
				return nil, rpcErr
			}
		}
		job := p.daemon.createPluginJobWithScope(p.cfg.PluginID, p.cfg.ProjectID, scopeID, title, strings.TrimSpace(in.Detail), in.Progress)
		return map[string]any{"job_id": job.ID, "id": job.ID, "job": job}, nil
	case "jobs/list":
		return map[string]any{"jobs": p.daemon.listPluginJobs(p.cfg.PluginID)}, nil
	case "jobs/update":
		var in pluginJobUpdateParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid jobs/update params")
		}
		var status *string
		if in.Status != nil {
			normalized := normalizePluginJobStatus(*in.Status)
			if normalized == "" {
				return nil, pluginRPCBadParams("invalid job status: " + *in.Status)
			}
			status = &normalized
		}
		job, found, owned := p.daemon.updatePluginJob(p.cfg.PluginID, in.jobID(), status, in.Detail, in.Progress)
		if id := in.jobID(); id == "" {
			return nil, pluginRPCBadParams("job_id is required")
		} else if !found {
			return nil, pluginRPCBadParams("plugin job not found: " + id)
		} else if !owned {
			return nil, pluginRPCDenied("plugin job does not belong to this plugin: " + id)
		}
		return map[string]any{"ok": true, "job": job}, nil
	case "jobs/finish":
		var in pluginJobFinishParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid jobs/finish params")
		}
		paramsID := pluginJobIDParams{JobID: in.JobID, ID: in.ID}
		errText := pluginJobErrText(in)
		ok := strings.TrimSpace(errText) == ""
		if in.Ok != nil {
			ok = *in.Ok
		}
		detail := ""
		if in.Detail != nil {
			detail = *in.Detail
		}
		id := paramsID.jobID()
		if id == "" {
			return nil, pluginRPCBadParams("job_id is required")
		}
		job, found, owned := p.daemon.finishPluginJob(p.cfg.PluginID, id, ok, detail, errText)
		if !found {
			return nil, pluginRPCBadParams("plugin job not found: " + id)
		}
		if !owned {
			return nil, pluginRPCDenied("plugin job does not belong to this plugin: " + id)
		}
		return map[string]any{"ok": true, "job": job}, nil
	case "jobs/cancel":
		var in pluginJobIDParams
		if len(params) > 0 {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, pluginRPCBadParams("invalid jobs/cancel params")
			}
		}
		id := in.jobID()
		if id == "" {
			return nil, pluginRPCBadParams("job_id is required")
		}
		job, found, owned := p.daemon.cancelPluginJob(p.cfg.PluginID, id)
		if !found {
			return nil, pluginRPCBadParams("plugin job not found: " + id)
		}
		if !owned {
			return nil, pluginRPCDenied("plugin job does not belong to this plugin: " + id)
		}
		return map[string]any{"ok": true, "job": job}, nil
	default:
		return nil, &pluginRPCError{Code: -32601, Message: "unknown plugin method: " + method}
	}
}

// --- ui/ask ------------------------------------------------------------------

type pluginAskResult struct {
	Answered  bool   `json:"answered"`
	Cancelled bool   `json:"cancelled"`
	Value     string `json:"value"`
}

type pendingPluginAsk struct {
	ID           string
	PluginID     string
	ProjectID    string
	Title        string
	Message      string
	Kind         string
	Options      []string
	DefaultValue string
	TimeoutMS    int
	CreatedAt    string
	ch           chan pluginAskResult
}

type pluginAskParams struct {
	Title        string   `json:"title"`
	Message      string   `json:"message"`
	Kind         string   `json:"kind"`
	Options      []string `json:"options"`
	DefaultValue string   `json:"default_value"`
	TimeoutMS    int      `json:"timeout_ms"`
}

func (p *pluginProcess) handlePluginAsk(params json.RawMessage) (any, *pluginRPCError) {
	if p.daemon == nil {
		return nil, pluginRPCInternal(errors.New("plugin daemon is unavailable"))
	}
	var in pluginAskParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, pluginRPCBadParams("invalid ui/ask params")
		}
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, pluginRPCBadParams("title is required")
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		kind = "confirm"
	}
	if kind != "confirm" && kind != "text" && kind != "select" {
		return nil, pluginRPCBadParams("invalid ui/ask kind: " + in.Kind)
	}
	options := make([]string, 0, len(in.Options))
	for _, option := range in.Options {
		if trimmed := strings.TrimSpace(option); trimmed != "" {
			options = append(options, trimmed)
		}
	}
	if kind == "select" && len(options) == 0 {
		return nil, pluginRPCBadParams("ui/ask select requires options")
	}
	defaultValue := in.DefaultValue
	if kind == "select" {
		found := false
		for _, option := range options {
			if option == defaultValue {
				found = true
				break
			}
		}
		if !found {
			defaultValue = options[0]
		}
	}
	timeoutMS := clampPluginAskTimeoutMS(in.TimeoutMS)
	ask := &pendingPluginAsk{
		ID:           newID("ask"),
		PluginID:     p.cfg.PluginID,
		ProjectID:    p.cfg.ProjectID,
		Title:        title,
		Message:      in.Message,
		Kind:         kind,
		Options:      options,
		DefaultValue: defaultValue,
		TimeoutMS:    timeoutMS,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		ch:           make(chan pluginAskResult, 1),
	}
	result := p.daemon.awaitPluginAsk(p, ask, time.Duration(timeoutMS)*time.Millisecond)
	return map[string]any{
		"answered":  result.Answered,
		"cancelled": result.Cancelled,
		"value":     result.Value,
	}, nil
}

func (p *pluginProcess) doneChan() chan struct{} {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done
}

func (d *cathedralDaemon) claimPluginAsk(id string, ask *pendingPluginAsk) bool {
	d.pluginAsksMu.Lock()
	defer d.pluginAsksMu.Unlock()
	d.ensurePluginJobMapsLocked()
	if d.pluginAsks[id] != ask {
		return false
	}
	delete(d.pluginAsks, id)
	return true
}

func (d *cathedralDaemon) broadcastPluginAskResolved(ask *pendingPluginAsk, reason string) {
	if d == nil || d.hub == nil || ask == nil {
		return
	}
	d.hub.broadcast(map[string]any{
		"type":      "plugin_ask_resolved",
		"ask_id":    ask.ID,
		"plugin_id": ask.PluginID,
		"reason":    reason,
	})
}

// awaitPluginAsk registers the ask, announces it, and blocks until the UI
// answers, the timeout expires, or the owning plugin process stops.
func (d *cathedralDaemon) awaitPluginAsk(p *pluginProcess, ask *pendingPluginAsk, timeout time.Duration) pluginAskResult {
	d.pluginAsksMu.Lock()
	d.ensurePluginJobMapsLocked()
	d.pluginAsks[ask.ID] = ask
	d.pluginAsksMu.Unlock()

	options := ask.Options
	if options == nil {
		options = []string{}
	}
	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type":          "plugin_ask_requested",
			"ask_id":        ask.ID,
			"plugin_id":     ask.PluginID,
			"project_id":    ask.ProjectID,
			"title":         ask.Title,
			"message":       ask.Message,
			"kind":          ask.Kind,
			"options":       options,
			"default_value": ask.DefaultValue,
			"timeout_ms":    ask.TimeoutMS,
		})
	}

	cancelledResult := pluginAskResult{Answered: false, Cancelled: true, Value: ""}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	done := p.doneChan()
	for {
		select {
		case result := <-ask.ch:
			return result
		case <-timer.C:
			if d.claimPluginAsk(ask.ID, ask) {
				d.broadcastPluginAskResolved(ask, "timeout")
				return cancelledResult
			}
			return <-ask.ch
		case <-done:
			if d.claimPluginAsk(ask.ID, ask) {
				d.broadcastPluginAskResolved(ask, "cancelled")
				return cancelledResult
			}
			return <-ask.ch
		}
	}
}

// resolvePluginAsk delivers the user's answer to the waiting ui/ask call.
// The row is removed under the lock first, so a second answer (or a late
// click after a timeout) reports not-found instead of resolving twice.
func (d *cathedralDaemon) resolvePluginAsk(id string, cancelled bool, value string) (pluginAskResult, bool) {
	if d == nil {
		return pluginAskResult{}, false
	}
	d.pluginAsksMu.Lock()
	d.ensurePluginJobMapsLocked()
	ask, ok := d.pluginAsks[id]
	if ok {
		delete(d.pluginAsks, id)
	}
	d.pluginAsksMu.Unlock()
	if !ok {
		return pluginAskResult{}, false
	}
	result := pluginAskResult{Answered: !cancelled, Cancelled: cancelled, Value: value}
	if cancelled {
		result.Value = ""
	}
	select {
	case ask.ch <- result:
	default:
	}
	reason := "answered"
	if cancelled {
		reason = "cancelled"
	}
	d.broadcastPluginAskResolved(ask, reason)
	return result, true
}

func (d *cathedralDaemon) cancelPluginAsksForPlugin(pluginID string) {
	if d == nil {
		return
	}
	d.pluginAsksMu.Lock()
	d.ensurePluginJobMapsLocked()
	ids := make([]string, 0)
	for id, ask := range d.pluginAsks {
		if ask.PluginID == pluginID {
			ids = append(ids, id)
		}
	}
	d.pluginAsksMu.Unlock()
	for _, id := range ids {
		_, _ = d.resolvePluginAsk(id, true, "")
	}
}

// --- HTTP FFI anchors (used from Ffi.fl / Api routing in Server.fl) ---------

func ffiListPluginJobs(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	body, err := json.Marshal(map[string]any{"jobs": d.listPluginJobs("")})
	if err != nil {
		return flickrt.Err("not_found: plugin jobs are unavailable")
	}
	return string(body)
}

func ffiCancelPluginJob(_ *flickrt.Fiber, daemonVal, idVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	job, found, _ := d.cancelPluginJob("", strings.TrimSpace(flickrt.AsString(idVal)))
	if !found {
		return nil, errors.New("not_found: plugin job not found")
	}
	body, err := json.Marshal(map[string]any{"ok": true, "job": job})
	if err != nil {
		return nil, err
	}
	return string(body), nil
}

func ffiResolvePluginAsk(_ *flickrt.Fiber, daemonVal, idVal, bodyVal flickrt.Value) (flickrt.Value, error) {
	d, ok := lookupDaemon(daemonVal)
	if !ok {
		return nil, errors.New("cathedral: unknown daemon handle")
	}
	var body struct {
		Cancelled *bool  `json:"cancelled"`
		Value     string `json:"value"`
	}
	raw := strings.TrimSpace(flickrt.AsString(bodyVal))
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			return nil, errors.New("bad_request: invalid json body")
		}
	}
	cancelled := body.Cancelled != nil && *body.Cancelled
	result, found := d.resolvePluginAsk(strings.TrimSpace(flickrt.AsString(idVal)), cancelled, body.Value)
	if !found {
		return nil, errors.New("not_found: plugin ask not found")
	}
	out, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return string(out), nil
}
