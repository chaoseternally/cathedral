<script setup lang="ts">
import { nextTick, ref, watch } from 'vue';
import type { ContextInfo, MessageNode, ModelInfo, PendingApproval, Session, StreamState } from './types';

export interface TabItem {
  id: string;
  kind: 'chat' | 'context' | 'diff' | 'full-diff' | 'code' | 'terminal';
  title: string;
  sessionId?: string;
  filePath?: string;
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
  fileContents: Record<string, string>;
  fileDiffs: Record<string, string>;
  fullDiffText: string;
  selectedModelKey: string;
  models: ModelInfo[];
  termLines: string[];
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
  (e: 'cancel-turn', sessionId: string): void;
  (e: 'update-model', model: string): void;
  (e: 'open-context', sessionId: string): void;
  (e: 'compact-session', sessionId: string): void;
  (e: 'resolve-approval', approvalId: string, allow: boolean): void;
  (e: 'open-code', path: string): void;
  (e: 'open-diff', path: string): void;
  (e: 'open-branches'): void;
  (e: 'term-cmd', cmd: string): void;
}>();

const dropZone = ref<'left' | 'right' | 'top' | 'bottom' | 'center' | null>(null);
const drafts = ref<Record<string, string>>({});
const termDraft = ref('');
const collapsedFiles = ref<Record<string, boolean>>({});
const splitEl = ref<HTMLElement | null>(null);
const chatScrollEl = ref<HTMLElement | null>(null);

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

function activeTabOf(leaf: LayoutNode): TabItem | null {
  if (leaf.type !== 'leaf') return null;
  return leaf.tabs.find((t) => t.id === leaf.activeTabId) || leaf.tabs[0] || null;
}

function getSession(id?: string): Session | undefined {
  return props.sessions.find((s) => s.id === id);
}

function parseFullDiff(raw: string): Array<{ path: string; lines: string[] }> {
  if (!raw.trim()) return [];
  const chunks = raw.split(/^diff --git /m).filter(Boolean);
  return chunks.map((chunk) => {
    const lines = ('diff --git ' + chunk).split('\n');
    const m = lines[0].match(/b\/(.+)$/);
    return { path: m ? m[1] : 'diff', lines };
  });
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

function onDragOver(e: DragEvent) {
  if (!props.dragTab) return;
  e.preventDefault();
  dropZone.value = calcZone(e);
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

function submitChat(sessionId: string) {
  const val = (drafts.value[sessionId] || '').trim();
  if (!val) return;
  drafts.value[sessionId] = '';
  emit('send-message', sessionId, val);
}

function submitTerm() {
  const val = termDraft.value.trim();
  if (!val) return;
  termDraft.value = '';
  emit('term-cmd', val);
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
        :file-contents="fileContents"
        :file-diffs="fileDiffs"
        :full-diff-text="fullDiffText"
        :selected-model-key="selectedModelKey"
        :models="models"
        :term-lines="termLines"
        :drag-tab="dragTab"
        @select-tab="(p, t) => emit('select-tab', p, t)"
        @close-tab="(p, t) => emit('close-tab', p, t)"
        @drag-start="(p, t) => emit('drag-start', p, t)"
        @drag-end="emit('drag-end')"
        @drop-tab="(p, z) => emit('drop-tab', p, z)"
        @resize-split="(s, r) => emit('resize-split', s, r)"
        @send-message="(s, txt) => emit('send-message', s, txt)"
        @cancel-turn="(s) => emit('cancel-turn', s)"
        @update-model="(m) => emit('update-model', m)"
        @open-context="(s) => emit('open-context', s)"
        @compact-session="(s) => emit('compact-session', s)"
        @resolve-approval="(id, ok) => emit('resolve-approval', id, ok)"
        @open-code="(f) => emit('open-code', f)"
        @open-diff="(f) => emit('open-diff', f)"
        @open-branches="emit('open-branches')"
        @term-cmd="(c) => emit('term-cmd', c)"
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
        :file-contents="fileContents"
        :file-diffs="fileDiffs"
        :full-diff-text="fullDiffText"
        :selected-model-key="selectedModelKey"
        :models="models"
        :term-lines="termLines"
        :drag-tab="dragTab"
        @select-tab="(p, t) => emit('select-tab', p, t)"
        @close-tab="(p, t) => emit('close-tab', p, t)"
        @drag-start="(p, t) => emit('drag-start', p, t)"
        @drag-end="emit('drag-end')"
        @drop-tab="(p, z) => emit('drop-tab', p, z)"
        @resize-split="(s, r) => emit('resize-split', s, r)"
        @send-message="(s, txt) => emit('send-message', s, txt)"
        @cancel-turn="(s) => emit('cancel-turn', s)"
        @update-model="(m) => emit('update-model', m)"
        @open-context="(s) => emit('open-context', s)"
        @compact-session="(s) => emit('compact-session', s)"
        @resolve-approval="(id, ok) => emit('resolve-approval', id, ok)"
        @open-code="(f) => emit('open-code', f)"
        @open-diff="(f) => emit('open-diff', f)"
        @open-branches="emit('open-branches')"
        @term-cmd="(c) => emit('term-cmd', c)"
      />
    </div>
  </div>

  <section
    v-else
    class="editor-pane"
    @dragover="onDragOver"
    @dragleave="dropZone = null"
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
        @dragstart="emit('drag-start', node.id, t.id)"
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
              <span class="mono">{{ m.author === 'error' ? 'не в контексте · ' : '' }}{{ m.created_at.slice(11, 16) }}</span>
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
            <div class="msg-body" style="white-space:pre-wrap">{{ m.content }}</div>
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
            <div v-if="streamingBySession[activeTabOf(node)!.sessionId!].content" class="msg-body" style="white-space:pre-wrap">{{ streamingBySession[activeTabOf(node)!.sessionId!].content }}<span class="stream-cursor" /></div>
          </article>

          <div
            v-for="ap in pendingApprovals.filter((a) => !a.session_id || a.session_id === activeTabOf(node)!.sessionId)"
            :key="ap.id"
            class="msg"
          >
            <div class="approval">
              <div class="tb-left" style="justify-content:space-between">
                <strong>Запрос права: {{ ap.tool }} ({{ ap.effect }})</strong>
                <span class="mono" style="color:var(--warn)">ask</span>
              </div>
              <div class="approval-cmd mono">{{ ap.detail }}</div>
              <div class="tb-left">
                <button type="button" class="btn btn-ok" @click="emit('resolve-approval', ap.id, true)">Разрешить</button>
                <button type="button" class="btn btn-err" @click="emit('resolve-approval', ap.id, false)">Отклонить</button>
              </div>
            </div>
          </div>
        </div>

        <div class="composer-wrap">
          <div class="composer-box">
            <div class="composer-top">
              <textarea
                v-model="drafts[activeTabOf(node)!.sessionId!]"
                class="composer-input"
                rows="2"
                :placeholder="streamingBySession[activeTabOf(node)!.sessionId!]?.active
                  ? 'Уточни задачу на лету (Enter — направить, Esc — остановить)...'
                  : 'Напиши задачу агенту (Enter — отправить, Shift+Enter — перенос)...'"
                @keydown.enter.exact.prevent="submitChat(activeTabOf(node)!.sessionId!)"
                @keydown.esc="streamingBySession[activeTabOf(node)!.sessionId!]?.active && emit('cancel-turn', activeTabOf(node)!.sessionId!)"
              />
              <template v-if="streamingBySession[activeTabOf(node)!.sessionId!]?.active">
                <button
                  v-if="(drafts[activeTabOf(node)!.sessionId!] || '').trim()"
                  type="button"
                  class="btn btn-primary"
                  @click="submitChat(activeTabOf(node)!.sessionId!)"
                >
                  Направить
                </button>
                <button
                  type="button"
                  class="btn btn-err"
                  title="Остановить активный ход (Esc)"
                  @click="emit('cancel-turn', activeTabOf(node)!.sessionId!)"
                >
                  Стоп
                </button>
              </template>
              <button
                v-else
                type="button"
                class="btn btn-primary"
                @click="submitChat(activeTabOf(node)!.sessionId!)"
              >
                Отправить
              </button>
            </div>
            <div class="composer-bottom">
              <select
                class="model-select mono"
                :value="selectedModelKey"
                :disabled="!models.length"
                @change="(e) => emit('update-model', (e.target as HTMLSelectElement).value)"
              >
                <option v-if="!models.length" value="">Нет моделей — подключи провайдер</option>
                <option v-for="m in models" :key="m.provider + '::' + m.id" :value="m.provider + '::' + m.id">
                  {{ m.name }} · {{ m.provider }}
                </option>
              </select>
              <button type="button" class="ctx-btn mono" @click="emit('open-context', activeTabOf(node)!.sessionId!)">
                {{ contextBySession[activeTabOf(node)!.sessionId!] ? contextBySession[activeTabOf(node)!.sessionId!].total_tokens + ' / 128k tok' : ((messagesBySession[activeTabOf(node)!.sessionId!] || []).length + ' msg · Контекст') }}
              </button>
            </div>
          </div>
        </div>
      </template>

      <!-- CONTEXT TAB -->
      <div v-else-if="activeTabOf(node)!.kind === 'context'" class="pane-scroll" style="max-width:68ch;margin:0 auto;width:100%;padding:20px">
        <div class="sec-row">
          <strong style="color:var(--text);font-size:14px">Контекст: {{ getSession(activeTabOf(node)!.sessionId)?.title }}</strong>
          <span class="mono">{{ contextBySession[activeTabOf(node)!.sessionId!]?.total_tokens || 0 }} / 128000 tok</span>
        </div>
        <div class="ctx-bar">
          <div style="width:12%;background:var(--accent)" />
          <div style="width:20%;background:var(--warn)" />
          <div style="width:28%;background:var(--ok)" />
        </div>
        <table class="kv mono">
          <tr><td>System + SKILL.md</td><td>{{ contextBySession[activeTabOf(node)!.sessionId!]?.system_tokens || 120 }} tok</td></tr>
          <tr><td>Tools + MCP schemas</td><td>{{ contextBySession[activeTabOf(node)!.sessionId!]?.tools_tokens || 480 }} tok</td></tr>
          <tr><td>История активной ветки</td><td>{{ contextBySession[activeTabOf(node)!.sessionId!]?.history_tokens || 0 }} tok</td></tr>
          <tr><td>Снимок роли</td><td>{{ getSession(activeTabOf(node)!.sessionId)?.role_snapshot?.name || 'нет' }}</td></tr>
        </table>
        <div style="margin-top:14px;display:flex;gap:8px">
          <button type="button" class="btn btn-primary" @click="emit('compact-session', activeTabOf(node)!.sessionId!)">Сжать контекст</button>
          <button type="button" class="btn" @click="emit('open-branches')">Ветки диалога (Alt+B)</button>
        </div>
      </div>

      <!-- SINGLE FILE DIFF TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'diff'">
        <div class="file-banner mono">
          <span>{{ activeTabOf(node)!.filePath }}</span>
          <button type="button" class="btn" style="height:24px;font-size:11.5px" @click="emit('open-code', activeTabOf(node)!.filePath!)">Открыть оригинал</button>
        </div>
        <div class="code-view mono">
          <div
            v-for="(line, i) in (fileDiffs[activeTabOf(node)!.filePath!] || 'Нет локальных diff-изменений').split('\n')"
            :key="i"
            class="diff-row"
            :class="{ add: line.startsWith('+') && !line.startsWith('+++'), del: line.startsWith('-') && !line.startsWith('---') }"
          >
            <span class="diff-ln">{{ i + 1 }}</span><span></span><span>{{ line }}</span>
          </div>
        </div>
      </template>

      <!-- VIEW FULL DIFF TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'full-diff'">
        <div class="file-banner">
          <strong>Full Diff</strong>
          <div class="tb-left">
            <button type="button" class="btn" style="height:24px;font-size:11.5px" @click="collapsedFiles = {}">Развернуть все</button>
          </div>
        </div>
        <div class="full-diff-scroll">
          <div v-if="!parseFullDiff(fullDiffText).length" style="color:var(--text-muted);padding:16px">Нет незакоммиченных изменений (git diff пуст).</div>
          <div v-for="blk in parseFullDiff(fullDiffText)" :key="blk.path" class="diff-acc">
            <div class="diff-acc-head" @click="collapsedFiles[blk.path] = !collapsedFiles[blk.path]">
              <span class="tb-left mono">
                <span>{{ collapsedFiles[blk.path] ? '▸' : '▾' }}</span>
                <span>{{ blk.path }}</span>
              </span>
              <button type="button" class="btn" style="height:22px;padding:0 8px;font-size:11px" @click.stop="emit('open-code', blk.path)">Оригинал</button>
            </div>
            <div v-if="!collapsedFiles[blk.path]" class="diff-acc-body mono">
              <div
                v-for="(line, i) in blk.lines"
                :key="i"
                class="diff-row"
                :class="{ add: line.startsWith('+') && !line.startsWith('+++'), del: line.startsWith('-') && !line.startsWith('---') }"
              >
                <span class="diff-ln">{{ i + 1 }}</span><span></span><span>{{ line }}</span>
              </div>
            </div>
          </div>
        </div>
      </template>

      <!-- FILE CODE TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'code'">
        <div class="file-banner mono">
          <span>{{ activeTabOf(node)!.filePath }}</span>
          <button type="button" class="btn" style="height:24px;font-size:11.5px" @click="emit('open-diff', activeTabOf(node)!.filePath!)">Открыть Diff</button>
        </div>
        <div class="code-view mono">
          <div v-for="(line, i) in (fileContents[activeTabOf(node)!.filePath!] || '').split('\n')" :key="i" class="diff-row">
            <span class="diff-ln">{{ i + 1 }}</span><span></span><span>{{ line }}</span>
          </div>
        </div>
      </template>

      <!-- TERMINAL TAB -->
      <template v-else-if="activeTabOf(node)!.kind === 'terminal'">
        <div class="term-body mono" style="flex:1">
          <div v-for="(l, i) in termLines" :key="i" :class="{ 't-cmd': l.startsWith('$') }">{{ l }}</div>
        </div>
        <div class="term-input-row mono">
          <span class="t-cmd">$</span>
          <input v-model="termDraft" type="text" placeholder="терминал (PTY подключится в v0.3)..." @keydown.enter="submitTerm" />
        </div>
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
