<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { CatButton, CatIcon } from '../ui';
import SidebarChats from './SidebarChats.vue';
import SidebarFileTree from './SidebarFileTree.vue';
import SidebarGit from './SidebarGit.vue';
import SidebarJobs from './SidebarJobs.vue';

const workspace = useWorkspace();
const { leftTab, createNewChat } = workspace;

const title = computed(
  () => ({ chats: 'Чаты', files: 'Файлы', git: 'Git', jobs: 'Задачи' })[leftTab.value],
);
</script>

<template>
  <aside class="pane b-r">
    <div class="pane-head">
      <strong style="color: var(--text)">{{ title }}</strong>
      <CatButton v-if="leftTab === 'chats'" variant="secondary" size="xs" @click="createNewChat">
        <CatIcon name="plus" :size="12" />
        Новый
      </CatButton>
    </div>
    <div class="pane-scroll">
      <SidebarChats v-if="leftTab === 'chats'" />
      <SidebarFileTree v-else-if="leftTab === 'files'" />
      <SidebarGit v-else-if="leftTab === 'git'" />
      <SidebarJobs v-else />
    </div>
  </aside>
</template>
