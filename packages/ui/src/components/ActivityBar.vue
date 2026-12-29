<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { useBuiltinEnabled, usePluginHost } from '../plugins/context';
import { CatIcon } from '../ui';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
/** The Git entry belongs to `cathedral-git`; it disappears with the plugin. */
const gitEnabled = useBuiltinEnabled('cathedral-git');
const { leftOpen, leftTab, toggleLeft, gitChangeCount, openSettings } = workspace;

const extraItems = computed(() =>
  [...pluginHost.activityItems.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
</script>

<template>
  <nav class="activity-bar" :aria-label="t('navigation')">
    <div class="act-group">
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'chats', selected: !leftOpen && leftTab === 'chats' }"
        :aria-pressed="leftOpen && leftTab === 'chats'"
        :aria-label="t('chats')"
        :title="t('chats')"
        @click="toggleLeft('chats')"
      >
        <CatIcon name="chat" class="ico" :size="15" />
      </button>
      <button
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'files', selected: !leftOpen && leftTab === 'files' }"
        :aria-pressed="leftOpen && leftTab === 'files'"
        :aria-label="t('filesTab')"
        :title="t('filesTab')"
        @click="toggleLeft('files')"
      >
        <CatIcon name="files" class="ico" :size="15" />
      </button>
      <button
        v-if="gitEnabled"
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === 'git', selected: !leftOpen && leftTab === 'git' }"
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
        :class="{ active: leftOpen && leftTab === 'crons', selected: !leftOpen && leftTab === 'crons' }"
        :aria-pressed="leftOpen && leftTab === 'crons'"
        :aria-label="t('scheduledTasks')"
        :title="t('scheduledTasks')"
        @click="toggleLeft('crons')"
      >
        <CatIcon name="clock" class="ico" :size="15" />
      </button>
      <button
        v-for="item in extraItems"
        :key="item.value.id"
        type="button"
        class="act-btn"
        :class="{ active: leftOpen && leftTab === item.value.id, selected: !leftOpen && leftTab === item.value.id }"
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
      <button type="button" class="act-btn" :aria-label="t('settings')" :title="t('settings')" @click="openSettings()">
        <CatIcon name="settings" class="ico" :size="16" />
      </button>
    </div>
  </nav>
</template>
