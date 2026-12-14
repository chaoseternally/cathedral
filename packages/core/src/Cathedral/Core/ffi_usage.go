package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"flick.app/flickrt"
)

type quotaWindow struct {
	ID               string  `json:"id"`
	Label            string  `json:"label"`
	ShortLabel       string  `json:"short_label"`
	UsedPercent      float64 `json:"used_percent"`
	RemainingPercent float64 `json:"remaining_percent"`
	PeriodSeconds    int64   `json:"period_seconds"`
	ResetsAt         int64   `json:"resets_at"`
	Limited          bool    `json:"limited"`
}

type quotaProviderUsage struct {
	Provider  string        `json:"provider"`
	Name      string        `json:"name"`
	Status    string        `json:"status"`
	Message   string        `json:"message"`
	CheckedAt int64         `json:"checked_at"`
	Windows   []quotaWindow `json:"windows"`
}

type quotaProvidersPayload struct {
	Providers []quotaProviderUsage `json:"providers"`
}

var (
	usageCacheMu sync.Mutex
	usageCacheAt time.Time
	usageCache   *quotaProvidersPayload
)

const usageCacheTTL = 60 * time.Second

func ffiFetchProvidersUsage(_ *flickrt.Fiber, refreshV, opencodeKeyV, opencodeBaseV flickrt.Value) flickrt.Value {
	refresh := flickrt.AsBool(refreshV)
	opencodeKey := flickrt.AsString(opencodeKeyV)
	opencodeBase := flickrt.AsString(opencodeBaseV)
	usageCacheMu.Lock()
	if !refresh && usageCache != nil && time.Since(usageCacheAt) < usageCacheTTL {
		cached := *usageCache
		usageCacheMu.Unlock()
		b, _ := json.Marshal(cached)
		return flickrt.Value(string(b))
	}
	usageCacheMu.Unlock()

	var wg sync.WaitGroup
	var ocUsage, cxUsage, agUsage quotaProviderUsage

	wg.Add(3)
	go func() {
		defer wg.Done()
		ocUsage = fetchOpenCodeGoUsage(opencodeKey, opencodeBase)
	}()
	go func() {
		defer wg.Done()
		cxUsage = fetchCodexUsage()
	}()
	go func() {
		defer wg.Done()
		agUsage = antigravityUsageForRequest(refresh)
	}()
	wg.Wait()

	payload := quotaProvidersPayload{
		Providers: []quotaProviderUsage{ocUsage, cxUsage, agUsage},
	}

	usageCacheMu.Lock()
	usageCache = &payload
	usageCacheAt = time.Now()
	usageCacheMu.Unlock()

	b, _ := json.Marshal(payload)
	return flickrt.Value(string(b))
}

func fetchOpenCodeGoUsage(apiKey, baseURL string) quotaProviderUsage {
	now := time.Now().Unix()
	res := quotaProviderUsage{
		Provider:  "opencode-go",
		Name:      "OpenCode Go",
		Status:    "unconfigured",
		CheckedAt: now,
		Windows:   []quotaWindow{},
	}
	if strings.TrimSpace(apiKey) == "" {
		res.Message = "API ключ не настроен"
		return res
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://opencode.ai/zen/go/v1"
	}
	endpoint := base + "/usage"

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Status = "unavailable"
		res.Message = err.Error()
		return res
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		res.Status = "unavailable"
		res.Message = "Не удалось подключиться к OpenCode Go"
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Status = "unavailable"
		res.Message = "HTTP " + resp.Status
		return res
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		res.Status = "unavailable"
		res.Message = err.Error()
		return res
	}

	var raw struct {
		Usage map[string]struct {
			Percent  float64 `json:"percent"`
			ResetsAt string  `json:"resetsAt"`
			Status   string  `json:"status"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &raw); err != nil || raw.Usage == nil {
		res.Status = "unavailable"
		res.Message = "Некорректный ответ OpenCode Go"
		return res
	}

	defs := []struct {
		key    string
		label  string
		short  string
		period int64
	}{
		{"rolling", "5 часов", "5ч", 5 * 3600},
		{"weekly", "Неделя", "нед", 7 * 24 * 3600},
		{"monthly", "Месяц", "мес", 30 * 24 * 3600},
	}
	for _, d := range defs {
		w, ok := raw.Usage[d.key]
		if !ok {
			continue
		}
		limited := w.Status == "rate-limited"
		used := w.Percent
		if limited {
			used = 100
		}
		if used < 0 {
			used = 0
		}
		if used > 100 {
			used = 100
		}
		var resetsAt int64
		if w.ResetsAt != "" {
			if t, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil {
				resetsAt = t.Unix()
			}
		}
		res.Windows = append(res.Windows, quotaWindow{
			ID:               d.key,
			Label:            d.label,
			ShortLabel:       d.short,
			UsedPercent:      used,
			RemainingPercent: 100 - used,
			PeriodSeconds:    d.period,
			ResetsAt:         resetsAt,
			Limited:          limited,
		})
	}
	if len(res.Windows) == 0 {
		res.Status = "unavailable"
		res.Message = "Окна лимитов не найдены"
		return res
	}
	res.Status = "ready"
	return res
}

func fetchCodexUsage() quotaProviderUsage {
	now := time.Now().Unix()
	res := quotaProviderUsage{
		Provider:  "codex-acp",
		Name:      "Codex",
		Status:    "unavailable",
		CheckedAt: now,
		Windows:   []quotaWindow{},
	}
	if _, err := exec.LookPath("codex"); err != nil {
		res.Status = "unconfigured"
		res.Message = "codex CLI не найден в PATH"
		return res
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "codex", "app-server", "--stdio")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		res.Message = err.Error()
		return res
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		res.Message = err.Error()
		return res
	}
	if err := cmd.Start(); err != nil {
		res.Message = "Не удалось запустить codex app-server"
		return res
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"cathedral","version":"0.1.0"}}}` + "\n"
	if _, err := io.WriteString(stdin, initReq); err != nil {
		res.Message = err.Error()
		return res
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	sentRateLimits := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		idStr := strings.TrimSpace(string(msg.ID))
		if idStr == "1" && !sentRateLimits {
			if msg.Error != nil {
				res.Message = msg.Error.Message
				return res
			}
			sentRateLimits = true
			rlReq := `{"jsonrpc":"2.0","id":2,"method":"account/rateLimits/read","params":{"excludeResetCreditDetails":true}}` + "\n"
			if _, err := io.WriteString(stdin, rlReq); err != nil {
				res.Message = err.Error()
				return res
			}
			continue
		}
		if idStr == "2" {
			if msg.Error != nil {
				res.Message = msg.Error.Message
				return res
			}
			parseCodexRateLimits(msg.Result, &res)
			return res
		}
	}
	if ctx.Err() != nil {
		res.Message = "Таймаут ответа Codex CLI"
	} else {
		res.Message = "Codex CLI завершился до ответа"
	}
	return res
}

type codexWindowRaw struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int64   `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt"`
}

type codexBucketsRaw struct {
	Primary   *codexWindowRaw `json:"primary"`
	Secondary *codexWindowRaw `json:"secondary"`
}

func parseCodexRateLimits(raw json.RawMessage, res *quotaProviderUsage) {
	var data struct {
		RateLimits          *codexBucketsRaw            `json:"rateLimits"`
		RateLimitsByLimitID map[string]*codexBucketsRaw `json:"rateLimitsByLimitId"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		res.Message = "Некорректный ответ Codex CLI"
		return
	}
	buckets := data.RateLimits
	if data.RateLimitsByLimitID != nil {
		if c, ok := data.RateLimitsByLimitID["codex"]; ok && c != nil {
			buckets = c
		}
	}
	if buckets == nil {
		res.Message = "Лимиты Codex недоступны"
		return
	}
	add := func(w *codexWindowRaw) {
		if w == nil || w.WindowDurationMins <= 0 {
			return
		}
		used := w.UsedPercent
		if used < 0 {
			used = 0
		}
		if used > 100 {
			used = 100
		}
		id := "session"
		label := "5 часов"
		short := "5ч"
		if w.WindowDurationMins >= 7*24*60 {
			id = "weekly"
			label = "Неделя"
			short = "нед"
		} else if w.WindowDurationMins >= 24*60 {
			id = "daily"
			label = "День"
			short = "дн"
		}
		res.Windows = append(res.Windows, quotaWindow{
			ID:               id,
			Label:            label,
			ShortLabel:       short,
			UsedPercent:      used,
			RemainingPercent: 100 - used,
			PeriodSeconds:    w.WindowDurationMins * 60,
			ResetsAt:         w.ResetsAt,
			Limited:          used >= 100,
		})
	}
	add(buckets.Primary)
	add(buckets.Secondary)
	if len(res.Windows) == 0 {
		res.Message = "Окна лимитов Codex не найдены"
		return
	}
	res.Status = "ready"
}

const (
	antigravityUsageCacheTTL = 5 * time.Minute
	agySignInMessage         = "Войдите в Antigravity через agy, чтобы видеть лимиты"
	agyUpdateMessage         = "Обновите Antigravity до 1.5.22+, чтобы видеть лимиты"
)

// Antigravity probing mirrors t3code: at most one `agy usage` run every
// five minutes (stale snapshot served meanwhile, refresh in background),
// single-flight, and a transient probe failure keeps the last good
// snapshot instead of blanking the chip. Definitive states (agy missing,
// sign-in required, CLI too old) replace it.
var (
	agyUsageMu       sync.Mutex
	agyFetchMu       sync.Mutex
	agyUsageCache    *quotaProviderUsage
	agyLastAttempt   time.Time
	agyRefreshingNow bool
)

// startAntigravityRefreshLocked kicks off one background refresh when none is
// already running. Caller holds agyUsageMu.
func startAntigravityRefreshLocked() {
	if agyRefreshingNow {
		return
	}
	agyRefreshingNow = true
	go func() {
		defer func() {
			agyUsageMu.Lock()
			agyRefreshingNow = false
			agyUsageMu.Unlock()
		}()
		runAntigravityRefresh()
	}()
}

func antigravityUsageForRequest(force bool) quotaProviderUsage {
	agyUsageMu.Lock()
	if agyUsageCache != nil && !force {
		cached := *agyUsageCache
		if time.Since(agyLastAttempt) >= antigravityUsageCacheTTL {
			startAntigravityRefreshLocked()
		}
		agyUsageMu.Unlock()
		return cached
	}
	agyUsageMu.Unlock()
	return runAntigravityRefresh()
}

// antigravityUsageSnapshot reports the last known usage snapshot without
// running the CLI. A missing or stale snapshot only schedules the background
// refresh: auth checks and quota chips must never block on the probe.
func antigravityUsageSnapshot() (quotaProviderUsage, bool) {
	agyUsageMu.Lock()
	defer agyUsageMu.Unlock()
	if agyUsageCache == nil {
		startAntigravityRefreshLocked()
		return quotaProviderUsage{}, false
	}
	if time.Since(agyLastAttempt) >= antigravityUsageCacheTTL {
		startAntigravityRefreshLocked()
	}
	return *agyUsageCache, true
}

func runAntigravityRefresh() quotaProviderUsage {
	agyFetchMu.Lock()
	defer agyFetchMu.Unlock()
	fresh := fetchAntigravityUsage()
	agyUsageMu.Lock()
	defer agyUsageMu.Unlock()
	agyLastAttempt = time.Now()
	if agyUsageCache == nil || agyShouldReplaceUsage(fresh, *agyUsageCache) {
		stored := fresh
		agyUsageCache = &stored
	}
	return *agyUsageCache
}

func agyShouldReplaceUsage(fresh, cached quotaProviderUsage) bool {
	switch fresh.Status {
	case "ready", "unconfigured":
		return true
	case "unavailable":
		return fresh.Message == agySignInMessage || fresh.Message == agyUpdateMessage
	}
	return false
}

// fetchAntigravityUsage reads account quota via the official `agy usage
// --json` subcommand (Antigravity 1.5.22+), mirroring t3code/projector:
// no OAuth token handling of our own, ambient API keys scrubbed so the
// account (not an API-key) quota is reported.
func fetchAntigravityUsage() quotaProviderUsage {
	now := time.Now().Unix()
	res := quotaProviderUsage{
		Provider:  "agy-acp",
		Name:      "Antigravity",
		Status:    "unavailable",
		CheckedAt: now,
		Windows:   []quotaWindow{},
	}
	path, err := exec.LookPath("agy")
	if err != nil {
		res.Status = "unconfigured"
		res.Message = "agy CLI не найден в PATH"
		return res
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, "usage", "--json")
	cmd.Env = scrubAmbientApiKeyEnv(os.Environ())
	stdout := &limitedBuffer{max: 512 * 1024}
	stderr := &limitedBuffer{max: 16 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		res.Message = antigravityUsageError(ctx, stderr.String(), err)
		return res
	}
	parseAntigravityUsage(stdout.String(), &res)
	return res
}

func scrubAmbientApiKeyEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(key) {
		case "GEMINI_API_KEY", "GOOGLE_API_KEY":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func antigravityUsageError(ctx context.Context, stderr string, err error) string {
	lower := strings.ToLower(stderr)
	switch {
	case ctx.Err() != nil:
		return "Таймаут ответа agy CLI"
	case strings.Contains(lower, "please sign in"):
		return agySignInMessage
	case strings.Contains(lower, "unexpected argument") && strings.Contains(lower, "usage"),
		strings.Contains(lower, "unknown command") && strings.Contains(lower, "usage"):
		return agyUpdateMessage
	default:
		if tail := lastLine(stderr); tail != "" {
			return tail
		}
		return err.Error()
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

type agyUsageBucket struct {
	ID                string   `json:"id"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

type agyUsageGroup struct {
	Name    string           `json:"name"`
	Buckets []agyUsageBucket `json:"buckets"`
}

type agyUsageOutput struct {
	Status   string `json:"status"`
	Response string `json:"response"`
	Command  *struct {
		Data *struct {
			Groups  []agyUsageGroup  `json:"groups"`
			Buckets []agyUsageBucket `json:"buckets"`
		} `json:"data"`
	} `json:"command"`
}

var (
	agyQuotaLineRe     = regexp.MustCompile(`(?i)^(.+?)\s+(Weekly|Five\s+Hour|5[- ]?Hour)\s+Limit\s+Remaining\s+(\d+(?:\.\d+)?)%(?:\s+(.+))?$`)
	agyTimestampRe     = regexp.MustCompile(`(?i)^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2})(?::(\d{2}))?\s*(Z|UTC|[+-]\d{2}(?::?\d{2})?)$`)
	agyOffsetHourRe    = regexp.MustCompile(`^[+-]\d{2}$`)
	agyOffsetCompactRe = regexp.MustCompile(`^[+-]\d{4}$`)
)

// parseAntigravityResetTime parses `agy usage` timestamps
// (`2026-12-12T21:55:29Z`, `2026-12-01 19:44 +05`); epoch 0 becomes 0.
func parseAntigravityResetTime(raw string) int64 {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0
	}
	iso := value
	if m := agyTimestampRe.FindStringSubmatch(value); m != nil {
		sec := m[3]
		if sec == "" {
			sec = "00"
		}
		offset := strings.ToUpper(m[4])
		switch {
		case offset == "UTC":
			offset = "Z"
		case agyOffsetHourRe.MatchString(offset):
			offset += ":00"
		case agyOffsetCompactRe.MatchString(offset):
			offset = offset[:3] + ":" + offset[3:]
		}
		iso = m[1] + "T" + m[2] + ":" + sec + offset
	}
	parsed, err := time.Parse(time.RFC3339, iso)
	if err != nil || parsed.Unix() <= 0 {
		return 0
	}
	return parsed.Unix()
}

func agyWindowDef(window string) (periodLabel, shortLabel string, periodSeconds int64, weekly bool, ok bool) {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "weekly":
		return "Неделя", "нед", 7 * 24 * 3600, true, true
	case "5h":
		return "5 часов", "5ч", 5 * 3600, false, true
	}
	return "", "", 0, false, false
}

func agyGroupLabel(groupName, bucketID string) string {
	g := strings.ToLower(groupName)
	id := strings.ToLower(bucketID)
	if strings.Contains(g, "gemini") || strings.HasPrefix(id, "gemini-") {
		return "Gemini"
	}
	if strings.Contains(g, "claude") || strings.Contains(g, "gpt") ||
		strings.Contains(g, "3p") || strings.Contains(g, "third") || strings.HasPrefix(id, "3p-") {
		return "Claude/GPT"
	}
	if trimmed := strings.TrimSpace(groupName); trimmed != "" {
		return trimmed
	}
	return "Antigravity"
}

// parseAntigravityUsage fills res.Windows from `agy usage --json` stdout
// (structured buckets, with plain-text response/stdout as fallback).
func parseAntigravityUsage(output string, res *quotaProviderUsage) {
	add := func(id, groupLabel, periodLabel, shortLabel string, weekly bool, periodSeconds int64, remainingPercent float64, resetsAt int64) {
		if remainingPercent < 0 {
			remainingPercent = 0
		}
		if remainingPercent > 100 {
			remainingPercent = 100
		}
		used := 100 - remainingPercent
		winID := id
		if winID == "" {
			winID = strings.ToLower(groupLabel) + "-" + map[bool]string{true: "weekly", false: "5h"}[weekly]
		}
		win := quotaWindow{
			ID:               winID,
			Label:            groupLabel + " · " + periodLabel,
			ShortLabel:       groupLabel + " " + shortLabel,
			UsedPercent:      used,
			RemainingPercent: remainingPercent,
			PeriodSeconds:    periodSeconds,
			ResetsAt:         resetsAt,
			Limited:          remainingPercent <= 0,
		}
		for i := range res.Windows {
			if res.Windows[i].ID == winID {
				if win.UsedPercent > res.Windows[i].UsedPercent {
					res.Windows[i] = win
				}
				return
			}
		}
		res.Windows = append(res.Windows, win)
	}

	trimmed := strings.TrimSpace(output)
	if strings.HasPrefix(trimmed, "{") {
		var parsed agyUsageOutput
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			structured := false
			for _, group := range parsedGroups(&parsed) {
				for _, bucket := range group.Buckets {
					if bucket.Disabled || bucket.RemainingFraction == nil {
						continue
					}
					periodLabel, shortLabel, periodSeconds, weekly, ok := agyWindowDef(bucket.Window)
					if !ok {
						continue
					}
					structured = true
					remaining := *bucket.RemainingFraction * 100
					add(bucket.ID, agyGroupLabel(group.Name, bucket.ID), periodLabel, shortLabel, weekly, periodSeconds, remaining, parseAntigravityResetTime(bucket.ResetTime))
				}
			}
			if structured {
				res.Status = "ready"
				return
			}
			if parsed.Response != "" {
				parseAntigravityPlainUsage(parsed.Response, add)
			}
		}
	} else {
		parseAntigravityPlainUsage(output, add)
	}
	if len(res.Windows) == 0 {
		res.Message = "Окна лимитов Antigravity не найдены"
		return
	}
	res.Status = "ready"
}

func parsedGroups(out *agyUsageOutput) []agyUsageGroup {
	if out.Command == nil || out.Command.Data == nil {
		return nil
	}
	groups := out.Command.Data.Groups
	if len(out.Command.Data.Buckets) > 0 {
		groups = append(groups, agyUsageGroup{Buckets: out.Command.Data.Buckets})
	}
	return groups
}

func parseAntigravityPlainUsage(text string, add func(id, groupLabel, periodLabel, shortLabel string, weekly bool, periodSeconds int64, remainingPercent float64, resetsAt int64)) {
	for _, rawLine := range strings.Split(text, "\n") {
		m := agyQuotaLineRe.FindStringSubmatch(strings.TrimSpace(rawLine))
		if m == nil {
			continue
		}
		weekly := strings.HasPrefix(strings.ToLower(m[2]), "week")
		window := "5h"
		if weekly {
			window = "weekly"
		}
		periodLabel, shortLabel, periodSeconds, _, _ := agyWindowDef(window)
		remaining, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			continue
		}
		groupLabel := agyGroupLabel(m[1], "")
		id := strings.ToLower(groupLabel) + "-" + window
		add(id, groupLabel, periodLabel, shortLabel, weekly, periodSeconds, remaining, parseAntigravityResetTime(m[4]))
	}
}
