<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatIcon } from '../ui';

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
        :aria-pressed="leftOpen && leftTab === 'chats'"
        aria-label="Чаты"
        title="Чаты"
        @click="toggleLeft('chats')"
      >
        <CatIcon name="chat" class="ico" :size="15" />
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'files' }"
        :aria-pressed="leftOpen && leftTab === 'files'"
        aria-label="Файлы"
        title="Файлы"
        @click="toggleLeft('files')"
      >
        <CatIcon name="files" class="ico" :size="15" />
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'git' }"
        :aria-pressed="leftOpen && leftTab === 'git'"
        aria-label="Git"
        title="Git"
        @click="toggleLeft('git')"
      >
        <CatIcon name="git" class="ico" :size="15" />
        <span v-if="gitChangeCount" class="act-badge mono">{{ gitChangeCount }}</span>
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'jobs' }"
        :aria-pressed="leftOpen && leftTab === 'jobs'"
        aria-label="Задачи"
        title="Задачи"
        @click="toggleLeft('jobs')"
      >
        <CatIcon name="clock" class="ico" :size="15" />
      </button>
      <button
        v-for="item in extraItems"
        :key="item.value.id"
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === item.value.id }"
        :aria-pressed="leftOpen && leftTab === item.value.id"
        :aria-label="item.value.title"
        :title="item.value.title"
        @click="toggleLeft(item.value.id)"
      >
        <component :is="item.value.icon" v-if="item.value.icon" class="ico" />
        <span v-else class="mono">{{ item.value.title.slice(0, 1) }}</span>
      </button>
    </div>
    <div class="act-group">
      <button type="button" class="act-btn" aria-label="Настройки" title="Настройки" @click="openSettings()">
        <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" aria-hidden="true">
          <circle cx="12" cy="12" r="3" />
          <path
            d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.604.852.997 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"
          />
        </svg>
      </button>
    </div>
  </nav>
</template>
