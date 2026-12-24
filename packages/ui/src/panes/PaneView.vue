<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { t } from '../i18n/index.ts';
import { usePluginHost, usePluginLoader } from '../plugins/context';
import type { TabItem } from '../layout';
import type { DiffViewState } from '../types';
import { CodeViewer, ContextPane } from '../lazy';
import TerminalSlot from './TerminalSlot.vue';
import AcpChildPane from '../components/AcpChildPane.vue';

const props = defineProps<{ tab: TabItem }>();
const workspace = useWorkspace();
const { loading: pluginsLoading } = usePluginLoader();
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
  commitDiffs,
  commitDiffLoading,
  commitDiffErrors,
  gitBusy,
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
const commitSha = computed(() => props.tab.commitSha || '');
const commitDiff = computed(() => (commitSha.value ? commitDiffs.value[commitSha.value] || null : null));
const commitDiffIsLoading = computed(() => Boolean(commitSha.value && commitDiffLoading.value[commitSha.value]));
const commitDiffError = computed(() => (commitSha.value ? commitDiffErrors.value[commitSha.value] || '' : ''));
const diffViewState = computed(() => workspace.getDiffViewState(props.tab.id));
const projectId = computed(() => activeProject.value?.id || '');

function onDiffViewState(patch: Partial<DiffViewState>) {
  workspace.updateDiffViewState(props.tab.id, patch);
}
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
    :tab-id="tab.id"
    :view-state="diffViewState"
    :busy="gitBusy"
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
    @stage-file="workspace.stageFile"
    @unstage-file="workspace.unstageFile"
    @discard-file="workspace.discardFile"
    @update-view-state="onDiffViewState"
    @save-comment="workspace.saveDiffComment"
    @update-comment="workspace.updateDiffComment"
    @delete-comment="workspace.deleteDiffComment"
    @send-comments="workspace.sendDiffComments"
  />

  <component
    :is="diffViewComponent"
    v-else-if="tab.kind === 'full-diff'"
    :tab-id="tab.id"
    :view-state="diffViewState"
    :jump-request="workspace.diffJumpRequest.value"
    :busy="gitBusy"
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
    @stage-file="workspace.stageFile"
    @unstage-file="workspace.unstageFile"
    @discard-file="workspace.discardFile"
    @update-view-state="onDiffViewState"
    @save-comment="workspace.saveDiffComment"
    @update-comment="workspace.updateDiffComment"
    @delete-comment="workspace.deleteDiffComment"
    @send-comments="workspace.sendDiffComments"
  />

  <component
    :is="diffViewComponent"
    v-else-if="tab.kind === 'commit-diff' && tab.commitSha"
    :tab-id="tab.id"
    :view-state="diffViewState"
    :files="commitDiff?.files || []"
    :commit="commitDiff?.commit || null"
    :loading="commitDiffIsLoading"
    :error="commitDiffError"
    :truncated="Boolean(commitDiff?.truncated)"
    :project-id="projectId"
    :comments="[]"
    :sessions="sessions"
    :default-session-id="defaultChatSessionId"
    variant="commit"
    @open-code="workspace.openCodeTab"
    @update-view-state="onDiffViewState"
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
  <div v-else role="status">
    {{ pluginsLoading ? t('loading') : t('pluginTabUnavailable') + ' ' + tab.kind }}
  </div>
</template>
