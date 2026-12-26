package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"flick.app/flickrt"
)

// ============================================================================
// Plugin background jobs (`jobs/*`) and the `ui/ask` host callback
// ============================================================================
//
// Portable job logic (schema, normalization, state transitions, pruning,
// JSON views, `jobs/*` and `ui/ask` validation) lives in `PluginJobsLogic.fl`.
// This file keeps the Go runtime seams: the in-memory job/ask maps, mutexes,
// hub broadcasts, blocking `ui/ask` channel waits tied to process lifecycle,
// and the HTTP FFI anchors.
//
// This file is anchored in the Flick build by the used foreign declarations
// `list_plugin_jobs` / `cancel_plugin_job` / `resolve_plugin_ask` in Ffi.fl.

const (
	pluginAskCapability       = "ui_ask"
	pluginAskDefaultTimeoutMS = 60000
	pluginAskMinTimeoutMS     = 5000
	pluginAskMaxTimeoutMS     = 120000
	pluginJobsMaxRetained     = 200
)

func clampPluginAskTimeoutMS(ms int) int {
	return int(F_Cathedral_Core_PluginJobsLogic__clamp_ask_timeout_ms(flickBridgeFiber(), int32(ms)))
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
}

func isTerminalPluginJobStatus(status string) bool {
	return F_Cathedral_Core_PluginJobsLogic__is_terminal_job_status(flickBridgeFiber(), status)
}

// normalizePluginJobStatus maps plugin spellings onto the host vocabulary;
// "" reports an unknown status.
func normalizePluginJobStatus(raw string) string {
	return F_Cathedral_Core_PluginJobsLogic__normalize_job_status(flickBridgeFiber(), raw)
}

// normalizePluginJobProgress accepts a percentage (0-100) or a fraction
// (0-1, scaled to a percentage) and clamps it into [0, 100].
func normalizePluginJobProgress(v float64) float64 {
	return F_Cathedral_Core_PluginJobsLogic__normalize_job_progress(flickBridgeFiber(), v)
}

func pluginJobView(job pluginJobRecord) pluginJobRecord {
	encoded, err := json.Marshal(job)
	if err != nil {
		return job
	}
	now := time.Now().UTC().Format(time.RFC3339)
	raw := F_Cathedral_Core_PluginJobsLogic__job_view_json(flickBridgeFiber(), string(encoded), now)
	var out pluginJobRecord
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return job
	}
	return out
}

func (s *sqliteStore) ensurePluginJobsSchema() {
	if s == nil || s.db == nil {
		return
	}
	s.pluginJobsOnce.Do(func() {
		_ = F_Cathedral_Core_PluginJobsLogic__ensure_jobs_schema(flickBridgeFiber(), flickStoreHandle(s))
	})
}

func (s *sqliteStore) upsertPluginJob(job pluginJobRecord) {
	if s == nil || s.db == nil {
		return
	}
	s.ensurePluginJobsSchema()
	encoded, err := json.Marshal(job)
	if err != nil {
		return
	}
	_ = F_Cathedral_Core_PluginJobsLogic__upsert_job_json(flickBridgeFiber(), flickStoreHandle(s), string(encoded))
}

func (d *cathedralDaemon) loadPluginJobsLocked() {
	if d.pluginJobsLoaded || d.store == nil || d.store.db == nil {
		return
	}
	d.pluginJobsLoaded = true
	d.store.ensurePluginJobsSchema()
	raw := F_Cathedral_Core_PluginJobsLogic__load_jobs_json(flickBridgeFiber(), flickStoreHandle(d.store), int32(pluginJobsMaxRetained))
	var loaded []pluginJobRecord
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		return
	}
	for _, job := range loaded {
		job.JobID = job.ID
		if _, exists := d.pluginJobs[job.ID]; !exists {
			copy := job
			d.pluginJobs[job.ID] = &copy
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
	}
	job.JobID = job.ID
	if progress != nil {
		job.Progress = normalizePluginJobProgress(*progress)
	}

	d.pluginJobsMu.Lock()
	d.ensurePluginJobMapsLocked()
	d.pluginJobs[job.ID] = job
	d.prunePluginJobsLocked()
	view := pluginJobView(*job)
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
	jobs := make([]pluginJobRecord, 0, len(d.pluginJobs))
	for _, job := range d.pluginJobs {
		jobs = append(jobs, *job)
	}
	encoded, err := json.Marshal(jobs)
	if err != nil {
		return
	}
	raw := F_Cathedral_Core_PluginJobsLogic__prune_job_ids_json(flickBridgeFiber(), string(encoded), int32(pluginJobsMaxRetained))
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return
	}
	for _, id := range ids {
		delete(d.pluginJobs, id)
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
			jobs = append(jobs, pluginJobView(*job))
		}
	}
	sortPluginJobs(jobs)
	return jobs
}

func sortPluginJobs(jobs []pluginJobRecord) {
	for i := 0; i < len(jobs); i++ {
		for j := i + 1; j < len(jobs); j++ {
			if jobs[j].CreatedAt > jobs[i].CreatedAt ||
				(jobs[j].CreatedAt == jobs[i].CreatedAt && jobs[j].ID > jobs[i].ID) {
				jobs[i], jobs[j] = jobs[j], jobs[i]
			}
		}
	}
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
	jobJSON, _ := json.Marshal(*job)
	updateJSON, _ := json.Marshal(struct {
		Status   *string  `json:"status,omitempty"`
		Detail   *string  `json:"detail,omitempty"`
		Progress *float64 `json:"progress,omitempty"`
	}{Status: status, Detail: detail, Progress: progress})
	now := time.Now().UTC().Format(time.RFC3339)
	raw := F_Cathedral_Core_PluginJobsLogic__update_job_json(flickBridgeFiber(), string(jobJSON), string(updateJSON), now)
	var updated pluginJobRecord
	if err := json.Unmarshal([]byte(raw), &updated); err == nil {
		*job = updated
	}
	view := *job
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
	jobJSON, _ := json.Marshal(*job)
	now := time.Now().UTC().Format(time.RFC3339)
	payload, _ := json.Marshal(map[string]any{
		"ok":         ok,
		"detail":     detail,
		"error_text": errText,
		"now":        now,
	})
	raw := F_Cathedral_Core_PluginJobsLogic__finish_job_json(flickBridgeFiber(), string(jobJSON), string(payload))
	var updated pluginJobRecord
	if err := json.Unmarshal([]byte(raw), &updated); err == nil {
		*job = updated
	}
	view := *job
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
	jobJSON, _ := json.Marshal(*job)
	now := time.Now().UTC().Format(time.RFC3339)
	raw := F_Cathedral_Core_PluginJobsLogic__cancel_job_json(flickBridgeFiber(), string(jobJSON), now)
	var updated pluginJobRecord
	if err := json.Unmarshal([]byte(raw), &updated); err == nil {
		*job = updated
	}
	view := *job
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

type jobBridgeResponse struct {
	OK      bool            `json:"ok"`
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Action  string          `json:"action"`
	Data    json.RawMessage `json:"data"`
}

func (p *pluginProcess) handlePluginJobs(method string, params json.RawMessage) (any, *pluginRPCError) {
	if p.daemon == nil {
		return nil, pluginRPCInternal(errors.New("plugin daemon is unavailable"))
	}
	trimmedParams := strings.TrimSpace(string(params))
	if trimmedParams == "" && (method == "jobs/update" || method == "jobs/finish") {
		return nil, pluginRPCBadParams("invalid " + method + " params")
	}
	if trimmedParams == "" {
		trimmedParams = "{}"
	}
	payload, _ := json.Marshal(map[string]any{
		"plugin_id":  p.cfg.PluginID,
		"project_id": p.cfg.ProjectID,
		"method":     method,
		"params":     json.RawMessage(trimmedParams),
	})
	raw := F_Cathedral_Core_PluginJobsLogic__prepare_job_rpc(flickBridgeFiber(), flickStoreHandle(p.daemon.store), string(payload))
	var res jobBridgeResponse
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, pluginRPCInternal(err)
	}
	if !res.OK {
		return nil, &pluginRPCError{Code: res.Code, Message: res.Message}
	}
	switch res.Action {
	case "list":
		return map[string]any{"jobs": p.daemon.listPluginJobs(p.cfg.PluginID)}, nil
	case "start":
		var in struct {
			ScopeID  string   `json:"scope_id"`
			Title    string   `json:"title"`
			Detail   string   `json:"detail"`
			Progress *float64 `json:"progress"`
		}
		if err := json.Unmarshal(res.Data, &in); err != nil {
			return nil, pluginRPCInternal(err)
		}
		job := p.daemon.createPluginJobWithScope(p.cfg.PluginID, p.cfg.ProjectID, in.ScopeID, in.Title, in.Detail, in.Progress)
		return map[string]any{"job_id": job.ID, "id": job.ID, "job": job}, nil
	case "update":
		var in struct {
			JobID    string   `json:"job_id"`
			Status   *string  `json:"status"`
			Detail   *string  `json:"detail"`
			Progress *float64 `json:"progress"`
		}
		if err := json.Unmarshal(res.Data, &in); err != nil {
			return nil, pluginRPCInternal(err)
		}
		job, found, owned := p.daemon.updatePluginJob(p.cfg.PluginID, in.JobID, in.Status, in.Detail, in.Progress)
		if in.JobID == "" {
			return nil, pluginRPCBadParams("job_id is required")
		} else if !found {
			return nil, pluginRPCBadParams("plugin job not found: " + in.JobID)
		} else if !owned {
			return nil, pluginRPCDenied("plugin job does not belong to this plugin: " + in.JobID)
		}
		return map[string]any{"ok": true, "job": job}, nil
	case "finish":
		var in struct {
			JobID     string `json:"job_id"`
			OK        bool   `json:"ok"`
			Detail    string `json:"detail"`
			ErrorText string `json:"error_text"`
		}
		if err := json.Unmarshal(res.Data, &in); err != nil {
			return nil, pluginRPCInternal(err)
		}
		job, found, owned := p.daemon.finishPluginJob(p.cfg.PluginID, in.JobID, in.OK, in.Detail, in.ErrorText)
		if !found {
			return nil, pluginRPCBadParams("plugin job not found: " + in.JobID)
		}
		if !owned {
			return nil, pluginRPCDenied("plugin job does not belong to this plugin: " + in.JobID)
		}
		return map[string]any{"ok": true, "job": job}, nil
	case "cancel":
		var in struct {
			JobID string `json:"job_id"`
		}
		if err := json.Unmarshal(res.Data, &in); err != nil {
			return nil, pluginRPCInternal(err)
		}
		job, found, owned := p.daemon.cancelPluginJob(p.cfg.PluginID, in.JobID)
		if !found {
			return nil, pluginRPCBadParams("plugin job not found: " + in.JobID)
		}
		if !owned {
			return nil, pluginRPCDenied("plugin job does not belong to this plugin: " + in.JobID)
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

func (p *pluginProcess) handlePluginAsk(params json.RawMessage) (any, *pluginRPCError) {
	if p.daemon == nil {
		return nil, pluginRPCInternal(errors.New("plugin daemon is unavailable"))
	}
	trimmed := strings.TrimSpace(string(params))
	if trimmed == "" {
		trimmed = "{}"
	}
	raw := F_Cathedral_Core_PluginJobsLogic__parse_ask_params(flickBridgeFiber(), trimmed)
	var res struct {
		OK           bool     `json:"ok"`
		Code         int      `json:"code"`
		Message      string   `json:"message"`
		Title        string   `json:"title"`
		AskMessage   string   `json:"message_text"`
		Kind         string   `json:"kind"`
		Options      []string `json:"options"`
		DefaultValue string   `json:"default_value"`
		TimeoutMS    int      `json:"timeout_ms"`
		Body         string   `json:"body"`
	}
	// The response uses `message` for both errors and the ask message; decode
	// twice through a generic map so both survive.
	var generic map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &generic); err != nil {
		return nil, pluginRPCInternal(err)
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, pluginRPCInternal(err)
	}
	if !res.OK {
		code := res.Code
		if code == 0 {
			code = -32602
		}
		return nil, &pluginRPCError{Code: code, Message: res.Message}
	}
	_ = json.Unmarshal(generic["message"], &res.AskMessage)
	timeoutMS := res.TimeoutMS
	ask := &pendingPluginAsk{
		ID:           newID("ask"),
		PluginID:     p.cfg.PluginID,
		ProjectID:    p.cfg.ProjectID,
		Title:        res.Title,
		Message:      res.AskMessage,
		Kind:         res.Kind,
		Options:      res.Options,
		DefaultValue: res.DefaultValue,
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
