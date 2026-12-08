<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatButton, CatIcon } from '../ui';
import ApprovalCenter from './ApprovalCenter.vue';
import ProviderUsageBar from './ProviderUsageBar.vue';
import SubagentMonitor from './SubagentMonitor.vue';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const { leftOpen, activeProject, uiNotice, openProjectPicker, openBranchesModal, openTermTab } = workspace;

const widgets = computed(() =>
  [...pluginHost.topbarWidgets.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
</script>

<template>
  <header class="topbar">
    <div class="tb-left">
      <CatButton
        variant="ghost"
        size="sm"
        icon-only
        :active="leftOpen"
        title="Левая панель"
        aria-label="Левая панель"
        @click="leftOpen = !leftOpen"
      >
        <CatIcon name="split" :size="15" />
      </CatButton>
      <span class="branch-pill mono"><strong>cathedral</strong></span>
      <button
        type="button"
        class="branch-pill project-pill mono"
        :title="activeProject ? activeProject.root_path : 'Выбрать проект'"
        @click="openProjectPicker"
      >
        {{ activeProject ? activeProject.name : 'Выбрать проект' }}
      </button>
    </div>
    <div class="tb-center">
      <span class="tb-notice" role="status" aria-live="polite" aria-atomic="true">{{ uiNotice }}</span>
    </div>
    <div class="tb-right">
      <ProviderUsageBar />
      <ApprovalCenter />
      <SubagentMonitor />
      <CatButton variant="secondary" size="xs" @click="openBranchesModal">
        <CatIcon name="branch" :size="13" />
        Ветки
      </CatButton>
      <CatButton variant="secondary" size="xs" @click="openTermTab">
        <CatIcon name="terminal" :size="13" />
        Терминал
      </CatButton>
      <component v-for="widget in widgets" :key="widget.seq" :is="widget.value.component" />
    </div>
  </header>
</template>
