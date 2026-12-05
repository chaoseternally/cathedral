<script setup lang="ts">
import { provide } from 'vue';
import { createWorkspace } from './createWorkspace';
import { provideWorkspace } from './context';
import { BranchesModal, ProjectPickerModal, SettingsModal, TerminalPane } from './lazy';
import AppSidebar from './components/AppSidebar.vue';
import AppTopbar from './components/AppTopbar.vue';
import ActivityBar from './components/ActivityBar.vue';
import SplitPane from './SplitPane.vue';
import { sidebarResizingKey } from './sidebarResize';
import { terminalFocusKey } from './terminalFocus';
import { terminalSlotsKey } from './terminalSlots';
import { terminalAppearanceKey } from './terminalConfig';

const workspace = createWorkspace();
provideWorkspace(workspace);
provide(sidebarResizingKey, workspace.sidebarResizing);
provide(terminalFocusKey, workspace.terminalFocus);
provide(terminalSlotsKey, workspace.terminalSlots);
provide(terminalAppearanceKey, workspace.terminalConfigOptions);

const {
  theme,
  pickerOpen,
  settingsOpen,
  branchesOpen,
  leftOpen,
  gridCols,
  layoutRoot,
  openTerminalTabs,
  terminalSlotMap,
  startLeftResize,
} = workspace;
</script>

<template>
  <div class="app ds-scope" :data-theme="theme" :data-ds-theme="theme">
    <ProjectPickerModal v-if="pickerOpen" />
    <AppTopbar />

    <div class="workspace" :style="{ gridTemplateColumns: gridCols }">
      <ActivityBar />

      <template v-if="leftOpen">
        <AppSidebar />
        <div class="resizer-x" @pointerdown="startLeftResize" />
      </template>

      <div class="main-col">
        <SplitPane :node="layoutRoot" />
        <div class="terminal-parking" aria-hidden="true">
          <template v-for="tab in openTerminalTabs" :key="tab.id">
            <Teleport :to="terminalSlotMap.get(tab.id) || 'body'" :disabled="!terminalSlotMap.get(tab.id)">
              <TerminalPane :terminal-id="tab.terminalId || ''" :visible="Boolean(terminalSlotMap.get(tab.id))" />
            </Teleport>
          </template>
        </div>
      </div>
    </div>

    <SettingsModal v-if="settingsOpen" />
    <BranchesModal v-if="branchesOpen" />
  </div>
</template>
