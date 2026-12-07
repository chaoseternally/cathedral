<script setup lang="ts">
import { computed, onBeforeUnmount, useTemplateRef, watch } from 'vue';
import { isApprovalActive, approvalAgentFor, approvalBelongsToSession } from '../approvals';
import { buildChatTimeline } from '../chatTimeline';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import type { MessagePart, ToolCallLog } from '../types';
import ApprovalCard from '../components/ApprovalCard.vue';
import TurnParts from './execution/TurnParts.vue';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const messageComponent = computed(() => pluginHost.resolveComponent('builtin:message-item'));
const composerComponent = computed(() => pluginHost.resolveComponent('builtin:composer'));
const { messagesBySession, streamingBySession, approvals, sessions, subagentTasks } = workspace;

const messages = computed(() => messagesBySession.value[props.sessionId] || []);
const stream = computed(() => streamingBySession.value[props.sessionId]);
const streamParts = computed<MessagePart[]>(() => stream.value?.parts || []);
const sessionApprovals = computed(() =>
  approvals.value.filter((approval) =>
    approvalBelongsToSession(approval, props.sessionId, subagentTasks.value),
  ),
);
const waitingForApproval = computed(() => sessionApprovals.value.some(isApprovalActive));
const timeline = computed(() => buildChatTimeline(messages.value, sessionApprovals.value));


const streamTools = computed<ToolCallLog[]>(() => stream.value?.tools || []);

const streamStatus = computed(() => {
  if (waitingForApproval.value) return 'ждёт подтверждения…';
  if (stream.value?.content) return 'печатает…';
  if (streamTools.value.some((call) => call.status === 'running')) return 'выполняет…';
  if (stream.value?.thinking) return 'думает…';
  return 'ожидание…';
});

const scrollEl = useTemplateRef<HTMLElement>('scroll');
let pinned = true;
let raf = 0;
let lastScrollTop = 0;

function onScroll() {
  const el = scrollEl.value;
  if (!el) return;
  const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
  if (dist < 120) {
    pinned = true;
  } else if (el.scrollTop < lastScrollTop) {
    pinned = false;
  }
  lastScrollTop = el.scrollTop;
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
          :agent="approvalAgentFor(item.approval, sessions, subagentTasks)"
          @resolve="workspace.resolveApproval"
        />
      </div>
    </template>

    <article v-if="stream?.active" class="msg">
      <div class="msg-meta">
        <strong>
          Cathedral
          <span v-if="stream.model" class="mono"> · {{ stream.model }}</span>
        </strong>
        <span class="mono">{{ streamStatus }}</span>
      </div>
      <TurnParts v-if="streamParts.length" :parts="streamParts" live />
    </article>

    <div v-for="approval in timeline.trailingApprovals" :key="approval.id" class="msg">
      <ApprovalCard
        :approval="approval"
        :agent="approvalAgentFor(approval, sessions, subagentTasks)"
        @resolve="workspace.resolveApproval"
      />
    </div>
  </div>

  <component :is="composerComponent" :session-id="sessionId" />

</template>
