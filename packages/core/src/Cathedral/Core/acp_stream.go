package main

import (
	"context"
	"encoding/json"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type acpStreamResult struct {
	Acquisition acpAcquisition
	Thinking    string
	Content     string
	ToolLogs    []toolCallLog
	Parts       []messagePartRecord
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
	text, err := d.attachmentText(item)
	if err != nil {
		return attachmentOmitted(item)
	}
	runes := []rune(text)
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
func (d *cathedralDaemon) formatACPMessageBody(m messageRecord) string {
	parts := []string{}
	if content := strings.TrimSpace(m.Content); content != "" {
		parts = append(parts, truncateRunes(content, acpHistoryMessageRunes))
	}
	for _, item := range m.Attachments {
		if item.isTextAttachment() {
			parts = append(parts, d.attachmentBlockForHistory(item))
		}
	}
	if refs := attachedContextBlock(acpReferenceLines(m.Context)); refs != "" {
		parts = append(parts, refs)
	}
	if skills := skillSection(m.Context); skills != "" {
		parts = append(parts, skills)
	}
	return strings.Join(parts, "\n\n")
}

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
		body := d.formatACPMessageBody(m)
		if body == "" {
			continue
		}
		b.WriteString("[" + role + "]\n")
		b.WriteString(body)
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

func handoffTokenCap() int {
	return callHandoffTokenCapDups(os.Getenv("CATHEDRAL_CONTEXT_HANDOFF_TOKEN_CAP"))
}

type handoffEntry struct {
	Index   int    `json:"index"`
	Author  string `json:"author"`
	Content string `json:"content"`
}

// buildPortableACPHandoff selects the latest compaction summary, the original
// user request, and as many newest user/assistant turns as fit inside the
// portable handoff token budget, emitting a `read_session` pointer for any
// omitted middle turns. Selection and rendering are the Flick
// `Cathedral.Core.ContextHandoff` rules; Go gathers the summary and bodies.
func (d *cathedralDaemon) buildPortableACPHandoff(sessionID string, prior []messageRecord) string {
	summary := ""
	if d.store != nil && strings.TrimSpace(sessionID) != "" {
		if compactions, err := d.store.listCompactions(sessionID); err == nil && len(compactions) > 0 {
			summary = strings.TrimSpace(compactions[len(compactions)-1].Summary)
		}
	}
	messages := make([]handoffEntry, 0, len(prior))
	for _, m := range prior {
		if m.Author != "user" && m.Author != "assistant" {
			continue
		}
		body := d.formatACPMessageBody(m)
		if body == "" {
			continue
		}
		messages = append(messages, handoffEntry{
			Index:   len(messages),
			Author:  m.Author,
			Content: body,
		})
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		return ""
	}
	return callRenderPortableHandoffDups(sessionID, summary, string(encoded), handoffTokenCap())
}

// buildACPContextPrompt decides how much history to transfer to ACP once we
// know whether the ACP session was actually resumed (`reused`) or freshly
// created (`!reused`). A fresh session (including a fallback from a failed
// session/load, provider switch, or respawned idle session) receives a
// budgeted portable handoff (summary + original request + newest turns +
// read_session pointer for omitted turns); a resumed session only receives the
// delta after watermark.
func (d *cathedralDaemon) buildACPContextPrompt(sessionID, systemPrompt string, history []messageRecord, watermark string, reused bool) acpContextPrefix {
	prior := history
	if len(prior) > 0 {
		prior = prior[:len(prior)-1]
	}
	if !reused {
		if len(prior) == 0 {
			return acpContextPrefix{Text: strings.TrimSpace(systemPrompt), HasSystem: true}
		}
		return acpContextPrefix{
			Text:      d.newACPContextPrefix(sessionID, systemPrompt, prior),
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
			Text:      d.newACPContextPrefix(sessionID, systemPrompt, prior),
			HasSystem: true,
		}
	}
	// Resumed via session/load before the first watermark landed (e.g. after an
	// interrupted first turn): the ACP session already holds its prior turn.
	return acpContextPrefix{}
}

func (d *cathedralDaemon) newACPContextPrefix(sessionID, systemPrompt string, prior []messageRecord) string {
	var b strings.Builder
	if strings.TrimSpace(systemPrompt) != "" {
		b.WriteString("=== Системные инструкции Cathedral ===\n")
		b.WriteString(strings.TrimSpace(systemPrompt))
		b.WriteString("\n\n")
	}
	b.WriteString("=== Активный контекст Cathedral (передача в новую ACP-сессию) ===\n")
	if strings.TrimSpace(sessionID) != "" {
		b.WriteString(d.buildPortableACPHandoff(sessionID, prior))
	} else {
		b.WriteString(d.formatACPHistory(prior))
	}
	return strings.TrimSpace(b.String())
}

// acpSinkDeps parameterizes the shared session/update handler used by a
// regular user turn (streamACP) and by a synthetic provider-initiated turn
// (acp_synthetic in this file). The handler folds every frame into the
// turn's tracker, checkpoint and live broadcasts; the two callers differ
// only in their builders, checkpoint target and delta callbacks.
type acpSinkDeps struct {
	d           *cathedralDaemon
	s           *agyACPSession
	sessionID   string
	provider    string
	model       string
	tracker     *acpToolTracker
	checkpoint  func(bool)
	onUsage     func(providerUsage)
	onThinking  func(string)
	onDelta     func(string)
	fullThought *strings.Builder
	full        *strings.Builder
	unknownSeen map[string]bool
	lastFrame   *atomic.Int64
	onFrame     func(params map[string]any, updType, child string)
	afterFrame  func(params map[string]any, updType, child string)
}

// makeACPUpdateHandler builds the session/update handler for one turn.
// Unknown sessionUpdate kinds are dropped (never fatal), but logged once
// per kind: that is exactly where new ACP protocol surface — and the
// non-standard subagent signals some agents use — first appears.
func (d *cathedralDaemon) makeACPUpdateHandler(deps acpSinkDeps) func(map[string]any) {
	return func(params map[string]any) {
		upd, ok := params["update"].(map[string]any)
		if !ok {
			return
		}
		s := deps.s
		tracker := deps.tracker
		updType, _ := upd["sessionUpdate"].(string)
		child := tracker.trackerDialect().childSessionID(params, upd, s.acpSessionID)
		if deps.lastFrame != nil && child == "" {
			deps.lastFrame.Store(time.Now().UnixNano())
		}
		if deps.onFrame != nil {
			deps.onFrame(params, updType, child)
		}
		defer func() {
			if deps.afterFrame != nil {
				deps.afterFrame(params, updType, child)
			}
		}()
		switch updType {
		case "agent_thought_chunk":
			if txt := acpContentText(upd["content"]); txt != "" {
				if child != "" {
					tracker.appendChildThinking(child, txt)
					deps.checkpoint(false)
				} else {
					deps.fullThought.WriteString(txt)
					tracker.appendTextPart("thinking", txt)
					deps.checkpoint(false)
					deps.onThinking(txt)
				}
			}
		case "agent_message_chunk", "":
			if txt := acpContentText(upd["content"]); txt != "" {
				if child != "" {
					tracker.appendChildText(child, txt)
					deps.checkpoint(false)
				} else if acpChunkThinking(upd["content"]) {
					deps.fullThought.WriteString(txt)
					tracker.appendTextPart("thinking", txt)
					deps.checkpoint(false)
					deps.onThinking(txt)
				} else if ends := tracker.trackerDialect().subagentEnds(txt); len(ends) > 0 {
					// The agent wraps up a subagent: close its task, do not
					// append the notify to the parent answer.
					for _, end := range ends {
						if task := tracker.taskBySession[end.Session]; task != nil {
							tracker.endTask(task, end.Status)
						}
					}
					deps.checkpoint(true)
				} else if session := tracker.trackerDialect().backgroundReceiptText(txt); session != "" {
					// Launch receipt in the parent's text stream: bind it
					// as background work, do not append it to the answer.
					tracker.noteBackgroundReceipt(session)
					deps.checkpoint(true)
				} else {
					deps.full.WriteString(txt)
					tracker.appendTextPart("text", txt)
					deps.checkpoint(false)
					deps.onDelta(txt)
				}
			}
		case "tool_call", "tool_call_update":
			// Only starts/finishes force a checkpoint; intermediate output
			// chunks ride the throttled path instead of fsyncing per chunk.
			deps.checkpoint(tracker.handleToolUpdate(upd, child))
		case "usage_update":
			if child != "" {
				tracker.recordChildUsage(child, upd)
			} else {
				d.acpUsageUpdate(deps.sessionID, deps.provider, deps.model, params, deps.onUsage)
			}
		case "compaction_update":
			if child == "" {
				if rawStatus, _ := upd["status"].(string); normalizeACPCompactionStatus(rawStatus) == "completed" {
					s.markCompacted()
				}
			}
			deps.checkpoint(tracker.handleCompactionUpdate(upd, child))
		case "compaction_summary_chunk":
			deps.checkpoint(tracker.handleCompactionSummaryChunk(upd, child))
		case "available_commands_update":
			s.metaMu.Lock()
			s.availableCommands = parseACPAvailableCommands(upd["availableCommands"])
			s.metaMu.Unlock()
			d.broadcastACPAvailableCommands(s, deps.sessionID)
			d.broadcastACPControls(s, deps.sessionID)
		case "config_option_update":
			if b, mErr := json.Marshal(upd); mErr == nil {
				var setup acpSessionSetup
				if json.Unmarshal(b, &setup) == nil && len(setup.ConfigOptions) > 0 {
					s.applySetup(setup)
					d.broadcastACPControls(s, deps.sessionID)
				}
			}
		case "current_mode_update":
			if modeID, ok := upd["currentModeId"].(string); ok && strings.TrimSpace(modeID) != "" {
				s.metaMu.Lock()
				s.currentModeID = strings.TrimSpace(modeID)
				s.metaMu.Unlock()
				tracker.broadcastTurnEvent(map[string]any{
					"type":       "acp_mode_updated",
					"session_id": deps.sessionID,
					"mode_id":    strings.TrimSpace(modeID),
				})
				d.broadcastACPControls(s, deps.sessionID)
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
						if rawStatus, _ := comp["status"].(string); normalizeACPCompactionStatus(rawStatus) == "completed" {
							s.markCompacted()
						}
						if tracker.handleCompactionUpdate(upd2, "") {
							deps.checkpoint(true)
						}
					}
				}
				if attempt, delayMs, message, cleared, ok := acpRetryInfo(upd); ok {
					tracker.broadcastTurnEvent(map[string]any{
						"type":       "acp_retry",
						"session_id": deps.sessionID,
						"attempt":    attempt,
						"delay_ms":   delayMs,
						"message":    message,
						"cleared":    cleared,
					})
				}
			}
		default:
			if updType != "" && deps.unknownSeen != nil && !deps.unknownSeen[updType] {
				deps.unknownSeen[updType] = true
				_, _ = fmt.Fprintf(os.Stderr, "cathedral acp: ignoring unknown sessionUpdate %q (provider=%s)\n", updType, deps.provider)
			}
		case "plan":
			if entries := parseACPPlanEntries(upd["entries"]); entries != nil {
				s.metaMu.Lock()
				s.lastPlan = entries
				s.metaMu.Unlock()
				tracker.broadcastTurnEvent(map[string]any{
					"type":       "acp_plan_updated",
					"session_id": deps.sessionID,
					"entries":    entries,
				})
			}
		}
	}
}

func (d *cathedralDaemon) streamACP(
	ctx context.Context,
	provider, sessionID, assistantID, model, thinking, systemPrompt string,
	history []messageRecord,
	onUsage func(providerUsage),
	onThinking func(string),
	onDelta func(string),
) (result acpStreamResult, streamErr error) {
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
			if text, readErr := d.attachmentText(item); readErr == nil {
				block = attachmentBlock(item, text)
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
	var acquisition acpAcquisition
	defer func() { result.Acquisition = acquisition }()
	var err error
	if persistent {
		s, acquisition, err = d.getOrCreateACPSession(ctx, provider, sessionID, forceNew)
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
		s, acquisition, err = d.getOrCreateACPSession(ctx, provider, sessionID, forceNew)
		if err != nil {
			return acpStreamResult{}, err
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	// The idle reaper counts from the end of the turn, not its start.
	defer func() { s.touch() }()

	prefix := d.buildACPContextPrompt(sessionID, systemPrompt, history, watermark, acquisition.warm)
	contextPrefix := prefix.Text
	// After an ACP-native compaction, the agent may have dropped Cathedral's
	// system instructions; re-deliver them once on the next turn without
	// discarding the compacted ACP session.
	if s.consumeCompacted() && acquisition.warm && !prefix.HasSystem && strings.TrimSpace(systemPrompt) != "" {
		sysBlock := "=== Системные инструкции Cathedral ===\n" + strings.TrimSpace(systemPrompt)
		if strings.TrimSpace(contextPrefix) == "" {
			contextPrefix = sysBlock
		} else {
			contextPrefix = sysBlock + "\n\n" + contextPrefix
		}
		prefix.HasSystem = true
	}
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
	// A user turn preempts any synthetic provider-initiated turn the idle
	// handler may still be streaming (finalized as-is), and clears the
	// post-cancel quarantine. Frames arriving after this point belong to
	// this turn: the dispatch base handlers installed below route them here.
	d.preemptSyntheticOnTurnStart(s)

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
		inBackgroundHold    atomic.Bool
		parentContinuedHold atomic.Bool
		frameNano           atomic.Int64
	)
	frameNano.Store(time.Now().UnixNano())
	// Unknown sessionUpdate kinds are dropped (never fatal), but logged once
	// per kind: that is exactly where new ACP protocol surface — and the
	// non-standard subagent signals some agents use — first appears.
	unknownUpdateSeen := map[string]bool{}
	onUpdate := d.makeACPUpdateHandler(acpSinkDeps{
		d: d, s: s, sessionID: sessionID, provider: provider, model: activeModel,
		tracker: tracker, checkpoint: checkpointACP,
		onUsage: onUsage, onThinking: onThinking, onDelta: onDelta,
		fullThought: &fullThought, full: &full,
		unknownSeen: unknownUpdateSeen, lastFrame: &frameNano,
		onFrame: func(_ map[string]any, updType, child string) {
			if inBackgroundHold.Load() && child == "" && !tracker.hasOpenWork() {
				switch updType {
				case "agent_thought_chunk", "agent_message_chunk", "", "tool_call":
					parentContinuedHold.Store(true)
				}
			}
		},
		afterFrame: func(_ map[string]any, _, _ string) {
			if inBackgroundHold.Load() && tracker.pollIdleOutcomes() {
				checkpointACP(true)
			}
		},
	})
	// Install the turn's handlers as the dispatch base pair so frames land
	// here between waits too, not only while a waitForResponse override is
	// active. Restored to the idle handler on every exit path.
	restoreBase := s.setBaseHandlers(onUpdate, func(msg agyRPCMessage) {
		handleAgentReq(ctx, msg)
	})
	defer restoreBase()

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
		mime, encoded, readErr := d.attachmentBase64(item)
		if readErr != nil {
			continue
		}
		promptBlocks = append(promptBlocks, map[string]any{
			"type":     "image",
			"mimeType": mime,
			"data":     encoded,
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
			// Pass onUpdate (not nil) so final tool/thinking/text frames the
			// agent emits while cancelling still land in the tracker and
			// the accumulated thinking/content buffers instead of being
			// dropped as the prompt response drains.
			_, drainErr := s.waitForResponse(drainCtx, promptID, onUpdate, cancelReq)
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
		if hasUsage && preferACPPromptUsage(u, maxUsageTotal) {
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
		inBackgroundHold.Store(true)
		tracker.pollIdleOutcomes()
		holdCtx, holdCancel := context.WithTimeout(ctx, 20*time.Minute)
		holdErr := s.awaitBackgroundSettle(
			holdCtx,
			settle,
			followUpGrace,
			idleCap,
			time.Second,
			tracker.hasBlockingOpenWork,
			tracker.hasOpenTasks,
			func() bool {
				return tracker.hadTasks() && !parentContinuedHold.Load()
			},
			func() time.Time {
				return time.Unix(0, frameNano.Load())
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
		)
		inBackgroundHold.Store(false)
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

// --- synthetic provider-initiated turns ----------------------------------
//
// Between user turns a persistent ACP session can wake on its own: a
// background subagent/shell finishes, the provider starts a continuation
// step and streams root-session frames with no prompt open. The idle
// handler below (installed as the dispatch fallback for stored sessions)
// turns the first such frame into a synthetic assistant turn owned by the
// Go daemon — a real message row streamed live, finalized after a quiet
// window with no open work. Root frames that are pure metering (usage,
// plan, commands) never create a turn; child-session frames project onto
// the owning message's persisted child snapshot instead.

// acpSyntheticTurn is one provider-initiated continuation turn.
type acpSyntheticTurn struct {
	assistantID    string
	parentID       string
	sessionID      string
	provider       string
	model          string
	ctx            context.Context
	cancel         context.CancelFunc
	tracker        *acpToolTracker
	sink           func(map[string]any)
	checkpoint     func(bool)
	quiet          time.Duration
	maxDur         time.Duration
	draft          messageRecord
	fullThought    strings.Builder
	full           strings.Builder
	lastFrame      atomic.Int64
	startedAt      time.Time
	lastCheckpoint time.Time
	materialized   bool
	hadPermission  bool
	finalized      bool
}

type acpSyntheticReason int

const (
	synthDone acpSyntheticReason = iota
	synthCancelled
	synthPreempt
	synthCap
	synthClosed
)

// acpSyntheticTrigger reports whether a root-session frame should open a
// synthetic turn: streamed content or tool work the provider started on
// its own. Metering frames (usage/plan/session-info/commands) never do.
func acpSyntheticTrigger(updType string, upd map[string]any) bool {
	switch updType {
	case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update":
		return true
	case "":
		return acpContentText(upd["content"]) != ""
	default:
		return false
	}
}

// bindIdleSession installs the between-turns handlers on a stored
// persistent session and defaults the synthetic-turn windows.
func (d *cathedralDaemon) bindIdleSession(s *agyACPSession, sessionID string) {
	if d == nil || s == nil || sessionID == "" {
		return
	}
	s.touch()
	s.idleMu.Lock()
	if s.idleUnknownSeen == nil {
		s.idleUnknownSeen = map[string]bool{}
	}
	if s.idleLogSeen == nil {
		s.idleLogSeen = map[string]bool{}
	}
	if s.syntheticQuiet <= 0 {
		s.syntheticQuiet = 3 * time.Second
	}
	if s.syntheticMaxTurn <= 0 {
		s.syntheticMaxTurn = 20 * time.Minute
	}
	s.idleMu.Unlock()
	s.bindIdleHandlers(
		func(params map[string]any) { d.acpIdleUpdate(s, sessionID, params) },
		func(msg agyRPCMessage) { d.acpIdleRequest(s, sessionID, msg) },
	)
}

// idleLogOnceLocked logs a dropped idle frame category once per session.
// Callers hold s.idleMu.
func (s *agyACPSession) idleLogOnceLocked(key, format string, args ...any) {
	if s.idleLogSeen == nil {
		s.idleLogSeen = map[string]bool{}
	}
	if s.idleLogSeen[key] {
		return
	}
	s.idleLogSeen[key] = true
	msg := fmt.Sprintf(format, args...)
	_, _ = fmt.Fprintf(os.Stderr, "cathedral acp: %s\n", msg)
}

// preemptSyntheticOnTurnStart finalizes any synthetic turn the idle
// handler is still streaming (a user prompt wins) and lifts the
// post-cancel quarantine.
func (d *cathedralDaemon) preemptSyntheticOnTurnStart(s *agyACPSession) {
	if d == nil || s == nil {
		return
	}
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	if s.synthetic != nil {
		d.finalizeSyntheticLocked(s, s.synthetic, synthPreempt)
	}
	s.quarantine = false
}

// acpIdleUpdate is the dispatch fallback for frames arriving while no user
// turn owns the session. It routes to the live synthetic turn when one is
// open, projects child frames onto persisted snapshots, opens a synthetic
// turn on provider-initiated root content, and otherwise applies the
// metering-only frame kinds without creating a turn.
func (d *cathedralDaemon) acpIdleUpdate(s *agyACPSession, sessionID string, params map[string]any) {
	upd, ok := params["update"].(map[string]any)
	if !ok {
		return
	}
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	if s.isClosing() {
		return
	}
	updType, _ := upd["sessionUpdate"].(string)
	child := s.sessionDialect().childSessionID(params, upd, s.acpSessionID)
	if s.quarantine {
		s.idleLogOnceLocked("quarantine", "dropping %q frames after user cancel until next prompt (provider=%s)", updType, s.provider)
		return
	}
	if s.synthetic != nil {
		s.synthetic.sink(params)
		return
	}
	if child != "" {
		d.projectLateChildFrameLocked(s, sessionID, upd, updType, child)
		return
	}
	if acpSyntheticTrigger(updType, upd) {
		if st, started := d.startSyntheticLocked(s, sessionID); started {
			st.sink(params)
		} else {
			s.idleLogOnceLocked("synthetic-start-failed", "provider wake frame %q dropped: synthetic turn not started (provider=%s)", updType, s.provider)
		}
		return
	}
	d.acpIdleMeteringLocked(s, sessionID, params, upd, updType)
}

// acpIdleMeteringLocked applies the frame kinds that carry no streamed
// answer while idle: context metering, commands, controls, retry notices
// and plans update the session/UI without opening a turn. Callers hold
// s.idleMu.
func (d *cathedralDaemon) acpIdleMeteringLocked(s *agyACPSession, sessionID string, params, upd map[string]any, updType string) {
	switch updType {
	case "usage_update":
		d.acpUsageUpdate(sessionID, s.provider, s.currentModel, params, func(u providerUsage) {
			_ = d.recordSessionUsage(sessionID, firstNonEmpty(s.currentModel, ""), u)
		})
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
			if d.hub != nil {
				d.hub.broadcast(map[string]any{
					"type":       "acp_mode_updated",
					"session_id": sessionID,
					"mode_id":    strings.TrimSpace(modeID),
				})
			}
			d.broadcastACPControls(s, sessionID)
		}
	case "session_info_update":
		if attempt, delayMs, message, cleared, ok := acpRetryInfo(upd); ok && d.hub != nil {
			d.hub.broadcast(map[string]any{
				"type":       "acp_retry",
				"session_id": sessionID,
				"attempt":    attempt,
				"delay_ms":   delayMs,
				"message":    message,
				"cleared":    cleared,
			})
		}
	case "plan":
		if entries := parseACPPlanEntries(upd["entries"]); entries != nil {
			s.metaMu.Lock()
			s.lastPlan = entries
			s.metaMu.Unlock()
			if d.hub != nil {
				d.hub.broadcast(map[string]any{
					"type":       "acp_plan_updated",
					"session_id": sessionID,
					"entries":    entries,
				})
			}
		}
	case "compaction_update", "compaction_summary_chunk":
		s.idleLogOnceLocked("idle-"+updType, "dropping %q between turns (no live turn to fold it into, provider=%s)", updType, s.provider)
	default:
		if updType != "" {
			if s.idleUnknownSeen == nil {
				s.idleUnknownSeen = map[string]bool{}
			}
			if !s.idleUnknownSeen[updType] {
				s.idleUnknownSeen[updType] = true
				_, _ = fmt.Fprintf(os.Stderr, "cathedral acp: ignoring unknown sessionUpdate %q (provider=%s)\n", updType, s.provider)
			}
		}
	}
}

// acpIdleRequest answers agent-to-client requests arriving between turns.
// A permission/elicitation request is itself wake evidence: it opens the
// synthetic turn (when none is live) so the approval has a turn context,
// then delegates to the normal permission flow. In quarantine (after a
// user cancel) requests are refused without prompting.
func (d *cathedralDaemon) acpIdleRequest(s *agyACPSession, sessionID string, msg agyRPCMessage) {
	if s.isClosing() {
		s.replyUnsupportedAgentRequest(msg)
		return
	}
	s.idleMu.Lock()
	if s.quarantine {
		s.idleMu.Unlock()
		if msg.Method == "session/request_permission" {
			_ = s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
			})
		} else {
			s.replyUnsupportedAgentRequest(msg)
		}
		return
	}
	st := s.synthetic
	if st == nil && (msg.Method == "session/request_permission" || msg.Method == "elicitation/create") {
		if started, ok := d.startSyntheticLocked(s, sessionID); ok {
			st = started
		}
	}
	if st != nil {
		st.hadPermission = true
		ctx := st.ctx
		s.idleMu.Unlock()
		d.handleACPAgentRequest(ctx, s, sessionID, msg)
		return
	}
	s.idleMu.Unlock()
	s.replyUnsupportedAgentRequest(msg)
}

// startSyntheticLocked opens a synthetic turn for the session. Callers
// hold s.idleMu. It fails cleanly (no row, no registration) when a user
// turn is already active for the session — that turn owns the stream.
func (d *cathedralDaemon) startSyntheticLocked(s *agyACPSession, sessionID string) (*acpSyntheticTurn, bool) {
	if s.synthetic != nil {
		return s.synthetic, true
	}
	if d.store == nil {
		return nil, false
	}
	sess, err := d.store.getSession(sessionID)
	if err != nil || sess == nil || !isACPProvider(sess.Provider) {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	assistantID := newID("msg")
	turn := &activeTurn{id: assistantID, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	d.turnsMu.Lock()
	if d.activeTurns == nil {
		d.activeTurns = map[string]*activeTurn{}
	}
	if d.activeTurnsByID == nil {
		d.activeTurnsByID = map[string]*activeTurn{}
	}
	if _, active := d.activeTurns[sessionID]; active {
		d.turnsMu.Unlock()
		cancel()
		return nil, false
	}
	d.activeTurns[sessionID] = turn
	d.activeTurnsByID[assistantID] = turn
	d.turnsMu.Unlock()

	model := firstNonEmpty(sess.Model, s.currentModel)
	tracker := newACPToolTracker(d, sessionID)
	tracker.assistantID = assistantID
	tracker.rootACPSessionID = s.acpSessionID
	tracker.dialect = s.sessionDialect()

	st := &acpSyntheticTurn{
		assistantID: assistantID,
		parentID:    sess.ActiveHeadID,
		sessionID:   sessionID,
		provider:    sess.Provider,
		model:       model,
		ctx:         ctx,
		cancel:      cancel,
		tracker:     tracker,
		draft: messageRecord{
			ID: assistantID, SessionID: sessionID, ParentID: sess.ActiveHeadID,
			Author: "assistant", Model: model,
			CreatedAt: time.Now().UTC().Format(time.RFC3339), Status: "streaming",
		},
		startedAt: time.Now(),
	}
	st.lastFrame.Store(st.startedAt.UnixNano())
	st.quiet = s.syntheticQuiet
	if st.quiet <= 0 {
		st.quiet = 3 * time.Second
	}
	st.maxDur = s.syntheticMaxTurn
	if st.maxDur <= 0 {
		st.maxDur = 20 * time.Minute
	}
	st.checkpoint = func(force bool) { d.checkpointSyntheticLocked(s, st, force) }
	if s.idleUnknownSeen == nil {
		s.idleUnknownSeen = map[string]bool{}
	}
	st.sink = d.makeACPUpdateHandler(acpSinkDeps{
		d: d, s: s, sessionID: sessionID, provider: sess.Provider, model: model,
		tracker: tracker, checkpoint: st.checkpoint,
		onUsage: func(u providerUsage) { _ = d.recordSessionUsage(sessionID, model, u) },
		onThinking: func(delta string) {
			if d.hub != nil {
				d.hub.broadcast(map[string]any{"type": "thinking_delta", "session_id": sessionID, "message_id": assistantID, "delta": delta, "model": model})
			}
		},
		onDelta: func(delta string) {
			if d.hub != nil {
				d.hub.broadcast(map[string]any{"type": "token_delta", "session_id": sessionID, "message_id": assistantID, "delta": delta, "model": model})
			}
		},
		fullThought: &st.fullThought,
		full:        &st.full,
		unknownSeen: s.idleUnknownSeen,
		lastFrame:   &st.lastFrame,
	})
	s.synthetic = st
	go d.watchSynthetic(s, st)
	return st, true
}

// checkpointSyntheticLocked publishes and (throttled) persists the
// synthetic draft. The message row and its message_created broadcast are
// deferred until the first real content so an empty wake leaves no trace.
// Callers hold s.idleMu (via the sink or finalize).
func (d *cathedralDaemon) checkpointSyntheticLocked(s *agyACPSession, st *acpSyntheticTurn, force bool) {
	if st.finalized {
		return
	}
	thought, content := st.fullThought.String(), st.full.String()
	parts := append([]messagePartRecord{}, st.tracker.parts...)
	logs := st.tracker.snapshotLogs()
	d.publishStreaming(&st.draft, thought, content, parts, logs)
	hasContent := thought != "" || content != "" || len(parts) > 0 || len(logs) > 0
	if !hasContent && !st.hadPermission {
		return
	}
	now := time.Now()
	if !force && !st.lastCheckpoint.IsZero() && now.Sub(st.lastCheckpoint) < turnCheckpointInterval {
		return
	}
	st.lastCheckpoint = now
	rec := mergedStreamingDraft(&st.draft, thought, content, parts, logs)
	if !st.materialized {
		st.materialized = true
		_ = d.store.upsertMessage(st.draft)
		if d.hub != nil {
			d.hub.broadcast(map[string]any{"type": "message_created", "session_id": st.sessionID, "message": rec})
		}
	}
	_ = d.store.upsertMessage(rec)
}

// watchSynthetic finalizes a synthetic turn on user cancel (ctx), process
// death, the quiet window (no root frames and no open blocking work), or
// the hard duration cap. Finalization itself is serialized by s.idleMu.
func (d *cathedralDaemon) watchSynthetic(s *agyACPSession, st *acpSyntheticTurn) {
	quiet := st.quiet
	maxDur := st.maxDur
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-st.ctx.Done():
			s.idleMu.Lock()
			if !st.finalized {
				d.finalizeSyntheticLocked(s, st, synthCancelled)
			}
			s.idleMu.Unlock()
			return
		case <-s.doneCh:
			s.idleMu.Lock()
			if !st.finalized {
				d.finalizeSyntheticLocked(s, st, synthClosed)
			}
			s.idleMu.Unlock()
			return
		case now := <-ticker.C:
			s.idleMu.Lock()
			if st.finalized {
				s.idleMu.Unlock()
				return
			}
			last := time.Unix(0, st.lastFrame.Load())
			switch {
			case now.Sub(st.startedAt) >= maxDur:
				d.finalizeSyntheticLocked(s, st, synthCap)
			case now.Sub(last) >= quiet && !st.tracker.hasBlockingOpenWork():
				d.finalizeSyntheticLocked(s, st, synthDone)
			}
			done := st.finalized
			s.idleMu.Unlock()
			if done {
				return
			}
		}
	}
}

// finalizeSyntheticLocked settles a synthetic turn exactly once: persists
// the final message, advances the branch head (reparenting a user message
// that won the preempt race), moves the ACP watermark, broadcasts
// turn_done and queues the turn_end hook for Flick to fire. Callers hold
// s.idleMu.
func (d *cathedralDaemon) finalizeSyntheticLocked(s *agyACPSession, st *acpSyntheticTurn, reason acpSyntheticReason) {
	if st.finalized || s.synthetic != st {
		return
	}
	st.finalized = true
	cancelled := reason == synthCancelled || reason == synthClosed
	logs := st.tracker.finishAll(cancelled)
	content := st.full.String()
	thinking := st.fullThought.String()
	hasContent := content != "" || thinking != "" || len(st.tracker.parts) > 0 || len(logs) > 0 || st.hadPermission
	if !st.materialized && !hasContent {
		s.synthetic = nil
		if cancelled {
			s.quarantine = true
		}
		d.endTurnByID(st.sessionID, st.assistantID)
		return
	}
	if cancelled {
		d.turnsMu.Lock()
		steered := false
		if turn := d.activeTurnsByID[st.assistantID]; turn != nil {
			steered = turn.steered
		}
		d.turnsMu.Unlock()
		if !steered {
			if strings.TrimSpace(content) == "" {
				content = "[остановлено пользователем]"
			} else {
				content += "\n\n[остановлено]"
			}
		}
	}
	if reason == synthCap && strings.TrimSpace(content) != "" {
		content += "\n\n[синтетический ход прерван по таймауту]"
	}
	final := st.draft
	final.Content = content
	final.Thinking = thinking
	final.Parts = append([]messagePartRecord{}, st.tracker.parts...)
	final.ToolCalls = logs
	final.DurationMs = int(time.Since(st.startedAt).Milliseconds())
	if cancelled {
		final.Status = "cancelled"
	} else {
		final.Status = "done"
	}
	_ = d.store.upsertMessage(final)

	advanced := false
	if moved, err := d.store.advanceSessionHead(st.sessionID, st.parentID, st.assistantID); err == nil && moved {
		advanced = true
	} else if sess, serr := d.store.getSession(st.sessionID); serr == nil && sess != nil {
		// A user message won the race and already hangs under our parent:
		// splice the synthetic turn into the chain above it.
		if headMsg, ok, gerr := d.store.getMessage(sess.ActiveHeadID); gerr == nil && ok && headMsg.ParentID == st.parentID {
			if uerr := d.store.updateMessageParent(headMsg.ID, st.assistantID); uerr == nil {
				advanced = true
			}
		}
	}
	if advanced {
		_ = d.store.setACPSyncedHead(st.sessionID, st.assistantID)
	}
	if d.hub != nil {
		d.hub.broadcast(map[string]any{"type": "turn_done", "session_id": st.sessionID, "cancelled": cancelled, "message": final})
	}
	if payload, err := json.Marshal(map[string]any{
		"session_id": st.sessionID,
		"workspace":  d.workspaceForSession(st.sessionID),
		"provider":   st.provider,
		"model":      st.model,
		"cancelled":  cancelled,
		"turn_id":    st.assistantID, "status": final.Status, "steps": []any{},
		"duration_ms": final.DurationMs, "ttft_ms": final.TtftMs, "cache_read_tokens": nil,
		"assistant_content": content,
		"tool_calls_count":  len(logs),
	}); err == nil {
		_ = d.store.enqueuePendingHook(st.sessionID, string(payload))
	}
	s.synthetic = nil
	if cancelled && reason == synthCancelled {
		s.quarantine = true
	}
	d.endTurnByID(st.sessionID, st.assistantID)
}

// appendStreamText concatenates one streamed delta through a strings.Builder
// so large child snapshots do not rely on repeated += copies.
func appendStreamText(current, delta string) string {
	if delta == "" {
		return current
	}
	var b strings.Builder
	b.Grow(len(current) + len(delta))
	b.WriteString(current)
	b.WriteString(delta)
	return b.String()
}

// projectLateChildFrameLocked folds a child-session frame that arrived
// between turns into the owning message's persisted child snapshot (the
// t3code carryover model). Unbindable frames drop with a once-per-child
// log. Callers hold s.idleMu.
func (d *cathedralDaemon) projectLateChildFrameLocked(s *agyACPSession, sessionID string, upd map[string]any, updType, child string) {
	msgs, err := d.store.listMessages(sessionID)
	if err != nil {
		s.idleLogOnceLocked("child:"+child, "dropping late child frames for %s: cannot load messages (provider=%s)", child, s.provider)
		return
	}
	for i := len(msgs) - 1; i >= 0 && i >= len(msgs)-25; i-- {
		m := msgs[i]
		if m.Author != "assistant" {
			continue
		}
		for pi := range m.Parts {
			for ti := range m.Parts[pi].ToolCalls {
				snap := m.Parts[pi].ToolCalls[ti].Child
				if snap == nil || snap.ID != child {
					continue
				}
				switch updType {
				case "agent_thought_chunk":
					snap.Thinking = appendStreamText(snap.Thinking, acpContentText(upd["content"]))
				case "agent_message_chunk", "":
					snap.Text = appendStreamText(snap.Text, acpContentText(upd["content"]))
				case "tool_call", "tool_call_update":
					callID, _ := upd["toolCallId"].(string)
					title, _ := upd["title"].(string)
					status, _ := normalizeACPToolStatus(firstString(upd["status"]))
					found := false
					for gi := range snap.Tools {
						if snap.Tools[gi].CallID == callID {
							if title != "" {
								snap.Tools[gi].Title = title
							}
							terminal := status == "ok" || status == "error"
							if terminal && snap.Tools[gi].Status != status {
								snap.Events = append(snap.Events, acpChildEvent{Kind: acpChildEventKind(status), Title: firstNonEmpty(title, snap.Tools[gi].Title), Status: status, At: time.Now().UTC().Format(time.RFC3339)})
							}
							snap.Tools[gi].Status = status
							found = true
						}
					}
					if !found && callID != "" {
						snap.Tools = append(snap.Tools, acpChildToolSnapshot{CallID: callID, Title: firstNonEmpty(title, "tool"), Status: status})
					}
				case "usage_update":
					used, size := acpUsageNumbers(upd)
					if used > 0 {
						snap.UsedTokens = used
					}
					if size > 0 {
						snap.ContextSize = size
					}
				default:
					s.idleLogOnceLocked("child-kind:"+child+":"+updType, "dropping late child frame kind %q for %s (provider=%s)", updType, child, s.provider)
					return
				}
				m.Parts[pi].ToolCalls[ti].Child = snap
				_ = d.store.upsertMessage(m)
				if d.hub != nil {
					d.hub.broadcast(map[string]any{"type": "acp_child_updated", "session_id": sessionID, "child": *snap})
				}
				return
			}
		}
	}
	s.idleLogOnceLocked("child:"+child, "dropping late child frames for unbound child %s (provider=%s)", child, s.provider)
}

func firstString(v any) string {
	str, _ := v.(string)
	return str
}

// ffiTakePendingTurnEndHooks atomically drains the synthetic-turn hook
// queue (see enqueuePendingHook) for Flick's HookRuntime to fire.
func ffiTakePendingTurnEndHooks(_ *flickrt.Fiber, daemonVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	if d == nil || d.store == nil {
		return []flickrt.Value{}
	}
	hooks, err := d.store.takePendingHooks()
	if err != nil {
		return []flickrt.Value{}
	}
	out := make([]flickrt.Value, 0, len(hooks))
	for _, h := range hooks {
		out = append(out, flatRecord(
			[]string{"session_id", "payload"},
			[]flickrt.Value{h.SessionID, h.Payload},
		))
	}
	return out
}

// ffiLLMStepWithTools is the resolved-tool variant: Flick already merged
// built-ins, wrap additions and overrides; Go only converts to the provider
// payload and keeps the existing availability restrictions.
func ffiLLMStepWithTools(ctx context.Context, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	messageVal := rec.Get("message_id")
	providerVal := rec.Get("provider")
	modelVal := rec.Get("model")
	thinkingVal := rec.Get("thinking")
	systemVal := rec.Get("system_prompt")
	toolsVal := rec.Get("use_tools")
	specsVal := rec.Get("tools")
	historyVal := rec.Get("history")
	d := takeDaemon(daemonVal)
	sessionID := flickrt.AsString(sessionVal)
	messageID := flickrt.AsString(messageVal)
	history := []messageRecord{}
	for _, item := range valuesFromList(historyVal) {
		history = append(history, messageFromValue(item))
	}
	stepCtx := ffiCallContext(ctx)
	d.turnsMu.Lock()
	if turn := d.activeTurns[sessionID]; turn != nil && turn.id == messageID && turn.ctx != nil {
		var cancel context.CancelFunc
		stepCtx, cancel = mergeCallContexts(stepCtx, turn.ctx)
		defer cancel()
	}
	d.turnsMu.Unlock()
	step := d.llmStep(
		stepCtx, sessionID, messageID,
		flickrt.AsString(providerVal), flickrt.AsString(modelVal), flickrt.AsString(thinkingVal),
		flickrt.AsString(systemVal), flickrt.AsBool(toolsVal), history,
		toolSpecsFromValue(specsVal), true, "",
	)
	return stepResultValue(step)
}

// compactACPSession runs native compaction inside the session's active ACP
// agent by sending `/compact` via `session/prompt` (mirroring t3code's
// `compactViaAdvertisedCommand` flow), instead of spinning up an ephemeral
// summarizer session or writing a Cathedral compaction row that would
// invalidate the ACP watermark and tear down the session.
func (d *cathedralDaemon) compactACPSession(ctx context.Context, sess *sessionRecord, provider, model string, auto bool, custom string) (compactionRecord, int, error) {
	if sess == nil || strings.TrimSpace(sess.ID) == "" {
		return compactionRecord{}, 0, errors.New("session not found")
	}
	d.turnsMu.Lock()
	busy := d.activeTurns[sess.ID] != nil
	d.turnsMu.Unlock()
	if busy {
		return compactionRecord{}, 0, errors.New("cannot compact while a turn is running")
	}

	d.acpMu.Lock()
	hasLive := d.acpSessions[sess.ID] != nil
	d.acpMu.Unlock()
	savedACPID := ""
	if d.store != nil {
		savedACPID, _ = d.store.getSessionACPState(sess.ID)
	}
	if !hasLive && strings.TrimSpace(savedACPID) == "" {
		return compactionRecord{}, 0, errors.New("no active ACP session to compact")
	}

	s, _, err := d.getOrCreateACPSession(ctx, provider, sess.ID, false)
	if err != nil {
		return compactionRecord{}, 0, err
	}

	s.mu.Lock()
	if !s.isAlive() {
		s.mu.Unlock()
		d.evictACPSession(sess.ID, s)
		s.close()
		s, _, err = d.getOrCreateACPSession(ctx, provider, sess.ID, false)
		if err != nil {
			return compactionRecord{}, 0, err
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	defer func() { s.touch() }()

	if known, supported := s.advertisedCompactCommand(); known && !supported {
		return compactionRecord{}, 0, fmt.Errorf("provider %s does not support native compaction (/compact command is not advertised)", provider)
	}

	compactText := "/compact"
	if trimmed := strings.TrimSpace(custom); trimmed != "" {
		compactText = "/compact " + trimmed
	}

	if s.stderr != nil {
		s.stderr.Reset()
	}
	d.preemptSyntheticOnTurnStart(s)

	activeModel := firstNonEmpty(model, s.currentModel, sess.Model)
	tracker := newACPToolTracker(d, sess.ID)
	tracker.rootACPSessionID = s.acpSessionID
	tracker.dialect = s.sessionDialect()

	var (
		summaryBuf    strings.Builder
		msgBuf        strings.Builder
		compactStatus string
		compactErr    string
		sawUsage      bool
	)
	recordUsage := func(u providerUsage) {
		sawUsage = true
		if d.store != nil {
			_ = d.store.saveSessionUsage(sessionUsage{
				SessionID:       sess.ID,
				InputTokens:     u.InputTokens,
				OutputTokens:    u.OutputTokens,
				CacheReadTokens: u.CacheReadTokens,
				Model:           activeModel,
				MeasuredAt:      time.Now().UTC().Format(time.RFC3339),
			})
		}
	}

	onUpdate := func(params map[string]any) {
		upd, ok := params["update"].(map[string]any)
		if !ok {
			return
		}
		updType, _ := upd["sessionUpdate"].(string)
		child := tracker.trackerDialect().childSessionID(params, upd, s.acpSessionID)
		switch updType {
		case "compaction_update":
			tracker.handleCompactionUpdate(upd, child)
			if child == "" {
				if rawStatus, _ := upd["status"].(string); rawStatus != "" {
					if st := normalizeACPCompactionStatus(rawStatus); st != "" {
						compactStatus = st
					}
				}
				if text := firstNonEmpty(acpCompactionText(upd["summary"]), acpCompactionText(upd["content"])); text != "" {
					summaryBuf.Reset()
					summaryBuf.WriteString(text)
				}
				if errText := acpCompactionText(upd["error"]); errText != "" {
					compactErr = errText
				}
			}
		case "compaction_summary_chunk":
			tracker.handleCompactionSummaryChunk(upd, child)
			if child == "" {
				if chunk := firstNonEmpty(acpCompactionText(upd["content"]), acpCompactionText(upd["summary"]), acpCompactionText(upd["delta"])); chunk != "" {
					summaryBuf.WriteString(chunk)
				}
			}
		case "session_info_update":
			if child == "" {
				if meta, ok := upd["_meta"].(map[string]any); ok {
					if comp, ok := meta["opencode/compaction"].(map[string]any); ok {
						messageID, _ := comp["messageId"].(string)
						upd2 := map[string]any{
							"compactionId": firstNonEmpty(strings.TrimSpace(messageID), "run"),
							"status":       comp["status"],
							"summary":      comp["summary"],
							"error":        comp["error"],
						}
						tracker.handleCompactionUpdate(upd2, "")
						if rawStatus, _ := comp["status"].(string); rawStatus != "" {
							if st := normalizeACPCompactionStatus(rawStatus); st != "" {
								compactStatus = st
							}
						}
						if text := acpCompactionText(comp["summary"]); text != "" {
							summaryBuf.Reset()
							summaryBuf.WriteString(text)
						}
						if errText := acpCompactionText(comp["error"]); errText != "" {
							compactErr = errText
						}
					}
				}
			}
		case "usage_update":
			if child == "" {
				d.acpUsageUpdate(sess.ID, provider, activeModel, params, recordUsage)
			}
		case "available_commands_update":
			s.metaMu.Lock()
			s.availableCommands = parseACPAvailableCommands(upd["availableCommands"])
			s.metaMu.Unlock()
			d.broadcastACPAvailableCommands(s, sess.ID)
			d.broadcastACPControls(s, sess.ID)
		case "agent_message_chunk", "":
			if child == "" {
				if txt := acpContentText(upd["content"]); txt != "" {
					msgBuf.WriteString(txt)
				}
			}
		}
	}
	handleAgentReq := func(rctx context.Context, msg agyRPCMessage) {
		d.handleACPAgentRequest(rctx, s, sess.ID, msg)
	}
	restoreBase := s.setBaseHandlers(onUpdate, func(msg agyRPCMessage) {
		handleAgentReq(ctx, msg)
	})
	defer restoreBase()

	promptID := s.allocID()
	if err := s.writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      promptID,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": s.acpSessionID,
			"prompt":    []map[string]any{{"type": "text", "text": compactText}},
		},
	}); err != nil {
		d.evictACPSession(sess.ID, s)
		go s.close()
		return compactionRecord{}, 0, s.formatError(provider+" /compact write failed", err)
	}
	s.prompted = true

	promptRes, err := s.waitForResponse(ctx, promptID, onUpdate, handleAgentReq)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			_ = s.writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/cancel",
				"params":  map[string]any{"sessionId": s.acpSessionID},
			})
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, drainErr := s.waitForResponse(drainCtx, promptID, onUpdate, func(_ context.Context, msg agyRPCMessage) {
				s.replyUnsupportedAgentRequest(msg)
			})
			drainCancel()
			if drainErr != nil {
				d.evictACPSession(sess.ID, s)
				go s.close()
			}
			return compactionRecord{}, 0, ctx.Err()
		}
		if !s.isAlive() {
			d.evictACPSession(sess.ID, s)
			go s.close()
		}
		return compactionRecord{}, 0, err
	}

	if msg, bad := acpStopReasonError(promptRes); bad {
		return compactionRecord{}, 0, errors.New(msg)
	}
	if compactStatus == "failed" {
		return compactionRecord{}, 0, errors.New(firstNonEmpty(strings.TrimSpace(compactErr), "agent compaction failed"))
	}

	if u, contextSize, hasUsage := extractACPUsage(promptRes); hasUsage || contextSize > 0 {
		if contextSize > 0 && activeModel != "" {
			d.recordModelContextLimit(provider, activeModel, contextSize)
		}
		if hasUsage {
			recordUsage(u)
		}
	}
	if !sawUsage && d.store != nil {
		_ = d.store.clearSessionUsage(sess.ID)
	}

	s.markCompacted()
	summary := firstNonEmpty(strings.TrimSpace(summaryBuf.String()), strings.TrimSpace(msgBuf.String()))
	d.broadcastCompacted(sess.ID, 0, auto, summary, "")
	return compactionRecord{}, 0, nil
}
