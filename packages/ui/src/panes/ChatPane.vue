<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useTemplateRef, watch } from 'vue';
import { isApprovalActive, approvalAgentFor, approvalBelongsToSession } from '../approvals';
import { buildChatTimeline } from '../chatTimeline';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { formatTps, liveStreamMetrics } from '../streamMetrics';
import type { MessagePart, ToolCallLog } from '../types';
import AcpSubagentWidget from '../components/AcpSubagentWidget.vue';
import AgentActivityDock from '../components/AgentActivityDock.vue';
import AgentPlanStrip from '../components/AgentPlanStrip.vue';
import AgentQuestions from '../components/AgentQuestions.vue';
import ApprovalCard from '../components/ApprovalCard.vue';
import { CatIcon, CatKbd } from '../ui';
import TurnParts from './execution/TurnParts.vue';
import BtwOverlay from './BtwOverlay.vue';
import { formatDuration } from './execution/toolMeta';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const messageComponent = computed(() => pluginHost.resolveComponent('builtin:message-item'));
const composerComponent = computed(() => pluginHost.resolveComponent('builtin:composer'));
const { messagesBySession, streamingBySession, approvals, sessions, subagentTasks, acpChildrenBySession } =
  workspace;

const messages = computed(() => messagesBySession.value[props.sessionId] || []);
/** The one-shot `/btw` overlay for this session, when one is showing. */
const btwState = computed(() => workspace.btwBySession.value[props.sessionId] ?? null);
const stream = computed(() => streamingBySession.value[props.sessionId]);
const streamParts = computed<MessagePart[]>(() => stream.value?.parts || []);
const acpChildren = computed(() => acpChildrenBySession.value[props.sessionId] || []);
const sessionApprovals = computed(() =>
  approvals.value.filter((approval) =>
    approvalBelongsToSession(approval, props.sessionId, subagentTasks.value, acpChildren.value),
  ),
);
const waitingForApproval = computed(() => sessionApprovals.value.some(isApprovalActive));
const timeline = computed(() => buildChatTimeline(messages.value, sessionApprovals.value));

const streamTools = computed<ToolCallLog[]>(() => stream.value?.tools || []);
const orphanLiveAcpChildren = computed(() => {
  const attached = new Set(
    streamTools.value
      .map((call) => call.child?.id)
      .filter((id): id is string => Boolean(id)),
  );
  return acpChildren.value.filter((child) => !attached.has(child.id));
});

const streamStatus = computed(() => {
  if (waitingForApproval.value) return 'ждёт подтверждения…';
  if (streamTools.value.some((call) => call.status === 'running')) return 'выполняет…';
  const parts = streamParts.value;
  for (let i = parts.length - 1; i >= 0; i -= 1) {
    const part = parts[i];
    if (part.part_type === 'thinking' && part.text.trim()) return 'думает…';
    if (part.part_type === 'text' && part.text.trim()) return 'печатает…';
  }
  if (stream.value?.content) return 'печатает…';
  if (stream.value?.thinking) return 'думает…';
  return 'ожидание…';
});

/** 2 Hz clock that exists only while a turn streams, so the live TPS/TTFT label stays fresh without rendering when idle. */
const nowMs = ref(Date.now());
let metricTimer: ReturnType<typeof setInterval> | undefined;
watch(
  () => stream.value?.active,
  (active) => {
    if (active && !metricTimer) {
      nowMs.value = Date.now();
      metricTimer = setInterval(() => {
        nowMs.value = Date.now();
      }, 500);
    } else if (!active && metricTimer) {
      clearInterval(metricTimer);
      metricTimer = undefined;
    }
  },
  { immediate: true },
);

const streamMetricsLabel = computed(() => {
  const current = stream.value;
  if (!current?.active) return '';
  const metrics = liveStreamMetrics(current, nowMs.value);
  const parts: string[] = [];
  if (metrics.elapsedMs > 0) parts.push(formatDuration(metrics.elapsedMs));
  if (metrics.ttftMs !== null) parts.push(`TTFT ${formatDuration(metrics.ttftMs)}`);
  if (metrics.tps !== null) parts.push(formatTps(metrics.tps));
  return parts.join(' · ');
});

watch(
  () => props.sessionId,
  (sid) => {
    if (sid) void workspace.refreshAcpControls(sid);
  },
  { immediate: true },
);

const scrollEl = useTemplateRef<HTMLElement>('scroll');
const showJump = ref(false);
let pinned = true;
let raf = 0;
let lastScrollTop = 0;
let lastScrollHeight = 0;

function onScroll() {
  const el = scrollEl.value;
  if (!el) return;
  const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
  const shrunk = el.scrollHeight < lastScrollHeight;
  if (dist < 120) {
    pinned = true;
  } else if (!shrunk && el.scrollTop < lastScrollTop) {
    pinned = false;
  }
  lastScrollTop = el.scrollTop;
  lastScrollHeight = el.scrollHeight;
  showJump.value = !pinned && dist > 240;
}

function scrollToBottom() {
  const el = scrollEl.value;
  if (!el) return;
  pinned = true;
  showJump.value = false;
  el.scrollTop = el.scrollHeight;
  lastScrollTop = el.scrollTop;
  lastScrollHeight = el.scrollHeight;
}

const starters = [
  { icon: 'search' as const, label: 'Разобраться в проекте', draft: 'Изучи этот проект: структура, ключевые модули и как его запустить. ' },
  { icon: 'file-text' as const, label: 'Написать план задачи', draft: 'Составь план решения моей задачи, прежде чем писать код: ' },
  { icon: 'git' as const, label: 'Посмотреть изменения', draft: 'Посмотри текущие изменения в git и кратко суммируй их. ' },
];

function insertStarter(text: string) {
  workspace.updateDraft(props.sessionId, text);
  const scope = scrollEl.value?.closest('.chat-pane-wrap');
  scope?.querySelector<HTMLTextAreaElement>('.composer-input')?.focus();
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
    if (!el) return;
    el.scrollTop = el.scrollHeight;
    lastScrollTop = el.scrollTop;
    lastScrollHeight = el.scrollHeight;
  });
}

watch(
  () => props.sessionId,
  () => {
    pinned = true;
    lastScrollTop = 0;
    scheduleScroll();
  },
  { immediate: true, flush: 'post' },
);

watch(
  () => {
    const list = messages.value;
    const last = list[list.length - 1];
    const toolsOut = streamTools.value.reduce((acc, call) => acc + (call.output?.length ?? 0), 0);
    return [
      list.length,
      last?.id ?? '',
      stream.value?.content.length ?? 0,
      stream.value?.thinking.length ?? 0,
      streamTools.value.length,
      toolsOut,
      sessionApprovals.value.length,
      acpChildren.value.reduce(
        (acc, child) => acc + (child.text?.length ?? 0),
        acpChildren.value.length,
      ),
    ] as const;
  },
  ([len, lastId], prev) => {
    if (prev && len > prev[0] && typeof lastId === 'string' && lastId.startsWith('tmp_')) {
      pinned = true;
    }
    scheduleScroll();
  },
  { flush: 'post' },
);

onBeforeUnmount(() => {
  if (raf) cancelAnimationFrame(raf);
  if (metricTimer) clearInterval(metricTimer);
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
    button.textContent = 'Копировать';
  }, 1200);
}

function onFork(messageId: string) {
  void workspace.forkMessage(props.sessionId, messageId);
}
</script>

<template>
  <div class="chat-pane-wrap">
  <div class="chat-scroll-wrap">
  <div ref="scroll" class="chat-scroll" @scroll.passive="onScroll" @click="onChatClick">
    <div v-if="!messages.length && !stream?.active" class="chat-empty">
      <span class="chat-empty__icon"><CatIcon name="sparkles" :size="22" /></span>
      <h2>Новая сессия</h2>
      <p>Опиши задачу внизу — агент прочитает проект, внесёт правки и покажет diff на ревью.</p>
      <div class="chat-empty__starters">
        <button
          v-for="starter in starters"
          :key="starter.label"
          type="button"
          class="chat-empty__starter"
          @click="insertStarter(starter.draft)"
        >
          <CatIcon :name="starter.icon" :size="13" />
          {{ starter.label }}
        </button>
      </div>
      <div class="chat-empty__keys">
        <span><CatKbd>@</CatKbd> контекст из проекта</span>
        <span><CatKbd>/</CatKbd> скиллы и команды</span>
        <span><CatKbd>/btw</CatKbd> побочный вопрос без записи в чат</span>
        <span><CatKbd>Alt+B</CatKbd> ветки диалога</span>
      </div>
    </div>

    <template v-for="item in timeline.items" :key="item.key">
      <component
        v-if="item.kind === 'message'"
        :is="messageComponent"
        :message="item.message"
        @fork="onFork"
      />
      <div v-else class="msg">
        <ApprovalCard
          :approval="item.approval"
          :agent="approvalAgentFor(item.approval, sessions, subagentTasks, acpChildren)"
          @resolve="workspace.resolveApproval"
        />
      </div>
    </template>

    <article v-if="stream?.active" class="msg msg-assistant">
      <div class="msg-meta">
        <span class="msg-author">
          <span class="msg-live-dot" aria-hidden="true" />
          <strong>
            Cathedral
            <span v-if="stream.model" class="mono"> · {{ stream.model }}</span>
          </strong>
        </span>
        <span class="mono"
          >{{ streamStatus
          }}<template v-if="streamMetricsLabel"> · {{ streamMetricsLabel }}</template></span
        >
      </div>
      <TurnParts v-if="streamParts.length" :parts="streamParts" :session-id="sessionId" live />
      <AcpSubagentWidget
        v-if="orphanLiveAcpChildren.length"
        :children="orphanLiveAcpChildren"
        :session-id="sessionId"
      />
    </article>

    <div v-for="approval in timeline.trailingApprovals" :key="approval.id" class="msg">
      <ApprovalCard
        :approval="approval"
        :agent="approvalAgentFor(approval, sessions, subagentTasks, acpChildren)"
        @resolve="workspace.resolveApproval"
      />
    </div>
  </div>

  <button v-if="showJump" type="button" class="chat-jump" @click="scrollToBottom">
    <CatIcon name="chevron-down" :size="13" />
    К последнему сообщению
  </button>
  </div>

  <AgentQuestions :session-id="sessionId" />
  <AgentPlanStrip :session-id="sessionId" />
  <AgentActivityDock :session-id="sessionId" />
  <BtwOverlay
    v-if="btwState"
    :state="btwState"
    @close="workspace.closeBtw(sessionId)"
    @cancel="workspace.cancelBtw(sessionId)"
  />
  <component :is="composerComponent" :session-id="sessionId" />
  </div>

</template>
