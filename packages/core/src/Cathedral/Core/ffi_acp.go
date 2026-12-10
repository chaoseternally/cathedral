package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

var acpProviderIDs = []string{"agy-acp", "codex-acp", "opencode-acp"}

func isACPProvider(provider string) bool {
	switch provider {
	case "agy-acp", "codex-acp", "opencode-acp":
		return true
	default:
		return false
	}
}

type acpLaunchSpec struct {
	provider string
	bin      string
	args     []string
	cmdDir   string
	env      []string
	isNPX    bool
}

func codexACPEnv(codexBin string) []string {
	env := os.Environ()
	if codexBin != "" && os.Getenv("CODEX_PATH") == "" {
		env = append(env, "CODEX_PATH="+codexBin)
	}
	return env
}

func resolveACPLaunch(provider, workspaceDir string) (acpLaunchSpec, error) {
	switch provider {
	case "agy-acp":
		bin, err := exec.LookPath("agy")
		if err != nil {
			return acpLaunchSpec{}, errors.New("agy CLI not found in PATH for agy-acp provider")
		}
		return acpLaunchSpec{
			provider: provider,
			bin:      bin,
			args:     []string{"acp"},
			cmdDir:   workspaceDir,
			env:      agyACPEnv(),
		}, nil

	case "opencode-acp":
		bin, err := exec.LookPath("opencode2")
		if err != nil {
			bin, err = exec.LookPath("opencode")
		}
		if err != nil {
			return acpLaunchSpec{}, errors.New("opencode CLI not found in PATH for opencode-acp provider")
		}
		return acpLaunchSpec{
			provider: provider,
			bin:      bin,
			args:     []string{"acp"},
			cmdDir:   workspaceDir,
			env:      os.Environ(),
		}, nil

	case "codex-acp":
		codexBin, _ := exec.LookPath("codex")
		if bin, err := exec.LookPath("codex-acp"); err == nil {
			return acpLaunchSpec{
				provider: provider,
				bin:      bin,
				cmdDir:   workspaceDir,
				env:      codexACPEnv(codexBin),
			}, nil
		}
		if codexBin == "" {
			return acpLaunchSpec{}, errors.New("codex-acp or codex CLI not found in PATH for codex-acp provider")
		}
		npxBin, err := exec.LookPath("npx")
		if err != nil {
			return acpLaunchSpec{}, errors.New("codex-acp or npx not found in PATH for codex-acp provider")
		}
		return acpLaunchSpec{
			provider: provider,
			bin:      npxBin,
			args:     []string{"-y", "@agentclientprotocol/codex-acp@2.1.1"},
			cmdDir:   os.TempDir(),
			env:      codexACPEnv(codexBin),
			isNPX:    true,
		}, nil

	default:
		return acpLaunchSpec{}, fmt.Errorf("unsupported ACP provider: %s", provider)
	}
}

func acpProviderAvailable(provider string) bool {
	_, err := resolveACPLaunch(provider, "")
	return err == nil
}

func agyACPEnv() []string {
	raw := os.Environ()
	env := make([]string, 0, len(raw))
	for _, kv := range raw {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") || strings.HasPrefix(kv, "GOOGLE_API_KEY=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newBoundedBuffer(maxBytes int) *boundedBuffer {
	return &boundedBuffer{max: maxBytes}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf.Reset()
		b.buf.Write(p[len(p)-b.max:])
		return len(p), nil
	}
	if overflow := b.buf.Len() + len(p) - b.max; overflow > 0 {
		b.buf.Next(overflow)
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

func (b *boundedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type agyRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *agyRPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Data != nil {
		if b, err := json.Marshal(e.Data); err == nil && len(b) > 0 && string(b) != "null" {
			return fmt.Sprintf("ACP RPC error %d: %s (%s)", e.Code, e.Message, string(b))
		}
	}
	return fmt.Sprintf("ACP RPC error %d: %s", e.Code, e.Message)
}

type agyRPCMessage struct {
	ID     any            `json:"id,omitempty"`
	Method string         `json:"method,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	Result map[string]any `json:"result,omitempty"`
	Error  *agyRPCError   `json:"error,omitempty"`
}

func rpcIDMatches(id any, want int) bool {
	switch v := id.(type) {
	case float64:
		return int(v) == want
	case int:
		return v == want
	case int64:
		return int(v) == want
	case json.Number:
		n, err := v.Int64()
		return err == nil && int(n) == want
	default:
		return false
	}
}

type agyACPSession struct {
	mu              sync.Mutex
	provider        string
	workspaceDir    string
	cmd             *exec.Cmd
	stdin           io.WriteCloser
	stderr          *boundedBuffer
	msgCh           chan agyRPCMessage
	doneCh          chan struct{}
	closed          bool
	nextID          int
	acpSessionID    string
	currentModel    string
	modelConfigID   string
	currentThought  string
	thoughtConfigID string
	canLoad         bool
	loaded          bool
	prompted        bool
	supportsImages  *bool
	lastUsageSize   int
}

func (s *agyACPSession) isAlive() bool {
	if s == nil {
		return false
	}
	select {
	case <-s.doneCh:
		return false
	default:
		return !s.closed
	}
}

func (s *agyACPSession) allocID() int {
	s.nextID++
	return s.nextID
}

func (s *agyACPSession) writeRPC(obj any) error {
	b, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = s.stdin.Write(append(b, '\n'))
	return err
}

func (s *agyACPSession) formatError(prefix string, err error) error {
	stderrText := ""
	if s.stderr != nil {
		stderrText = s.stderr.String()
	}
	msg := prefix
	if err != nil {
		if msg != "" {
			msg = msg + ": " + err.Error()
		} else {
			msg = err.Error()
		}
	}
	if stderrText != "" {
		msg += " (stderr: " + truncateRunes(stderrText, 600) + ")"
	}
	return errors.New(msg)
}

func (s *agyACPSession) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	stdin := s.stdin
	cmd := s.cmd
	doneCh := s.doneCh
	s.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	select {
	case <-doneCh:
		return
	case <-time.After(1 * time.Second):
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
	}
}

func (s *agyACPSession) waitForResponse(
	ctx context.Context,
	reqID int,
	onUpdate func(map[string]any),
	onAgentReq func(context.Context, agyRPCMessage),
) (map[string]any, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case msg, ok := <-s.msgCh:
			if !ok {
				return nil, s.formatError(firstNonEmpty(s.provider, "acp")+" exited unexpectedly", nil)
			}
			// Agent-to-client request: always reply so agy never hangs waiting for a response.
			if msg.ID != nil && msg.Method != "" {
				if onAgentReq != nil {
					onAgentReq(ctx, msg)
				} else {
					_ = s.writeRPC(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32601, "message": "method not supported: " + msg.Method},
					})
				}
				continue
			}
			if msg.ID != nil && rpcIDMatches(msg.ID, reqID) {
				if msg.Error != nil {
					return nil, s.formatError("", msg.Error)
				}
				return msg.Result, nil
			}
			if msg.Method == "session/update" && onUpdate != nil {
				onUpdate(msg.Params)
			}
		}
	}
}

// ACP agents such as agy do not publish a numeric window for every model in
// the catalog; without a fallback every ACP model would be unusable. The value
// is conservative and can be overridden for diagnostics.
const acpFallbackContextLimit = 200000

type acpConfigEntry struct {
	Value         string           `json:"value"`
	Name          string           `json:"name"`
	Group         string           `json:"group"`
	ContextWindow int              `json:"contextWindow"`
	ContextLimit  int              `json:"contextLimit"`
	Limit         *acpModelLimit   `json:"limit"`
	Options       []acpConfigEntry `json:"options"`
}

type acpModelLimit struct {
	Context int `json:"context"`
	Input   int `json:"input"`
}

type acpConfigOption struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Category     string           `json:"category"`
	Type         string           `json:"type"`
	CurrentValue any              `json:"currentValue"`
	Options      []acpConfigEntry `json:"options"`
}

type acpSessionSetup struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		CurrentModelID  string            `json:"currentModelId"`
		AvailableModels []json.RawMessage `json:"availableModels"`
	} `json:"models"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
}

func flattenACPOptions(entries []acpConfigEntry) []acpConfigEntry {
	out := []acpConfigEntry{}
	for _, entry := range entries {
		if len(entry.Options) > 0 {
			out = append(out, flattenACPOptions(entry.Options)...)
			continue
		}
		if entry.Value != "" {
			out = append(out, entry)
		}
	}
	return out
}

func (s *agyACPSession) applySetup(setup acpSessionSetup) {
	if setup.Models.CurrentModelID != "" {
		s.currentModel = strings.TrimSpace(setup.Models.CurrentModelID)
	}
	for _, option := range setup.ConfigOptions {
		switch {
		case option.Category == "model" || option.ID == "model":
			s.modelConfigID = option.ID
			if text, ok := option.CurrentValue.(string); ok && strings.TrimSpace(text) != "" {
				s.currentModel = strings.TrimSpace(text)
			}
		case option.Category == "thought_level" || option.ID == "thought_level" || option.Category == "reasoning_effort":
			s.thoughtConfigID = option.ID
			if text, ok := option.CurrentValue.(string); ok {
				s.currentThought = strings.TrimSpace(text)
			}
		}
	}
}

// acpImageCapability reads agentCapabilities.promptCapabilities.image. A
// missing field is unknown (nil), never an assumption of support.
func acpImageCapabilityJSON(raw json.RawMessage) *bool {
	var result map[string]any
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	return acpImageCapability(result)
}

func acpImageCapability(result map[string]any) *bool {
	caps, ok := result["agentCapabilities"].(map[string]any)
	if !ok {
		return nil
	}
	prompt, ok := caps["promptCapabilities"].(map[string]any)
	if !ok {
		return nil
	}
	value, ok := prompt["image"].(bool)
	if !ok {
		return nil
	}
	return &value
}

func parseACPCatalogModels(provider string, result json.RawMessage, supportsImages *bool) ([]modelInfo, error) {
	var setup acpSessionSetup
	if err := json.Unmarshal(result, &setup); err != nil {
		return nil, err
	}
	modes := []string{}
	defaultMode := ""
	var modelOptions []acpConfigEntry
	for _, option := range setup.ConfigOptions {
		switch {
		case option.Category == "thought_level" || option.ID == "thought_level" || option.Category == "reasoning_effort":
			for _, entry := range flattenACPOptions(option.Options) {
				if !containsString(modes, entry.Value) {
					modes = append(modes, entry.Value)
				}
			}
			if text, ok := option.CurrentValue.(string); ok {
				defaultMode = strings.TrimSpace(text)
			}
		case option.Category == "model" || option.ID == "model":
			modelOptions = flattenACPOptions(option.Options)
		}
	}
	if defaultMode == "" && len(modes) > 0 {
		defaultMode = modes[0]
	}
	if len(modelOptions) > 0 {
		out := make([]modelInfo, 0, len(modelOptions))
		for _, entry := range modelOptions {
			limit := firstNonZero(entry.ContextWindow, entry.ContextLimit)
			if limit == 0 && entry.Limit != nil {
				limit = firstNonZero(entry.Limit.Context, entry.Limit.Input)
			}
			if limit == 0 {
				limit = acpFallbackContextLimit
			}
			out = append(out, modelInfo{
				ID:              entry.Value,
				Name:            firstNonEmpty(entry.Name, entry.Value),
				Provider:        provider,
				ContextLimit:    limit,
				ThinkingModes:   append([]string(nil), modes...),
				DefaultThinking: defaultMode,
				SupportsImages:  supportsImages,
			})
		}
		return out, nil
	}
	out := make([]modelInfo, 0, len(setup.Models.AvailableModels))
	for _, raw := range setup.Models.AvailableModels {
		var m struct {
			ModelID       string         `json:"modelId"`
			Name          string         `json:"name"`
			ContextWindow int            `json:"contextWindow"`
			ContextLimit  int            `json:"contextLimit"`
			SnakeWindow   int            `json:"context_window"`
			SnakeLimit    int            `json:"context_limit"`
			Limit         *acpModelLimit `json:"limit"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || m.ModelID == "" {
			continue
		}
		var meta map[string]any
		_ = json.Unmarshal(raw, &meta)
		modelModes, modelDefault := extractThinkingMeta(meta)
		if len(modelModes) == 0 {
			modelModes = modes
		}
		if modelDefault == "" {
			modelDefault = defaultMode
		}
		limit := firstNonZero(m.ContextWindow, m.ContextLimit, m.SnakeWindow, m.SnakeLimit)
		if limit == 0 && m.Limit != nil {
			limit = firstNonZero(m.Limit.Context, m.Limit.Input)
		}
		if limit == 0 {
			limit = acpFallbackContextLimit
		}
		out = append(out, modelInfo{
			ID:              m.ModelID,
			Name:            firstNonEmpty(m.Name, m.ModelID),
			Provider:        provider,
			ContextLimit:    limit,
			ThinkingModes:   modelModes,
			DefaultThinking: modelDefault,
			SupportsImages:  supportsImages,
		})
	}
	return out, nil
}

func extractACPModelID(res map[string]any) string {
	if res == nil {
		return ""
	}
	if models, ok := res["models"].(map[string]any); ok {
		if cur, ok := models["currentModelId"].(string); ok {
			return strings.TrimSpace(cur)
		}
	}
	return ""
}

// acpSetupCurrentModel reads the selected model from a session/new or
// session/load result, for both the models map and configOptions shapes.
func acpSetupCurrentModel(result json.RawMessage) string {
	var setup acpSessionSetup
	if json.Unmarshal(result, &setup) != nil {
		return ""
	}
	if cur := strings.TrimSpace(setup.Models.CurrentModelID); cur != "" {
		return cur
	}
	for _, option := range setup.ConfigOptions {
		if option.Category == "model" || option.ID == "model" {
			if text, ok := option.CurrentValue.(string); ok {
				return strings.TrimSpace(text)
			}
		}
	}
	return ""
}

func acpSetupSessionID(result json.RawMessage) string {
	var setup acpSessionSetup
	if json.Unmarshal(result, &setup) != nil {
		return ""
	}
	return strings.TrimSpace(setup.SessionID)
}

func startACPSession(ctx context.Context, provider, workspaceDir, savedACPSessionID string) (*agyACPSession, error) {
	spec, err := resolveACPLaunch(provider, workspaceDir)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(spec.bin, spec.args...)
	cmd.Dir = spec.cmdDir
	cmd.Env = spec.env
	stderrBuf := newBoundedBuffer(8192)
	cmd.Stderr = stderrBuf

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	s := &agyACPSession{
		provider:     provider,
		workspaceDir: workspaceDir,
		cmd:          cmd,
		stdin:    stdin,
		stderr:   stderrBuf,
		msgCh:    make(chan agyRPCMessage, 128),
		doneCh:   make(chan struct{}),
	}

	go func() {
		defer close(s.msgCh)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var msg agyRPCMessage
			if json.Unmarshal([]byte(line), &msg) != nil {
				continue
			}
			s.msgCh <- msg
		}
	}()
	go func() {
		_ = cmd.Wait()
		close(s.doneCh)
	}()

	initTimeout := 15 * time.Second
	if spec.isNPX {
		initTimeout = 30 * time.Second
	}
	initCtx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()

	initID := s.allocID()
	if err := s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      initID,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion":    1,
			"clientInfo":         map[string]any{"name": "cathedral", "version": "0.2.0"},
			"clientCapabilities": map[string]any{},
		},
	}); err != nil {
		s.close()
		return nil, s.formatError(provider+" initialize write failed", err)
	}
	initRes, err := s.waitForResponse(initCtx, initID, nil, nil)
	if err != nil {
		s.close()
		return nil, err
	}
	s.supportsImages = acpImageCapability(initRes)
	if caps, ok := initRes["agentCapabilities"].(map[string]any); ok {
		if loadCap, ok := caps["loadSession"].(bool); ok {
			s.canLoad = loadCap
		}
	}
	captureUsage := func(params map[string]any) { s.noteUsageSize(params) }

	// If we have a persisted ACP session ID and the agent supports session/load,
	// try restoring it first (ignoring historical session/update replay).
	if savedACPSessionID != "" && s.canLoad {
		loadID := s.allocID()
		if err := s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      loadID,
			"method":  "session/load",
			"params": map[string]any{
				"sessionId":  savedACPSessionID,
				"cwd":        workspaceDir,
				"mcpServers": []any{},
			},
		}); err == nil {
			if loadRes, lErr := s.waitForResponse(initCtx, loadID, captureUsage, nil); lErr == nil {
				s.acpSessionID = savedACPSessionID
				s.loaded = true
				if b, mErr := json.Marshal(loadRes); mErr == nil {
					var setup acpSessionSetup
					if json.Unmarshal(b, &setup) == nil {
						s.applySetup(setup)
					}
				}
				if s.currentModel == "" {
					s.currentModel = extractACPModelID(loadRes)
				}
				s.drainUpdates(250*time.Millisecond, captureUsage)
			}
		}
		if !s.isAlive() {
			s.close()
			return nil, s.formatError(provider+" exited during session/load", nil)
		}
	}

	if s.acpSessionID == "" {
		newIDReq := s.allocID()
		if err := s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      newIDReq,
			"method":  "session/new",
			"params": map[string]any{
				"cwd":        workspaceDir,
				"mcpServers": []any{},
			},
		}); err != nil {
			s.close()
			return nil, s.formatError(provider+" session/new write failed", err)
		}
		newRes, err := s.waitForResponse(initCtx, newIDReq, captureUsage, nil)
		if err != nil {
			s.close()
			return nil, err
		}
		s.drainUpdates(250*time.Millisecond, captureUsage)
		if b, mErr := json.Marshal(newRes); mErr == nil {
			var setup acpSessionSetup
			if json.Unmarshal(b, &setup) == nil {
				s.applySetup(setup)
				if s.acpSessionID == "" {
					s.acpSessionID = strings.TrimSpace(setup.SessionID)
				}
			}
		}
		if s.acpSessionID == "" {
			s.close()
			return nil, s.formatError(provider+" session/new returned empty sessionId", nil)
		}
		if s.currentModel == "" {
			s.currentModel = extractACPModelID(newRes)
		}
	}

	return s, nil
}

// selectACPModel applies a model through the agent's preferred RPC and drains
// the trailing usage_update so the window is learned before the first prompt.
func selectACPModel(ctx context.Context, s *agyACPSession, model string, onUpdate func(map[string]any)) error {
	id := s.allocID()
	var req map[string]any
	if s.modelConfigID != "" {
		req = map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "session/set_config_option",
			"params": map[string]any{
				"sessionId": s.acpSessionID,
				"configId":  s.modelConfigID,
				"value":     model,
			},
		}
	} else {
		req = map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "session/set_model",
			"params": map[string]any{
				"sessionId": s.acpSessionID,
				"modelId":   model,
			},
		}
	}
	if err := s.writeRPC(req); err != nil {
		return err
	}
	res, err := s.waitForResponse(ctx, id, onUpdate, nil)
	if err != nil {
		return err
	}
	if b, mErr := json.Marshal(res); mErr == nil {
		var setup acpSessionSetup
		if json.Unmarshal(b, &setup) == nil {
			s.applySetup(setup)
		}
	}
	s.currentModel = model
	return nil
}

// warmACPSession starts an ACP process for an existing session and selects its
// model in the background so the window can reach the UI before the first turn.
func (d *cathedralDaemon) warmACPSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil || !isACPProvider(sess.Provider) || sess.Model == "" {
		return
	}
	provider, model := sess.Provider, sess.Model
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s, _, err := d.getOrCreateACPSession(ctx, provider, sessionID, false)
		if err != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.isAlive() {
			return
		}
		active := func() string { return firstNonEmpty(model, s.currentModel) }
		onUpdate := func(params map[string]any) {
			size := d.acpUsageUpdate(provider, active(), params, func(u providerUsage) {
				_ = d.recordSessionUsage(sessionID, active(), u)
			})
			if size > s.lastUsageSize {
				s.lastUsageSize = size
			}
		}
		if model != s.currentModel {
			_ = selectACPModel(ctx, s, model, onUpdate)
		}
		s.drainUpdates(250*time.Millisecond, onUpdate)
		if s.lastUsageSize > 0 {
			d.broadcastModelLimit(sessionID, provider, active(), s.lastUsageSize)
		}
	}()
}

func (d *cathedralDaemon) broadcastModelLimit(sessionID, provider, model string, limit int) {
	if sessionID == "" || limit <= 0 {
		return
	}
	d.hub.broadcast(map[string]any{
		"type":               "context_updated",
		"session_id":         sessionID,
		"provider":           provider,
		"model":              model,
		"model_limit_tokens": limit,
	})
}

func (d *cathedralDaemon) getOrCreateACPSession(ctx context.Context, provider, sessionID string, forceNew bool) (*agyACPSession, bool, error) {
	workspaceDir := d.workspaceForSession(sessionID)
	d.acpMu.Lock()
	if existing, ok := d.acpSessions[sessionID]; ok {
		if !forceNew && existing.provider == provider && existing.workspaceDir == workspaceDir && existing.isAlive() {
			reused := existing.loaded || existing.prompted
			d.acpMu.Unlock()
			return existing, reused, nil
		}
		if existing.provider != provider || existing.workspaceDir != workspaceDir {
			forceNew = true
		}
		delete(d.acpSessions, sessionID)
		go existing.close()
	}
	d.acpMu.Unlock()

	savedACPID := ""
	if !forceNew {
		savedACPID = d.store.getSessionACPID(sessionID)
	} else {
		_ = d.store.resetSessionACP(sessionID)
	}
	s, err := startACPSession(ctx, provider, workspaceDir, savedACPID)
	if err != nil {
		return nil, false, err
	}
	_ = d.store.setSessionACPID(sessionID, s.acpSessionID)
	if s.lastUsageSize > 0 && s.currentModel != "" {
		d.recordModelContextLimit(provider, s.currentModel, s.lastUsageSize)
	}

	d.acpMu.Lock()
	if existing, ok := d.acpSessions[sessionID]; ok && existing.provider == provider && existing.workspaceDir == workspaceDir && existing.isAlive() {
		reused := existing.loaded || existing.prompted
		d.acpMu.Unlock()
		s.close()
		return existing, reused, nil
	}
	d.acpSessions[sessionID] = s
	reused := s.loaded
	d.acpMu.Unlock()
	return s, reused, nil
}

func (d *cathedralDaemon) evictACPSession(sessionID string, target *agyACPSession) {
	if sessionID == "" {
		return
	}
	d.acpMu.Lock()
	if cur, ok := d.acpSessions[sessionID]; ok && (target == nil || cur == target) {
		delete(d.acpSessions, sessionID)
	}
	d.acpMu.Unlock()
}

func (d *cathedralDaemon) closeACPSession(sessionID string, clearPersisted bool) {
	if sessionID == "" {
		return
	}
	d.acpMu.Lock()
	s := d.acpSessions[sessionID]
	delete(d.acpSessions, sessionID)
	d.acpMu.Unlock()
	if s != nil {
		s.close()
	}
	if clearPersisted {
		_ = d.store.setSessionACPID(sessionID, "")
	}
}

func (d *cathedralDaemon) closeAllACPSessions() {
	d.acpMu.Lock()
	all := make([]*agyACPSession, 0, len(d.acpSessions))
	for id, s := range d.acpSessions {
		all = append(all, s)
		delete(d.acpSessions, id)
	}
	d.acpMu.Unlock()
	for _, s := range all {
		s.close()
	}
}

func (d *cathedralDaemon) requestACPPermission(ctx context.Context, sessionID, tool, effect, detail string) (bool, error) {
	ap := &pendingApproval{
		ID:        newID("apr"),
		SessionID: sessionID,
		Tool:      tool,
		Effect:    effect,
		Detail:    detail,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ch:        make(chan bool, 1),
	}
	return d.awaitApproval(ctx, ap)
}

func pickACPPermissionOption(options []any, allowed bool) string {
	preferred := []string{"reject_once", "reject_always"}
	if allowed {
		preferred = []string{"allow_once", "allow_always"}
	}
	for _, wantKind := range preferred {
		for _, raw := range options {
			if opt, ok := raw.(map[string]any); ok {
				kind, _ := opt["kind"].(string)
				optID, _ := opt["optionId"].(string)
				if kind == wantKind && optID != "" {
					return optID
				}
			}
		}
	}
	if allowed {
		for _, raw := range options {
			if opt, ok := raw.(map[string]any); ok {
				if optID, _ := opt["optionId"].(string); optID != "" {
					return optID
				}
			}
		}
	}
	return ""
}

func acpPolicyRule(pol policyProfile, toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "read", "search", "grep", "glob", "list":
		return pol.FsRead
	case "edit", "write", "delete", "move", "fs_write":
		return pol.FsWrite
	case "execute", "shell", "bash", "terminal", "command":
		return pol.Shell
	case "fetch", "web", "web_fetch", "net":
		return pol.Net
	case "mcp":
		return pol.Mcp
	default:
		return pol.Shell
	}
}

func (d *cathedralDaemon) handleACPAgentRequest(ctx context.Context, s *agyACPSession, sessionID string, msg agyRPCMessage) {
	if msg.Method != "session/request_permission" {
		_ = s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": -32601, "message": "method not supported: " + msg.Method},
		})
		return
	}

	toolName := "acp_tool"
	effect := "acp"
	detail := "ACP permission request"
	if tc, ok := msg.Params["toolCall"].(map[string]any); ok {
		if title, ok := tc["title"].(string); ok && strings.TrimSpace(title) != "" {
			detail = strings.TrimSpace(title)
		}
		if kind, ok := tc["kind"].(string); ok && strings.TrimSpace(kind) != "" {
			toolName = strings.TrimSpace(kind)
		}
		if rawIn, ok := tc["rawInput"]; ok && rawIn != nil {
			if b, err := json.Marshal(rawIn); err == nil && len(b) > 0 && string(b) != "{}" && string(b) != "null" {
				detail = detail + " " + truncateRunes(string(b), 240)
			}
		}
	}
	options, _ := msg.Params["options"].([]any)

	var outcome map[string]any
	if sessionID == "" {
		// Ephemeral calls (e.g. compaction) have no interactive UI session.
		outcome = map[string]any{"outcome": "cancelled"}
	} else {
		rule := acpPolicyRule(d.activePolicyProfile(), toolName)
		var allowed bool
		var err error
		switch rule {
		case "allow":
			allowed = true
		case "deny":
			allowed = false
		default:
			allowed, err = d.requestACPPermission(ctx, sessionID, toolName, effect, detail)
		}
		if err != nil {
			outcome = map[string]any{"outcome": "cancelled"}
		} else if optID := pickACPPermissionOption(options, allowed); optID != "" {
			outcome = map[string]any{"outcome": "selected", "optionId": optID}
		} else {
			outcome = map[string]any{"outcome": "cancelled"}
		}
	}

	_ = s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      msg.ID,
		"result":  map[string]any{"outcome": outcome},
	})
}

func extractACPUsage(m map[string]any) (providerUsage, int, bool) {
	if m == nil {
		return providerUsage{}, 0, false
	}
	intFrom := func(obj map[string]any, keys ...string) int {
		for _, k := range keys {
			if v, ok := obj[k]; ok {
				switch n := v.(type) {
				case float64:
					if int(n) > 0 {
						return int(n)
					}
				case int:
					if n > 0 {
						return n
					}
				}
			}
		}
		return 0
	}
	contextSize := intFrom(m, "size", "contextWindow", "contextLimit", "context_window", "context_limit", "maxTokens", "max_tokens")
	if uObj, ok := m["usage"].(map[string]any); ok {
		in := intFrom(uObj, "inputTokens", "input_tokens", "promptTokens", "prompt_tokens")
		out := intFrom(uObj, "outputTokens", "output_tokens", "completionTokens", "completion_tokens")
		cached := intFrom(uObj, "cachedTokens", "cached_tokens", "cacheReadTokens", "cache_read_tokens", "cacheReadInputTokens", "cache_read_input_tokens")
		if contextSize == 0 {
			contextSize = intFrom(uObj, "size", "contextWindow", "contextLimit", "context_window", "context_limit")
		}
		if in > 0 || out > 0 || contextSize > 0 {
			return providerUsage{InputTokens: in, OutputTokens: out, CacheReadTokens: cached}, contextSize, in > 0 || out > 0
		}
	}
	in := intFrom(m, "inputTokens", "input_tokens", "used")
	out := intFrom(m, "outputTokens", "output_tokens")
	cached := intFrom(m, "cachedTokens", "cached_tokens", "cacheReadTokens", "cache_read_tokens")
	if in > 0 || out > 0 || contextSize > 0 {
		return providerUsage{InputTokens: in, OutputTokens: out, CacheReadTokens: cached}, contextSize, in > 0 || out > 0
	}
	return providerUsage{}, 0, false
}

// acpUsageUpdate returns the model window carried by a session/update frame
// and forwards any token counters to the caller's usage callback.
func (d *cathedralDaemon) acpUsageUpdate(provider, model string, params map[string]any, onUsage func(providerUsage)) int {
	upd, ok := params["update"].(map[string]any)
	if !ok {
		return 0
	}
	if kind, _ := upd["sessionUpdate"].(string); kind != "usage_update" {
		return 0
	}
	usage, size, hasUsage := extractACPUsage(upd)
	if size > 0 {
		d.recordModelContextLimit(provider, model, size)
	}
	if hasUsage && onUsage != nil {
		onUsage(usage)
	}
	return size
}

// drainUpdates reads trailing session/update frames for up to timeout. Some
// ACP agents (agy acp) emit usage_update just after the RPC reply, so the
// caller waits briefly to learn the window before the first turn.
func (s *agyACPSession) drainUpdates(timeout time.Duration, onUpdate func(map[string]any)) {
	if s == nil || onUpdate == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, _ = s.waitForResponse(ctx, -1, onUpdate, nil)
}

// awaitBackgroundSettle keeps consuming session/update frames after the prompt
// response while provider-native subagents still run. It ends when pending
// reports nothing open and the connection has been quiet for settle, when
// nothing arrives for idleCap, or when ctx ends.
func (s *agyACPSession) awaitBackgroundSettle(
	ctx context.Context,
	settle time.Duration,
	idleCap time.Duration,
	pending func() bool,
	onIdle func(),
	onUpdate func(map[string]any),
	onAgentReq func(context.Context, agyRPCMessage),
) error {
	if pending == nil || !pending() {
		return nil
	}
	timer := time.NewTimer(settle)
	defer timer.Stop()
	lastAt := time.Now()
	reset := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(settle)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if !pending() {
				return nil
			}
			if time.Since(lastAt) >= idleCap {
				if onIdle != nil {
					onIdle()
				}
				return nil
			}
			timer.Reset(settle)
		case msg, ok := <-s.msgCh:
			if !ok {
				return s.formatError(firstNonEmpty(s.provider, "acp")+" exited while waiting for background subagents", nil)
			}
			lastAt = time.Now()
			if msg.ID != nil && msg.Method != "" {
				if onAgentReq != nil {
					onAgentReq(ctx, msg)
				} else {
					_ = s.writeRPC(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32601, "message": "method not supported: " + msg.Method},
					})
				}
			} else if msg.Method == "session/update" && onUpdate != nil {
				onUpdate(msg.Params)
			}
			reset()
		}
	}
}

func (s *agyACPSession) noteUsageSize(params map[string]any) int {
	upd, ok := params["update"].(map[string]any)
	if !ok {
		return 0
	}
	if kind, _ := upd["sessionUpdate"].(string); kind != "usage_update" {
		return 0
	}
	_, size, _ := extractACPUsage(upd)
	if size > s.lastUsageSize {
		s.lastUsageSize = size
	}
	return size
}

type acpStreamResult struct {
	Thinking string
	Content  string
	ToolLogs []toolCallLog
	Parts    []messagePartRecord
}

type acpToolState struct {
	log       toolCallLog
	startedAt time.Time
	finished  bool
}

type acpToolTracker struct {
	daemon        *cathedralDaemon
	sessionID     string
	order         []string
	byID          map[string]*acpToolState
	parts         []messagePartRecord
	tasks         []*acpTaskState
	taskByCall    map[string]*acpTaskState
	taskBySession map[string]*acpTaskState
	orphanText    map[string]string
}

func newACPToolTracker(d *cathedralDaemon, sessionID string) *acpToolTracker {
	return &acpToolTracker{
		daemon:        d,
		sessionID:     sessionID,
		byID:          map[string]*acpToolState{},
		taskByCall:    map[string]*acpTaskState{},
		taskBySession: map[string]*acpTaskState{},
		orphanText:    map[string]string{},
	}
}

// acpTaskState tracks a provider-native subagent call. A background subagent
// answers at once but keeps working on the same ACP connection, so its tool
// call stays open after the prompt response.
type acpTaskState struct {
	callID     string
	sessionID  string
	title      string
	background bool
	ended      bool
	status     string
	summary    strings.Builder
}

func (t *acpToolTracker) taskForCall(callID string) *acpTaskState {
	return t.taskByCall[callID]
}

func (t *acpToolTracker) startTask(callID, title string, background bool) *acpTaskState {
	task := &acpTaskState{callID: callID, title: title, background: background}
	t.tasks = append(t.tasks, task)
	t.taskByCall[callID] = task
	return task
}

func (t *acpToolTracker) bindTaskSession(task *acpTaskState, sessionID string) {
	if task == nil || sessionID == "" || task.sessionID == sessionID {
		return
	}
	task.sessionID = sessionID
	t.taskBySession[sessionID] = task
	if orphan := t.orphanText[sessionID]; orphan != "" {
		delete(t.orphanText, sessionID)
		task.summary.WriteString(orphan)
	}
}

func (t *acpToolTracker) hasOpenBackground() bool {
	for _, task := range t.tasks {
		if task.background && !task.ended {
			return true
		}
	}
	return false
}

func (t *acpToolTracker) releaseBackground(status, note string) {
	for _, task := range t.tasks {
		if !task.background || task.ended {
			continue
		}
		if note != "" {
			task.summary.WriteString("\n[" + note + "]")
		}
		t.endTask(task, status)
	}
}

// endTask closes a provider-native subagent call once, with the child's
// summary as the tool output.
func (t *acpToolTracker) endTask(task *acpTaskState, status string) {
	if task == nil || task.ended {
		return
	}
	task.ended = true
	task.status = status
	state := t.byID[task.callID]
	if state == nil || state.finished {
		return
	}
	state.finished = true
	state.log.Status = status
	state.log.Output = task.summary.String()
	state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
	t.upsertToolAnywhere(state.log)
	if t.sessionID == "" || t.daemon == nil {
		return
	}
	t.daemon.hub.broadcast(map[string]any{
		"type":        "tool_finished",
		"session_id":  t.sessionID,
		"call_id":     state.log.CallID,
		"tool":        state.log.Tool,
		"detail":      state.log.Detail,
		"status":      state.log.Status,
		"output":      state.log.Output,
		"arguments":   state.log.Arguments,
		"duration_ms": state.log.DurationMs,
	})
}

// appendChildText routes a subagent's own stream into its task summary instead
// of the parent answer.
func (t *acpToolTracker) appendChildText(sessionID, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	task := t.taskBySession[sessionID]
	if task == nil {
		t.orphanText[sessionID] += text
		return
	}
	if task.ended {
		return
	}
	task.summary.WriteString(text)
	state := t.byID[task.callID]
	if state == nil {
		return
	}
	state.log.Output = task.summary.String()
	t.upsertToolAnywhere(state.log)
	if t.sessionID == "" || t.daemon == nil {
		return
	}
	t.daemon.hub.broadcast(map[string]any{
		"type":       "tool_output",
		"session_id": t.sessionID,
		"call_id":    state.log.CallID,
		"tool":       state.log.Tool,
		"chunk":      text,
	})
}

func (t *acpToolTracker) handleChildToolUpdate(sessionID string, upd map[string]any) {
	task := t.taskBySession[sessionID]
	if task == nil || task.ended {
		return
	}
	title, _ := upd["title"].(string)
	status, _ := upd["status"].(string)
	line := strings.TrimSpace(title)
	if line == "" {
		return
	}
	if strings.TrimSpace(status) != "" {
		line += " (" + strings.TrimSpace(status) + ")"
	}
	t.appendChildText(sessionID, "\n→ "+line)
}

// upsertToolAnywhere updates a call's part wherever it sits: child output can
// arrive after a text part was appended.
func (t *acpToolTracker) upsertToolAnywhere(log toolCallLog) {
	for i := range t.parts {
		if t.parts[i].PartType != "tools" {
			continue
		}
		for j := range t.parts[i].ToolCalls {
			if t.parts[i].ToolCalls[j].CallID == log.CallID {
				t.parts[i].ToolCalls[j] = log
				return
			}
		}
	}
	t.upsertToolPart(log)
}

func (t *acpToolTracker) appendTextPart(partType, delta string) {
	if delta == "" {
		return
	}
	if n := len(t.parts); n > 0 && t.parts[n-1].PartType == partType {
		t.parts[n-1].Text += delta
		return
	}
	t.parts = append(t.parts, messagePartRecord{
		PartType: partType,
		Text:     delta,
	})
}

func (t *acpToolTracker) upsertToolPart(log toolCallLog) {
	if n := len(t.parts); n > 0 && t.parts[n-1].PartType == "tools" {
		calls := t.parts[n-1].ToolCalls
		for i := range calls {
			if calls[i].CallID == log.CallID {
				calls[i] = log
				return
			}
		}
		t.parts[n-1].ToolCalls = append(calls, log)
		return
	}
	t.parts = append(t.parts, messagePartRecord{
		PartType:  "tools",
		ToolCalls: []toolCallLog{log},
	})
}

func extractACPToolLocation(upd map[string]any) string {
	locs, ok := upd["locations"].([]any)
	if !ok || len(locs) == 0 {
		return ""
	}
	first, ok := locs[0].(map[string]any)
	if !ok {
		return ""
	}
	p, _ := first["path"].(string)
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if line, ok := first["line"].(float64); ok && int(line) > 0 {
		return fmt.Sprintf("%s:%d", p, int(line))
	}
	return p
}

func extractACPToolArgs(upd map[string]any) string {
	rawIn, ok := upd["rawInput"]
	if !ok || rawIn == nil {
		return ""
	}
	if s, ok := rawIn.(string); ok {
		return strings.TrimSpace(s)
	}
	b, err := json.Marshal(rawIn)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return ""
	}
	return string(b)
}

func extractACPToolOutput(upd map[string]any) string {
	var out strings.Builder
	if blocks, ok := upd["content"].([]any); ok {
		for _, raw := range blocks {
			blk, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			bType, _ := blk["type"].(string)
			switch bType {
			case "content":
				if inner, ok := blk["content"].(map[string]any); ok {
					if txt, ok := inner["text"].(string); ok && txt != "" {
						if out.Len() > 0 {
							out.WriteString("\n")
						}
						out.WriteString(txt)
					}
				}
			case "diff":
				p, _ := blk["path"].(string)
				if p != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString("diff: " + p)
				}
			case "terminal":
				if tid, _ := blk["terminalId"].(string); tid != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString("terminal: " + tid)
				}
			default:
				if txt, ok := blk["text"].(string); ok && txt != "" {
					if out.Len() > 0 {
						out.WriteString("\n")
					}
					out.WriteString(txt)
				}
			}
		}
	}
	if rawOut, ok := upd["rawOutput"]; ok && rawOut != nil && out.Len() == 0 {
		switch v := rawOut.(type) {
		case string:
			out.WriteString(v)
		default:
			if b, err := json.Marshal(v); err == nil && len(b) > 0 && string(b) != "null" && string(b) != "{}" {
				out.Write(b)
			}
		}
	}
	return out.String()
}

func normalizeACPToolStatus(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "ok", "done", "success":
		return "ok", true
	case "failed", "error", "cancelled", "canceled":
		return "error", true
	default:
		return "running", false
	}
}

var (
	acpSessionIDPattern  = regexp.MustCompile(`"sessionID"\s*:\s*"(ses_[^"]+)"`)
	acpBackgroundProse   = regexp.MustCompile(`working in the background\s*\(\s*sessionID:\s*(ses_[^\s)]+)`)
	acpBackgroundLine    = regexp.MustCompile(`(?:^|\n)\s*sessionID:\s*(ses_\S+)`)
	acpSubagentNotify    = regexp.MustCompile(`<subagent\b[^>]*\bsessionID="(ses_[^"]+)"[^>]*\bstate="(completed|failed|error|cancelled)"`)
	acpSubagentFailed    = regexp.MustCompile(`Subagent failed \(sessionID:\s*(ses_[^)]+)\)`)
	acpSubagentCancelled = regexp.MustCompile(`Subagent cancelled \(sessionID:\s*(ses_[^)]+)\)`)
)

// acpChildSessionID tells which child session an ACP update belongs to. OpenCode
// tags child updates in _meta and names child tool calls "<session>:<call>".
func acpChildSessionID(params, upd map[string]any, root string) string {
	if params != nil {
		if sid, _ := params["sessionId"].(string); strings.TrimSpace(sid) != "" && strings.TrimSpace(sid) != root {
			return strings.TrimSpace(sid)
		}
	}
	if meta, ok := upd["_meta"].(map[string]any); ok {
		switch child := meta["opencode/child-session"].(type) {
		case map[string]any:
			if id, _ := child["id"].(string); strings.TrimSpace(id) != "" {
				return strings.TrimSpace(id)
			}
		case string:
			if strings.TrimSpace(child) != "" {
				return strings.TrimSpace(child)
			}
		}
	}
	if callID, _ := upd["toolCallId"].(string); strings.HasPrefix(callID, "ses_") {
		if i := strings.Index(callID, ":"); i > 0 {
			return callID[:i]
		}
	}
	return ""
}

// acpSubagentInput reads the call that starts a subagent: rawInput carries the
// agent name and, for a background one, the background flag.
func acpSubagentInput(upd map[string]any) (string, string, bool) {
	raw, ok := upd["rawInput"]
	if !ok || raw == nil {
		return "", "", false
	}
	var obj map[string]any
	switch v := raw.(type) {
	case map[string]any:
		obj = v
	case string:
		if json.Unmarshal([]byte(v), &obj) != nil {
			return "", "", false
		}
	default:
		b, err := json.Marshal(v)
		if err != nil || json.Unmarshal(b, &obj) != nil {
			return "", "", false
		}
	}
	agent, _ := obj["agent"].(string)
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return "", "", false
	}
	description, _ := obj["description"].(string)
	background, _ := obj["background"].(bool)
	return agent, strings.TrimSpace(description), background
}

// acpBackgroundSession reads the receipt of a background subagent: a JSON
// {"sessionID","status":"running"} or the prose "working in the background".
func acpBackgroundSession(output string) string {
	if output == "" {
		return ""
	}
	if m := acpSessionIDPattern.FindStringSubmatch(output); m != nil &&
		strings.Contains(output, `"status"`) && strings.Contains(output, `"running"`) {
		return m[1]
	}
	if m := acpBackgroundProse.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	if m := acpBackgroundLine.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

type acpSubagentEnd struct {
	Session string
	Status  string
}

// acpSubagentEnds reads the later notify that a subagent finished.
func acpSubagentEnds(text string) []acpSubagentEnd {
	if !strings.Contains(text, "subagent") && !strings.Contains(text, "Subagent") {
		return nil
	}
	seen := map[string]bool{}
	out := []acpSubagentEnd{}
	push := func(session, status string) {
		if seen[session] {
			return
		}
		seen[session] = true
		out = append(out, acpSubagentEnd{Session: session, Status: status})
	}
	for _, m := range acpSubagentNotify.FindAllStringSubmatch(text, -1) {
		status := "ok"
		if m[2] != "completed" {
			status = "error"
		}
		push(m[1], status)
	}
	for _, m := range acpSubagentFailed.FindAllStringSubmatch(text, -1) {
		push(m[1], "error")
	}
	for _, m := range acpSubagentCancelled.FindAllStringSubmatch(text, -1) {
		push(m[1], "error")
	}
	return out
}

// handleToolUpdate folds one tool_call/tool_call_update frame into the
// tracker. It reports whether the frame is a checkpoint-worthy milestone —
// a call starting, finishing, or a subagent task closing — as opposed to an
// intermediate output chunk, which the caller only checkpoints throttled.
func (t *acpToolTracker) handleToolUpdate(upd map[string]any, childSession string) bool {
	if childSession != "" {
		t.handleChildToolUpdate(childSession, upd)
		return false
	}
	significant := false
	callID, _ := upd["toolCallId"].(string)
	callID = strings.TrimSpace(callID)
	if callID == "" {
		callID = fmt.Sprintf("acp_tool_%d", len(t.order)+1)
	}
	kind, _ := upd["kind"].(string)
	kind = strings.TrimSpace(kind)
	title, _ := upd["title"].(string)
	title = strings.TrimSpace(title)
	loc := extractACPToolLocation(upd)
	argsJSON := extractACPToolArgs(upd)
	rawStatus, _ := upd["status"].(string)
	mappedStatus, isTerminal := normalizeACPToolStatus(rawStatus)
	newOutput := extractACPToolOutput(upd)

	state, exists := t.byID[callID]
	if !exists {
		toolName := firstNonEmpty(kind, "acp")
		detail := firstNonEmpty(title, loc, toolName)
		if argsJSON == "" {
			argsJSON = "{}"
		}
		state = &acpToolState{
			log: toolCallLog{
				CallID:    callID,
				Tool:      toolName,
				Detail:    detail,
				Arguments: argsJSON,
				Status:    "running",
			},
			startedAt: time.Now(),
		}
		t.byID[callID] = state
		t.order = append(t.order, callID)
		significant = true
		t.upsertToolPart(state.log)
		if t.sessionID != "" && t.daemon != nil {
			t.daemon.hub.broadcast(map[string]any{
				"type":       "tool_started",
				"session_id": t.sessionID,
				"call_id":    state.log.CallID,
				"tool":       state.log.Tool,
				"detail":     state.log.Detail,
				"arguments":  state.log.Arguments,
			})
		}
	} else {
		if kind != "" && (state.log.Tool == "" || state.log.Tool == "acp") {
			state.log.Tool = kind
		}
		if title != "" {
			state.log.Detail = title
		} else if state.log.Detail == "" && loc != "" {
			state.log.Detail = loc
		}
		if argsJSON != "" && (state.log.Arguments == "" || state.log.Arguments == "{}") {
			state.log.Arguments = argsJSON
		}
	}

	task := t.taskForCall(callID)
	if agent, description, background := acpSubagentInput(upd); agent != "" {
		if task == nil {
			task = t.startTask(callID, firstNonEmpty(description, title, agent), background)
			significant = true
		} else if background {
			task.background = true
		}
	}
	if session := acpBackgroundSession(newOutput); session != "" {
		if task == nil {
			task = t.startTask(callID, firstNonEmpty(title, "subagent"), true)
			significant = true
		}
		task.background = true
		t.bindTaskSession(task, session)
		// The receipt is protocol metadata, not the subagent's answer.
		newOutput = ""
	}
	for _, end := range acpSubagentEnds(newOutput) {
		if ended := t.taskBySession[end.Session]; ended != nil && !ended.ended {
			significant = true
			t.endTask(ended, end.Status)
		}
	}
	if task != nil && task.background && !task.ended {
		// A background subagent answers at once and keeps working: the receipt
		// is not the end of the task.
		isTerminal = false
	}

	if newOutput != "" {
		prev := state.log.Output
		if len(newOutput) > 32768 {
			newOutput = newOutput[:32768] + "\n...[truncated]"
		}
		if prev == "" || strings.HasPrefix(newOutput, prev) {
			delta := strings.TrimPrefix(newOutput, prev)
			state.log.Output = newOutput
			if !isTerminal && delta != "" && t.sessionID != "" && t.daemon != nil {
				t.daemon.hub.broadcast(map[string]any{
					"type":       "tool_output",
					"session_id": t.sessionID,
					"call_id":    state.log.CallID,
					"tool":       state.log.Tool,
					"chunk":      delta,
				})
			}
		} else if newOutput != prev {
			state.log.Output = newOutput
		}
	}

	if isTerminal && !state.finished {
		significant = true
		state.finished = true
		if task != nil {
			task.ended = true
			task.status = mappedStatus
		}
		state.log.Status = mappedStatus
		state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
		t.upsertToolPart(state.log)
		if t.sessionID != "" && t.daemon != nil {
			t.daemon.hub.broadcast(map[string]any{
				"type":        "tool_finished",
				"session_id":  t.sessionID,
				"call_id":     state.log.CallID,
				"tool":        state.log.Tool,
				"detail":      state.log.Detail,
				"status":      state.log.Status,
				"output":      state.log.Output,
				"arguments":   state.log.Arguments,
				"duration_ms": state.log.DurationMs,
			})
		}
	} else {
		t.upsertToolPart(state.log)
	}
	return significant
}

// snapshotLogs returns the calls in start order without closing any of them,
// for a streaming checkpoint mid-turn.
func (t *acpToolTracker) snapshotLogs() []toolCallLog {
	out := make([]toolCallLog, 0, len(t.order))
	for _, callID := range t.order {
		if state := t.byID[callID]; state != nil {
			out = append(out, state.log)
		}
	}
	return out
}

func (t *acpToolTracker) finishAll(failed bool) []toolCallLog {
	out := make([]toolCallLog, 0, len(t.order))
	fallbackStatus := "ok"
	if failed {
		fallbackStatus = "error"
	}
	for _, callID := range t.order {
		state := t.byID[callID]
		if state == nil {
			continue
		}
		if !state.finished {
			state.finished = true
			state.log.Status = fallbackStatus
			state.log.DurationMs = time.Since(state.startedAt).Milliseconds()
			t.upsertToolPart(state.log)
			if t.sessionID != "" && t.daemon != nil {
				t.daemon.hub.broadcast(map[string]any{
					"type":        "tool_finished",
					"session_id":  t.sessionID,
					"call_id":     state.log.CallID,
					"tool":        state.log.Tool,
					"detail":      state.log.Detail,
					"status":      state.log.Status,
					"output":      state.log.Output,
					"arguments":   state.log.Arguments,
					"duration_ms": state.log.DurationMs,
				})
			}
		}
		out = append(out, state.log)
	}
	return out
}

// Rune budgets of the ACP context prefix. The whole prefix is bounded because
// ACP only receives text, but a bound must always be visible in the text.
const (
	acpHistoryMessageRunes    = 6000
	acpHistoryAttachmentRunes = 6000
	acpHistoryPrefixRunes     = 60000
)

// skillBlocks renders the skills a turn activated as explicit blocks. The body
// is the complete SKILL.md snapshot: skills are never truncated by the chat
// message cap, and the caller only bounds the whole ACP prefix, visibly.
func skillBlocks(skills []skillSnapshot) string {
	if len(skills) == 0 {
		return ""
	}
	blocks := make([]string, 0, len(skills))
	for _, skill := range skills {
		blocks = append(blocks, fmt.Sprintf(
			"<skill name=%q source=%q location=%q bytes=\"%d\">\n%s\n</skill>",
			skill.Name, skill.Source, skill.Location, skill.Bytes, skill.Content,
		))
	}
	return strings.Join(blocks, "\n")
}

// skillSection wraps the turn's skills in the same `<active_skills>` section
// the OpenAI system prompt carries, so every provider sees one format.
func skillSection(ctx *messageContext) string {
	if ctx == nil {
		return ""
	}
	blocks := skillBlocks(ctx.Skills)
	if blocks == "" {
		return ""
	}
	return "<active_skills>\n" + blocks + "\n</active_skills>"
}

// attachmentBlockForHistory renders one stored text attachment for the ACP
// history prefix. A body that does not fit the per-attachment budget is cut
// with an explicit marker: silently dropping an attached paste would hide
// context the user deliberately provided.
func (d *cathedralDaemon) attachmentBlockForHistory(item attachmentRecord) string {
	data, _, err := d.attachmentBytes(item)
	if err != nil {
		return attachmentOmitted(item)
	}
	runes := []rune(string(data))
	if len(runes) > acpHistoryAttachmentRunes {
		return attachmentBlock(item, string(runes[:acpHistoryAttachmentRunes])+
			fmt.Sprintf("\n…[вложение усечено: %d из %d символов]", acpHistoryAttachmentRunes, len(runes)))
	}
	return attachmentBlock(item, string(runes))
}

// formatACPHistory renders Cathedral messages as plain text context for ACP,
// which otherwise only receives the current prompt. Text attachments of earlier
// turns travel with their message: they are part of the prompt the provider saw
// and must survive a session re-sync (compaction, branch switch, fork). Images
// are not replayed, because ACP only carries images for the active turn.
func (d *cathedralDaemon) formatACPHistory(history []messageRecord) string {
	var b strings.Builder
	for _, m := range history {
		if m.Author == "error" {
			continue
		}
		role := m.Author
		if role == "user" {
			role = "Пользователь"
		} else if role == "assistant" {
			role = "Ассистент"
		}
		parts := []string{}
		if content := strings.TrimSpace(m.Content); content != "" {
			parts = append(parts, truncateRunes(content, acpHistoryMessageRunes))
		}
		for _, item := range m.Attachments {
			if item.isTextAttachment() {
				parts = append(parts, d.attachmentBlockForHistory(item))
			}
		}
		// Resolved `@` references travel with their message, exactly as
		// snapshotted: a re-sync after compaction or a fork must keep the file,
		// directory and session context the turn was sent with.
		if refs := attachedContextBlock(referenceBlocks(m.Context)); refs != "" {
			parts = append(parts, refs)
		}
		// Skills of earlier turns travel with their message too: a retry after a
		// compaction or a fork must keep the instructions the turn was given.
		// The snapshot is replayed verbatim, whatever the file on disk says now.
		if skills := skillSection(m.Context); skills != "" {
			parts = append(parts, skills)
		}
		if len(parts) == 0 {
			continue
		}
		b.WriteString("[" + role + "]\n")
		b.WriteString(strings.Join(parts, "\n\n"))
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}

// acpContextPrefix is the text sent ahead of the current request. HasSystem
// tells the caller whether the turn's system prompt (and therefore its skills)
// already traveled inside the prefix, so the two are never sent twice.
type acpContextPrefix struct {
	Text      string
	HasSystem bool
}

// acpForceNew reports whether the persisted ACP session must be discarded
// before this turn. A watermark that vanished from the active branch (after
// compaction or a branch switch) forces a fresh ACP session; a missing
// watermark with prior history only forces a new session when there is no
// persisted ACP session to resume (e.g. a fork or non-ACP history), so an
// interrupted first turn can still resume its saved ACP session via session/load.
func acpForceNew(history []messageRecord, watermark, savedACPID string) bool {
	if watermark != "" {
		for _, m := range history {
			if m.ID == watermark {
				return false
			}
		}
		return true
	}
	priorLen := len(history)
	if priorLen > 0 {
		priorLen--
	}
	return priorLen > 0 && strings.TrimSpace(savedACPID) == ""
}

// buildACPContextPrompt decides how much history to transfer to ACP once we
// know whether the ACP session was actually resumed (`reused`) or freshly
// created (`!reused`). A fresh session (including a fallback from a failed
// session/load or an unprompted warmed session) always receives the full
// active context; a resumed session only receives the delta after watermark.
func (d *cathedralDaemon) buildACPContextPrompt(systemPrompt string, history []messageRecord, watermark string, reused bool) acpContextPrefix {
	prior := history
	if len(prior) > 0 {
		prior = prior[:len(prior)-1]
	}
	if !reused {
		if len(prior) == 0 {
			return acpContextPrefix{Text: strings.TrimSpace(systemPrompt), HasSystem: true}
		}
		return acpContextPrefix{
			Text:      truncateRunes(d.newACPContextPrefix(systemPrompt, prior), acpHistoryPrefixRunes),
			HasSystem: true,
		}
	}
	if watermark != "" {
		index := -1
		for i, m := range history {
			if m.ID == watermark {
				index = i
				break
			}
		}
		if index >= 0 {
			delta := history[index+1:]
			if len(delta) > 0 {
				delta = delta[:len(delta)-1]
			}
			if len(delta) == 0 {
				return acpContextPrefix{}
			}
			prefix := "=== Контекст Cathedral с прошлой синхронизации ACP ===\n" + d.formatACPHistory(delta)
			return acpContextPrefix{Text: truncateRunes(prefix, acpHistoryPrefixRunes)}
		}
		return acpContextPrefix{
			Text:      truncateRunes(d.newACPContextPrefix(systemPrompt, prior), acpHistoryPrefixRunes),
			HasSystem: true,
		}
	}
	// Resumed via session/load before the first watermark landed (e.g. after an
	// interrupted first turn): the ACP session already holds its prior turn.
	return acpContextPrefix{}
}

func (d *cathedralDaemon) newACPContextPrefix(systemPrompt string, prior []messageRecord) string {
	var b strings.Builder
	if strings.TrimSpace(systemPrompt) != "" {
		b.WriteString("=== Системные инструкции Cathedral ===\n")
		b.WriteString(strings.TrimSpace(systemPrompt))
		b.WriteString("\n\n")
	}
	b.WriteString("=== Активный контекст Cathedral (передача в новую ACP-сессию) ===\n")
	b.WriteString(d.formatACPHistory(prior))
	return strings.TrimSpace(b.String())
}

func (d *cathedralDaemon) streamACP(
	ctx context.Context,
	provider, sessionID, assistantID, model, thinking, systemPrompt string,
	history []messageRecord,
	onUsage func(providerUsage),
	onThinking func(string),
	onDelta func(string),
) (acpStreamResult, error) {
	if onUsage == nil {
		onUsage = func(providerUsage) {}
	}
	maxUsageTotal := 0
	rawOnUsage := onUsage
	onUsage = func(u providerUsage) {
		if total := u.InputTokens + u.OutputTokens; total > maxUsageTotal {
			maxUsageTotal = total
		}
		rawOnUsage(u)
	}
	if onThinking == nil {
		onThinking = func(string) {}
	}
	if onDelta == nil {
		onDelta = func(string) {}
	}

	prompt := ""
	last := messageRecord{}
	if len(history) > 0 {
		last = history[len(history)-1]
		prompt = last.Content
	}
	// Text attachments and resolved `@` references belong to the request text:
	// ACP receives them as part of the same text block, whole and untruncated.
	// Only real images become image blocks.
	promptImages := []attachmentRecord{}
	attachmentBlocks := []string{}
	for _, item := range last.Attachments {
		if item.isTextAttachment() {
			block := attachmentOmitted(item)
			if data, _, readErr := d.attachmentBytes(item); readErr == nil {
				block = attachmentBlock(item, string(data))
			}
			attachmentBlocks = append(attachmentBlocks, block)
			continue
		}
		promptImages = append(promptImages, item)
	}
	prompt = joinTurnText(
		prompt,
		attachedContextBlock(referenceBlocks(last.Context), strings.Join(attachmentBlocks, "\n\n")),
	)

	persistent := sessionID != "" && strings.HasPrefix(sessionID, "ses_")
	savedACPID, watermark := "", ""
	if persistent {
		savedACPID, watermark = d.store.getSessionACPState(sessionID)
	}
	forceNew := acpForceNew(history, watermark, savedACPID)

	var s *agyACPSession
	var reused bool
	var err error
	if persistent {
		s, reused, err = d.getOrCreateACPSession(ctx, provider, sessionID, forceNew)
		if err != nil {
			return acpStreamResult{}, err
		}
	} else {
		s, err = startACPSession(ctx, provider, d.workspaceForSession(sessionID), "")
		if err != nil {
			return acpStreamResult{}, err
		}
		defer s.close()
	}

	s.mu.Lock()
	if persistent && !s.isAlive() {
		s.mu.Unlock()
		d.evictACPSession(sessionID, s)
		s.close()
		s, reused, err = d.getOrCreateACPSession(ctx, provider, sessionID, forceNew)
		if err != nil {
			return acpStreamResult{}, err
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()

	prefix := d.buildACPContextPrompt(systemPrompt, history, watermark, reused)
	contextPrefix := prefix.Text
	// The turn's own skills travel with the request. When the prefix already
	// carries the system prompt they are inside it; a watermark-based delta
	// excludes it, so the active turn would otherwise reach the agent without
	// the instructions it was started with.
	if skills := skillSection(last.Context); skills != "" && !prefix.HasSystem {
		if strings.TrimSpace(contextPrefix) == "" {
			contextPrefix = skills
		} else {
			contextPrefix = contextPrefix + "\n\n" + skills
		}
	}
	fullPrompt := prompt
	if strings.TrimSpace(contextPrefix) != "" {
		fullPrompt = contextPrefix + "\n\n=== Текущий запрос ===\n" + prompt
	}

	if s.stderr != nil {
		s.stderr.Reset()
	}

	handleAgentReq := func(rctx context.Context, msg agyRPCMessage) {
		d.handleACPAgentRequest(rctx, s, sessionID, msg)
	}

	activeModel := firstNonEmpty(model, s.currentModel)
	tracker := newACPToolTracker(d, sessionID)
	var fullThought strings.Builder
	var full strings.Builder
	// Checkpointing writes go through the store while this call holds s.mu;
	// the exec is synchronous and short, and never calls back into ACP, so
	// the single SQLite connection cannot deadlock against the session lock.
	acpBase := d.streamingBase(assistantID)
	var lastACPCheckpoint time.Time
	checkpointACP := func(force bool) {
		if acpBase == nil {
			return
		}
		// Publish on every update so a reconnect snapshot has no gap behind
		// the last broadcast chunk; the DB write stays throttled below.
		d.publishStreaming(acpBase, fullThought.String(), full.String(), append([]messagePartRecord{}, tracker.parts...), tracker.snapshotLogs())
		now := time.Now()
		if !force && !lastACPCheckpoint.IsZero() && now.Sub(lastACPCheckpoint) < turnCheckpointInterval {
			return
		}
		lastACPCheckpoint = now
		d.checkpointStreaming(acpBase, fullThought.String(), full.String(), append([]messagePartRecord{}, tracker.parts...), tracker.snapshotLogs())
	}
	var onUpdate func(map[string]any)
	onUpdate = func(params map[string]any) {
		upd, ok := params["update"].(map[string]any)
		if !ok {
			return
		}
		updType, _ := upd["sessionUpdate"].(string)
		child := acpChildSessionID(params, upd, s.acpSessionID)
		switch updType {
		case "agent_thought_chunk":
			if content, ok := upd["content"].(map[string]any); ok {
				if txt, ok := content["text"].(string); ok && txt != "" {
					if child != "" {
						tracker.appendChildText(child, txt)
					} else {
						fullThought.WriteString(txt)
						tracker.appendTextPart("thinking", txt)
						onThinking(txt)
					}
					checkpointACP(false)
				}
			}
		case "agent_message_chunk", "":
			if content, ok := upd["content"].(map[string]any); ok {
				if txt, ok := content["text"].(string); ok && txt != "" {
					cType, _ := content["type"].(string)
					if child != "" {
						tracker.appendChildText(child, txt)
						checkpointACP(false)
					} else if cType == "thinking" {
						fullThought.WriteString(txt)
						tracker.appendTextPart("thinking", txt)
						onThinking(txt)
						checkpointACP(false)
					} else if ends := acpSubagentEnds(txt); len(ends) > 0 {
						// The agent wraps up a subagent: close its task, do not
						// append the notify to the parent answer.
						for _, end := range ends {
							if task := tracker.taskBySession[end.Session]; task != nil {
								tracker.endTask(task, end.Status)
							}
						}
						checkpointACP(true)
					} else {
						full.WriteString(txt)
						tracker.appendTextPart("text", txt)
						onDelta(txt)
						checkpointACP(false)
					}
				}
			}
		case "tool_call", "tool_call_update":
			// Only starts/finishes force a checkpoint; intermediate output
			// chunks ride the throttled path instead of fsyncing per chunk.
			checkpointACP(tracker.handleToolUpdate(upd, child))
		case "usage_update":
			d.acpUsageUpdate(provider, activeModel, params, onUsage)
		}
	}

	// Await model change before sending session/prompt. Newer ACP agents (opencode, codex)
	// expose model selection as a config option; legacy agents use session/set_model.
	if model != "" && model != s.currentModel {
		setID := s.allocID()
		var req map[string]any
		var method string
		if s.modelConfigID != "" {
			method = "session/set_config_option"
			req = map[string]any{
				"jsonrpc": "2.0",
				"id":      setID,
				"method":  method,
				"params": map[string]any{
					"sessionId": s.acpSessionID,
					"configId":  s.modelConfigID,
					"value":     model,
				},
			}
		} else {
			method = "session/set_model"
			req = map[string]any{
				"jsonrpc": "2.0",
				"id":      setID,
				"method":  method,
				"params": map[string]any{
					"sessionId": s.acpSessionID,
					"modelId":   model,
				},
			}
		}
		if err := s.writeRPC(req); err != nil {
			if persistent {
				d.evictACPSession(sessionID, s)
				go s.close()
			}
			return acpStreamResult{}, s.formatError(provider+" "+method+" write failed", err)
		}
		setRes, err := s.waitForResponse(ctx, setID, onUpdate, handleAgentReq)
		if err != nil {
			if !s.isAlive() && persistent {
				d.evictACPSession(sessionID, s)
				go s.close()
			}
			return acpStreamResult{}, err
		}
		if b, mErr := json.Marshal(setRes); mErr == nil {
			var setup acpSessionSetup
			if json.Unmarshal(b, &setup) == nil {
				s.applySetup(setup)
			}
		}
		s.currentModel = model
		// Agents emit usage_update right after the reply, so pick up the window
		// the selected model reports before the first prompt.
		s.drainUpdates(250*time.Millisecond, onUpdate)
	}

	// Thinking is an ACP config option (category thought_level), not a model ID.
	if thinking != "" && s.thoughtConfigID != "" && thinking != s.currentThought {
		configID := s.allocID()
		if err := s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      configID,
			"method":  "session/set_config_option",
			"params": map[string]any{
				"sessionId": s.acpSessionID,
				"configId":  s.thoughtConfigID,
				"value":     thinking,
			},
		}); err == nil {
			if _, cErr := s.waitForResponse(ctx, configID, onUpdate, handleAgentReq); cErr == nil {
				s.currentThought = thinking
				s.drainUpdates(250*time.Millisecond, onUpdate)
			} else if !s.isAlive() && persistent {
				d.evictACPSession(sessionID, s)
				go s.close()
				return acpStreamResult{}, cErr
			}
		}
	}

	promptBlocks := []map[string]any{}
	if strings.TrimSpace(fullPrompt) != "" {
		promptBlocks = append(promptBlocks, map[string]any{"type": "text", "text": fullPrompt})
	}
	for _, item := range promptImages {
		data, mime, readErr := d.attachmentBytes(item)
		if readErr != nil {
			continue
		}
		promptBlocks = append(promptBlocks, map[string]any{
			"type":     "image",
			"mimeType": mime,
			"data":     base64.StdEncoding.EncodeToString(data),
		})
	}
	if len(promptBlocks) == 0 {
		promptBlocks = append(promptBlocks, map[string]any{"type": "text", "text": ""})
	}
	promptID := s.allocID()
	if err := s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      promptID,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": s.acpSessionID,
			"prompt":    promptBlocks,
		},
	}); err != nil {
		if persistent {
			d.evictACPSession(sessionID, s)
			go s.close()
		}
		return acpStreamResult{}, s.formatError(provider+" session/prompt write failed", err)
	}
	s.prompted = true

	promptRes, err := s.waitForResponse(ctx, promptID, onUpdate, handleAgentReq)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			// Notify agy acp to cancel the active turn and drain the prompt response so the session can stay alive.
			_ = s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/cancel",
				"params":  map[string]any{"sessionId": s.acpSessionID},
			})
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
			cancelReq := func(_ context.Context, msg agyRPCMessage) {
				if msg.Method == "session/request_permission" {
					_ = s.writeRPC(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
					})
					return
				}
				_ = s.writeRPC(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32601, "message": "method not supported: " + msg.Method},
				})
			}
			_, drainErr := s.waitForResponse(drainCtx, promptID, nil, cancelReq)
			drainCancel()
			if drainErr != nil && persistent {
				d.evictACPSession(sessionID, s)
				go s.close()
			}
			logs := tracker.finishAll(true)
			checkpointACP(true)
			return acpStreamResult{
				Thinking: fullThought.String(),
				Content:  full.String(),
				ToolLogs: logs,
				Parts:    tracker.parts,
			}, ctx.Err()
		}
		if !s.isAlive() && persistent {
			d.evictACPSession(sessionID, s)
			go s.close()
		}
		logs := tracker.finishAll(true)
		checkpointACP(true)
		return acpStreamResult{
			Thinking: fullThought.String(),
			Content:  full.String(),
			ToolLogs: logs,
			Parts:    tracker.parts,
		}, err
	}

	if u, contextSize, hasUsage := extractACPUsage(promptRes); hasUsage || contextSize > 0 {
		if contextSize > 0 && activeModel != "" {
			d.recordModelContextLimit(provider, activeModel, contextSize)
		}
		if hasUsage && (maxUsageTotal == 0 || u.InputTokens+u.OutputTokens >= maxUsageTotal) {
			onUsage(u)
		}
	}

	// A background subagent answers at once and keeps working on this same
	// connection; the prompt response is the end of the parent step, not of the
	// children. Keep reading until every child reported and the wire went quiet,
	// so the continuation the agent starts afterwards lands in this answer.
	if tracker.hasOpenBackground() {
		const settle = 2 * time.Second
		const idleCap = time.Minute
		holdCtx, holdCancel := context.WithTimeout(ctx, 20*time.Minute)
		holdErr := s.awaitBackgroundSettle(
			holdCtx,
			settle,
			idleCap,
			tracker.hasOpenBackground,
			func() {
				tracker.releaseBackground("ok", "no completion notify; released after inactivity")
			},
			onUpdate,
			handleAgentReq,
		)
		holdCancel()
		if holdErr != nil {
			if ctx.Err() != nil {
				_ = s.writeRPC(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/cancel",
					"params":  map[string]any{"sessionId": s.acpSessionID},
				})
				logs := tracker.finishAll(true)
				checkpointACP(true)
				return acpStreamResult{
					Thinking: fullThought.String(),
					Content:  full.String(),
					ToolLogs: logs,
					Parts:    tracker.parts,
				}, ctx.Err()
			}
			if errors.Is(holdErr, context.DeadlineExceeded) {
				tracker.releaseBackground("error", "background subagent did not finish within 20 minutes")
				full.WriteString("\n\n[фоновые задачи не завершились за 20 минут]")
			} else {
				if persistent {
					d.evictACPSession(sessionID, s)
					go s.close()
				}
				logs := tracker.finishAll(true)
				checkpointACP(true)
				return acpStreamResult{
					Thinking: fullThought.String(),
					Content:  full.String(),
					ToolLogs: logs,
					Parts:    tracker.parts,
				}, holdErr
			}
		}
	}

	logs := tracker.finishAll(false)
	checkpointACP(true)
	return acpStreamResult{
		Thinking: fullThought.String(),
		Content:  full.String(),
		ToolLogs: logs,
		Parts:    tracker.parts,
	}, nil
}

// ffiCloseACP is the FFI entry point for the daemon's ACP teardown.
func ffiCloseACP(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).closeAllACPSessions()
	return flickrt.Unit
}
