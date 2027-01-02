<script setup lang="ts">
import { localizeServerMessage, localizeSessionTitle, t } from '../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { BranchesModal, CommandPalette, CronModal, ProjectPickerModal, SettingsModal, TerminalPane } from '../lazy';
import { CatButton, CatIcon, CatModal } from '../ui';

const workspace = useWorkspace();
const pluginHost = usePluginHost();

const {
  theme,
  density,
  pickerOpen,
  settingsOpen,
  branchesOpen,
  cronModalOpen,
  commandPaletteOpen,
  closeCommandPalette,
  uiNotice,
  dismissNotice,
  leftOpen,
  sidebarOverlay,
  gridCols,
  layoutRoot,
  openTerminalTabs,
  terminalSlotMap,
  startLeftResize,
  pendingDeleteSession,
  deleteSessionBusy,
  confirmDeleteSession,
  cancelDeleteSession,
} = workspace;

const topbarComponent = computed(() => pluginHost.resolveComponent('builtin:topbar'));
const activityBarComponent = computed(() => pluginHost.resolveComponent('builtin:activity-bar'));
const sidebarComponent = computed(() => pluginHost.resolveComponent('builtin:sidebar'));
const splitPaneComponent = computed(() => pluginHost.resolveComponent('builtin:split-pane'));
</script>

<template>
  <div
    class="app ds-scope"
    :data-theme="theme"
    :data-ds-theme="theme"
    :data-ds-density="density === 'compact' ? 'compact' : undefined"
  >
    <ProjectPickerModal v-if="pickerOpen" />
    <component :is="topbarComponent" />

    <div
      class="workspace"
      :class="{ 'workspace--overlay': sidebarOverlay }"
      :style="{ gridTemplateColumns: gridCols }"
    >
      <component :is="activityBarComponent" />

      <button
        v-if="sidebarOverlay && leftOpen"
        type="button"
        class="sidebar-backdrop"
        tabindex="-1"
        :aria-label="t('hideLeftSidebar')"
        @click="leftOpen = false"
      />
      <template v-if="leftOpen">
        <component :is="sidebarComponent" />
        <div v-if="!sidebarOverlay" class="resizer-x" @pointerdown="startLeftResize" />
      </template>

      <div class="main-col" :inert="sidebarOverlay && leftOpen">
        <component :is="splitPaneComponent" :node="layoutRoot" />
        <div class="terminal-parking" aria-hidden="true">
          <template v-for="tab in openTerminalTabs" :key="tab.id">
            <Teleport :to="terminalSlotMap.get(tab.id) || 'body'" :disabled="!terminalSlotMap.get(tab.id)">
              <TerminalPane :terminal-id="tab.terminalId || ''" :visible="Boolean(terminalSlotMap.get(tab.id))" />
            </Teleport>
          </template>
        </div>
      </div>
    </div>

    <div v-if="uiNotice" class="cat-toast" role="status" aria-live="polite" aria-atomic="true">
      <CatIcon name="info" :size="14" class="cat-toast__icon" />
      <span class="cat-toast__text">{{ localizeServerMessage(uiNotice) }}</span>
      <button type="button" class="cat-toast__close" :aria-label="t('dismissNotification')" @click="dismissNotice">
        <CatIcon name="close" :size="12" />
      </button>
    </div>

    <CommandPalette v-if="commandPaletteOpen" @close="closeCommandPalette" />
    <SettingsModal v-if="settingsOpen" />
    <BranchesModal v-if="branchesOpen" />
    <CronModal v-if="cronModalOpen" />

    <CatModal
      :open="!!pendingDeleteSession"
      :title="t('deleteSession')"
      :subtitle="pendingDeleteSession ? localizeSessionTitle(pendingDeleteSession.title) : ''"
      size="sm"
      :closable="!deleteSessionBusy"
      @close="cancelDeleteSession"
    >
      <p class="delete-session-copy">{{ t('irreversible') }}</p>
      <template #footer>
        <CatButton variant="ghost" size="sm" :disabled="deleteSessionBusy" @click="cancelDeleteSession">
          {{ t('cancel') }}
        </CatButton>
        <CatButton variant="danger" size="sm" :loading="deleteSessionBusy" @click="confirmDeleteSession">
          {{ t('delete') }}
        </CatButton>
      </template>
    </CatModal>
  </div>
</template>

<style scoped>
.cat-toast {
  position: fixed;
  right: 16px;
  bottom: 16px;
  z-index: 1800;
  display: flex;
  align-items: center;
  gap: 8px;
  max-width: min(440px, calc(100vw - 32px));
  padding: 8px 10px 8px 12px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  box-shadow: var(--ds-shadow-popover);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
}

.cat-toast__icon {
  flex: none;
  color: var(--ds-warn);
}

.delete-session-copy {
  margin: 0;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  line-height: 1.5;
}

.cat-toast__text {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

.cat-toast__close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  flex: none;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-dim);
  cursor: pointer;
}

.cat-toast__close:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}
</style>
