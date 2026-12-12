package main

import (
	"math"
	"testing"
)

const agyUsageJSONSample = `{"status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t19%\t2026-12-12T21:55:29Z\n","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.18820136785507202,"reset_time":"2026-12-12T21:55:29Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":1,"reset_time":"2026-12-12T20:20:44Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.5},{"id":"3p-5h","window":"5h","remaining_fraction":0,"disabled":true}]}]}}}`

func TestParseAntigravityUsageStructured(t *testing.T) {
	res := quotaProviderUsage{Windows: []quotaWindow{}}
	parseAntigravityUsage(agyUsageJSONSample, &res)
	if res.Status != "ready" {
		t.Fatalf("status = %q, want ready (message %q)", res.Status, res.Message)
	}
	if len(res.Windows) != 3 {
		t.Fatalf("windows = %d, want 3 (disabled bucket skipped): %+v", len(res.Windows), res.Windows)
	}
	byID := map[string]quotaWindow{}
	for _, w := range res.Windows {
		byID[w.ID] = w
	}
	gw := byID["gemini-weekly"]
	if gw.Label != "Gemini · Неделя" || gw.PeriodSeconds != 7*24*3600 {
		t.Errorf("gemini-weekly = %+v", gw)
	}
	if math.Abs(gw.RemainingPercent-18.820136785507202) > 1e-9 {
		t.Errorf("gemini-weekly remaining = %v, want ~18.82", gw.RemainingPercent)
	}
	if gw.ResetsAt != parseAntigravityResetTime("2026-12-12T21:55:29Z") || gw.ResetsAt == 0 {
		t.Errorf("gemini-weekly resets_at = %d", gw.ResetsAt)
	}
	if got := byID["3p-weekly"]; got.Label != "Claude/GPT · Неделя" || got.RemainingPercent != 50 {
		t.Errorf("3p-weekly = %+v", got)
	}
	if got := byID["gemini-5h"]; got.PeriodSeconds != 5*3600 || got.Limited {
		t.Errorf("gemini-5h = %+v", got)
	}
}

func TestParseAntigravityUsagePlainFallback(t *testing.T) {
	res := quotaProviderUsage{Windows: []quotaWindow{}}
	parseAntigravityUsage("Gemini Models\tFive Hour Limit Remaining\t42%\t2026-12-01 14:44 +05\nClaude and GPT models\tWeekly Limit Remaining\t0%\n", &res)
	if res.Status != "ready" || len(res.Windows) != 2 {
		t.Fatalf("status=%q windows=%+v", res.Status, res.Windows)
	}
	if res.Windows[0].ID != "gemini-5h" || res.Windows[0].RemainingPercent != 42 || res.Windows[0].ResetsAt == 0 {
		t.Errorf("plain gemini-5h = %+v", res.Windows[0])
	}
	if !res.Windows[1].Limited || res.Windows[1].RemainingPercent != 0 {
		t.Errorf("plain 3p-weekly = %+v", res.Windows[1])
	}
}

func TestParseAntigravityResetTime(t *testing.T) {
	cases := map[string]int64{
		"2026-12-01T14:44:02Z":      1796136242,
		"2026-12-01 19:44 +05":      1796136240,
		"2026-12-01 19:44:02 +0500": 1796136242,
		"1970-01-01T00:00:00Z":      0,
		"":                          0,
		"not-a-time":                0,
	}
	for raw, want := range cases {
		if got := parseAntigravityResetTime(raw); got != want {
			t.Errorf("parseAntigravityResetTime(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestAgyShouldReplaceUsage(t *testing.T) {
	good := quotaProviderUsage{Status: "ready", Windows: []quotaWindow{{ID: "gemini-weekly"}}}
	cases := []struct {
		name  string
		fresh quotaProviderUsage
		want  bool
	}{
		{"ready replaces", quotaProviderUsage{Status: "ready"}, true},
		{"unconfigured replaces", quotaProviderUsage{Status: "unconfigured"}, true},
		{"sign-in replaces", quotaProviderUsage{Status: "unavailable", Message: agySignInMessage}, true},
		{"update replaces", quotaProviderUsage{Status: "unavailable", Message: agyUpdateMessage}, true},
		{"timeout keeps last good", quotaProviderUsage{Status: "unavailable", Message: "Таймаут ответа agy CLI"}, false},
		{"exit error keeps last good", quotaProviderUsage{Status: "unavailable", Message: "boom"}, false},
	}
	for _, tc := range cases {
		if got := agyShouldReplaceUsage(tc.fresh, good); got != tc.want {
			t.Errorf("%s: agyShouldReplaceUsage(%+v) = %v, want %v", tc.name, tc.fresh, got, tc.want)
		}
	}
}

func TestScrubAmbientApiKeyEnv(t *testing.T) {
	got := scrubAmbientApiKeyEnv([]string{"PATH=/bin", "GEMINI_API_KEY=x", "google_api_key=y", "HOME=/home/x"})
	if len(got) != 2 || got[0] != "PATH=/bin" || got[1] != "HOME=/home/x" {
		t.Fatalf("scrubbed = %v", got)
	}
}
