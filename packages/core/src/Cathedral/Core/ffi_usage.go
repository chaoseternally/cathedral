package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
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
	var ocUsage, cxUsage quotaProviderUsage

	wg.Add(2)
	go func() {
		defer wg.Done()
		ocUsage = fetchOpenCodeGoUsage(opencodeKey, opencodeBase)
	}()
	go func() {
		defer wg.Done()
		cxUsage = fetchCodexUsage()
	}()
	wg.Wait()

	payload := quotaProvidersPayload{
		Providers: []quotaProviderUsage{ocUsage, cxUsage},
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
		RateLimits          *codexBucketsRaw           `json:"rateLimits"`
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
