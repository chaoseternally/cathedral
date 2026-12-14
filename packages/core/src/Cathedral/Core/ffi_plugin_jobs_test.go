package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func pluginJobsTestProcess(t *testing.T, pluginID string, capabilities []string) (*pluginProcess, *cathedralDaemon) {
	t.Helper()
	d, _, _ := newCronTestDaemon(t)
	d.plugins = newPluginPool(d)
	proc := &pluginProcess{
		daemon: d,
		cfg: pluginLaunchConfig{
			PluginID:     pluginID,
			ProjectID:    "proj_1",
			Capabilities: capabilities,
		},
	}
	return proc, d
}

func decodePluginCallback(t *testing.T, result any, rpcErr *pluginRPCError) map[string]any {
	t.Helper()
	if rpcErr != nil {
		t.Fatalf("callback error %d: %s", rpcErr.Code, rpcErr.Message)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode callback result %s: %v", raw, err)
	}
	return out
}

func callbackJob(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	job, ok := out["job"].(map[string]any)
	if !ok {
		t.Fatalf("result = %v, want a job object", out)
	}
	return job
}

func TestPluginJobsLifecycle(t *testing.T) {
	proc, d := pluginJobsTestProcess(t, "demo-plugin", nil)

	// jobs/start requires a title.
	if _, rpcErr := proc.handleCallback("jobs/start", json.RawMessage(`{"detail":"x"}`)); rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("start without title err=%v, want -32602", rpcErr)
	}

	result, rpcErr := proc.handleCallback("jobs/start", json.RawMessage(
		`{"title":"Index workspace","detail":"scanning","progress":10}`))
	started := decodePluginCallback(t, result, rpcErr)
	jobID, _ := started["job_id"].(string)
	if jobID == "" {
		t.Fatalf("start result = %v, want a job_id", started)
	}
	if got := callbackJob(t, started); got["status"] != "running" || got["progress"] != float64(10) || got["plugin_id"] != "demo-plugin" {
		t.Fatalf("started job = %v, want running/10/demo-plugin", got)
	}

	// jobs/update: fractional progress scales to a percentage, detail applies.
	result, rpcErr = proc.handleCallback("jobs/update", json.RawMessage(
		`{"job_id":"`+jobID+`","status":"running","detail":"halfway","progress":0.5}`))
	updated := callbackJob(t, decodePluginCallback(t, result, rpcErr))
	if updated["progress"] != float64(50) || updated["detail"] != "halfway" {
		t.Fatalf("updated job = %v, want progress 50 and the new detail", updated)
	}

	// Unknown status and unknown job are params errors.
	if _, rpcErr := proc.handleCallback("jobs/update", json.RawMessage(`{"job_id":"`+jobID+`","status":"bogus"}`)); rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("update bogus status err=%v, want -32602", rpcErr)
	}
	if _, rpcErr := proc.handleCallback("jobs/update", json.RawMessage(`{"job_id":"job_missing","progress":1}`)); rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("update missing job err=%v, want -32602", rpcErr)
	}

	// jobs/list is scoped to the owning plugin.
	result, rpcErr = proc.handleCallback("jobs/list", json.RawMessage(`{}`))
	listed := decodePluginCallback(t, result, rpcErr)
	if jobs, ok := listed["jobs"].([]any); !ok || len(jobs) != 1 {
		t.Fatalf("list = %v, want exactly one job", listed)
	}
	other, _ := pluginJobsTestProcess(t, "other-plugin", nil)
	other.daemon = d
	other.cfg.ProjectID = "proj_1"
	result, rpcErr = other.handleCallback("jobs/list", json.RawMessage(`{}`))
	if jobs, ok := decodePluginCallback(t, result, rpcErr)["jobs"].([]any); !ok || len(jobs) != 0 {
		t.Fatalf("other plugin list = %v, want no jobs", result)
	}

	// jobs/finish settles the job; a later update cannot revive it.
	result, rpcErr = proc.handleCallback("jobs/finish", json.RawMessage(`{"job_id":"`+jobID+`","ok":true,"detail":"indexed"}`))
	finished := callbackJob(t, decodePluginCallback(t, result, rpcErr))
	if finished["status"] != "done" || finished["finished_at"] == "" || finished["progress"] != float64(100) {
		t.Fatalf("finished job = %v, want done/100 with finished_at", finished)
	}
	result, rpcErr = proc.handleCallback("jobs/update", json.RawMessage(`{"job_id":"`+jobID+`","status":"running","progress":1}`))
	if revived := callbackJob(t, decodePluginCallback(t, result, rpcErr)); revived["status"] != "done" {
		t.Fatalf("job after late update = %v, want still done", revived)
	}

	// A failed finish records the error text.
	result, rpcErr = proc.handleCallback("jobs/start", json.RawMessage(`{"title":"Flaky"}`))
	flakyID, _ := decodePluginCallback(t, result, rpcErr)["job_id"].(string)
	result, rpcErr = proc.handleCallback("jobs/finish", json.RawMessage(`{"job_id":"`+flakyID+`","ok":false,"error":"boom"}`))
	failed := callbackJob(t, decodePluginCallback(t, result, rpcErr))
	if failed["status"] != "failed" || failed["error"] != "boom" {
		t.Fatalf("failed job = %v, want failed with error boom", failed)
	}
}

func TestPluginJobsCancelAndOwnership(t *testing.T) {
	proc, d := pluginJobsTestProcess(t, "owner-plugin", nil)
	result, rpcErr := proc.handleCallback("jobs/start", json.RawMessage(`{"title":"Long task"}`))
	jobID, _ := decodePluginCallback(t, result, rpcErr)["job_id"].(string)

	// Another plugin cannot update, finish or cancel this job.
	stranger, _ := pluginJobsTestProcess(t, "stranger-plugin", nil)
	stranger.daemon = d
	attempts := map[string]string{
		"jobs/update": `{"job_id":"` + jobID + `","progress":90}`,
		"jobs/finish": `{"job_id":"` + jobID + `","ok":true}`,
		"jobs/cancel": `{"job_id":"` + jobID + `"}`,
	}
	for method, body := range attempts {
		result, rpcErr := stranger.handleCallback(method, json.RawMessage(body))
		if result != nil || rpcErr == nil || rpcErr.Code != -32001 {
			t.Fatalf("%s by stranger result=%v err=%v, want -32001", method, result, rpcErr)
		}
	}

	// The host-side cancel (empty owner) can stop any plugin's job, and the
	// owning plugin can cancel its own too.
	result, rpcErr = proc.handleCallback("jobs/start", json.RawMessage(`{"title":"Second"}`))
	secondID, _ := decodePluginCallback(t, result, rpcErr)["job_id"].(string)
	job, found, owned := d.cancelPluginJob("", secondID)
	if !found || !owned || job.Status != "cancelled" || job.FinishedAt == "" {
		t.Fatalf("host cancel = %+v found=%v owned=%v, want cancelled", job, found, owned)
	}
	result, rpcErr = proc.handleCallback("jobs/cancel", json.RawMessage(`{"job_id":"`+jobID+`"}`))
	cancelled := callbackJob(t, decodePluginCallback(t, result, rpcErr))
	if cancelled["status"] != "cancelled" {
		t.Fatalf("owner cancel = %v, want cancelled", cancelled)
	}

	if _, rpcErr := proc.handleCallback("jobs/cancel", json.RawMessage(`{"job_id":"job_missing"}`)); rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("cancel missing job err=%v, want -32602", rpcErr)
	}
}

func TestPluginJobsProgressNormalization(t *testing.T) {
	cases := map[float64]float64{
		-5:   0,
		0:    0,
		0.25: 25,
		1:    100,
		42:   42,
		150:  100,
	}
	for in, want := range cases {
		if got := normalizePluginJobProgress(in); got != want {
			t.Fatalf("normalizePluginJobProgress(%v) = %v, want %v", in, got, want)
		}
	}
	if got := normalizePluginJobStatus("Succeeded"); got != "done" {
		t.Fatalf("normalizePluginJobStatus(Succeeded) = %q, want done", got)
	}
	if got := normalizePluginJobStatus("bogus"); got != "" {
		t.Fatalf("normalizePluginJobStatus(bogus) = %q, want empty", got)
	}
}

func TestPluginAskCapabilityGate(t *testing.T) {
	proc, _ := pluginJobsTestProcess(t, "demo-plugin", []string{"fs_read"})
	result, rpcErr := proc.handleCallback("ui/ask", json.RawMessage(`{"title":"Proceed?"}`))
	if result != nil || rpcErr == nil || rpcErr.Code != -32001 {
		t.Fatalf("ui/ask without capability result=%v err=%v, want -32001", result, rpcErr)
	}
	if !strings.Contains(rpcErr.Message, "ui_ask") {
		t.Fatalf("ui/ask denial = %q, want it to name ui_ask", rpcErr.Message)
	}
}

func TestPluginAskValidationAndTimeoutClamp(t *testing.T) {
	proc, _ := pluginJobsTestProcess(t, "demo-plugin", []string{"ui_ask"})
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing title", `{}`, "title is required"},
		{"blank title", `{"title":"  "}`, "title is required"},
		{"bad kind", `{"title":"x","kind":"slider"}`, "kind"},
		{"select without options", `{"title":"x","kind":"select"}`, "options"},
	}
	for _, tc := range cases {
		result, rpcErr := proc.handleCallback("ui/ask", json.RawMessage(tc.body))
		if result != nil || rpcErr == nil || rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, tc.want) {
			t.Fatalf("%s: result=%v err=%v, want -32602 containing %q", tc.name, result, rpcErr, tc.want)
		}
	}
	clamps := map[int]int{
		0:      pluginAskDefaultTimeoutMS,
		1:      pluginAskMinTimeoutMS,
		4999:   pluginAskMinTimeoutMS,
		30000:  30000,
		120000: pluginAskMaxTimeoutMS,
		999999: pluginAskMaxTimeoutMS,
	}
	for in, want := range clamps {
		if got := clampPluginAskTimeoutMS(in); got != want {
			t.Fatalf("clampPluginAskTimeoutMS(%d) = %d, want %d", in, got, want)
		}
	}
}

func runPluginAskAsync(proc *pluginProcess, d *cathedralDaemon, ask *pendingPluginAsk, timeout time.Duration) chan pluginAskResult {
	out := make(chan pluginAskResult, 1)
	go func() { out <- d.awaitPluginAsk(proc, ask, timeout) }()
	return out
}

func waitForAsk(t *testing.T, d *cathedralDaemon, askID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		d.pluginAsksMu.Lock()
		_, ok := d.pluginAsks[askID]
		d.pluginAsksMu.Unlock()
		if ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("ask %s was never registered", askID)
}

func TestPluginAskAnswerCancelAndTimeout(t *testing.T) {
	proc, d := pluginJobsTestProcess(t, "demo-plugin", []string{"ui_ask"})
	newAsk := func(title string) *pendingPluginAsk {
		return &pendingPluginAsk{
			ID: newID("ask"), PluginID: "demo-plugin", Title: title, Kind: "text",
			ch: make(chan pluginAskResult, 1),
		}
	}

	// Answered: the HTTP-side resolve unblocks the waiting call exactly once.
	ask := newAsk("Name?")
	reply := runPluginAskAsync(proc, d, ask, time.Minute)
	waitForAsk(t, d, ask.ID)
	result, found := d.resolvePluginAsk(ask.ID, false, "Ada")
	if !found || result != (pluginAskResult{Answered: true, Cancelled: false, Value: "Ada"}) {
		t.Fatalf("resolve = %+v found=%v, want answered Ada", result, found)
	}
	if got := <-reply; got.Value != "Ada" || !got.Answered || got.Cancelled {
		t.Fatalf("waiting ask got %+v, want answered Ada", got)
	}
	if _, found := d.resolvePluginAsk(ask.ID, false, "again"); found {
		t.Fatal("second resolve of the same ask succeeded, want not-found")
	}

	// Cancelled by the user.
	ask = newAsk("Sure?")
	reply = runPluginAskAsync(proc, d, ask, time.Minute)
	waitForAsk(t, d, ask.ID)
	if _, found := d.resolvePluginAsk(ask.ID, true, "ignored"); !found {
		t.Fatal("cancel resolve reported not-found")
	}
	if got := <-reply; got.Answered || !got.Cancelled || got.Value != "" {
		t.Fatalf("cancelled ask got %+v, want cancelled with empty value", got)
	}

	// Timeout (short-circuited through the await helper's own deadline).
	ask = newAsk("Quick?")
	reply = runPluginAskAsync(proc, d, ask, 30*time.Millisecond)
	if got := <-reply; got.Answered || !got.Cancelled {
		t.Fatalf("timed-out ask got %+v, want cancelled", got)
	}
	if _, found := d.resolvePluginAsk(ask.ID, false, "late"); found {
		t.Fatal("late answer after timeout succeeded, want not-found")
	}

	// Plugin stop cancels the pending ask.
	ask = newAsk("Stop?")
	reply = runPluginAskAsync(proc, d, ask, time.Minute)
	waitForAsk(t, d, ask.ID)
	d.cancelPluginAsksForPlugin("demo-plugin")
	if got := <-reply; got.Answered || !got.Cancelled {
		t.Fatalf("ask on plugin stop got %+v, want cancelled", got)
	}
}

func TestPluginAskThroughCallback(t *testing.T) {
	proc, d := pluginJobsTestProcess(t, "demo-plugin", []string{"ui_ask"})
	proc.cfg.Capabilities = []string{"ui_ask"}

	type reply struct {
		result any
		rpcErr *pluginRPCError
	}
	done := make(chan reply, 1)
	go func() {
		result, rpcErr := proc.handleCallback("ui/ask", json.RawMessage(
			`{"title":"Pick one","kind":"select","options":["a","b"],"timeout_ms":120000}`))
		done <- reply{result, rpcErr}
	}()

	// The ask registers with the select default resolved to the first option.
	deadline := time.Now().Add(5 * time.Second)
	var ask *pendingPluginAsk
	for time.Now().Before(deadline) {
		d.pluginAsksMu.Lock()
		for _, pending := range d.pluginAsks {
			ask = pending
		}
		d.pluginAsksMu.Unlock()
		if ask != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ask == nil {
		t.Fatal("ui/ask callback never registered a pending ask")
	}
	if ask.Kind != "select" || ask.DefaultValue != "a" || ask.TimeoutMS != pluginAskMaxTimeoutMS {
		t.Fatalf("registered ask = %+v, want select/a/120000", ask)
	}
	if _, found := d.resolvePluginAsk(ask.ID, false, "b"); !found {
		t.Fatal("resolve via registry reported not-found")
	}
	select {
	case got := <-done:
		out := decodePluginCallback(t, got.result, got.rpcErr)
		if out["answered"] != true || out["cancelled"] != false || out["value"] != "b" {
			t.Fatalf("ui/ask answer = %v, want answered b", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ui/ask callback never returned after resolve")
	}
}

func TestPluginStopCancelsJobsAndAsks(t *testing.T) {
	proc, d := pluginJobsTestProcess(t, "demo-plugin", nil)
	result, rpcErr := proc.handleCallback("jobs/start", json.RawMessage(`{"title":"Orphan"}`))
	jobID, _ := decodePluginCallback(t, result, rpcErr)["job_id"].(string)

	ask := &pendingPluginAsk{
		ID: newID("ask"), PluginID: "demo-plugin", Kind: "confirm",
		ch: make(chan pluginAskResult, 1),
	}
	reply := runPluginAskAsync(proc, d, ask, time.Minute)
	waitForAsk(t, d, ask.ID)

	d.cancelPluginArtifacts("demo-plugin")

	if got := <-reply; !got.Cancelled || got.Answered {
		t.Fatalf("ask after artifact cancel = %+v, want cancelled", got)
	}
	jobs := d.listPluginJobs("demo-plugin")
	if len(jobs) != 1 || jobs[0].ID != jobID || jobs[0].Status != "cancelled" {
		t.Fatalf("jobs after artifact cancel = %+v, want the job cancelled", jobs)
	}
}
