<script setup lang="ts">
import { onBeforeUnmount, provide, computed } from 'vue';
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
import { activateBuiltinPromptsPlugin } from './plugins/builtinPromptsPlugin';
import CathedralShell from './components/CathedralShell.vue';
import AppSidebar from './components/AppSidebar.vue';
import AppTopbar from './components/AppTopbar.vue';
import ActivityBar from './components/ActivityBar.vue';
import SplitPane from './SplitPane.vue';
import ChatPane from './panes/ChatPane.vue';
import ChatComposer from './panes/ChatComposer.vue';
import ChatMessage from './panes/ChatMessage.vue';
import { DiffReview } from './lazy';

const workspace = createWorkspace();
provideWorkspace(workspace);
provide(sidebarResizingKey, workspace.sidebarResizing);
provide(terminalFocusKey, workspace.terminalFocus);
provide(terminalSlotsKey, workspace.terminalSlots);
provide(terminalAppearanceKey, workspace.terminalConfigOptions);

const pluginHost = createPluginHost(workspace, (pluginId, projectId, path, init) =>
  callPluginApi(pluginId, path, init, projectId),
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

const stopBuiltinPrompts = activateBuiltinPromptsPlugin(pluginHost.createApi('builtin:prompts'));
const pluginLoader = createPluginLoader(pluginHost, workspace);
providePluginLoader(pluginLoader);
pluginLoader.start();

const shellComponent = computed(() => pluginHost.resolveComponent('cathedral:shell'));

onBeforeUnmount(() => {
  workspace.setPluginEventSink(undefined);
  stopBuiltinPrompts();
  void pluginLoader.stop();
  pluginHost.dispose();
});
</script>

<template>
  <component :is="shellComponent" />
</template>
