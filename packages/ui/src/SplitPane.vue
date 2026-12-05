<script setup lang="ts">
import { inject, nextTick, onBeforeUnmount, ref, watch, type ComponentPublicInstance } from 'vue';
import CodeViewer from './CodeViewer.vue';
import DiffReview from './DiffReview.vue';
import SelectMenu, { type SelectOption } from './SelectMenu.vue';
import { renderMarkdown } from './markdown';
import { buildModelOptions } from './modelCatalog';
import { terminalSlotsKey } from './terminalSlots';
import { CatBadge, CatButton, CatIcon } from './ui';
import type { ContextInfo, DiffComment, DiffFile, FileView, MessageNode, ModelInfo, PendingApproval, ProviderStatus, Session, StreamState, SubagentTask } from './types';

export interface TabItem {
  id: string;
  kind: 'chat' | 'context' | 'diff' | 'full-diff' | 'code' | 'terminal';
  title: string;
  sessionId?: string;
  filePath?: string;
  scope?: string;
  terminalId?: string;
}

export type LayoutNode =
  | { type: 'leaf'; id: string; tabs: TabItem[]; activeTabId: string | null }
  | { type: 'split'; id: string; dir: 'row' | 'col'; ratio: number; a: LayoutNode; b: LayoutNode };

const props = defineProps<{
  node: LayoutNode;
  sessions: Session[];
  messagesBySession: Record<string, MessageNode[]>;
  streamingBySession: Record<string, StreamState>;
  contextBySession: Record<string, ContextInfo>;
  pendingApprovals: PendingApproval[];
  fileViews: Record<string, FileView>;
  fileLoading: Record<string, boolean>;
  fileErrors: Record<string, string>;
  diffFiles: Record<string, DiffFile[]>;
  diffLoading: Record<string, boolean>;
  diffErrors: Record<string, string>;
  diffTruncated: Record<string, boolean>;
  fullDiffFiles: DiffFile[];
  fullDiffLoading: boolean;
  fullDiffError: string;
  fullDiffTruncated: boolean;
  diffComments: DiffComment[];
  subagentTasks: SubagentTask[];
  projectId: string;
  defaultChatSessionId: string;
  drafts: Record<string, string>;
  models: ModelInfo[];
  providers: ProviderStatus[];
  dragTab: { tabId: string; fromPaneId: string } | null;
}>();

const emit = defineEmits<{
  (e: 'select-tab', paneId: string, tabId: string): void;
  (e: 'close-tab', paneId: string, tabId: string): void;
  (e: 'drag-start', paneId: string, tabId: string): void;
  (e: 'drag-end'): void;
  (e: 'drop-tab', targetPaneId: string, zone: 'left' | 'right' | 'top' | 'bottom' | 'center'): void;
  (e: 'resize-split', splitId: string, ratio: number): void;
  (e: 'send-message', sessionId: string, text: string): void;
  (e: 'update-draft', sessionId: string, text: string): void;
  (e: 'update-session-model', sessionId: string, provider: string, model: string): void;
  (e: 'update-session-thinking', sessionId: string, thinking: string): void;
  (e: 'cancel-turn', sessionId: string): void;
  (e: 'open-context', sessionId: string): void;
  (e: 'compact-session', sessionId: string): void;
  (e: 'resolve-approval', approvalId: string, allow: boolean): void;
  (e: 'open-code', path: string): void;
  (e: 'open-diff', path: string, scope: string): void;
  (e: 'save-diff-comment', comment: DiffComment): void;
  (e: 'update-diff-comment', id: string, text: string): void;
  (e: 'delete-diff-comment', id: string): void;
  (e: 'send-diff-comments', payload: { sessionId: string; text: string; commentIds: string[] }): void;
  (e: 'cancel-subagent', id: string): void;
  (e: 'open-branches'): void;
  (e: 'fork-message', sessionId: string, messageId: string): void;
}>();

const dropZone = ref<'left' | 'right' | 'top' | 'bottom' | 'center' | null>(null);
const splitEl = ref<HTMLElement | null>(null);
const chatScrollEl = ref<HTMLElement | null>(null);
const terminalSlots = inject(terminalSlotsKey, null);
let activeTerminalSlotTabId: string | null = null;
let activeTerminalSlotEl: HTMLElement | null = null;

function bindTerminalSlot(tabId: string | null, el: Element | ComponentPublicInstance | null) {
  const host = el instanceof HTMLElement ? el : null;
  if (host && tabId) {
    if (activeTerminalSlotTabId && activeTerminalSlotTabId !== tabId && activeTerminalSlotEl) {
      terminalSlots?.unregister(activeTerminalSlotTabId, activeTerminalSlotEl);
    }
    activeTerminalSlotTabId = tabId;
    activeTerminalSlotEl = host;
    terminalSlots?.register(tabId, host);
  } else if (activeTerminalSlotTabId && activeTerminalSlotEl) {
    terminalSlots?.unregister(activeTerminalSlotTabId, activeTerminalSlotEl);
    activeTerminalSlotTabId = null;
    activeTerminalSlotEl = null;
  }
}

onBeforeUnmount(() => {
  if (activeTerminalSlotTabId && activeTerminalSlotEl) {
    terminalSlots?.unregister(activeTerminalSlotTabId, activeTerminalSlotEl);
    activeTerminalSlotTabId = null;
    activeTerminalSlotEl = null;
  }
});

watch(
  () => [props.messagesBySession, props.streamingBySession],
  async () => {
    await nextTick();
    const el = chatScrollEl.value;
    if (!el) return;
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
    if (dist < 140) el.scrollTop = el.scrollHeight;
  },
  { deep: true },
);

async function onChatClick(event: MouseEvent) {
  const target = event.target as HTMLElement | null;
  const button = target?.closest<HTMLButtonElement>('button.md-copy');
  if (!button) return;
  const host = button.closest('.md-code');
  const code = host?.querySelector('pre code')?.textContent ?? '';
  try {
    await navigator.clipboard.writeText(code);
    button.textContent = 'Скопировано';
  } catch {
    button.textContent = 'Не удалось';
  }
  window.setTimeout(() => {
    button.textContent = 'Copy';
  }, 1200);
}

function activeTabOf(leaf: LayoutNode): TabItem | null {
  if (leaf.type !== 'leaf') return null;
  return leaf.tabs.find((t) => t.id === leaf.activeTabId) || leaf.tabs[0] || null;
}

function activeSessionId(node: LayoutNode): string {
  return activeTabOf(node)?.sessionId || '';
}

function getSession(id?: string): Session | undefined {
  return props.sessions.find((s) => s.id === id);
}

function ctxOf(sessionId: string): ContextInfo | undefined {
  return props.contextBySession[sessionId];
}

function sessionSubagents(sessionId: string): SubagentTask[] {
  return props.subagentTasks
    .filter((task) => task.session_id === sessionId)
    .sort((a, b) => (a.created_at < b.created_at ? 1 : -1))
    .slice(0, 6);
}

function subagentResultPreview(task: SubagentTask): string {
  const text = (task.result_text || task.error_text || task.prompt || '').replace(/\s+/g, ' ').trim();
  return text.length > 90 ? text.slice(0, 90) + '…' : text;
}

function fmtTokens(n: number | undefined): string {
  return Math.round(n || 0).toLocaleString('ru-RU');
}

function contextUsed(ctx: ContextInfo): number {
  return ctx.forecast_tokens > 0 ? ctx.forecast_tokens : ctx.measured_tokens > 0 ? ctx.measured_tokens : ctx.estimated_tokens;
}

function modelWindow(ctx: ContextInfo | undefined): number {
  return ctx && ctx.model_limit_tokens > 0 ? ctx.model_limit_tokens : 0;
}

function meterLimit(ctx: ContextInfo | undefined): number {
  const window = modelWindow(ctx);
  return window > 0 ? window : ctx?.limit_tokens || 0;
}

function contextPercent(ctx: ContextInfo | undefined): number {
  const limit = meterLimit(ctx);
  if (!ctx || limit <= 0) return 0;
  return (contextUsed(ctx) / limit) * 100;
}

function contextPercentLabel(ctx: ContextInfo | undefined): string {
  const pct = contextPercent(ctx);
  if (pct <= 0) return '0%';
  if (pct < 0.1) return '<0,1%';
  return pct.toLocaleString('ru-RU', { maximumFractionDigits: pct < 10 ? 1 : 0 }) + '%';
}

function contextHeader(sessionId: string): string {
  const ctx = ctxOf(sessionId);
  if (!ctx) return (props.messagesBySession[sessionId] || []).length + ' msg · Контекст';
  const forecast = contextForecast(ctx);
  const limit = meterLimit(ctx);
  if (limit > 0) return fmtTokens(forecast) + ' / ' + fmtTokens(limit) + ' tok';
  return '~' + fmtTokens(forecast) + ' tok';
}

function contextBarStyle(ctx: ContextInfo | undefined): Record<string, string> {
  const pct = contextPercent(ctx);
  const width = pct <= 0 ? '0%' : Math.max(0.6, Math.min(100, pct)) + '%';
  const background = pct >= 90 ? 'var(--err)' : pct >= 70 ? 'var(--warn)' : 'var(--ok)';
  return { width, background };
}

function measuredLabel(sessionId: string): string {
  const ctx = ctxOf(sessionId);
  if (!ctx) return '—';
  if (ctx.measured_tokens > 0) {
    return fmtTokens(ctx.measured_tokens) + ' tok (' + fmtTokens(ctx.measured_input_tokens) + ' in + ' + fmtTokens(ctx.measured_output_tokens) + ' out)';
  }
  if (ctx.branch_messages <= 0) return 'запросов ещё не было';
  return 'провайдер не отдал usage';
}

function compactedLabel(ctx: ContextInfo | undefined): string {
  if (!ctx || ctx.compacted_count <= 0) return 'нет';
  return fmtTokens(ctx.summary_tokens) + ' tok · сжато ' + ctx.compacted_count + ' из ' + ctx.branch_messages;
}

function contextLabel(sessionId: string): string {
  const ctx = ctxOf(sessionId);
  if (!ctx) return (props.messagesBySession[sessionId] || []).length + ' msg · Контекст';
  const forecast = contextForecast(ctx);
  const limit = meterLimit(ctx);
  if (limit > 0) return fmtTokens(forecast) + ' / ' + Math.round(limit / 1000) + 'k tok';
  return '~' + fmtTokens(forecast) + ' tok';
}

function limitLabel(ctx: ContextInfo | undefined): string {
  if (!ctx) return 'Бюджет компактинга';
  if (ctx.limit_source === 'model') return 'Бюджет компактинга (окно модели)';
  if (ctx.limit_source === 'env') return 'Бюджет компактинга (env)';
  return 'Бюджет компактинга (настройка)';
}

function modelWindowLabel(ctx: ContextInfo | undefined): string {
  if (!ctx) return '—';
  if (ctx.model_limit_tokens > 0) return fmtTokens(ctx.model_limit_tokens) + ' tok · ' + (ctx.model || 'модель');
  return 'провайдер не сообщил';
}

function diffCacheKey(tab: TabItem): string {
  return (tab.scope || 'unstaged') + ':' + (tab.filePath || '');
}

function calcZone(e: DragEvent): 'left' | 'right' | 'top' | 'bottom' | 'center' {
  const target = e.currentTarget as HTMLElement;
  const rect = target.getBoundingClientRect();
  const rx = (e.clientX - rect.left) / rect.width;
  const ry = (e.clientY - rect.top) / rect.height;
  const dists: Array<{ z: 'left' | 'right' | 'top' | 'bottom'; d: number }> = [
    { z: 'left', d: rx },
    { z: 'right', d: 1 - rx },
    { z: 'top', d: ry },
    { z: 'bottom', d: 1 - ry },
  ];
  dists.sort((a, b) => a.d - b.d);
  return dists[0].d < 0.25 ? dists[0].z : 'center';
}

function onDragStart(e: DragEvent, paneId: string, tabId: string) {
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move';
    // Firefox requires setData() for HTML5 drag-and-drop to start; a custom
    // MIME type also prevents dropping tab IDs as text into chat textareas.
    e.dataTransfer.setData('application/x-cathedral-tab', tabId);
  }
  emit('drag-start', paneId, tabId);
}

function onDragOver(e: DragEvent) {
  if (!props.dragTab) return;
  e.preventDefault();
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
  dropZone.value = calcZone(e);
}

function onDragLeave(e: DragEvent) {
  const current = e.currentTarget as HTMLElement | null;
  const next = e.relatedTarget as Node | null;
  if (current && next && current.contains(next)) return;
  dropZone.value = null;
}

function onDrop(e: DragEvent, paneId: string) {
  e.preventDefault();
  const z = calcZone(e);
  dropZone.value = null;
  if (props.dragTab) emit('drop-tab', paneId, z);
}

function startSplitResize(e: PointerEvent, split: LayoutNode) {
  if (split.type !== 'split') return;
  e.preventDefault();
  const el = splitEl.value;
  if (!el) return;
  const rect = el.getBoundingClientRect();
  document.body.classList.add(split.dir === 'row' ? 'resizing-x' : 'resizing-y');
  const onMove = (ev: PointerEvent) => {
    const raw = split.dir === 'row'
      ? (ev.clientX - rect.left) / rect.width
      : (ev.clientY - rect.top) / rect.height;
    emit('resize-split', split.id, Math.max(0.15, Math.min(0.85, raw)));
  };
  const onUp = () => {
    document.body.classList.remove('resizing-x', 'resizing-y');
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
  };
  window.addEventListener('pointermove', onMove);
  window.addEventListener('pointerup', onUp);
}

function sessionModel(sessionId: string): ModelInfo | undefined {
  const session = getSession(sessionId);
  if (!session?.model) return undefined;
  return props.models.find((model) => model.provider === session.provider && model.id === session.model);
}

function sessionModelValue(sessionId: string): string {
  const session = getSession(sessionId);
  return session?.model ? session.provider + '::' + session.model : '';
}

function modelOptions(): SelectOption[] {
  return buildModelOptions(props.models, props.providers);
}

function pickModel(sessionId: string, key: string) {
  const index = key.indexOf('::');
  if (index < 0) return;
  emit('update-session-model', sessionId, key.slice(0, index), key.slice(index + 2));
}

function modelThinkingModes(model: ModelInfo | undefined): string[] {
  return Array.isArray(model?.thinking_modes) ? model.thinking_modes : [];
}

function thinkingOptions(sessionId: string): SelectOption[] {
  const modes = modelThinkingModes(sessionModel(sessionId));
  return modes.map((mode) => ({ value: mode, label: mode }));
}

function sessionThinking(sessionId: string): string {
  const session = getSession(sessionId);
  const model = sessionModel(sessionId);
  if (!session || !model) return '';
  const modes = modelThinkingModes(model);
  const chosen = (Array.isArray(session.thinking_by_model) ? session.thinking_by_model : []).find(
    (choice) => choice.model === model.id,
  )?.mode;
  if (chosen && modes.includes(chosen)) return chosen;
  if (model.default_thinking && modes.includes(model.default_thinking)) {
    return model.default_thinking;
  }
  return modes[0] || '';
}

function sendBlockReason(sessionId: string): string {
  const session = getSession(sessionId);
  if (!session) return 'Чат не найден';
  if (!session.model) return 'Выберите модель перед отправкой';
  const model = sessionModel(sessionId);
  if (!model || model.context_limit <= 0) return 'Сохранённая модель недоступна — выберите другую';
  return '';
}

function canSend(sessionId: string): boolean {
  return (props.drafts[sessionId] || '').trim().length > 0 && !sendBlockReason(sessionId);
}

function submitChat(sessionId: string) {
  const val = (props.drafts[sessionId] || '').trim();
  if (!val || sendBlockReason(sessionId)) return;
  emit('send-message', sessionId, val);
}

function contextForecast(ctx: ContextInfo | undefined): number {
  if (!ctx) return 0;
  return ctx.forecast_tokens > 0 ? ctx.forecast_tokens : contextUsed(ctx);
}

function forecastOverLimit(sessionId: string): boolean {
  const ctx = ctxOf(sessionId);
  return Boolean(ctx?.over_limit);
}

const zoneLabel: Record<string, string> = {
  left: 'Сплит слева',
  right: 'Сплит справа',
  top: 'Сплит сверху',
  bottom: 'Сплит снизу',
  center: 'Переместить сюда',
};
</script>

<template>
  <div v-if="node.type === 'split'" ref="splitEl" class="split-node" :class="'dir-' + node.dir">
    <div class="split-child" :style="{ flex: `${(node.ratio * 100).toFixed(2)} 1 0` }">
      <SplitPane
        :node="node.a"
        :sessions="sessions"
        :messages-by-session="messagesBySession"
        :streaming-by-session="streamingBySession"
        :context-by-session="contextBySession"
        :pending-approvals="pendingApprovals"
        :file-views="fileViews"
        :file-loading="fileLoading"
        :file-errors="fileErrors"
        :diff-files="diffFiles"
        :diff-loading="diffLoading"
        :diff-errors="diffErrors"
        :diff-truncated="diffTruncated"
        :full-diff-files="fullDiffFiles"
        :full-diff-loading="fullDiffLoading"
        :full-diff-error="fullDiffError"
        :full-diff-truncated="fullDiffTruncated"
        :diff-comments="diffComments"
        :subagent-tasks="subagentTasks"
        :project-id="projectId"
        :default-chat-session-id="defaultChatSessionId"
        :drafts="drafts"
        :models="models"
        :providers="providers"
        :drag-tab="dragTab"
        @select-tab="(p, t) => emit('select-tab', p, t)"
        @close-tab="(p, t) => emit('close-tab', p, t)"
        @drag-start="(p, t) => emit('drag-start', p, t)"
        @drag-end="emit('drag-end')"
        @drop-tab="(p, z) => emit('drop-tab', p, z)"
        @resize-split="(s, r) => emit('resize-split', s, r)"
        @send-message="(s, txt) => emit('send-message', s, txt)"
        @update-draft="(s, text) => emit('update-draft', s, text)"
        @update-session-model="(s, p, m) => emit('update-session-model', s, p, m)"
        @update-session-thinking="(s, mode) => emit('update-session-thinking', s, mode)"
        @cancel-turn="(s) => emit('cancel-turn', s)"
        @open-context="(s) => emit('open-context', s)"
        @compact-session="(s) => emit('compact-session', s)"
        @resolve-approval="(id, ok) => emit('resolve-approval', id, ok)"
        @open-code="(f) => emit('open-code', f)"
        @open-diff="(f, s) => emit('open-diff', f, s)"
        @save-diff-comment="(c) => emit('save-diff-comment', c)"
        @update-diff-comment="(id, text) => emit('update-diff-comment', id, text)"
        @delete-diff-comment="(id) => emit('delete-diff-comment', id)"
        @send-diff-comments="(payload) => emit('send-diff-comments', payload)"
        @cancel-subagent="(id) => emit('cancel-subagent', id)"
        @open-branches="emit('open-branches')"
        @fork-message="(s, m) => emit('fork-message', s, m)"
      />
    </div>
    <div
      :class="node.dir === 'row' ? 'pane-divider-x' : 'pane-divider-y'"
      @pointerdown="(e) => startSplitResize(e, node)"
    />
    <div class="split-child" :style="{ flex: `${((1 - node.ratio) * 100).toFixed(2)} 1 0` }">
      <SplitPane
        :node="node.b"
        :sessions="sessions"
        :messages-by-session="messagesBySession"
        :streaming-by-session="streamingBySession"
        :context-by-session="contextBySession"
        :pending-approvals="pendingApprovals"
        :file-views="fileViews"
        :file-loading="fileLoading"
        :file-errors="fileErrors"
        :diff-files="diffFiles"
        :diff-loading="diffLoading"
        :diff-errors="diffErrors"
        :diff-truncated="diffTruncated"
        :full-diff-files="fullDiffFiles"
        :full-diff-loading="fullDiffLoading"
        :full-diff-error="fullDiffError"
        :full-diff-truncated="fullDiffTruncated"
        :diff-comments="diffComments"
        :subagent-tasks="subagentTasks"
        :project-id="projectId"
        :default-chat-session-id="defaultChatSessionId"
        :drafts="drafts"
        :models="models"
        :providers="providers"
        :drag-tab="dragTab"
        @select-tab="(p, t) => emit('select-tab', p, t)"
        @close-tab="(p, t) => emit('close-tab', p, t)"
        @drag-start="(p, t) => emit('drag-start', p, t)"
        @drag-end="emit('drag-end')"
        @drop-tab="(p, z) => emit('drop-tab', p, z)"
        @resize-split="(s, r) => emit('resize-split', s, r)"
        @send-message="(s, txt) => emit('send-message', s, txt)"
        @update-draft="(s, text) => emit('update-draft', s, text)"
        @update-session-model="(s, p, m) => emit('update-session-model', s, p, m)"
        @update-session-thinking="(s, mode) => emit('update-session-thinking', s, mode)"
        @cancel-turn="(s) => emit('cancel-turn', s)"
        @open-context="(s) => emit('open-context', s)"
        @compact-session="(s) => emit('compact-session', s)"
        @resolve-approval="(id, ok) => emit('resolve-approval', id, ok)"
        @open-code="(f) => emit('open-code', f)"
        @open-diff="(f, s) => emit('open-diff', f, s)"
        @save-diff-comment="(c) => emit('save-diff-comment', c)"
        @update-diff-comment="(id, text) => emit('update-diff-comment', id, text)"
        @delete-diff-comment="(id) => emit('delete-diff-comment', id)"
        @send-diff-comments="(payload) => emit('send-diff-comments', payload)"
        @cancel-subagent="(id) => emit('cancel-subagent', id)"
        @open-branches="emit('open-branches')"
        @fork-message="(s, m) => emit('fork-message', s, m)"
      />
    </div>
  </div>

  <section
    v-else
    class="editor-pane"
    @dragover="onDragOver"
    @dragleave="onDragLeave"
    @drop="(e) => onDrop(e, node.id)"
  >
    <div class="tab-strip">
      <div
        v-for="t in node.tabs"
        :key="t.id"
        class="ed-tab"
        :class="{ active: activeTabOf(node)?.id === t.id }"
        draggable="true"
        @click="emit('select-tab', node.id, t.id)"
        @dragstart="(e) => onDragStart(e, node.id, t.id)"
        @dragend="emit('drag-end')"
      >
        <span>{{ t.title }}</span>
        <button type="button" class="tab-close" @click.stop="emit('close-tab', node.id, t.id)">×</button>
      </div>
    </div>

    <template v-if="activeTabOf(node)">
      <!-- CHAT TAB -->
      <template v-if="activeTabOf(node)!.kind === 'chat'">
        <div ref="chatScrollEl" class="chat-scroll">
          <div v-if="!(messagesBySession[activeTabOf(node)!.sessionId!] || []).length && !streamingBySession[activeTabOf(node)!.sessionId!]?.active" class="msg" style="margin-top:40px;text-align:center;color:var(--text-muted)">
            Новая сессия. Напиши задачу ниже.
          </div>
          <article
            v-for="m in messagesBySession[activeTabOf(node)!.sessionId!] || []"
            :key="m.id"
            class="msg"
            :class="{ 'msg-user': m.author === 'user', 'msg-error': m.author === 'error' }"
          >
            <div class="msg-meta">
              <strong>
                {{ m.author === 'user' ? 'Ты' : m.author === 'error' ? 'Ошибка' : 'Cathedral' }}
                <span v-if="m.model" class="mono"> · {{ m.model }}</span>
              </strong>
              <span class="msg-meta-right">
                <span class="mono">{{ m.author === 'error' ? 'не в контексте · ' : '' }}{{ m.created_at.slice(11, 16) }}</span>
                <button
                  v-if="m.author !== 'error'"
                  type="button"
                  class="msg-fork"
                  title="Ответвить диалог от этого сообщения"
                  @click.stop="emit('fork-message', activeTabOf(node)!.sessionId!, m.id)"
                >Fork</button>
              </span>
            </div>
            <details v-if="m.thinking" class="thinking-block">
              <summary>
                <span>Рассуждение</span>
                <span class="mono">{{ m.thinking.length }} симв.</span>
              </summary>
              <div class="thinking-body">{{ m.thinking }}</div>
            </details>
            <details v-for="(tc, idx) in m.tool_calls || []" :key="tc.call_id || idx" class="thinking-block">
              <summary>
                <span class="mono">{{ tc.tool }}({{ tc.detail }})</span>
                <span class="mono">{{ tc.status }}</span>
              </summary>
              <div v-if="tc.output" class="thinking-body mono">{{ tc.output }}</div>
            </details>
            <div
              v-if="m.author === 'assistant'"
              class="msg-body md-body"
              @click="onChatClick"
              v-html="renderMarkdown(m.content)"
            />
            <div v-else class="msg-body" style="white-space:pre-wrap">{{ m.content }}</div>
          </article>

          <article v-if="streamingBySession[activeTabOf(node)!.sessionId!]?.active" class="msg">
            <div class="msg-meta">
              <strong>
                Cathedral
                <span v-if="streamingBySession[activeTabOf(node)!.sessionId!].model" class="mono">
                  · {{ streamingBySession[activeTabOf(node)!.sessionId!].model }}
                </span>
              </strong>
              <span class="mono">
                {{ streamingBySession[activeTabOf(node)!.sessionId!].content ? 'печатает…' : (streamingBySession[activeTabOf(node)!.sessionId!].thinking ? 'думает…' : 'ожидание…') }}
              </span>
            </div>
            <details v-if="streamingBySession[activeTabOf(node)!.sessionId!].thinking" class="thinking-block" open>
              <summary>
                <span>Рассуждение</span>
                <span class="mono">{{ streamingBySession[activeTabOf(node)!.sessionId!].content ? 'готово' : 'в процессе…' }}</span>
              </summary>
              <div class="thinking-body">{{ streamingBySession[activeTabOf(node)!.sessionId!].thinking }}</div>
            </details>
            <details
              v-for="(tc, idx) in streamingBySession[activeTabOf(node)!.sessionId!].tools || []"
              :key="tc.call_id || idx"
              class="thinking-block"
              :open="tc.status === 'running'"
            >
              <summary>
                <span class="mono">{{ tc.tool }}({{ tc.detail }})</span>
                <span class="mono">{{ tc.status === 'running' ? 'выполняется…' : tc.status }}</span>
              </summary>
              <div v-if="tc.output" class="thinking-body mono">{{ tc.output }}</div>
            </details>
            <div
              v-if="streamingBySession[activeTabOf(node)!.sessionId!].content"
              class="msg-body md-body"
              @click="onChatClick"
            ><div v-html="renderMarkdown(streamingBySession[activeTabOf(node)!.sessionId!].content)" /><span class="stream-cursor" /></div>
          </article>

          <div
            v-for="ap in pendingApprovals.filter((a) => !a.session_id || a.session_id === activeTabOf(node)!.sessionId)"
            :key="ap.id"
            class="msg"
          >
            <div class="approval">
              <div class="tb-left" style="justify-content:space-between">
                <strong>Запрос права: {{ ap.tool }} ({{ ap.effect }})</strong>
                <CatBadge tone="warn" mono>ask</CatBadge>
              </div>
              <div class="approval-cmd mono">{{ ap.detail }}</div>
              <div class="tb-left">
                <CatButton variant="ok" size="sm" @click="emit('resolve-approval', ap.id, true)">
                  <CatIcon name="check" :size="13" />
                  Разрешить
                </CatButton>
                <CatButton variant="danger" size="sm" @click="emit('resolve-approval', ap.id, false)">
                  <CatIcon name="close" :size="13" />
                  Отклонить
                </CatButton>
              </div>
            </div>
          </div>
        </div>

        <div class="composer-wrap">
          <div class="composer-box">
            <div class="composer-top">
              <textarea
                :value="drafts[activeTabOf(node)!.sessionId!] || ''"
                class="composer-input"
                rows="2"
                :placeholder="streamingBySession[activeTabOf(node)!.sessionId!]?.active
                  ? 'Уточни задачу на лету (Enter — направить, Esc — остановить)...'
                  : 'Напиши задачу агенту (Enter — отправить, Shift+Enter — перенос)...'"
                @input="emit('update-draft', activeTabOf(node)!.sessionId!, ($event.target as HTMLTextAreaElement).value)"
                @keydown.enter.exact.prevent="submitChat(activeTabOf(node)!.sessionId!)"
                @keydown.esc="streamingBySession[activeTabOf(node)!.sessionId!]?.active && emit('cancel-turn', activeTabOf(node)!.sessionId!)"
              />
              <template v-if="streamingBySession[activeTabOf(node)!.sessionId!]?.active">
                <CatButton
                  v-if="(drafts[activeTabOf(node)!.sessionId!] || '').trim()"
                  variant="primary"
                  size="sm"
                  :disabled="!canSend(activeTabOf(node)!.sessionId!)"
                  :title="sendBlockReason(activeTabOf(node)!.sessionId!)"
                  @click="submitChat(activeTabOf(node)!.sessionId!)"
                >
                  Направить
                </CatButton>
                <CatButton
                  variant="danger"
                  size="sm"
                  title="Остановить активный ход (Esc)"
                  @click="emit('cancel-turn', activeTabOf(node)!.sessionId!)"
                >
                  <CatIcon name="stop" :size="13" />
                  Стоп
                </CatButton>
              </template>
              <CatButton
                v-else
                variant="primary"
                size="sm"
                :disabled="!canSend(activeTabOf(node)!.sessionId!)"
                :title="sendBlockReason(activeTabOf(node)!.sessionId!)"
                @click="submitChat(activeTabOf(node)!.sessionId!)"
              >
                Отправить
              </CatButton>
            </div>
            <div class="composer-bottom">
              <SelectMenu
                class="composer-model"
                :model-value="sessionModelValue(activeTabOf(node)!.sessionId!)"
                :options="modelOptions()"
                :disabled="!modelOptions().length"
                placeholder="Выберите модель"
                title="Модель чата"
                search-placeholder="Поиск по модели или провайдеру…"
                @update:model-value="(key) => pickModel(activeTabOf(node)!.sessionId!, key)"
              />
              <SelectMenu
                v-if="thinkingOptions(activeTabOf(node)!.sessionId!).length"
                class="composer-thinking"
                compact
                :model-value="sessionThinking(activeTabOf(node)!.sessionId!)"
                :options="thinkingOptions(activeTabOf(node)!.sessionId!)"
                placeholder="thinking"
                title="Режим thinking"
                @update:model-value="(mode) => emit('update-session-thinking', activeTabOf(node)!.sessionId!, mode)"
              />
              <span v-if="sendBlockReason(activeTabOf(node)!.sessionId!)" class="composer-error mono">
                {{ sendBlockReason(activeTabOf(node)!.sessionId!) }}
              </span>
              <span class="composer-spacer" />
              <CatButton
                v-if="forecastOverLimit(activeTabOf(node)!.sessionId!) && !ctxOf(activeTabOf(node)!.sessionId!)?.is_acp"
                variant="secondary"
                size="xs"
                class="btn-compact"
                title="Сжать контекст перед следующей отправкой"
                @click="emit('compact-session', activeTabOf(node)!.sessionId!)"
              >
                Compact
              </CatButton>
              <button
                type="button"
                class="ctx-btn mono"
                :class="{ danger: forecastOverLimit(activeTabOf(node)!.sessionId!) }"
                :title="ctxOf(activeTabOf(node)!.sessionId!)?.is_acp
                  ? 'ACP управляет контекстом: превышение только предупреждает'
                  : 'Прогноз следующей отправки с учётом черновика'"
                @click="emit('open-context', activeTabOf(node)!.sessionId!)"
              >
                {{ contextLabel(activeTabOf(node)!.sessionId!) }}
              </button>
            </div>
          </div>
        </div>
        <div v-if="sessionSubagents(activeSessionId(node)).length" class="subagent-widget">
          <div class="subagent-widget-head">
            <strong>Сабагенты</strong>
            <span class="mono">{{ sessionSubagents(activeSessionId(node)).filter((t) => t.status === 'running').length }} активных</span>
          </div>
          <div v-for="task in sessionSubagents(activeSessionId(node))" :key="task.id" class="subagent-widget-row">
            <span class="dot" :class="{ warn: task.status === 'running', err: task.status === 'failed' }" />
            <div class="subagent-widget-info">
              <span class="mono subagent-widget-title">{{ task.role_snapshot?.name || 'role' }} · {{ task.status }}</span>
              <span class="subagent-widget-text">{{ subagentResultPreview(task) }}</span>
            </div>
            <button
              v-if="task.status === 'running'"
              type="button"
              class="git-action"
              title="Остановить сабагента, не прерывая основной ход"
              @click="emit('cancel-subagent', task.id)"
            >
              Стоп
            </button>
          </div>
        </div>
      </template>

      <!-- CONTEXT TAB -->
      <div v-else-if="activeTabOf(node)!.kind === 'context'" class="pane-scroll" style="max-width:68ch;margin:0 auto;width:100%;padding:20px">
        <div class="sec-row">
          <strong style="color:var(--text);font-size:14px">Контекст: {{ getSession(activeSessionId(node))?.title }}</strong>
          <span class="mono" :title="ctxOf(activeSessionId(node))?.measured_tokens ? 'Замер последнего запроса провайдера' : 'Прогноз следующего запроса, а не замер'">
            {{ contextHeader(activeSessionId(node)) }} · {{ contextPercentLabel(ctxOf(activeSessionId(node))) }}
          </span>
        </div>
        <div class="ctx-bar">
          <div :style="contextBarStyle(ctxOf(activeSessionId(node)))" />
        </div>
        <table class="kv mono">
          <tr><td>Замер последнего запроса (факт)</td><td>{{ measuredLabel(activeSessionId(node)) }}</td></tr>
          <tr><td>Прогноз следующей отправки + черновик</td><td>~{{ fmtTokens(ctxOf(activeSessionId(node))?.forecast_tokens) }} tok</td></tr>
          <tr><td>Оценка истории и резерва</td><td>~{{ fmtTokens(ctxOf(activeSessionId(node))?.estimated_tokens) }} tok</td></tr>
          <tr><td>System + SKILL.md</td><td>{{ fmtTokens(ctxOf(activeSessionId(node))?.system_tokens) }} tok</td></tr>
          <tr><td>Tools + MCP schemas</td><td>{{ fmtTokens(ctxOf(activeSessionId(node))?.tools_tokens) }} tok</td></tr>
          <tr><td>История в модели (хвост)</td><td>{{ fmtTokens(ctxOf(activeSessionId(node))?.history_tokens) }} tok</td></tr>
          <tr><td>Сводка компактинга</td><td>{{ compactedLabel(ctxOf(activeSessionId(node))) }}</td></tr>
          <tr><td>Резерв на ответ</td><td>{{ fmtTokens(ctxOf(activeSessionId(node))?.reserve_tokens) }} tok</td></tr>
          <tr><td>Окно контекста модели</td><td>{{ modelWindowLabel(ctxOf(activeSessionId(node))) }}</td></tr>
          <tr><td>{{ limitLabel(ctxOf(activeSessionId(node))) }}</td><td>{{ fmtTokens(ctxOf(activeSessionId(node))?.limit_tokens) }} tok</td></tr>
          <tr><td>Свободно до бюджета</td><td>{{ fmtTokens(ctxOf(activeSessionId(node))?.available_tokens) }} tok</td></tr>
          <tr><td>Модель чата</td><td>{{ getSession(activeSessionId(node))?.model || 'не выбрана' }} · {{ getSession(activeSessionId(node))?.provider || '—' }}</td></tr>
          <tr><td>Thinking</td><td>{{ sessionThinking(activeSessionId(node)) || 'не поддерживается' }}</td></tr>
        </table>
        <p class="ctx-note">
          Счётчик и шкала показывают окно контекста выбранной модели из каталога провайдера. Бюджет
          компактинга — порог авто-сжатия: окно модели, иначе запасная настройка.
        </p>
        <details v-if="ctxOf(activeSessionId(node))?.summary" class="thinking-block" style="margin-top:12px">
          <summary>
            <span>Сводка сжатого контекста</span>
            <span class="mono">{{ ctxOf(activeSessionId(node))?.summary!.length }} симв.</span>
          </summary>
          <div class="thinking-body">{{ ctxOf(activeSessionId(node))?.summary }}</div>
        </details>
        <div style="margin-top:14px;display:flex;gap:8px">
          <CatButton variant="primary" size="sm" @click="emit('compact-session', activeSessionId(node))">Сжать контекст</CatButton>
          <CatButton variant="secondary" size="sm" @click="emit('open-branches')">
            <CatIcon name="branch" :size="13" />
            Ветки диалога (Alt+B)
          </CatButton>
        </div>
      </div>

      <!-- SINGLE FILE DIFF TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'diff'">
        <DiffReview
          :files="diffFiles[diffCacheKey(activeTabOf(node)!)] || []"
          :loading="Boolean(diffLoading[diffCacheKey(activeTabOf(node)!)])"
          :error="diffErrors[diffCacheKey(activeTabOf(node)!)] || ''"
          :truncated="Boolean(diffTruncated[diffCacheKey(activeTabOf(node)!)])"
          :project-id="projectId"
          :comments="diffComments"
          :sessions="sessions"
          :default-session-id="defaultChatSessionId"
          variant="single"
          @open-code="(f) => emit('open-code', f)"
          @open-diff="(f, s) => emit('open-diff', f, s)"
          @save-comment="(c) => emit('save-diff-comment', c)"
          @update-comment="(id, text) => emit('update-diff-comment', id, text)"
          @delete-comment="(id) => emit('delete-diff-comment', id)"
          @send-comments="(payload) => emit('send-diff-comments', payload)"
        />
      </template>

      <!-- VIEW FULL DIFF TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'full-diff'">
        <DiffReview
          :files="fullDiffFiles"
          :loading="fullDiffLoading"
          :error="fullDiffError"
          :truncated="fullDiffTruncated"
          :project-id="projectId"
          :comments="diffComments"
          :sessions="sessions"
          :default-session-id="defaultChatSessionId"
          variant="full"
          @open-code="(f) => emit('open-code', f)"
          @open-diff="(f, s) => emit('open-diff', f, s)"
          @save-comment="(c) => emit('save-diff-comment', c)"
          @update-comment="(id, text) => emit('update-diff-comment', id, text)"
          @delete-comment="(id) => emit('delete-diff-comment', id)"
          @send-comments="(payload) => emit('send-diff-comments', payload)"
        />
      </template>

      <!-- FILE CODE TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'code'">
        <CodeViewer
          :path="activeTabOf(node)!.filePath!"
          :view="fileViews[activeTabOf(node)!.filePath!] || null"
          :loading="Boolean(fileLoading[activeTabOf(node)!.filePath!])"
          :error="fileErrors[activeTabOf(node)!.filePath!] || ''"
          @open-diff="(p) => emit('open-diff', p, 'unstaged')"
        />
      </template>

      <!-- TERMINAL TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'terminal'">
        <div
          :key="activeTabOf(node)!.id"
          class="terminal-slot"
          :ref="(el) => bindTerminalSlot(activeTabOf(node)?.id ?? null, el)"
        />
      </template>
    </template>

    <div v-else style="flex:1;display:flex;align-items:center;justify-content:center;color:var(--text-dim)">
      Открой чат, файл или diff из левой панели
    </div>

    <div class="drop-overlay" :class="{ show: Boolean(dropZone) }">
      <div v-if="dropZone" class="drop-preview" :class="'zone-' + dropZone">{{ zoneLabel[dropZone] }}</div>
    </div>
  </section>
</template>
