<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatButton, CatIcon } from '../ui';
import SidebarChats from './SidebarChats.vue';
import SidebarFileTree from './SidebarFileTree.vue';
import SidebarCrons from './SidebarCrons.vue';
import SidebarGit from './SidebarGit.vue';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const { leftTab, createNewChat, closeLeftIfOverlay, openCronModal } = workspace;

const pluginPanels = computed(() =>
  [...pluginHost.sidebarPanels.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
const pluginPanel = computed(() => pluginPanels.value.find((panel) => panel.value.id === leftTab.value));
const pluginPanelComponent = computed(() => pluginPanel.value?.value.component);

function onNewChat() {
  void createNewChat();
  closeLeftIfOverlay();
}

const title = computed(
  () =>
    ({ chats: t('chats'), files: t('filesTab'), git: 'Git', crons: t('scheduledTasks'), jobs: t('scheduledTasks') })[leftTab.value] ||
    pluginPanel.value?.value.title ||
    leftTab.value,
);
</script>

<template>
  <aside class="pane b-r">
    <div class="pane-head">
      <strong class="pane-title">{{ title }}</strong>
      <CatButton v-if="leftTab === 'chats'" variant="secondary" size="xs" :title="t('newChat')" @click="onNewChat">
        <CatIcon name="plus" :size="12" />
        {{ t('new') }}
      </CatButton>
      <CatButton
        v-else-if="leftTab === 'crons'"
        variant="secondary"
        size="xs"
        :title="t('newScheduledTask')"
        @click="openCronModal(null, 'settings')"
      >
        <CatIcon name="plus" :size="12" />
        {{ t('new') }}
      </CatButton>
    </div>
    <div class="pane-scroll" :class="{ 'pane-scroll--flush': leftTab === 'git' }">
      <SidebarChats v-if="leftTab === 'chats'" />
      <SidebarFileTree v-else-if="leftTab === 'files'" />
      <SidebarGit v-else-if="leftTab === 'git'" />
      <SidebarCrons v-else-if="leftTab === 'crons'" />
      <component :is="pluginPanelComponent" v-else-if="pluginPanelComponent" />
    </div>
  </aside>
</template>
