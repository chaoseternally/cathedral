package main

import "testing"

func TestOpenCodeCachedReadTokens(t *testing.T) {
	fields := map[string]any{"inputTokens": 355, "outputTokens": 2, "cachedReadTokens": 3584, "thoughtTokens": 10, "totalTokens": 3951}
	for _, frame := range []map[string]any{fields, {"usage": fields}} {
		u, _, ok := extractACPUsage(frame)
		if !ok || u.InputTokens != 355 || u.OutputTokens != 2 || u.CacheReadTokens != 3584 || !preferACPPromptUsage(u, 3951) {
			t.Fatalf("prompt usage: %+v", u)
		}
	}
	if preferACPPromptUsage(providerUsage{InputTokens: 1}, 3951) {
		t.Fatal("lost larger usage update")
	}
}

func TestACPCacheMissingVsZero(t *testing.T) {
	usage := map[string]any{"inputTokens": 123}
	u, _, _ := extractACPUsage(usage)
	if u.CacheReported {
		t.Fatal("missing cache counter reported")
	}
	usage["cachedReadTokens"] = float64(0)
	u, _, _ = extractACPUsage(usage)
	if !u.CacheReported || u.CacheReadTokens != 0 {
		t.Fatal("explicit zero lost")
	}
}
