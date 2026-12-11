<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import type { TabItem } from '../layout';
import { CodeViewer, ContextPane } from '../lazy';
import TerminalSlot from './TerminalSlot.vue';
import AcpChildPane from '../components/AcpChildPane.vue';

const props = defineProps<{ tab: TabItem }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const chatPaneComponent = computed(() => pluginHost.resolveComponent('builtin:chat-pane'));
const diffViewComponent = computed(() => pluginHost.resolveComponent('builtin:diff-view'));
const customTabComponent = computed(() => pluginHost.resolveTabType(props.tab.kind));
const {
  fileViews,
  fileLoading,
  fileErrors,
  diffFiles,
  diffLoading,
  diffErrors,
  diffTruncated,
  fullDiffFiles,
  fullDiffLoading,
  fullDiffError,
  fullDiffTruncated,
  diffComments,
  sessions,
  defaultChatSessionId,
  activeProject,
} = workspace;

const diffKey = computed(() => (props.tab.scope || 'unstaged') + ':' + (props.tab.filePath || ''));
const diff = computed(() => diffFiles.value[diffKey.value] || []);
const diffIsLoading = computed(() => Boolean(diffLoading.value[diffKey.value]));
const diffError = computed(() => diffErrors.value[diffKey.value] || '');
const diffIsTruncated = computed(() => Boolean(diffTruncated.value[diffKey.value]));
const projectId = computed(() => activeProject.value?.id || '');
</script>

<template>
  <component
    :is="chatPaneComponent"
    v-if="tab.kind === 'chat' && tab.sessionId"
    :session-id="tab.sessionId"
  />

  <ContextPane v-else-if="tab.kind === 'context' && tab.sessionId" :session-id="tab.sessionId" />

  <component
    :is="diffViewComponent"
    v-else-if="tab.kind === 'diff'"
    :files="diff"
    :loading="diffIsLoading"
    :error="diffError"
    :truncated="diffIsTruncated"
    :project-id="projectId"
    :comments="diffComments"
    :sessions="sessions"
    :default-session-id="defaultChatSessionId"
    variant="single"
    @open-code="workspace.openCodeTab"
    @open-diff="workspace.openDiffTab"
    @save-comment="workspace.saveDiffComment"
    @update-comment="workspace.updateDiffComment"
    @delete-comment="workspace.deleteDiffComment"
    @send-comments="workspace.sendDiffComments"
  />

  <component
    :is="diffViewComponent"
    v-else-if="tab.kind === 'full-diff'"
    :files="fullDiffFiles"
    :loading="fullDiffLoading"
    :error="fullDiffError"
    :truncated="fullDiffTruncated"
    :project-id="projectId"
    :comments="diffComments"
    :sessions="sessions"
    :default-session-id="defaultChatSessionId"
    variant="full"
    @open-code="workspace.openCodeTab"
    @open-diff="workspace.openDiffTab"
    @save-comment="workspace.saveDiffComment"
    @update-comment="workspace.updateDiffComment"
    @delete-comment="workspace.deleteDiffComment"
    @send-comments="workspace.sendDiffComments"
  />

  <CodeViewer
    v-else-if="tab.kind === 'code' && tab.filePath"
    :path="tab.filePath"
    :line="tab.line"
    :view="fileViews[tab.filePath] || null"
    :loading="Boolean(fileLoading[tab.filePath])"
    :error="fileErrors[tab.filePath] || ''"
    @open-diff="(path) => workspace.openDiffTab(path, 'unstaged')"
  />

  <TerminalSlot v-else-if="tab.kind === 'terminal'" :tab-id="tab.id" />

  <AcpChildPane
    v-else-if="tab.kind === 'acp-child'"
    :session-id="tab.sessionId"
    :child-id="tab.scope"
  />

  <component v-else-if="customTabComponent" :is="customTabComponent" :tab="tab" />
</template>
