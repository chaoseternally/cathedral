<script setup lang="ts">
import { computed, onBeforeUnmount, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { renderMarkdown } from '../markdown';
import { CatBadge, CatButton, CatIcon } from '../ui';
import type { SubagentTask, ToolCallLog } from '../types';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const messageComponent = computed(() => pluginHost.resolveComponent('builtin:message-item'));
const composerComponent = computed(() => pluginHost.resolveComponent('builtin:composer'));
const { messagesBySession, streamingBySession, pendingApprovals, subagentTasks } = workspace;

const messages = computed(() => messagesBySession.value[props.sessionId] || []);
const stream = computed(() => streamingBySession.value[props.sessionId]);
const streamHtml = computed(() => (stream.value?.content ? renderMarkdown(stream.value.content) : ''));
const approvals = computed(() =>
  pendingApprovals.value.filter(
    (approval) => !approval.session_id || approval.session_id === props.sessionId,
  ),
);

function subagentPreview(task: SubagentTask): string {
  const text = (task.result_text || task.error_text || task.prompt || '').replace(/\s+/g, ' ').trim();
  return text.length > 90 ? text.slice(0, 90) + '…' : text;
}

const subagents = computed(() =>
  subagentTasks.value
    .filter((task) => task.session_id === props.sessionId)
    .sort((a, b) => (a.created_at < b.created_at ? 1 : -1))
    .slice(0, 6),
);
const runningSubagents = computed(() => subagents.value.filter((task) => task.status === 'running').length);

const streamTools = computed<ToolCallLog[]>(() => stream.value?.tools || []);

function toolRenderer(tool: string) {
  return pluginHost.resolveToolRenderer(tool);
}

const streamStatus = computed(() =>
  stream.value?.content ? 'печатает…' : stream.value?.thinking ? 'думает…' : 'ожидание…',
);

const scrollEl = useTemplateRef<HTMLElement>('scroll');
let pinned = true;
let raf = 0;

function onScroll() {
  const el = scrollEl.value;
  if (!el) return;
  pinned = el.scrollHeight - el.scrollTop - el.clientHeight < 120;
}

// Auto-scroll reacts to primitives only: message count and streamed length.
// Coalescing into rAF keeps a token stream from scheduling a scroll per delta
// and keeps this watcher out of every non-chat pane.
function scheduleScroll() {
  if (raf) return;
  raf = requestAnimationFrame(() => {
    raf = 0;
    if (!pinned) return;
    const el = scrollEl.value;
    if (el) el.scrollTop = el.scrollHeight;
  });
}

watch(
  () => [
    messages.value.length,
    stream.value?.content.length ?? 0,
    stream.value?.thinking.length ?? 0,
    approvals.value.length,
  ],
  scheduleScroll,
  { flush: 'post' },
);

onBeforeUnmount(() => {
  if (raf) cancelAnimationFrame(raf);
});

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

function onFork(messageId: string) {
  void workspace.forkMessage(props.sessionId, messageId);
}
</script>

<template>
  <div ref="scroll" class="chat-scroll" @scroll.passive="onScroll" @click="onChatClick">
    <div
      v-if="!messages.length && !stream?.active"
      class="msg"
      style="margin-top: 40px; text-align: center; color: var(--text-muted)"
    >
      Новая сессия. Напиши задачу ниже.
    </div>

    <component
      :is="messageComponent"
      v-for="message in messages"
      :key="message.id"
      v-memo="[message, messageComponent]"
      :message="message"
      @fork="onFork"
    />

    <article v-if="stream?.active" class="msg">
      <div class="msg-meta">
        <strong>
          Cathedral
          <span v-if="stream.model" class="mono"> · {{ stream.model }}</span>
        </strong>
        <span class="mono">{{ streamStatus }}</span>
      </div>
      <details v-if="stream.thinking" class="thinking-block" open>
        <summary>
          <span>Рассуждение</span>
          <span class="mono">{{ stream.content ? 'готово' : 'в процессе…' }}</span>
        </summary>
        <div class="thinking-body">{{ stream.thinking }}</div>
      </details>
      <template v-for="(call, idx) in streamTools" :key="call.call_id || idx">
        <component v-if="toolRenderer(call.tool)" :is="toolRenderer(call.tool)" :call="call" />
        <details v-else class="thinking-block" :open="call.status === 'running'">
          <summary>
            <span class="mono">{{ call.tool }}({{ call.detail }})</span>
            <span class="mono">{{ call.status === 'running' ? 'выполняется…' : call.status }}</span>
          </summary>
          <div v-if="call.output" class="thinking-body mono">{{ call.output }}</div>
        </details>
      </template>
      <div v-if="stream.content" class="msg-body md-body">
        <div v-html="streamHtml" /><span class="stream-cursor" />
      </div>
    </article>

    <div v-for="approval in approvals" :key="approval.id" class="msg">
      <div class="approval">
        <div class="tb-left" style="justify-content: space-between">
          <strong>Запрос права: {{ approval.tool }} ({{ approval.effect }})</strong>
          <CatBadge tone="warn" mono>ask</CatBadge>
        </div>
        <div class="approval-cmd mono">{{ approval.detail }}</div>
        <div class="tb-left">
          <CatButton variant="ok" size="sm" @click="workspace.resolveApproval(approval.id, true)">
            <CatIcon name="check" :size="13" />
            Разрешить
          </CatButton>
          <CatButton variant="danger" size="sm" @click="workspace.resolveApproval(approval.id, false)">
            <CatIcon name="close" :size="13" />
            Отклонить
          </CatButton>
        </div>
      </div>
    </div>
  </div>

  <component :is="composerComponent" :session-id="sessionId" />

  <div v-if="subagents.length" class="subagent-widget">
      <div class="subagent-widget-head">
        <strong>Сабагенты</strong>
        <span class="mono">{{ runningSubagents }} активных</span>
      </div>
      <div v-for="task in subagents" :key="task.id" class="subagent-widget-row">
        <span class="dot" :class="{ warn: task.status === 'running', err: task.status === 'failed' }" />
        <div class="subagent-widget-info">
          <span class="mono subagent-widget-title">{{ task.role_snapshot?.name || 'role' }} · {{ task.status }}</span>
          <span class="subagent-widget-text">{{ subagentPreview(task) }}</span>
        </div>
        <button
          v-if="task.status === 'running'"
          type="button"
          class="git-action"
          title="Остановить сабагента, не прерывая основной ход"
          @click="workspace.cancelSubagentTask(task.id)"
        >
          Стоп
        </button>
      </div>
    </div>
</template>
