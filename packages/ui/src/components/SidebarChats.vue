<script setup lang="ts">
import { nextTick, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';

const workspace = useWorkspace();
const { sessions, activeBranchSessionId, renamingId, renameDraft, openChatTab, removeSession, startRename, cancelRename, commitRename } =
  workspace;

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
      <span class="item-left" role="button" tabindex="0" @click="openChatTab(session)" @keydown.enter="openChatTab(session)">
        <span class="dot accent" /><span class="item-label">{{ session.title }}</span>
      </span>
      <span class="item-actions">
        <button type="button" class="item-action" title="Переименовать" @click.stop="startRename(session)">✎</button>
        <button type="button" class="item-action danger" title="Удалить сессию" @click.stop="removeSession(session)">×</button>
      </span>
    </template>
  </div>
</template>
