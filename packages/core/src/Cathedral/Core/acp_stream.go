package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type acpStreamResult struct {
	Thinking string
	Content  string
	ToolLogs []toolCallLog
	Parts    []messagePartRecord
}

// Rune budgets of the ACP context prefix. The whole prefix is bounded because
// ACP only receives text, but a bound must always be visible in the text.
const (
	acpHistoryMessageRunes    = 6000
	acpHistoryAttachmentRunes = 6000
	acpHistoryPrefixRunes     = 60000
	// acpHistoryReplayMessages bounds how many prior messages a freshly
	// created ACP session receives: only the tail is replayed, the system
	// prompt always travels with it.
	acpHistoryReplayMessages = 10
)

// truncateRunesTail truncates s to its last limit runes (keeping the suffix,
// where the newest context lives), marking the cut with a leading ellipsis.
// A non-positive limit leaves s untouched.
func truncateRunesTail(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return "…\n" + string(r[len(r)-limit:])
}

// acpImageBlocked reports whether attaching images must be refused outright:
// the provider explicitly advertised no image support (supportsImages is a
// known false) and the turn carries at least one image. Unknown support
// (nil) is left to the provider.
func acpImageBlocked(supports *bool, n int) bool {
	return n > 0 && supports != nil && !*supports
}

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

// acpReferenceLines renders one turn's `@` references for ACP prompts.
// File and directory references travel as `@path` lines only — the agent
// reads the workspace itself, so inlining the snapshot would spend prompt
// budget on text the agent can open on demand (and go stale). Session
// references keep their excerpt: there is no path for the agent to open.
func acpReferenceLines(ctx *messageContext) string {
	if ctx == nil || len(ctx.References) == 0 {
		return ""
	}
	parts := []string{}
	for _, ref := range ctx.References {
		if strings.EqualFold(strings.TrimSpace(ref.Kind), "session") {
			if strings.TrimSpace(ref.Content) != "" {
				parts = append(parts, ref.Content)
			}
			continue
		}
		target := strings.TrimSpace(ref.Target)
		if target == "" {
			continue
		}
		line := "@" + target
		switch strings.ToLower(strings.TrimSpace(ref.Status)) {
		case "missing":
			line += " (недоступен)"
		case "truncated":
			line += " (частично)"
		}
		parts = append(parts, line)
	}
	return strings.Join(parts, "\n")
}

// acpResourceLinks builds baseline `resource_link` prompt blocks for the
// file and directory references of one turn, resolving each target inside
// the session workspace. Targets escaping the workspace (or duplicated
// links) are skipped: the `@path` line still names them in the text block.
func acpResourceLinks(ctx *messageContext, workspaceDir string) []map[string]any {
	if ctx == nil || strings.TrimSpace(workspaceDir) == "" {
		return nil
	}
	root := filepath.Clean(workspaceDir)
	seen := map[string]bool{}
	links := []map[string]any{}
	for _, ref := range ctx.References {
		if strings.EqualFold(strings.TrimSpace(ref.Kind), "session") {
			continue
		}
		target := strings.TrimSpace(ref.Target)
		if target == "" {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(target))
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		uri := (&url.URL{Scheme: "file", Path: abs}).String()
		if seen[uri] {
			continue
		}
		seen[uri] = true
		links = append(links, map[string]any{
			"type": "resource_link",
			"name": filepath.Base(abs),
			"uri":  uri,
		})
	}
	return links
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
		// `@` references travel with their message: files and directories as
		// paths (see acpReferenceLines), sessions as their snapshotted
		// excerpt, so a re-sync after compaction or a fork keeps the context
		// the turn was sent with.
		if refs := attachedContextBlock(acpReferenceLines(m.Context)); refs != "" {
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
// session/load or an unprompted warmed session) always receives the system
// prompt plus the last acpHistoryReplayMessages prior messages; a resumed
// session only receives the delta after watermark.
func (d *cathedralDaemon) buildACPContextPrompt(systemPrompt string, history []messageRecord, watermark string, reused bool) acpContextPrefix {
	prior := history
	if len(prior) > 0 {
		prior = prior[:len(prior)-1]
	}
	if !reused {
		if len(prior) == 0 {
			return acpContextPrefix{Text: strings.TrimSpace(systemPrompt), HasSystem: true}
		}
		priorTail := prior
		if len(priorTail) > acpHistoryReplayMessages {
			priorTail = priorTail[len(priorTail)-acpHistoryReplayMessages:]
		}
		return acpContextPrefix{
			Text:      truncateRunesTail(d.newACPContextPrefix(systemPrompt, priorTail), acpHistoryPrefixRunes),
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
			return acpContextPrefix{Text: truncateRunesTail(prefix, acpHistoryPrefixRunes)}
		}
		return acpContextPrefix{
			Text:      truncateRunesTail(d.newACPContextPrefix(systemPrompt, prior), acpHistoryPrefixRunes),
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
		attachedContextBlock(acpReferenceLines(last.Context), strings.Join(attachmentBlocks, "\n\n")),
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
		s, err = d.startACPSessionForMCP(ctx, provider, d.workspaceForSession(sessionID), "", "", "", nil)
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
	// Flush any trailing frames buffered in s.msgCh while the session was idle
	// between turns so they cannot leak into this turn's prompt/setup.
	s.drainIdle()

	tracker := newACPToolTracker(d, sessionID)
	tracker.assistantID = assistantID
	tracker.rootACPSessionID = s.acpSessionID
	tracker.dialect = s.sessionDialect()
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
	var (
		inBackgroundHold    bool
		parentContinuedHold bool
	)
	// Unknown sessionUpdate kinds are dropped (never fatal), but logged once
	// per kind: that is exactly where new ACP protocol surface — and the
	// non-standard subagent signals some agents use — first appears.
	unknownUpdateSeen := map[string]bool{}
	var onUpdate func(map[string]any)
	onUpdate = func(params map[string]any) {
		upd, ok := params["update"].(map[string]any)
		if !ok {
			return
		}
		updType, _ := upd["sessionUpdate"].(string)
		child := tracker.trackerDialect().childSessionID(params, upd, s.acpSessionID)
		if inBackgroundHold && child == "" && !tracker.hasOpenWork() {
			switch updType {
			case "agent_thought_chunk", "agent_message_chunk", "", "tool_call":
				parentContinuedHold = true
			}
		}
		switch updType {
		case "agent_thought_chunk":
			if txt := acpContentText(upd["content"]); txt != "" {
				if child != "" {
					tracker.appendChildThinking(child, txt)
					checkpointACP(false)
				} else {
					fullThought.WriteString(txt)
					tracker.appendTextPart("thinking", txt)
					checkpointACP(false)
					onThinking(txt)
				}
			}
		case "agent_message_chunk", "":
			if txt := acpContentText(upd["content"]); txt != "" {
				if child != "" {
					tracker.appendChildText(child, txt)
					checkpointACP(false)
				} else if acpChunkThinking(upd["content"]) {
					fullThought.WriteString(txt)
					tracker.appendTextPart("thinking", txt)
					checkpointACP(false)
					onThinking(txt)
				} else if ends := tracker.trackerDialect().subagentEnds(txt); len(ends) > 0 {
					// The agent wraps up a subagent: close its task, do not
					// append the notify to the parent answer.
					for _, end := range ends {
						if task := tracker.taskBySession[end.Session]; task != nil {
							tracker.endTask(task, end.Status)
						}
					}
					checkpointACP(true)
				} else if session := tracker.trackerDialect().backgroundReceiptText(txt); session != "" {
					// Launch receipt in the parent's text stream: bind it
					// as background work, do not append it to the answer.
					tracker.noteBackgroundReceipt(session)
					checkpointACP(true)
				} else {
					full.WriteString(txt)
					tracker.appendTextPart("text", txt)
					checkpointACP(false)
					onDelta(txt)
				}
			}
		case "tool_call", "tool_call_update":
			// Only starts/finishes force a checkpoint; intermediate output
			// chunks ride the throttled path instead of fsyncing per chunk.
			checkpointACP(tracker.handleToolUpdate(upd, child))
		case "usage_update":
			if child != "" {
				tracker.recordChildUsage(child, upd)
			} else {
				d.acpUsageUpdate(sessionID, provider, activeModel, params, onUsage)
			}
		case "compaction_update":
			checkpointACP(tracker.handleCompactionUpdate(upd, child))
		case "compaction_summary_chunk":
			checkpointACP(tracker.handleCompactionSummaryChunk(upd, child))
		case "available_commands_update":
			s.metaMu.Lock()
			s.availableCommands = parseACPAvailableCommands(upd["availableCommands"])
			s.metaMu.Unlock()
			d.broadcastACPAvailableCommands(s, sessionID)
			d.broadcastACPControls(s, sessionID)
		case "config_option_update":
			if b, mErr := json.Marshal(upd); mErr == nil {
				var setup acpSessionSetup
				if json.Unmarshal(b, &setup) == nil && len(setup.ConfigOptions) > 0 {
					s.applySetup(setup)
					d.broadcastACPControls(s, sessionID)
				}
			}
		case "current_mode_update":
			if modeID, ok := upd["currentModeId"].(string); ok && strings.TrimSpace(modeID) != "" {
				s.metaMu.Lock()
				s.currentModeID = strings.TrimSpace(modeID)
				s.metaMu.Unlock()
				tracker.broadcastTurnEvent(map[string]any{
					"type":       "acp_mode_updated",
					"session_id": sessionID,
					"mode_id":    strings.TrimSpace(modeID),
				})
				d.broadcastACPControls(s, sessionID)
			}
		case "session_info_update":
			if child == "" {
				// Legacy compaction notices ride session_info_update's
				// _meta on some agents: fold them into the synthetic
				// compaction tool row like a compaction_update frame.
				if meta, ok := upd["_meta"].(map[string]any); ok {
					if comp, ok := meta["opencode/compaction"].(map[string]any); ok {
						messageID, _ := comp["messageId"].(string)
						upd2 := map[string]any{
							"compactionId": firstNonEmpty(strings.TrimSpace(messageID), "run"),
							"status":       comp["status"],
							"summary":      comp["summary"],
							"error":        comp["error"],
						}
						if tracker.handleCompactionUpdate(upd2, "") {
							checkpointACP(true)
						}
					}
				}
				if attempt, delayMs, message, cleared, ok := acpRetryInfo(upd); ok {
					tracker.broadcastTurnEvent(map[string]any{
						"type":       "acp_retry",
						"session_id": sessionID,
						"attempt":    attempt,
						"delay_ms":   delayMs,
						"message":    message,
						"cleared":    cleared,
					})
				}
			}
		default:
			if updType != "" && !unknownUpdateSeen[updType] {
				unknownUpdateSeen[updType] = true
				_, _ = fmt.Fprintf(os.Stderr, "cathedral acp: ignoring unknown sessionUpdate %q (provider=%s)\n", updType, provider)
			}
		case "plan":
			if entries := parseACPPlanEntries(upd["entries"]); entries != nil {
				s.metaMu.Lock()
				s.lastPlan = entries
				s.metaMu.Unlock()
				tracker.broadcastTurnEvent(map[string]any{
					"type":       "acp_plan_updated",
					"session_id": sessionID,
					"entries":    entries,
				})
			}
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

	if acpImageBlocked(s.supportsImages, len(promptImages)) {
		return acpStreamResult{}, fmt.Errorf("Провайдер %s не поддерживает изображения: уберите вложения или выберите другую модель", provider)
	}

	promptBlocks := []map[string]any{}
	if strings.TrimSpace(fullPrompt) != "" {
		promptBlocks = append(promptBlocks, map[string]any{"type": "text", "text": fullPrompt})
	}
	// Baseline resource links for `@file`/`@dir` references: the text block
	// already names each target as `@path`; the link lets the agent open it
	// without guessing (projector's promptBlocks shape).
	promptBlocks = append(promptBlocks, acpResourceLinks(last.Context, s.workspaceDir)...)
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
	// Commands learned from session/new|load setup (or an early update)
	// reach the UI once, before the prompt goes out.
	d.broadcastACPAvailableCommands(s, sessionID)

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
				s.replyUnsupportedAgentRequest(msg)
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

	if msg, bad := acpStopReasonError(promptRes); bad {
		logs := tracker.finishAll(true)
		checkpointACP(true)
		return acpStreamResult{
			Thinking: fullThought.String(),
			Content:  full.String(),
			ToolLogs: logs,
			Parts:    tracker.parts,
		}, errors.New(msg)
	}

	// A background subagent answers at once and keeps working on this same
	// connection; the prompt response is the end of the parent step, not of the
	// children. Keep reading until every child reported and the wire went quiet,
	// so the continuation the agent starts afterwards lands in this answer.
	// The hold triggers on any blocking open work — an unended task or a
	// tool call that never got a terminal update — not only on tasks already
	// recognized as background: the prompt response is not proof the work
	// settled, and finalizing here would strand the late frames in the
	// channel for the next turn to trip over. Detached background shell
	// commands are the one exception: they outlive the turn by design and
	// must not hold it open.
	if tracker.hasBlockingOpenWork() {
		const settle = 3 * time.Second
		const followUpGrace = 20 * time.Second
		const idleCap = 30 * time.Second
		inBackgroundHold = true
		tracker.pollIdleOutcomes()
		holdUpdate := func(params map[string]any) {
			onUpdate(params)
			if tracker.pollIdleOutcomes() {
				checkpointACP(true)
			}
		}
		holdCtx, holdCancel := context.WithTimeout(ctx, 20*time.Minute)
		holdErr := s.awaitBackgroundSettle(
			holdCtx,
			settle,
			followUpGrace,
			idleCap,
			time.Second,
			tracker.hasBlockingOpenWork,
			func() bool {
				return tracker.hadTasks() && !parentContinuedHold
			},
			func() {
				if tracker.pollIdleOutcomes() {
					checkpointACP(true)
				}
			},
			func() {
				tracker.pollIdleOutcomes()
				tracker.releaseBackground("ok", "no completion notify; released after inactivity")
			},
			holdUpdate,
			handleAgentReq,
		)
		inBackgroundHold = false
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

// ffiLLMStepWithTools is the resolved-tool variant: Flick already merged
// built-ins, wrap additions and overrides; Go only converts to the provider
// payload and keeps the existing availability restrictions.
func ffiLLMStepWithTools(_ *flickrt.Fiber, daemonVal, sessionVal, messageVal, providerVal, modelVal, thinkingVal, systemVal, toolsVal, specsVal, historyVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	messageID := flickrt.AsString(messageVal)
	history := []messageRecord{}
	for _, item := range valuesFromList(historyVal) {
		history = append(history, messageFromValue(item))
	}
	ctx := context.Background()
	d.turnsMu.Lock()
	if turn := d.activeTurns[sessionID]; turn != nil && turn.id == messageID && turn.ctx != nil {
		ctx = turn.ctx
	}
	d.turnsMu.Unlock()
	step := d.llmStep(
		ctx, sessionID, messageID,
		flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsString(thinkingVal),
		flickrt.AsString(systemVal), flickrt.AsBool(toolsVal), history,
		toolSpecsFromValue(specsVal), true,
	)
	return stepResultValue(step)
}
