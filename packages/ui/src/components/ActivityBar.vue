<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const { leftOpen, leftTab, toggleLeft, gitChangeCount, openSettings } = workspace;

const extraItems = computed(() =>
  [...pluginHost.activityItems.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
</script>

<template>
  <nav class="activity-bar" aria-label="Навигация">
    <div class="act-group">
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'chats' }"
        title="Чаты"
        @click="toggleLeft('chats')"
      >
        <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75">
          <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
        </svg>
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'files' }"
        title="Файлы"
        @click="toggleLeft('files')"
      >
        <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75">
          <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
        </svg>
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'git' }"
        title="Git"
        @click="toggleLeft('git')"
      >
        <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75">
          <line x1="6" y1="3" x2="6" y2="15" />
          <circle cx="18" cy="6" r="3" />
          <circle cx="6" cy="18" r="3" />
          <path d="M18 9a9 9 0 0 1-9 9" />
        </svg>
        <span v-if="gitChangeCount" class="act-badge mono">{{ gitChangeCount }}</span>
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'jobs' }"
        title="Задачи"
        @click="toggleLeft('jobs')"
      >
        <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75">
          <circle cx="12" cy="12" r="9" />
          <polyline points="12 7 12 12 15 14" />
        </svg>
      </button>
      <button
        v-for="item in extraItems"
        :key="item.value.id"
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === item.value.id }"
        :title="item.value.title"
        @click="toggleLeft(item.value.id)"
      >
        <component :is="item.value.icon" v-if="item.value.icon" class="ico" />
        <span v-else class="mono">{{ item.value.title.slice(0, 1) }}</span>
      </button>
    </div>
    <div class="act-group">
      <button type="button" class="act-btn" title="Настройки" @click="openSettings()">
        <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75">
          <circle cx="12" cy="12" r="3" />
          <path
            d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.604.852.997 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"
          />
        </svg>
      </button>
    </div>
  </nav>
</template>
