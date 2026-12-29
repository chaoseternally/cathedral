<script setup lang="ts">
import { localizeSessionTitle, t } from '../i18n/index.ts';
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';
import { loadWorkspaceFiles } from '../composerResources';
import { CatIcon, CatKbd, type CatIconName } from '../ui';
import { subagentsPluginEnabled, terminalPluginEnabled } from '../plugins/enabledFlags';

interface PaletteItem {
  id: string;
  group: 'actions' | 'chats' | 'filesTab';
  label: string;
  hint?: string;
  icon: CatIconName;
  run: () => void | Promise<void>;
}

const emit = defineEmits<{ (e: 'close'): void }>();
const workspace = useWorkspace();
const {
  activeProject,
  sessions,
  isDark,
  leftOpen,
  toggleTheme,
  createNewChat,
  openChatTab,
  openCodeTab,
  openTermTab,
  openFullDiffTab,
  openBranchesModal,
  openProjectPicker,
  openSettings,
  toggleLeft,
} = workspace;

const query = ref('');
const activeIndex = ref(0);
const files = ref<string[]>([]);
const loadingFiles = ref(false);
const inputEl = useTemplateRef<HTMLInputElement>('inputEl');
const listEl = useTemplateRef<HTMLElement>('listEl');

onMounted(() => {
  void nextTick(() => inputEl.value?.focus());
  const projectId = activeProject.value?.id;
  if (projectId) {
    loadingFiles.value = true;
    void loadWorkspaceFiles(projectId)
      .then((list) => {
        files.value = list;
      })
      .catch(() => {})
      .finally(() => {
        loadingFiles.value = false;
      });
  }
});

const actions = computed<PaletteItem[]>(() => [
  {
    id: 'act:new-chat',
    group: 'actions',
    label: t('newChat'),
    icon: 'plus',
    run: () => createNewChat(),
  },
  ...(subagentsPluginEnabled.value
    ? [
        {
          id: 'act:subagents',
          group: 'actions' as const,
          label: t('subagentsGroup'),
          icon: 'bot' as const,
          run: () => {
            window.dispatchEvent(new Event('cathedral:open-subagents'));
          },
        },
      ]
    : []),
  ...(terminalPluginEnabled.value
    ? [
        {
          id: 'act:terminal',
          group: 'actions' as const,
          label: t('openTerminal'),
          icon: 'terminal' as const,
          run: () => openTermTab(),
        },
      ]
    : []),
  {
    id: 'act:full-diff',
    group: 'actions',
    label: t('fullProjectDiff'),
    icon: 'git',
    run: () => openFullDiffTab(),
  },
  {
    id: 'act:branches',
    group: 'actions',
    label: t('conversationBranches'),
    hint: 'Alt+B',
    icon: 'branch',
    run: () => openBranchesModal(),
  },
  {
    id: 'act:project',
    group: 'actions',
    label: t('selectProject'),
    icon: 'folder',
    run: () => openProjectPicker(),
  },
  {
    id: 'act:theme',
    group: 'actions',
    label: isDark.value ? t('useLightTheme') : t('useDarkTheme'),
    icon: isDark.value ? 'sun' : 'moon',
    run: () => toggleTheme(),
  },
  {
    id: 'act:sidebar',
    group: 'actions',
    label: leftOpen.value ? t('hideLeftSidebar') : t('showLeftSidebar'),
    icon: 'split',
    run: () => {
      leftOpen.value = !leftOpen.value;
    },
  },
  {
    id: 'act:tab-files',
    group: 'actions',
    label: t('sidebarFiles'),
    icon: 'files',
    run: () => {
      if (!leftOpen.value) leftOpen.value = true;
      if (workspace.leftTab.value !== 'files') toggleLeft('files');
    },
  },
  {
    id: 'act:tab-git',
    group: 'actions',
    label: t('sidebarGit'),
    icon: 'git',
    run: () => {
      if (!leftOpen.value) leftOpen.value = true;
      if (workspace.leftTab.value !== 'git') toggleLeft('git');
    },
  },
  {
    id: 'act:settings',
    group: 'actions',
    label: t('settings'),
    icon: 'settings',
    run: () => openSettings(),
  },
]);

const items = computed<PaletteItem[]>(() => {
  const q = query.value.trim().toLowerCase();
  const out: PaletteItem[] = [];

  for (const act of actions.value) {
    if (!q || act.label.toLowerCase().includes(q)) out.push(act);
  }

  const chatLimit = q ? 12 : 5;
  let chatCount = 0;
  for (const session of sessions.value) {
    const title = localizeSessionTitle(session.title);
    if (q && !title.toLowerCase().includes(q)) continue;
    out.push({
      id: 'chat:' + session.id,
      group: 'chats',
      label: title,
      hint: session.model || undefined,
      icon: 'chat',
      run: () => openChatTab(session),
    });
    if (++chatCount >= chatLimit) break;
  }

  if (q) {
    let fileCount = 0;
    for (const file of files.value) {
      if (!file.toLowerCase().includes(q)) continue;
      out.push({
        id: 'file:' + file,
        group: 'filesTab',
        label: file,
        icon: 'file-code',
        run: () => openCodeTab(file),
      });
      if (++fileCount >= 18) break;
    }
  }

  return out;
});

watch(items, () => {
  if (activeIndex.value >= items.value.length) activeIndex.value = 0;
});

watch(activeIndex, (idx) => {
  void nextTick(() => {
    listEl.value?.querySelector<HTMLElement>(`[data-cp-idx="${idx}"]`)?.scrollIntoView({ block: 'nearest' });
  });
});

function execute(item: PaletteItem | undefined) {
  if (!item) return;
  emit('close');
  void item.run();
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    e.preventDefault();
    emit('close');
    return;
  }
  if (!items.value.length) return;
  if (e.key === 'ArrowDown') {
    e.preventDefault();
    activeIndex.value = (activeIndex.value + 1) % items.value.length;
  } else if (e.key === 'ArrowUp') {
    e.preventDefault();
    activeIndex.value = (activeIndex.value - 1 + items.value.length) % items.value.length;
  } else if (e.key === 'Enter') {
    e.preventDefault();
    execute(items.value[activeIndex.value]);
  }
}
</script>

<template>
  <div class="cp-backdrop" @mousedown.self="emit('close')">
    <div class="cp-dialog ds-scope" role="dialog" :aria-label="t('quickLaunch')">
      <div class="cp-head">
        <CatIcon name="search" :size="15" class="cp-search-icon" />
        <input
          ref="inputEl"
          v-model="query"
          type="text"
          class="cp-input"
          :placeholder="t('actionChatOrFilePath')"
          :aria-label="t('searchCommandsChatsAndFiles')"
          autocomplete="off"
          spellcheck="false"
          @keydown="onKeydown"
        />
        <CatKbd>Esc</CatKbd>
      </div>

      <div ref="listEl" class="cp-list" role="listbox">
        <template v-for="(item, idx) in items" :key="item.id">
          <div
            v-if="idx === 0 || items[idx - 1].group !== item.group"
            class="cp-group"
          >
            {{ t(item.group) }}
          </div>
          <button
            type="button"
            class="cp-item"
            :class="{ active: idx === activeIndex }"
            :data-cp-idx="idx"
            role="option"
            :aria-selected="idx === activeIndex"
            @mouseenter="activeIndex = idx"
            @click="execute(item)"
          >
            <CatIcon :name="item.icon" :size="14" class="cp-item-icon" />
            <span class="cp-item-label" :class="{ mono: item.group === 'filesTab' }">{{ item.label }}</span>
            <span v-if="item.hint" class="cp-item-hint mono">{{ item.hint }}</span>
          </button>
        </template>
        <div v-if="!items.length" class="cp-empty">
          {{ loadingFiles ? t('loadingProjectFiles') : t('noResults') }}
        </div>
      </div>

      <div class="cp-foot">
        <span><CatKbd>↑</CatKbd> <CatKbd>↓</CatKbd> {{ t('selectionHint') }}</span>
        <span><CatKbd>Enter</CatKbd> {{ t('openHint') }}</span>
        <span v-if="!query" class="cp-foot-tip">{{ t('startTypingToSearchProjectFiles') }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cp-backdrop {
  position: fixed;
  inset: 0;
  z-index: 2500;
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding: 12vh 16px 24px;
  background: var(--ds-backdrop);
}

.cp-dialog {
  width: min(560px, 100%);
  max-height: min(460px, 76vh);
  display: flex;
  flex-direction: column;
  border-radius: var(--ds-radius-xl);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  box-shadow: var(--ds-shadow-dialog);
  overflow: hidden;
  animation: cp-in 140ms var(--ds-ease-out);
}

@keyframes cp-in {
  from {
    opacity: 0;
    transform: translateY(-6px) scale(0.99);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

.cp-head {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  border-bottom: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.cp-search-icon {
  color: var(--ds-text-dim);
  flex: none;
}

.cp-input {
  flex: 1;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--ds-text);
  font-size: var(--ds-text-md);
  outline: none;
}

.cp-input::placeholder {
  color: var(--ds-text-dim);
}

.cp-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 6px;
  overscroll-behavior: contain;
}

.cp-group {
  padding: 8px 10px 3px;
  font-size: var(--ds-text-xs);
  font-weight: 500;
  color: var(--ds-text-dim);
}

.cp-item {
  display: flex;
  align-items: center;
  gap: 9px;
  width: 100%;
  padding: 7px 10px;
  border: 0;
  border-radius: var(--ds-radius-md);
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-base);
  text-align: left;
  cursor: pointer;
}

.cp-item.active,
.cp-item:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.cp-item.active {
  background: var(--ds-bg-active);
}

.cp-item-icon {
  flex: none;
  color: var(--ds-text-dim);
}

.cp-item.active .cp-item-icon {
  color: var(--ds-accent);
}

.cp-item-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cp-item-hint {
  flex: 0 1 auto;
  max-width: 45%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.cp-empty {
  padding: 20px 12px;
  text-align: center;
  font-size: var(--ds-text-sm);
  color: var(--ds-text-dim);
}

.cp-foot {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 7px 12px;
  border-top: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}

.cp-foot-tip {
  margin-left: auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (prefers-reduced-motion: reduce) {
  .cp-dialog {
    animation: none;
  }
}
</style>
