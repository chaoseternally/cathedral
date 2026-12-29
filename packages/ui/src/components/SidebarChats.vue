<script setup lang="ts">
import { localizeSessionTitle, t } from '../i18n/index.ts';
import { computed, nextTick, ref, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';
import type { Session } from '../types';
import { CatIcon, CatInput } from '../ui';

const workspace = useWorkspace();
const {
  sessions,
  streamingBySession,
  activeBranchSessionId,
  renamingId,
  renameDraft,
  openChatTab,
  closeLeftIfOverlay,
  removeSession,
  startRename,
  cancelRename,
  commitRename,
  pendingApprovals,
  subagentTasks,
} = workspace;

const filter = ref('');

const visibleSessions = computed(() => {
  const q = filter.value.trim().toLowerCase();
  if (!q) return sessions.value;
  return sessions.value.filter(
    (session) =>
      localizeSessionTitle(session.title).toLowerCase().includes(q) ||
      (session.model || '').toLowerCase().includes(q),
  );
});

function dateGroupLabel(iso?: string): string {
  if (!iso) return t('chats');
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return t('chats');
  const now = new Date();
  const startToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const startDay = new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
  const diffDays = Math.floor((startToday - startDay) / 86_400_000);
  if (diffDays <= 0) return t('today');
  if (diffDays === 1) return t('yesterday');
  if (diffDays <= 7) return t('thisWeek');
  return t('earlier');
}

const groupedSessions = computed(() => {
  const groups: { label: string; items: Session[] }[] = [];
  for (const session of visibleSessions.value) {
    const label = dateGroupLabel(session.created_at);
    const last = groups[groups.length - 1];
    if (!last || last.label !== label) groups.push({ label, items: [session] });
    else last.items.push(session);
  }
  return groups;
});

const pendingSessionIds = computed(() => {
  const ids = new Set<string>();
  for (const entry of pendingApprovals.value) {
    const task = subagentTasks.value.find((item) => item.id === entry.session_id);
    const sessionId = task?.session_id || entry.session_id;
    if (sessionId) ids.add(sessionId);
  }
  return ids;
});

function isStreaming(sessionId: string): boolean {
  return Boolean(streamingBySession.value[sessionId]?.active);
}

function shortModelName(session: Session): string {
  const raw = session.model || session.provider || '';
  if (!raw) return t('noModelSelected');
  const slash = raw.lastIndexOf('/');
  return slash >= 0 && slash < raw.length - 1 ? raw.slice(slash + 1) : raw;
}

function selectChat(session: Session) {
  void openChatTab(session);
  // On narrow viewports the sidebar is an overlay; picking a chat reveals it.
  closeLeftIfOverlay();
}

const renameInput = useTemplateRef<HTMLInputElement | HTMLInputElement[]>('renameInput');

watch(
  renamingId,
  async (id) => {
    if (!id) return;
    await nextTick();
    const el = Array.isArray(renameInput.value) ? renameInput.value[0] : renameInput.value;
    el?.focus();
    el?.select();
  },
);
</script>

<template>
  <div v-if="!sessions.length" class="sidebar-empty">
    <span class="pane-empty__icon"><CatIcon name="chat" :size="18" /></span>
    <strong>{{ t('noChatsYet') }}</strong>
    <span>{{ t('clickNewToStartChattingWith') }}</span>
  </div>
  <template v-else>
    <div v-if="sessions.length > 3" class="sidebar-search">
      <CatInput
        v-model="filter"
        type="search"
        size="sm"
        clearable
        :placeholder="t('searchChatsPlaceholder')"
        :aria-label="t('searchChats')"
      />
    </div>
    <div v-if="!visibleSessions.length" class="sidebar-empty">
      <span>{{ t('noResults') }}</span>
    </div>
    <template v-for="group in groupedSessions" :key="group.label">
      <div v-if="groupedSessions.length > 1 || group.label !== t('chats')" class="sec-row">
        <span>{{ group.label }}</span>
        <span class="mono">{{ group.items.length }}</span>
      </div>
      <div
        v-for="session in group.items"
        :key="session.id"
        class="list-item chat-item"
        :class="{ active: session.id === activeBranchSessionId }"
      >
        <template v-if="renamingId === session.id">
          <input
            ref="renameInput"
            v-model="renameDraft"
            class="rename-input"
            @click.stop
            @keydown.enter.prevent="commitRename(session)"
            @keydown.esc.prevent="cancelRename"
            @blur="cancelRename"
          />
        </template>
        <template v-else>
          <button type="button" class="item-left" :title="localizeSessionTitle(session.title)" @click="selectChat(session)">
            <span
              v-if="isStreaming(session.id)"
              class="dot run chat-dot-live"
            />
            <span class="item-main">
              <span class="item-title">{{ localizeSessionTitle(session.title) }}</span>
              <span class="item-sub mono" :title="session.model || session.provider || ''">
                {{ shortModelName(session) }}
                <template v-if="session.created_at"> · {{ session.created_at.slice(11, 16) }}</template>
              </span>
            </span>
            <span
              v-if="pendingSessionIds.has(session.id)"
              class="dot warn"
              role="img"
              :title="t('awaitingApproval')"
              :aria-label="t('awaitingApproval')"
            />
          </button>
          <span class="item-actions">
            <button
              type="button"
              class="item-action"
              :aria-label="`${t('renameChat')} ${localizeSessionTitle(session.title)}`"
              :title="`${t('renameChat')} ${localizeSessionTitle(session.title)}`"
              @click.stop="startRename(session)"
            >
              <CatIcon name="pencil" :size="12" />
            </button>
            <button
              type="button"
              class="item-action danger"
              :aria-label="`${t('deleteSession')} ${localizeSessionTitle(session.title)}`"
              :title="`${t('deleteSession')} ${localizeSessionTitle(session.title)}`"
              @click.stop="removeSession(session)"
            >
              <CatIcon name="trash" :size="12" />
            </button>
          </span>
        </template>
      </div>
    </template>
  </template>
</template>

<style scoped>
.sidebar-search {
  padding: 0 2px 6px;
}

.sidebar-search :deep(.cat-input-shell) {
  background: var(--bg-hover);
  border-color: transparent;
}

.sidebar-search :deep(.cat-input-shell:focus-within) {
  background: var(--bg);
  border-color: var(--border);
}

.chat-dot-live {
  animation: chat-dot-pulse 1.4s ease-in-out infinite;
}

@keyframes chat-dot-pulse {
  0%, 100% { opacity: 0.4; }
  50% { opacity: 1; }
}

@media (prefers-reduced-motion: reduce) {
  .chat-dot-live { animation: none; }
}
</style>
