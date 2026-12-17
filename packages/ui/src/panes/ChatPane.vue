<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue';
import { isApprovalActive, approvalAgentFor, approvalBelongsToSession } from '../approvals';
import { buildChatTimeline } from '../chatTimeline';
import {
  DEFAULT_VISIBLE_TURNS,
  EXPAND_SCROLL_THRESHOLD_PX,
  expandVisibleCount,
  sliceTailWindow,
  splitTimelineIntoTurns,
  summarizeTurns,
  visibleCountToRevealTurn,
} from '../chatWindow';
import { useWorkspace } from '../context';
import { findPendingComposerForm, formDraft } from '../composerUiForm';
import { widgetsPluginEnabled } from '../plugins/enabledFlags';
import { errorMessage } from '../lib/errors';
import { usePluginHost } from '../plugins/context';
import UiBlock from '../widgets/UiBlock.vue';
import { encodeUiReply } from '../widgets/uiReply';
import { formatTps, liveStreamMetrics } from '../streamMetrics';
import type { MessagePart, ToolCallLog } from '../types';
import AcpSubagentWidget from '../components/AcpSubagentWidget.vue';
import AgentActivityDock from '../components/AgentActivityDock.vue';
import AgentPlanStrip from '../components/AgentPlanStrip.vue';
import AgentQuestions from '../components/AgentQuestions.vue';
import ApprovalCard from '../components/ApprovalCard.vue';
import { CatIcon, CatKbd } from '../ui';
import ChatTimelineDots from './ChatTimelineDots.vue';
import WorktreeBar from './WorktreeBar.vue';
import WorktreeEnable from './WorktreeEnable.vue';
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
/** The `/btw` hint is shown only while `cathedral-btw` contributes its slash command. */
const btwEnabled = computed(() =>
  pluginHost.slashCommands.value.some((entry) => entry.value.name === 'btw'),
);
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

/* A trailing ui form in the last completed assistant reply replaces the text
   composer until it is answered or the user toggles back to text. Toggling
   never touches the workspace drafts (text, images, texts, skills,
   references): they live in the session store, so unmounting the composer
   and remounting it restores the draft exactly as it was. */
const pendingUiForm = computed(() =>
  // While `cathedral-widgets` is disabled the trailing form stays plain
  // Markdown in the message and never replaces the composer.
  widgetsPluginEnabled.value
    ? findPendingComposerForm(messages.value, { streaming: Boolean(stream.value?.active) })
    : null,
);
const draft = computed(() => pendingUiForm.value
  ? formDraft(workspace, props.sessionId, pendingUiForm.value.messageId)
  : null);
const dismissedUiFormId = ref<string | null>(null);
const uiFormSubmitting = ref(false);
const showUiForm = computed(
  () => Boolean(pendingUiForm.value) && dismissedUiFormId.value !== pendingUiForm.value?.messageId,
);
const uiFormDisabled = computed(
  () => Boolean(stream.value?.active) || waitingForApproval.value || uiFormSubmitting.value,
);

watch(
  () => props.sessionId,
  () => {
    dismissedUiFormId.value = null;
    uiFormSubmitting.value = false;
  },
);

function showTextComposer() {
  if (pendingUiForm.value) dismissedUiFormId.value = pendingUiForm.value.messageId;
}

function showFormComposer() {
  dismissedUiFormId.value = null;
}

async function onUiFormReply(values: Record<string, unknown>) {
  const pending = pendingUiForm.value;
  if (!pending || uiFormDisabled.value) return;
  const submitted = draft.value;
  uiFormSubmitting.value = true;
  try {
    // Low-level send like a widget reply: only the encoded form answer goes
    // out. The text draft and its attachments/skills/references stay put.
    const sent = await workspace.sendMessage(props.sessionId, encodeUiReply(pending.messageId, values));
    // A sent answer becomes the last (user) message, so the pending form
    // clears itself; only a refused send keeps the form open for a retry.
    if (sent) {
      submitted?.clear();
      if (dismissedUiFormId.value === pending.messageId) dismissedUiFormId.value = null;
    }
  } catch (error) {
    workspace.showNotice(errorMessage(error));
  } finally {
    uiFormSubmitting.value = false;
  }
}

/* Tail window: only the last turns mount; the rest stays in memory unrendered
   until the reader scrolls to the top, clicks "earlier", or jumps via a dot. */
const turns = computed(() => splitTimelineIntoTurns(timeline.value.items));
const visibleTurnCount = ref(DEFAULT_VISIBLE_TURNS);
const windowed = computed(() => sliceTailWindow(turns.value, visibleTurnCount.value));
const hiddenTurnCount = computed(() => windowed.value.hiddenCount);
const turnSummaries = computed(() => {
  const list = summarizeTurns(turns.value);
  if (stream.value?.active && list.length) {
    const last = list[list.length - 1];
    const settled = last.status === 'error' || last.status === 'interrupted' || last.status === 'cancelled';
    return [
      ...list.slice(0, -1),
      settled ? last : { ...last, status: 'streaming' as const, statusLabel: t('inProgress') },
    ];
  }
  return list;
});
const activeTurnIndex = ref(-1);
const activeDotIndex = computed(() => {
  const list = turnSummaries.value;
  if (!list.length) return -1;
  const target = activeTurnIndex.value >= 0 ? activeTurnIndex.value : turns.value.length - 1;
  for (let i = list.length - 1; i >= 0; i -= 1) {
    if (list[i].turnIndex <= target) return i;
  }
  return 0;
});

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
  if (waitingForApproval.value) return t('waitingForApproval');
  if (streamTools.value.some((call) => call.status === 'running')) return t('executing');
  const parts = streamParts.value;
  for (let i = parts.length - 1; i >= 0; i -= 1) {
    const part = parts[i];
    if (part.part_type === 'thinking' && part.text.trim()) return t('thinkingProgress');
    if (part.part_type === 'text' && part.text.trim()) return t('typing');
  }
  if (stream.value?.content) return t('typing');
  if (stream.value?.thinking) return t('thinkingProgress');
  return t('waitingProgress');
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
const sentinelEl = useTemplateRef<HTMLElement>('earlier-sentinel');
const showJump = ref(false);
let pinned = true;
let raf = 0;
let activeRaf = 0;
let lastScrollTop = 0;
let lastScrollHeight = 0;
let expansionArmed = false;
let expanding = false;
let revealGuardUntil = 0;
let topObserver: IntersectionObserver | undefined;

/** Grows the tail window backwards one chunk, keeping the reading anchor put. */
function expandOlderTurns(preserveAnchor = true) {
  if (!hiddenTurnCount.value || expanding) return;
  const el = scrollEl.value;
  const prevHeight = el?.scrollHeight ?? 0;
  const prevTop = el?.scrollTop ?? 0;
  expanding = true;
  visibleTurnCount.value = expandVisibleCount(visibleTurnCount.value, turns.value.length);
  void nextTick(() => {
    const nextEl = scrollEl.value;
    if (preserveAnchor && nextEl) {
      nextEl.scrollTop = prevTop + Math.max(0, nextEl.scrollHeight - prevHeight);
      lastScrollTop = nextEl.scrollTop;
      lastScrollHeight = nextEl.scrollHeight;
    }
    expanding = false;
    scheduleActiveUpdate();
  });
}

function updateActiveTurn() {
  const el = scrollEl.value;
  if (!el || !turns.value.length) return;
  const elRect = el.getBoundingClientRect();
  const probe = el.scrollTop + 120;
  let current = windowed.value.startIndex;
  el.querySelectorAll<HTMLElement>('[data-chat-turn]').forEach((node) => {
    const idx = Number(node.dataset.chatTurn);
    if (!Number.isFinite(idx)) return;
    const contentTop = node.getBoundingClientRect().top - elRect.top + el.scrollTop;
    if (contentTop <= probe) current = idx;
  });
  activeTurnIndex.value = current;
}

function scheduleActiveUpdate() {
  if (activeRaf) return;
  activeRaf = requestAnimationFrame(() => {
    activeRaf = 0;
    updateActiveTurn();
  });
}

function revealTurn(messageId: string, turnIndex: number) {
  const needed = visibleCountToRevealTurn(turnIndex, turns.value.length);
  if (needed > visibleTurnCount.value) visibleTurnCount.value = needed;
  activeTurnIndex.value = turnIndex;
  pinned = false;
  expansionArmed = false;
  // The smooth jump crosses the top boundary on its way; do not let that
  // programmatic pass expand the window again behind the target turn.
  revealGuardUntil = Date.now() + 2000;
  void nextTick(() => {
    const el = scrollEl.value;
    const target = el?.querySelector<HTMLElement>(
      `[data-turn-message-id="${messageId.replace(/"/g, '')}"]`,
    );
    target?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    scheduleActiveUpdate();
  });
}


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
  // Arm expansion only after real scrolling happened, so the initial
  // scroll-to-bottom on open never mistakes the top sentinel for intent.
  if (el.scrollTop > EXPAND_SCROLL_THRESHOLD_PX) expansionArmed = true;
  if (
    expansionArmed &&
    Date.now() >= revealGuardUntil &&
    hiddenTurnCount.value > 0 &&
    el.scrollTop <= EXPAND_SCROLL_THRESHOLD_PX
  ) {
    expandOlderTurns();
  }
  scheduleActiveUpdate();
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

const starters = computed(() => [
  { icon: 'search' as const, label: t('exploreProject'), draft: t('exploreThisProjectExplainItsStructure') + ' ' },
  { icon: 'file-text' as const, label: t('planATask'), draft: t('planHowToSolveMyTask') + ' ' },
  { icon: 'git' as const, label: t('reviewChanges'), draft: t('reviewTheCurrentGitChangesAnd') + ' ' },
]);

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
    visibleTurnCount.value = DEFAULT_VISIBLE_TURNS;
    activeTurnIndex.value = -1;
    expansionArmed = false;
    scheduleScroll();
  },
  { immediate: true, flush: 'post' },
);

onMounted(() => {
  if (typeof IntersectionObserver === 'undefined') return;
  topObserver = new IntersectionObserver(
    (entries) => {
      const el = scrollEl.value;
      if (
        entries.some((entry) => entry.isIntersecting) &&
        expansionArmed &&
        Date.now() >= revealGuardUntil &&
        el &&
        el.scrollTop <= EXPAND_SCROLL_THRESHOLD_PX
      ) {
        expandOlderTurns();
      }
    },
    { root: scrollEl.value ?? null, threshold: 0 },
  );
});

watch(
  sentinelEl,
  (el, prev) => {
    if (prev) topObserver?.unobserve(prev);
    if (el) topObserver?.observe(el);
  },
  { flush: 'post' },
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
  if (activeRaf) cancelAnimationFrame(activeRaf);
  topObserver?.disconnect();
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
    button.textContent = t('copySuccess');
  } catch {
    button.textContent = t('copyFailure');
  }
  window.setTimeout(() => {
    button.textContent = t('copy');
  }, 1200);
}

const rewindUndo = computed(() => workspace.rewindUndoBySession.value[props.sessionId] ?? '');
const rewindBusy = ref(false);

async function undoRewind() {
  rewindBusy.value = true;
  try {
    await workspace.undoRewind(props.sessionId);
  } finally {
    rewindBusy.value = false;
  }
}

function onFork(messageId: string) {
  void workspace.forkMessage(props.sessionId, messageId);
}
</script>

<template>
  <div class="chat-pane-wrap">
  <WorktreeBar :session-id="sessionId" />
  <div class="chat-scroll-wrap">
  <div ref="scroll" class="chat-scroll" @scroll.passive="onScroll" @click="onChatClick">
    <div v-if="hiddenTurnCount" ref="earlier-sentinel" class="chat-earlier">
      <button type="button" class="chat-earlier__button" @click="expandOlderTurns()">
        <CatIcon name="chevron-down" :size="13" style="transform: rotate(180deg)" />
        {{ t('showEarlierMessagesRemaining') }} {{ hiddenTurnCount }})
      </button>
    </div>

    <div v-if="!messages.length && !stream?.active" class="chat-empty">
      <span class="chat-empty__icon"><CatIcon name="sparkles" :size="22" /></span>
      <h2>{{ t('newSession') }}</h2>
      <p>{{ t('describeATaskBelowTheAgent') }}</p>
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
        <span><CatKbd>@</CatKbd> {{ t('projectContext') }}</span>
        <span><CatKbd>/</CatKbd> {{ t('skillsHint') }}</span>
        <span v-if="btwEnabled"><CatKbd>/btw</CatKbd> {{ t('sideQuestionWithoutSavingToHistory') }}</span>
        <span><CatKbd>Alt+B</CatKbd> {{ t('branchesHint') }}</span>
      </div>
      <WorktreeEnable :session-id="sessionId" />
    </div>

    <div
      v-for="(turn, turnOffset) in windowed.visible"
      :key="turn.userMessage?.id ?? turn.messages[0]?.id ?? `turn-${windowed.startIndex + turnOffset}`"
      class="chat-turn"
      :data-chat-turn="windowed.startIndex + turnOffset"
      :data-turn-message-id="turn.userMessage?.id"
    >
      <template v-for="item in turn.items" :key="item.key">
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
    </div>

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

  <ChatTimelineDots
    :turns="turnSummaries"
    :active-index="activeDotIndex"
    :mounted-start-index="windowed.startIndex"
    @select="revealTurn"
  />

  <button v-if="showJump" type="button" class="chat-jump" @click="scrollToBottom">
    <CatIcon name="chevron-down" :size="13" />
    {{ t('jumpToLatestMessage') }}
  </button>
  </div>

  <div v-if="rewindUndo" class="rewind-banner" role="status">
    <CatIcon name="history" :size="13" />
    <span>{{ t('filesRestoredASafetyCheckpointWas') }}</span>
    <button type="button" class="msg-fork" :disabled="rewindBusy" @click="undoRewind">{{ t('undoRewind') }}</button>
    <button
      type="button"
      class="msg-fork"
      :aria-label="t('hide')"
      :disabled="rewindBusy"
      @click="workspace.dismissRewindUndo(sessionId)"
    >
      <CatIcon name="close" :size="11" />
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
  <div v-if="pendingUiForm" v-show="showUiForm" class="composer-ui-form">
    <div class="composer-ui-form__bar" role="status">
      <span>{{ t('fillOutTheFormOrReply') }}</span>
      <button type="button" class="msg-fork" @click="showTextComposer">
        <CatIcon name="message-square" :size="11" />
        {{ t('writeText') }}
      </button>
    </div>
    <UiBlock
      :key="pendingUiForm.messageId"
      :code="pendingUiForm.code"
      :initial="draft?.initial"
      :on-draft="draft?.save"
      :disabled="uiFormDisabled"
      :on-reply="onUiFormReply"
    />
  </div>
  <template v-if="!showUiForm">
    <div v-if="pendingUiForm" class="composer-ui-form__bar composer-ui-form__bar--text" role="status">
      <span>{{ t('theLatestResponseContainsAForm') }}</span>
      <button type="button" class="msg-fork" @click="showFormComposer">{{ t('showForm') }}</button>
    </div>
    <component :is="composerComponent" :session-id="sessionId" />
  </template>
  </div>

</template>

<style scoped>
.composer-ui-form {
  flex: none;
  max-height: 50%;
  overflow-y: auto;
  padding: 4px 20px 8px;
}

.composer-ui-form__bar {
  max-width: 72ch;
  margin: 0 auto 6px;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

.composer-ui-form__bar > span {
  flex: 1;
  min-width: 0;
}

.composer-ui-form__bar--text {
  padding: 6px 20px 0;
}

.composer-ui-form > :last-child {
  max-width: 72ch;
  margin: 0 auto;
}
</style>
