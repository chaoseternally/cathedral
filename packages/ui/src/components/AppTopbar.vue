<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatButton, CatIcon, CatKbd } from '../ui';
import ApprovalCenter from './ApprovalCenter.vue';
import ProviderUsageBar from './ProviderUsageBar.vue';
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const {
  leftOpen,
  activeProject,
  gitHead,
  isGitRepo,
  openProjectPicker,
  openCommandPalette,
} = workspace;

const widgets = computed(() =>
  [...pluginHost.topbarWidgets.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
</script>

<template>
  <header class="topbar">
    <div class="tb-left">
      <CatButton
        variant="ghost"
        size="xs"
        icon-only
        :active="leftOpen"
        :title="t('leftSidebar')"
        :aria-label="t('leftSidebar')"
        @click="leftOpen = !leftOpen"
      >
        <CatIcon name="split" :size="15" />
      </CatButton>
      <span class="brand-mark">cathedral</span>
      <button
        type="button"
        class="project-trigger"
        :title="activeProject ? activeProject.root_path : t('selectProject')"
        :aria-label="t('selectProject')"
        @click="openProjectPicker"
      >
        <CatIcon name="folder" :size="13" />
        <span class="project-trigger__name">{{ activeProject ? activeProject.name : t('selectProject') }}</span>
        <CatIcon name="chevron-down" :size="11" />
      </button>
      <span v-if="activeProject && isGitRepo && gitHead" class="topbar-branch mono" :title="'HEAD: ' + gitHead">
        <CatIcon name="git" :size="11" />
        <span class="topbar-branch__text">{{ gitHead }}</span>
      </span>
    </div>

    <div class="tb-center">
      <button
        type="button"
        class="cmd-trigger"
        :title="t('quickSearchAndCommandsCtrlK')"
        :aria-label="t('quickSearchAndCommands')"
        @click="openCommandPalette"
      >
        <CatIcon name="search" :size="13" />
        <span class="cmd-trigger__text">{{ t('commandsChatsFiles') }}</span>
        <CatKbd>Ctrl+K</CatKbd>
      </button>
    </div>

    <div class="tb-right">
      <ProviderUsageBar />
      <ApprovalCenter />
      <component v-for="widget in widgets" :key="widget.seq" :is="widget.value.component" />
    </div>
  </header>
</template>

<style scoped>
.cmd-trigger {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: var(--ds-ctrl-xs);
  flex: 0 1 340px;
  min-width: 140px;
  max-width: 340px;
  padding: 0 8px 0 10px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg);
  color: var(--ds-text-dim);
  font-size: 12px;
  cursor: pointer;
  overflow: hidden;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cmd-trigger:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-text-muted);
}

.cmd-trigger__text {
  flex: 1;
  min-width: 0;
  text-align: left;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (max-width: 1280px) {
  .cmd-trigger {
    flex: 0 0 auto;
    min-width: 0;
    padding: 0 8px;
  }
  .cmd-trigger__text {
    display: none;
  }
}

@media (max-width: 900px) {
  .cmd-trigger :deep(.cat-kbd) {
    display: none;
  }
}
</style>
