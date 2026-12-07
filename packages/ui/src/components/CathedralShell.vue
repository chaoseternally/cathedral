<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { BranchesModal, ProjectPickerModal, SettingsModal, TerminalPane } from '../lazy';

const workspace = useWorkspace();
const pluginHost = usePluginHost();

const {
  theme,
  density,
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

    <div class="workspace" :style="{ gridTemplateColumns: gridCols }">
      <component :is="activityBarComponent" />

      <template v-if="leftOpen">
        <component :is="sidebarComponent" />
        <div class="resizer-x" @pointerdown="startLeftResize" />
      </template>

      <div class="main-col">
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

    <SettingsModal v-if="settingsOpen" />
    <BranchesModal v-if="branchesOpen" />
  </div>
</template>
