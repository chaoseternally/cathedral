package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// acpTruthyCapability treats a capability flag sent as a bool or as an
// object as enabled; an absent or false value stays disabled.
func acpTruthyCapability(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case map[string]any:
		return v != nil
	default:
		return value != nil
	}
}

// applyInitResult records the capabilities and auth methods an agent
// advertised in its initialize result, plus the negotiated protocol
// version (we still send version 1; this only records what was answered).
func (s *agyACPSession) applyInitResult(result map[string]any) {
	s.supportsImages = acpImageCapability(result)
	if result == nil {
		return
	}
	switch v := result["protocolVersion"].(type) {
	case float64:
		s.protocolVersion = int(v)
	case int:
		s.protocolVersion = v
	case int64:
		s.protocolVersion = int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			s.protocolVersion = int(n)
		}
	}
	if caps, ok := result["agentCapabilities"].(map[string]any); ok {
		if loadCap, ok := caps["loadSession"].(bool); ok {
			s.canLoad = loadCap
		}
		if sessionCaps, ok := caps["sessionCapabilities"].(map[string]any); ok {
			s.canList = acpTruthyCapability(sessionCaps["list"])
			s.canDelete = acpTruthyCapability(sessionCaps["delete"])
			s.canResume = acpTruthyCapability(sessionCaps["resume"])
			s.canClose = acpTruthyCapability(sessionCaps["close"])
		}
		if mcpCaps, ok := caps["mcpCapabilities"].(map[string]any); ok {
			s.mcpHTTP = acpTruthyCapability(mcpCaps["http"])
			s.mcpSSE = acpTruthyCapability(mcpCaps["sse"])
		}
	}
	if methods, ok := result["authMethods"].([]any); ok {
		for _, raw := range methods {
			method, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if id, ok := method["id"].(string); ok && strings.TrimSpace(id) != "" {
				s.authMethods = append(s.authMethods, strings.TrimSpace(id))
			}
		}
	}
}

var acpAuthErrorPattern = regexp.MustCompile(`(?i)authenticat|auth required|not logged|login|log in`)

// isACPAuthError reports whether an ACP failure looks like a missing login:
// RPC code 401 (also when formatError flattened it into the message) or an
// authentication-flavoured message.
func isACPAuthError(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *agyRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == 401 {
		return true
	}
	msg := err.Error()
	if strings.Contains(msg, "ACP RPC error 401:") {
		return true
	}
	return acpAuthErrorPattern.MatchString(msg)
}
func (s *agyACPSession) authenticateWithFirstMethod(ctx context.Context) error {
	authID := s.allocID()
	if err := s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      authID,
		"method":  "authenticate",
		"params":  map[string]any{"methodId": s.authMethods[0]},
	}); err != nil {
		return s.formatError(s.provider+" authenticate write failed", err)
	}
	_, err := s.waitForResponse(ctx, authID, nil, nil)
	return err
}

// tryAuthenticate sends one authenticate request for an auth-looking
// failure when the agent advertised a method and the provider allows it.
// It reports true only when authenticate succeeded and the caller should
// retry the failed step once; otherwise it returns the error to surface
// (the original cause when no retry is applicable, or the authenticate
// failure itself).
func (s *agyACPSession) tryAuthenticate(ctx context.Context, cause error) (bool, error) {
	if cause == nil || !isACPAuthError(cause) || s.sessionDialect().skipAuthenticate() || len(s.authMethods) == 0 || s.authMethods[0] == "" {
		return false, cause
	}
	if err := s.authenticateWithFirstMethod(ctx); err != nil {
		return false, err
	}
	return true, nil
}

var acpMethodNotImplementedPattern = regexp.MustCompile(`(?i)method not (found|implemented)|not implemented`)
var acpSessionMissingPattern = regexp.MustCompile(`(?i)not found|no such session|unknown session|does not exist`)

// isACPMethodNotImplemented reports whether an ACP failure says the method
// itself is unavailable: RPC code -32601 (also when formatError flattened
// it into the message as "ACP RPC error -32601: ...") or the usual wording.
func isACPMethodNotImplemented(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *agyRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32601 {
		return true
	}
	msg := err.Error()
	if strings.Contains(msg, "-32601") {
		return true
	}
	return acpMethodNotImplementedPattern.MatchString(msg)
}

// isACPSessionMissing reports whether an ACP failure says the session
// itself no longer exists. Callers must check isACPMethodNotImplemented
// first: "method not found" contains "not found".
func isACPSessionMissing(err error) bool {
	if err == nil {
		return false
	}
	return acpSessionMissingPattern.MatchString(err.Error())
}

// acpResumeFallback classifies a session/resume failure for startACPSession:
//   - "auth": auth-looking; the shared authenticate-once wrapper owns it and
//     a still-failing auth error propagates instead of falling through.
//   - "new": the saved session is gone; skip session/load, start fresh.
//   - "load": everything else (including -32601 method-not-implemented and
//     other errors); fall through to session/load, then session/new.
//
// A nil error yields "".
func acpResumeFallback(err error) string {
	if err == nil {
		return ""
	}
	if isACPAuthError(err) {
		return "auth"
	}
	if isACPMethodNotImplemented(err) {
		return "load"
	}
	if isACPSessionMissing(err) {
		return "new"
	}
	return "load"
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
	Modes struct {
		CurrentModeID  string        `json:"currentModeId"`
		AvailableModes []acpModeInfo `json:"availableModes"`
	} `json:"modes"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
	// AvailableCommands arrives on session/new|load alongside models.
	AvailableCommands json.RawMessage `json:"availableCommands"`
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
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if len(setup.AvailableCommands) > 0 {
		s.availableCommands = parseACPAvailableCommands(setup.AvailableCommands)
	}
	if strings.TrimSpace(setup.Modes.CurrentModeID) != "" {
		s.currentModeID = strings.TrimSpace(setup.Modes.CurrentModeID)
	}
	if len(setup.Modes.AvailableModes) > 0 {
		s.modes = append([]acpModeInfo(nil), setup.Modes.AvailableModes...)
	}
	if len(setup.ConfigOptions) > 0 {
		s.configOptions = append([]acpConfigOption(nil), setup.ConfigOptions...)
	}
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
		case option.Category == "mode" || option.ID == "mode":
			if text, ok := option.CurrentValue.(string); ok && strings.TrimSpace(text) != "" {
				s.currentModeID = strings.TrimSpace(text)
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

// acpInitTimeoutDefault bounds the non-NPX initialize/resume/load/new
// handshake; the NPX default keeps its extra package-launch allowance.
const (
	acpInitDefaultTimeout    = 60 * time.Second
	acpInitNPXDefaultTimeout = 30 * time.Second
)

// acpInitTimeout reads CATHEDRAL_ACP_INIT_TIMEOUT (Go duration or positive
// bare seconds). Invalid or non-positive values fall back to 60s; with no
// override a non-NPX provider uses 60s and NPX keeps 30s.
func acpInitTimeout(isNPX ...bool) time.Duration {
	useNPXDefault := len(isNPX) > 0 && isNPX[0]
	raw := strings.TrimSpace(os.Getenv("CATHEDRAL_ACP_INIT_TIMEOUT"))
	if raw == "" {
		if useNPXDefault {
			return acpInitNPXDefaultTimeout
		}
		return acpInitDefaultTimeout
	}
	if n, err := strconv.Atoi(raw); err == nil {
		if n > 0 && int64(n) <= (1<<63-1)/1_000_000_000 {
			return time.Duration(n) * time.Second
		}
		return acpInitDefaultTimeout
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return acpInitDefaultTimeout
	}
	return parsed
}

func startACPSession(ctx context.Context, provider, workspaceDir, savedACPSessionID string) (*agyACPSession, error) {
	return startACPSessionWithMCP(ctx, provider, workspaceDir, savedACPSessionID, "", "", nil, nil)
}

// startACPSessionForMCP starts an ACP session with the daemon's persisted
// launch override and dialect (including plugin-registered ACP dialects)
// applied.
func (d *cathedralDaemon) startACPSessionForMCP(ctx context.Context, provider, workspaceDir, savedACPSessionID, mcpEndpoint, mcpToken string, mcpRevoke func()) (*agyACPSession, error) {
	dialect := d.acpDialectFor(provider)
	if dialect == nil {
		return nil, errors.New("unknown ACP provider")
	}
	ov := d.acpLaunchOverride(provider)
	return startACPSessionWithDialect(ctx, dialect, provider, workspaceDir, savedACPSessionID, mcpEndpoint, mcpToken, mcpRevoke, &ov)
}

func startACPSessionWithMCP(ctx context.Context, provider, workspaceDir, savedACPSessionID, mcpEndpoint, mcpToken string, mcpRevoke func(), launchOv *acpLaunchOverride) (*agyACPSession, error) {
	return startACPSessionWithDialect(ctx, acpDialectFor(provider), provider, workspaceDir, savedACPSessionID, mcpEndpoint, mcpToken, mcpRevoke, launchOv)
}

func startACPSessionWithDialect(ctx context.Context, dialect acpDialect, provider, workspaceDir, savedACPSessionID, mcpEndpoint, mcpToken string, mcpRevoke func(), launchOv *acpLaunchOverride) (*agyACPSession, error) {
	if dialect == nil {
		dialect = acpDialectFor(provider)
	}
	var (
		spec acpLaunchSpec
		err  error
	)
	if launchOv != nil {
		spec, err = resolveACPLaunchWithDialectAndOverride(dialect, provider, workspaceDir, *launchOv)
	} else {
		spec, err = dialect.launch(provider, workspaceDir)
	}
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
		dialect:      dialect,
		workspaceDir: workspaceDir,
		cmd:          cmd,
		stdin:        stdin,
		stderr:       stderrBuf,
		msgCh:        make(chan agyRPCMessage, 128),
		doneCh:       make(chan struct{}),
		mcpRevoke:    mcpRevoke,
	}

	go func() {
		defer close(s.msgCh)
		reader := bufio.NewReaderSize(stdout, 64*1024)
		for {
			raw, readErr := reader.ReadBytes('\n')
			line := bytes.TrimSpace(raw)
			if len(line) > 0 {
				var msg agyRPCMessage
				if json.Unmarshal(line, &msg) == nil {
					select {
					case s.msgCh <- msg:
					case <-s.doneCh:
						return
					}
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		close(s.doneCh)
	}()

	initTimeout := acpInitTimeout(spec.isNPX)
	initCtx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()

	initID := s.allocID()
	if err := s.writeInitialize(initID); err != nil {
		s.close()
		return nil, s.formatError(provider+" initialize write failed", err)
	}
	initRes, err := s.waitForResponse(initCtx, initID, nil, nil)
	if err != nil {
		s.close()
		return nil, err
	}
	s.applyInitResult(initRes)
	captureUsage := func(params map[string]any) { s.noteUsageSize(params) }

	// An auth-looking resume/load/new failure gets one authenticate attempt
	// (with the first advertised method) and one retry of the failed step,
	// shared across all three behind the single authAttempted guard.
	// Providers whose login blocks stdio skip authenticate entirely. fatal
	// marks an auth failure that survived the retry: callers surface it
	// instead of falling through to the next step.
	authAttempted := false
	runWithAuth := func(attempt func() (map[string]any, error)) (map[string]any, error, bool) {
		res, err := attempt()
		if err == nil || !isACPAuthError(err) {
			return res, err, false
		}
		if authAttempted {
			return res, withACPAuthHint(provider, err), true
		}
		ok, aErr := s.tryAuthenticate(initCtx, err)
		if !ok {
			return nil, withACPAuthHint(provider, aErr), true
		}
		authAttempted = true
		res, err = attempt()
		if err != nil && isACPAuthError(err) {
			return res, withACPAuthHint(provider, err), true
		}
		return res, err, false
	}

	captureSetupUpdates := func(params map[string]any) {
		captureUsage(params)
		if upd, ok := params["update"].(map[string]any); ok {
			if updType, _ := upd["sessionUpdate"].(string); updType == "available_commands_update" {
				s.availableCommands = parseACPAvailableCommands(upd["availableCommands"])
			}
		}
	}
	// markLoaded adopts the saved session id after a successful
	// session/resume or session/load and applies its setup.
	markLoaded := func(res map[string]any) {
		s.acpSessionID = savedACPSessionID
		s.loaded = true
		if b, mErr := json.Marshal(res); mErr == nil {
			s.setupRaw = append([]byte(nil), b...)
			var setup acpSessionSetup
			if json.Unmarshal(b, &setup) == nil {
				s.applySetup(setup)
			}
		}
		if s.currentModel == "" {
			s.currentModel = extractACPModelID(res)
		}
		s.drainUpdates(250*time.Millisecond, captureSetupUpdates)
	}

	skipLoad := false
	mcpServers := acpMcpServerEntries(s, mcpEndpoint, mcpToken)

	// Prefer session/resume for a persisted session when the agent
	// advertises it: it restores without replaying historical updates.
	if savedACPSessionID != "" && s.canResume {
		attemptResume := func() (map[string]any, error) {
			resumeID := s.allocID()
			if err := s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      resumeID,
				"method":  "session/resume",
				"params": map[string]any{
					"sessionId":  savedACPSessionID,
					"cwd":        workspaceDir,
					"mcpServers": mcpServers,
				},
			}); err != nil {
				return nil, s.formatError(provider+" session/resume write failed", err)
			}
			return s.waitForResponse(initCtx, resumeID, captureSetupUpdates, nil)
		}
		resumeRes, rErr, fatal := runWithAuth(attemptResume)
		if fatal {
			s.close()
			return nil, rErr
		}
		if rErr == nil {
			markLoaded(resumeRes)
		} else {
			switch acpResumeFallback(rErr) {
			case "auth":
				// Unreachable while runWithAuth owns auth failures, but an
				// auth error must never silently fall through to load/new.
				s.close()
				return nil, rErr
			case "new":
				skipLoad = true
			}
		}
		if !s.isAlive() {
			s.close()
			return nil, s.formatError(provider+" exited during session/resume", nil)
		}
	}

	// If we have a persisted ACP session ID and the agent supports session/load,
	// try restoring it first (ignoring historical session/update replay).
	if savedACPSessionID != "" && s.canLoad && !skipLoad && s.acpSessionID == "" {
		attemptLoad := func() (map[string]any, error) {
			loadID := s.allocID()
			if err := s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      loadID,
				"method":  "session/load",
				"params": map[string]any{
					"sessionId":  savedACPSessionID,
					"cwd":        workspaceDir,
					"mcpServers": mcpServers,
				},
			}); err != nil {
				return nil, s.formatError(provider+" session/load write failed", err)
			}
			return s.waitForResponse(initCtx, loadID, captureSetupUpdates, nil)
		}
		loadRes, lErr, fatal := runWithAuth(attemptLoad)
		if fatal {
			s.close()
			return nil, lErr
		}
		if lErr == nil {
			markLoaded(loadRes)
		}
		if !s.isAlive() {
			s.close()
			return nil, s.formatError(provider+" exited during session/load", nil)
		}
	}

	if s.acpSessionID == "" {
		attemptNew := func() (map[string]any, error) {
			newIDReq := s.allocID()
			if err := s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      newIDReq,
				"method":  "session/new",
				"params": map[string]any{
					"cwd":        workspaceDir,
					"mcpServers": mcpServers,
				},
			}); err != nil {
				return nil, s.formatError(provider+" session/new write failed", err)
			}
			return s.waitForResponse(initCtx, newIDReq, captureUsage, nil)
		}
		newRes, err, _ := runWithAuth(attemptNew)
		if err != nil {
			s.close()
			return nil, err
		}
		s.drainUpdates(250*time.Millisecond, captureUsage)
		if b, mErr := json.Marshal(newRes); mErr == nil {
			s.setupRaw = append([]byte(nil), b...)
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

// lockACPSessionStart serializes starts for one session id with a per-key
// channel lock, so waiting on a slow handshake never blocks other sessions.
// The returned release closure must be called once the start completes.
func (d *cathedralDaemon) lockACPSessionStart(ctx context.Context, sessionID string) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(sessionID)
	for {
		d.acpStartMu.Lock()
		if d.acpStartLocks == nil {
			d.acpStartLocks = map[string]chan struct{}{}
		}
		if wait, busy := d.acpStartLocks[key]; busy {
			d.acpStartMu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		releaseCh := make(chan struct{})
		d.acpStartLocks[key] = releaseCh
		d.acpStartMu.Unlock()
		var once sync.Once
		return func() {
			once.Do(func() {
				d.acpStartMu.Lock()
				if d.acpStartLocks[key] == releaseCh {
					delete(d.acpStartLocks, key)
				}
				close(releaseCh)
				d.acpStartMu.Unlock()
			})
		}, nil
	}
}

type acpAcquisition struct {
	process       string
	warm, resumed bool
}

func (d *cathedralDaemon) getOrCreateACPSession(ctx context.Context, provider, sessionID string, forceNew bool) (*agyACPSession, acpAcquisition, error) {
	release, err := d.lockACPSessionStart(ctx, sessionID)
	if err != nil {
		return nil, acpAcquisition{}, err
	}
	defer release()
	return d.getOrCreateACPSessionLocked(ctx, provider, sessionID, forceNew)
}

func (d *cathedralDaemon) getOrCreateACPSessionLocked(ctx context.Context, provider, sessionID string, forceNew bool) (*agyACPSession, acpAcquisition, error) {
	if _, ok := d.pluginACPProvider(provider); !ok {
		return nil, acpAcquisition{}, errors.New("unknown ACP provider")
	}
	workspaceDir := d.workspaceForSession(sessionID)
	replacing := false
	d.acpMu.Lock()
	if existing, ok := d.acpSessions[sessionID]; ok {
		if !forceNew && existing.provider == provider && existing.workspaceDir == workspaceDir && existing.isAlive() {
			reused := existing.loaded || existing.prompted
			d.acpMu.Unlock()
			d.bindIdleSession(existing, sessionID)
			return existing, acpAcquisition{process: "reused", warm: reused}, nil
		}
		if existing.provider != provider || existing.workspaceDir != workspaceDir {
			forceNew = true
		}
		replacing = true
		delete(d.acpSessions, sessionID)
		go existing.close()
	}
	d.acpMu.Unlock()

	savedACPID := d.store.getSessionACPID(sessionID)
	replacing = replacing || savedACPID != ""
	if forceNew {
		savedACPID = ""
		_ = d.store.resetSessionACP(sessionID)
	}
	var (
		mcpEndpoint string
		mcpToken    string
		mcpRevoke   func()
	)
	// The loopback MCP endpoint is the `cathedral-mcp` bridge surface: a
	// disabled plugin issues no endpoint/token, so the ACP agent bridges
	// no MCP tools for this session.
	if d.mcpPluginEnabled() {
		if srv, mcpErr := d.ensureACPMcpServer(); mcpErr == nil {
			if ep, tok, rev, issueErr := srv.issueSession(sessionID, workspaceDir); issueErr == nil {
				mcpEndpoint, mcpToken, mcpRevoke = ep, tok, rev
			}
		}
	}
	s, err := d.startACPSessionForMCP(ctx, provider, workspaceDir, savedACPID, mcpEndpoint, mcpToken, mcpRevoke)
	if err != nil {
		d.recordACPAuth(provider, err)
		if mcpRevoke != nil {
			mcpRevoke()
		}
		return nil, acpAcquisition{}, err
	}
	d.recordACPAuth(provider, nil)
	_ = d.store.setSessionACPID(sessionID, s.acpSessionID)
	if s.lastUsageSize > 0 && s.currentModel != "" {
		d.recordModelContextLimit(provider, s.currentModel, s.lastUsageSize)
	}

	d.acpMu.Lock()
	if existing, ok := d.acpSessions[sessionID]; ok && existing.provider == provider && existing.workspaceDir == workspaceDir && existing.isAlive() {
		reused := existing.loaded || existing.prompted
		d.acpMu.Unlock()
		s.close()
		d.bindIdleSession(existing, sessionID)
		return existing, acpAcquisition{process: "reused", warm: reused}, nil
	}
	d.acpSessions[sessionID] = s
	reused := s.loaded
	d.acpMu.Unlock()
	d.bindIdleSession(s, sessionID)
	d.broadcastACPControls(s, sessionID)
	process := "started"
	if replacing {
		process = "restarted"
	}
	return s, acpAcquisition{process: process, warm: reused, resumed: reused}, nil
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

// acpCloseNativeRequest builds the session/close RPC payload.
func acpCloseNativeRequest(sessionID string, id int) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/close",
		"params":  map[string]any{"sessionId": sessionID},
	}
}

// cleanupNativeSession asks the agent to drop its state for this session
// before teardown (best effort): session/delete when the agent advertised
// it, else session/close when advertised. The reply is awaited up to the
// timeout; anything else (unsupported, dead process, no session) is a no-op.
// Like deleteNativeSession it must run before close() and never holds s.mu.
func (s *agyACPSession) cleanupNativeSession(timeout time.Duration) {
	if s == nil || s.acpSessionID == "" || s.stdin == nil || !s.isAlive() {
		return
	}
	s.markClosing()
	reqID := s.allocID()
	var req map[string]any
	switch {
	case s.canDelete:
		req = acpDeleteNativeRequest(s.acpSessionID, reqID)
	case s.canClose:
		req = acpCloseNativeRequest(s.acpSessionID, reqID)
	default:
		return
	}
	if err := s.writeRPC(req); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, _ = s.waitForResponse(ctx, reqID, nil, nil)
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
		if clearPersisted {
			s.cleanupNativeSession(3 * time.Second)
		}
		s.close()
	}
	if clearPersisted {
		_ = d.store.setSessionACPID(sessionID, "")
	}
}

func (d *cathedralDaemon) closeAllACPSessions() {
	d.stopIdleCompactionLoop()
	d.stopACPLifecycle()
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
	d.closeACPMcpServer()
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
	case "agent", "subagent", "task":
		return pol.Subagent
	case "think":
		return "allow"
	default:
		return pol.Shell
	}
}

func acpEffectForTool(toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "read", "search", "grep", "glob", "list":
		return "fs_read"
	case "edit", "write", "delete", "move", "fs_write":
		return "fs_write"
	case "execute", "shell", "bash", "terminal", "command":
		return "shell"
	case "fetch", "web", "web_fetch", "net":
		return "net"
	case "mcp":
		return "mcp"
	case "agent", "subagent", "task":
		return "subagent"
	default:
		return "shell"
	}
}

func buildACPPermissionDetail(tc map[string]any) string {
	parts := []string{}
	if title, ok := tc["title"].(string); ok && strings.TrimSpace(title) != "" {
		parts = append(parts, strings.TrimSpace(title))
	}
	if meta, ok := tc["_meta"].(map[string]any); ok {
		if warn, ok := meta["agy.security.warning"].(string); ok && strings.TrimSpace(warn) != "" {
			parts = append(parts, "⚠ "+strings.TrimSpace(warn))
		}
	}
	if rawIn, ok := tc["rawInput"].(map[string]any); ok {
		for _, key := range []string{"CommandLine", "command_line", "command", "cmd"} {
			if cmd, ok := rawIn[key].(string); ok && strings.TrimSpace(cmd) != "" {
				parts = append(parts, "$ "+strings.TrimSpace(cmd))
				break
			}
		}
	}
	if preview := extractACPToolOutput(tc); preview != "" {
		parts = append(parts, truncateRunes(preview, 600))
	} else if len(parts) <= 1 {
		if rawIn, ok := tc["rawInput"]; ok && rawIn != nil {
			if b, err := json.Marshal(rawIn); err == nil && len(b) > 0 && string(b) != "{}" && string(b) != "null" {
				parts = append(parts, truncateRunes(string(b), 320))
			}
		}
	}
	if len(parts) == 0 {
		return "ACP permission request"
	}
	return strings.Join(parts, "\n")
}

func (d *cathedralDaemon) handleACPElicitation(ctx context.Context, s *agyACPSession, sessionID string, msg agyRPCMessage) {
	if sessionID == "" {
		s.replyUnsupportedAgentRequest(msg)
		return
	}
	reply, err := d.requestACPElicitation(ctx, sessionID, msg.Params)
	if err != nil {
		_ = s.writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result":  map[string]any{"action": "cancel"},
		})
		return
	}
	res := map[string]any{"action": reply.Action}
	if reply.Action == "accept" {
		if reply.Content != nil {
			res["content"] = reply.Content
		} else {
			res["content"] = map[string]any{}
		}
	}
	_ = s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      msg.ID,
		"result":  res,
	})
}

func (d *cathedralDaemon) handleACPAgentRequest(ctx context.Context, s *agyACPSession, sessionID string, msg agyRPCMessage) {
	if msg.Method == "elicitation/create" {
		d.handleACPElicitation(ctx, s, sessionID, msg)
		return
	}
	if msg.Method != "session/request_permission" {
		s.replyUnsupportedAgentRequest(msg)
		return
	}

	toolName := "acp_tool"
	detail := "ACP permission request"
	if tc, ok := msg.Params["toolCall"].(map[string]any); ok {
		if kind, ok := tc["kind"].(string); ok && strings.TrimSpace(kind) != "" {
			toolName = strings.TrimSpace(kind)
		}
		detail = buildACPPermissionDetail(tc)
	}
	effect := acpEffectForTool(toolName)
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

// ffiCloseACP is the FFI entry point for the daemon's ACP teardown.
// It stays in ffi_acp.go because Ffi.fl references this file; the ACP
// implementation lives in the acp_*.go modules beside it.
func ffiCloseACP(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).closeAllACPSessions()
	return flickrt.Unit
}

// Idle lifecycle for ACP agent processes.
//
// A turn spawns `agy acp`/`opencode acp`/`codex-acp` and, until this reaper
// existed, nothing ever stopped it: a chat opened once kept a 200 MB agent on
// the machine for days. The reaper closes a session that has been idle for
// acpIdleTimeout and leaves the persisted ACP session id in place, so the next
// turn respawns the agent and resumes the very same provider-side session
// (session/resume, then session/load, then session/new — the same fallback
// chain a daemon restart uses).
const (
	// acpIdleDefaultTimeout is deliberately generous: respawning costs a
	// handshake (and a full history replay when the agent cannot resume).
	acpIdleDefaultTimeout = 15 * time.Minute
	// acpIdleMinTimeout keeps a misconfigured env from turning the reaper into
	// a spawn loop.
	acpIdleMinTimeout = 60 * time.Second
	// acpIdleReapTick only bounds how late an eviction happens, not its cause.
	acpIdleReapTick = 30 * time.Second
	// acpIdleCloseTimeout bounds the best-effort session/close before the kill.
	acpIdleCloseTimeout = 3 * time.Second
)

// acpIdleTimeout reads CATHEDRAL_ACP_IDLE_TIMEOUT (Go duration, or bare
// seconds); 0 disables eviction.
func acpIdleTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CATHEDRAL_ACP_IDLE_TIMEOUT"))
	if raw == "" {
		return acpIdleDefaultTimeout
	}
	if n, err := strconv.Atoi(raw); err == nil {
		if n <= 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return acpIdleDefaultTimeout
	}
	if parsed <= 0 {
		return 0
	}
	if parsed < acpIdleMinTimeout {
		return acpIdleMinTimeout
	}
	return parsed
}

// acpLifecycle is the reaper goroutine and its stop signal.
type acpLifecycle struct {
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// startACPLifecycle launches the idle reaper once per daemon.
func (d *cathedralDaemon) startACPLifecycle() {
	if d == nil || acpIdleTimeout() == 0 {
		return
	}
	d.acpLifecycleMu.Lock()
	if d.acpLifecycle != nil {
		d.acpLifecycleMu.Unlock()
		return
	}
	lifecycle := &acpLifecycle{stop: make(chan struct{}), done: make(chan struct{})}
	d.acpLifecycle = lifecycle
	d.acpLifecycleMu.Unlock()
	go d.runACPLifecycle(lifecycle)
}

func (d *cathedralDaemon) stopACPLifecycle() {
	if d == nil {
		return
	}
	d.acpLifecycleMu.Lock()
	lifecycle := d.acpLifecycle
	d.acpLifecycle = nil
	d.acpLifecycleMu.Unlock()
	if lifecycle == nil {
		return
	}
	lifecycle.once.Do(func() { close(lifecycle.stop) })
	select {
	case <-lifecycle.done:
	case <-time.After(2 * time.Second):
	}
}

func (d *cathedralDaemon) runACPLifecycle(lifecycle *acpLifecycle) {
	defer close(lifecycle.done)
	ticker := time.NewTicker(acpIdleReapTick)
	defer ticker.Stop()
	for {
		select {
		case <-lifecycle.stop:
			return
		case <-ticker.C:
			d.reapIdleACPSessions(time.Now())
		}
	}
}

// reapIdleACPSessions closes every ACP session idle past the timeout. The
// persisted session id is intentionally untouched: eviction is a process
// decision, not a provider-state reset.
func (d *cathedralDaemon) reapIdleACPSessions(now time.Time) {
	timeout := acpIdleTimeout()
	if timeout == 0 {
		return
	}
	d.acpMu.Lock()
	candidates := make(map[string]*agyACPSession, len(d.acpSessions))
	for sessionID, s := range d.acpSessions {
		if s == nil {
			continue
		}
		last := s.lastActiveAt()
		// A session that was never touched has no activity baseline; leave it
		// alone rather than guess.
		if last.IsZero() || now.Sub(last) < timeout {
			continue
		}
		candidates[sessionID] = s
	}
	d.acpMu.Unlock()
	if len(candidates) == 0 {
		return
	}
	for sessionID, s := range candidates {
		// Busy checks take other locks, so they run outside acpMu.
		if d.acpSessionBusy(sessionID) {
			continue
		}
		d.acpMu.Lock()
		current, ok := d.acpSessions[sessionID]
		if !ok || current != s {
			d.acpMu.Unlock()
			continue
		}
		delete(d.acpSessions, sessionID)
		d.acpMu.Unlock()
		d.retireIdleACPSession(sessionID, s)
	}
}

// retireIdleACPSession asks the agent to drop the session (best effort, only
// when it advertised session/close or session/delete) and then stops the
// process. Callers have already removed it from d.acpSessions.
func (d *cathedralDaemon) retireIdleACPSession(sessionID string, s *agyACPSession) {
	if s == nil {
		return
	}
	s.cleanupNativeSession(acpIdleCloseTimeout)
	s.close()
	if d.hub != nil {
		d.hub.broadcast(map[string]any{
			"type":       "acp_session_idle_closed",
			"session_id": sessionID,
			"provider":   s.provider,
		})
	}
}

// acpSessionBusy reports whether anything still needs the live process: a
// running (or steered) turn, a side chat, a pending approval or elicitation,
// or a subagent the agent is still serving. An idle-chat tab is not activity.
func (d *cathedralDaemon) acpSessionBusy(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	if d.hasActiveTurn(sessionID) {
		return true
	}
	if d.hasActiveBtw(sessionID) {
		return true
	}
	if d.hasPendingSteer(sessionID) {
		return true
	}
	if d.hasPendingApproval(sessionID) || d.hasPendingElicitation(sessionID) {
		return true
	}
	return d.hasRunningSubagents(sessionID)
}

func (d *cathedralDaemon) hasActiveTurn(sessionID string) bool {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	return d.activeTurns[sessionID] != nil
}

func (d *cathedralDaemon) hasPendingSteer(sessionID string) bool {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	return d.pendingSteers[sessionID] != nil
}

func (d *cathedralDaemon) hasActiveBtw(sessionID string) bool {
	d.btwMu.Lock()
	defer d.btwMu.Unlock()
	return d.btwTurns[sessionID] != nil
}

func (d *cathedralDaemon) hasPendingApproval(sessionID string) bool {
	d.approvalMu.Lock()
	defer d.approvalMu.Unlock()
	for _, ap := range d.approvals {
		if ap != nil && ap.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (d *cathedralDaemon) hasPendingElicitation(sessionID string) bool {
	d.elicitationMu.Lock()
	defer d.elicitationMu.Unlock()
	for _, req := range d.elicitations {
		if req != nil && req.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (d *cathedralDaemon) hasRunningSubagents(sessionID string) bool {
	d.subagentMu.Lock()
	for _, queued := range d.subagentQueue {
		if queued.task.SessionID == sessionID {
			d.subagentMu.Unlock()
			return true
		}
	}
	d.subagentMu.Unlock()
	if d.store == nil {
		return false
	}
	tasks, err := d.store.listSubagentTasks(sessionID)
	if err != nil {
		// A store error must not turn into an eviction of a possibly busy session.
		return true
	}
	for _, task := range tasks {
		switch task.Status {
		case "running", "queued", "pending":
			return true
		}
	}
	return false
}

func (s *agyACPSession) writeInitialize(initID int) error {
	return s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      initID,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion":    1,
			"clientInfo":         map[string]any{"name": "cathedral", "version": "0.2.0"},
			"clientCapabilities": acpCapabilitiesFor(s.sessionDialect()),
		},
	})
}
