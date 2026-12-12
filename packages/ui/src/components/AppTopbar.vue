<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatButton, CatIcon, CatKbd } from '../ui';
import { terminalPluginEnabled } from '../plugins/builtins/terminalPlugin';
import { subagentsPluginEnabled } from '../plugins/builtins/subagentsPlugin';
import ApprovalCenter from './ApprovalCenter.vue';
import ProviderUsageBar from './ProviderUsageBar.vue';
import SubagentMonitor from './SubagentMonitor.vue';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const {
  leftOpen,
  activeProject,
  gitHead,
  isGitRepo,
  theme,
  applyTheme,
  openProjectPicker,
  openBranchesModal,
  openTermTab,
  openCommandPalette,
} = workspace;

const widgets = computed(() =>
  [...pluginHost.topbarWidgets.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);

function toggleTheme() {
  applyTheme(theme.value === 'blooming-dark' ? 'blooming-light' : 'blooming-dark');
}
</script>

<template>
  <header class="topbar">
    <div class="tb-left">
      <CatButton
        variant="ghost"
        size="xs"
        icon-only
        :active="leftOpen"
        title="Левая панель"
        aria-label="Левая панель"
        @click="leftOpen = !leftOpen"
      >
        <CatIcon name="split" :size="15" />
      </CatButton>
      <span class="brand-mark">cathedral</span>
      <button
        type="button"
        class="project-trigger"
        :title="activeProject ? activeProject.root_path : 'Выбрать проект'"
        aria-label="Выбрать проект"
        @click="openProjectPicker"
      >
        <CatIcon name="folder" :size="13" />
        <span class="project-trigger__name">{{ activeProject ? activeProject.name : 'Выбрать проект' }}</span>
        <CatIcon name="chevron-down" :size="11" />
      </button>
      <span v-if="activeProject && isGitRepo && gitHead" class="topbar-branch mono" :title="'HEAD: ' + gitHead">
        <CatIcon name="git" :size="11" />
        {{ gitHead }}
      </span>
    </div>

    <div class="tb-center">
      <button
        type="button"
        class="cmd-trigger"
        title="Быстрый поиск и команды (Ctrl+K)"
        aria-label="Быстрый поиск и команды"
        @click="openCommandPalette"
      >
        <CatIcon name="search" :size="13" />
        <span class="cmd-trigger__text">Команды, чаты, файлы…</span>
        <CatKbd>Ctrl+K</CatKbd>
      </button>
    </div>

    <div class="tb-right">
      <ProviderUsageBar />
      <ApprovalCenter />
      <SubagentMonitor v-if="subagentsPluginEnabled" />
      <span class="topbar-sep" aria-hidden="true" />
      <CatButton variant="secondary" size="xs" title="Ветки диалога (Alt+B)" @click="openBranchesModal">
        <CatIcon name="branch" :size="13" />
        Ветки
      </CatButton>
      <CatButton v-if="terminalPluginEnabled" variant="secondary" size="xs" title="Открыть терминал" @click="openTermTab">
        <CatIcon name="terminal" :size="13" />
        Терминал
      </CatButton>
      <CatButton
        variant="ghost"
        size="xs"
        icon-only
        :title="theme === 'blooming-dark' ? 'Светлая тема' : 'Тёмная тема'"
        :aria-label="theme === 'blooming-dark' ? 'Включить светлую тему' : 'Включить тёмную тему'"
        @click="toggleTheme"
      >
        <CatIcon :name="theme === 'blooming-dark' ? 'sun' : 'moon'" :size="14" />
      </CatButton>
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
  min-width: 220px;
  max-width: 340px;
  padding: 0 8px 0 10px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg);
  color: var(--ds-text-dim);
  font-size: 12px;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cmd-trigger:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-text-muted);
}

.cmd-trigger__text {
  flex: 1;
  text-align: left;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (max-width: 1080px) {
  .cmd-trigger {
    min-width: 0;
  }
  .cmd-trigger__text {
    display: none;
  }
}
</style>
