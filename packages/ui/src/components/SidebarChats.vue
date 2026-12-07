<script setup lang="ts">
import { computed, nextTick, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';
import { CatIcon } from '../ui';

const workspace = useWorkspace();
const { sessions, activeBranchSessionId, renamingId, renameDraft, openChatTab, removeSession, startRename, cancelRename, commitRename, pendingApprovals, subagentTasks } =
  workspace;

const pendingSessionIds = computed(() => {
  const ids = new Set<string>();
  for (const entry of pendingApprovals.value) {
    const task = subagentTasks.value.find((item) => item.id === entry.session_id);
    const sessionId = task?.session_id || entry.session_id;
    if (sessionId) ids.add(sessionId);
  }
  return ids;
});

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
  <div
    v-for="session in sessions"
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
      <button type="button" class="item-left" @click="openChatTab(session)">
        <span class="dot accent" /><span class="item-label">{{ session.title }}</span>
        <span
          v-if="pendingSessionIds.has(session.id)"
          class="dot warn"
          style="margin-left: auto"
          role="img"
          title="Ожидает подтверждения"
          aria-label="Ожидает подтверждения"
        />
      </button>
      <span class="item-actions">
        <button
          type="button"
          class="item-action"
          :aria-label="`Переименовать чат ${session.title}`"
          :title="`Переименовать чат ${session.title}`"
          @click.stop="startRename(session)"
        >
          <CatIcon name="pencil" :size="12" />
        </button>
        <button
          type="button"
          class="item-action danger"
          :aria-label="`Удалить сессию ${session.title}`"
          :title="`Удалить сессию ${session.title}`"
          @click.stop="removeSession(session)"
        >
          <CatIcon name="close" :size="12" />
        </button>
      </span>
    </template>
  </div>
</template>
