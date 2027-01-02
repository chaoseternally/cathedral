<script setup lang="ts">
import { onBeforeUnmount, provide, computed, ref, watch } from 'vue';
import { createWorkspace } from './createWorkspace';
import { provideWorkspace } from './context';
import { sidebarResizingKey } from './sidebarResize';
import { terminalFocusKey } from './terminalFocus';
import { terminalSlotsKey } from './terminalSlots';
import { terminalAppearanceKey } from './terminalConfig';
import { createPluginHost } from './plugins/pluginHost';
import { callPluginApi } from './api';
import { createPluginLoader } from './plugins/loader';
import { providePluginHost, providePluginLoader } from './plugins/context';
import CathedralShell from './components/CathedralShell.vue';
import AppSidebar from './components/AppSidebar.vue';
import { subagentsPluginEnabled } from './plugins/enabledFlags';
import SubagentMonitor from './components/SubagentMonitor.vue';
import AppTopbar from './components/AppTopbar.vue';
import ActivityBar from './components/ActivityBar.vue';
import SplitPane from './SplitPane.vue';
import ChatPane from './panes/ChatPane.vue';
import ChatComposer from './panes/ChatComposer.vue';
import ChatMessage from './panes/ChatMessage.vue';
import PluginAskModal from './components/PluginAskModal.vue';
import ScopeGrantModal from './components/ScopeGrantModal.vue';
import { DiffReview } from './lazy';
import {
  CatBadge,
  CatButton,
  CatCallout,
  CatCard,
  CatCheckbox,
  CatEmptyState,
  CatIcon,
  CatInput,
  CatKbd,
  CatModal,
  CatRadio,
  CatSelect,
  CatSkeleton,
  CatSwitch,
  CatTabs,
  CatTextarea,
} from './ui';

const workspace = createWorkspace();
provideWorkspace(workspace);
provide(sidebarResizingKey, workspace.sidebarResizing);
provide(terminalFocusKey, workspace.terminalFocus);
provide(terminalSlotsKey, workspace.terminalSlots);
provide(terminalAppearanceKey, workspace.terminalConfigOptions);

const pluginHost = createPluginHost(
  workspace,
  (pluginId, projectId, path, init) => callPluginApi(pluginId, path, init, projectId),
  {
    CatBadge,
    CatButton,
    CatCallout,
    CatCard,
    CatCheckbox,
    CatEmptyState,
    CatIcon,
    CatInput,
    CatKbd,
    CatModal,
    CatRadio,
    CatSelect,
    CatSkeleton,
    CatSwitch,
    CatTabs,
    CatTextarea,
  },
);
providePluginHost(pluginHost);
workspace.setPluginEventSink((event) => pluginHost.dispatchPluginEvent(event));

pluginHost.registerBuiltinComponent('cathedral:shell', CathedralShell);
pluginHost.registerBuiltinComponent('builtin:topbar', AppTopbar);
pluginHost.registerBuiltinComponent('builtin:activity-bar', ActivityBar);
pluginHost.registerBuiltinComponent('builtin:sidebar', AppSidebar);
pluginHost.registerBuiltinComponent('builtin:split-pane', SplitPane);
pluginHost.registerBuiltinComponent('builtin:chat-pane', ChatPane);
pluginHost.registerBuiltinComponent('builtin:composer', ChatComposer);
pluginHost.registerBuiltinComponent('builtin:message-item', ChatMessage);
pluginHost.registerBuiltinComponent('builtin:diff-view', DiffReview);

const pluginLoader = createPluginLoader(pluginHost, workspace);
providePluginLoader(pluginLoader);
// Give overrides a chance to register before mounting the shell. A stalled
// plugin must never prevent access to the workspace or plugin settings.
const shellReady = ref(false);
let shellTimer: number | undefined;
watch(workspace.projectResolved, () => {
  shellTimer = window.setTimeout(() => { shellReady.value = true; }, 500);
  void pluginLoader.start().then(() => {
    window.clearTimeout(shellTimer);
    shellReady.value = true;
  });
}, { once: true });

const shellComponent = computed(() => pluginHost.resolveComponent('cathedral:shell'));

onBeforeUnmount(() => {
  window.clearTimeout(shellTimer);
  workspace.setPluginEventSink(undefined);
  void pluginLoader.stop();
  pluginHost.dispose();
});
</script>

<template>
  <component v-if="shellReady" :is="shellComponent" />
  <SubagentMonitor v-if="subagentsPluginEnabled" />
  <PluginAskModal />
  <ScopeGrantModal />
</template>
