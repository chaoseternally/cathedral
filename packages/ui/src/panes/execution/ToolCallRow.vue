<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { useWorkspace } from '../../context';
import { usePluginHost } from '../../plugins/context';
import { CatIcon } from '../../ui';
import type { MessageNode, ToolCallLog } from '../../types';
import {
  executionStatus,
  extractDiffLines,
  extractFilePath,
  extractShellCommand,
  formatArguments,
  formatDuration,
  toolDisplay,
  toolVisual,
} from './toolMeta';

const props = defineProps<{ call: ToolCallLog; message?: MessageNode }>();
const pluginHost = usePluginHost();
const workspace = useWorkspace();

const customRenderer = computed(() => pluginHost.resolveToolRenderer(props.call.tool));
const display = computed(() => toolDisplay(props.call.tool));
const visual = computed(() => toolVisual(props.call.tool));
const status = computed(() => executionStatus(props.call.status));
const duration = computed(() => formatDuration(props.call.duration_ms));
const args = computed(() => formatArguments(props.call.arguments));
const output = computed(() => props.call.output || '');
const diffLines = computed(() => extractDiffLines(props.call));
const shellCommand = computed(() => (visual.value === 'bash' ? extractShellCommand(props.call) : ''));
const filePath = computed(() =>
  visual.value === 'read' || visual.value === 'edit' || visual.value === 'write'
    ? extractFilePath(props.call)
    : '',
);

// Smart disclosure defaults (Projector-style): auto-open on failure or while a
// bash command is actively streaming, and auto-collapse when a bash command
// completes cleanly unless the user manually toggled it.
const userToggled = ref(false);
const isOpen = ref(
  status.value.state === 'failed' || (visual.value === 'bash' && status.value.state === 'running'),
);

watch(
  () => status.value.state,
  (next, prev) => {
    if (next === 'failed') {
      isOpen.value = true;
    } else if (!userToggled.value && visual.value === 'bash') {
      if (next === 'running') isOpen.value = true;
      else if (prev === 'running' && next === 'completed') isOpen.value = false;
    }
  },
);

function onToggle(event: Event) {
  const el = event.target as HTMLDetailsElement | null;
  if (!el) return;
  isOpen.value = el.open;
  userToggled.value = true;
}

function openFile(event: MouseEvent) {
  event.preventDefault();
  event.stopPropagation();
  if (!filePath.value) return;
  void workspace.openCodeTab(filePath.value);
}
</script>

<template>
  <component v-if="customRenderer" :is="customRenderer" :call="call" :message="message" />

  <details
    v-else
    class="exec-call"
    :class="`exec-call--${status.state}`"
    :open="isOpen"
    @toggle="onToggle"
  >
    <summary>
      <span class="exec-icon"><CatIcon :name="display.icon" :size="13" /></span>
      <span class="exec-name">{{ display.label }}</span>
      <button
        v-if="filePath"
        type="button"
        class="exec-file-link mono"
        :title="`${t('open')} ${filePath}`"
        @click="openFile"
      >
        {{ call.detail || filePath }}
      </button>
      <span v-else-if="call.detail" class="exec-detail mono" :title="call.detail">
        <span v-if="display.prefix" class="exec-detail-prefix">{{ display.prefix }}</span>{{ call.detail }}
      </span>
      <span class="exec-tail">
        <span v-if="duration" class="exec-duration mono">{{ duration }}</span>
        <span v-if="status.state !== 'completed'" class="exec-state-tag" :class="`exec-state-tag--${status.tone}`">
          <span v-if="status.state === 'running'" class="exec-pulse" aria-hidden="true" />
          <CatIcon v-else-if="status.icon" :name="status.icon" :size="11" />
          <span>{{ status.label }}</span>
        </span>
        <CatIcon name="chevron-down" :size="11" class="exec-chevron" aria-hidden="true" />
      </span>
    </summary>

    <div class="exec-body">
      <template v-if="visual === 'bash'">
        <div v-if="shellCommand" class="exec-cmd mono"><span class="exec-cmd-prompt">$</span> {{ shellCommand }}</div>
        <pre
          v-if="output"
          class="exec-pre exec-pre--term mono"
          :class="{ 'exec-pre--error': status.state === 'failed' }"
        >{{ output }}</pre>
        <div v-else-if="!shellCommand" class="exec-empty">{{ t('noData') }}</div>
      </template>

      <template v-else-if="diffLines">
        <div class="exec-diff mono">
          <div
            v-for="(line, idx) in diffLines"
            :key="idx"
            class="exec-diff-line"
            :class="`exec-diff-line--${line.kind}`"
          >{{ line.text }}</div>
        </div>
      </template>

      <template v-else>
        <template v-if="args">
          <div class="exec-section-label">{{ t('arguments') }}</div>
          <pre class="exec-pre mono">{{ args }}</pre>
        </template>
        <template v-if="output">
          <div class="exec-section-label">{{ status.state === 'failed' ? t('errorTitle') : t('output') }}</div>
          <pre class="exec-pre mono" :class="{ 'exec-pre--error': status.state === 'failed' }">{{ output }}</pre>
        </template>
        <div v-if="!args && !output" class="exec-empty">{{ t('noData') }}</div>
      </template>
    </div>
  </details>
</template>

<style scoped>
.exec-call {
  border-top: 1px solid var(--ds-border-subtle);
  font-size: 12px;
}

.exec-call:first-child {
  border-top: 0;
}

.exec-call > summary {
  display: flex;
  align-items: center;
  gap: 7px;
  min-height: 28px;
  padding: 3px 10px;
  cursor: pointer;
  user-select: none;
  list-style: none;
  color: var(--ds-text-muted);
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.exec-chevron {
  flex: none;
  color: var(--ds-text-dim);
  opacity: 0.65;
  transition: transform 140ms ease, opacity 120ms ease;
}

.exec-call > summary:hover .exec-chevron,
.exec-call[open] .exec-chevron {
  opacity: 1;
}

.exec-call[open] .exec-chevron {
  transform: rotate(180deg);
}

.exec-call > summary::-webkit-details-marker {
  display: none;
}

.exec-call > summary:hover {
  background: var(--ds-bg-hover);
}

.exec-icon {
  display: inline-flex;
  flex: none;
  color: var(--ds-text-dim);
}

.exec-call--running .exec-icon {
  color: var(--ds-accent);
}

.exec-call--failed .exec-icon {
  color: var(--ds-err);
}

.exec-name {
  flex: none;
  max-width: 38%;
  overflow: hidden;
  font-size: 11.5px;
  font-weight: 500;
  color: var(--ds-text);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.exec-detail {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ds-text-dim);
  font-size: 11px;
}

.exec-detail-prefix {
  color: var(--ds-text-muted);
}

.exec-tail {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  flex: none;
  margin-left: auto;
}

.exec-duration {
  color: var(--ds-text-dim);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}

.exec-state-tag {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 10.5px;
  font-weight: 550;
  white-space: nowrap;
}

.exec-state-tag--run {
  color: var(--ds-accent);
}

.exec-state-tag--err {
  color: var(--ds-err);
}

.exec-state-tag--warn {
  color: var(--ds-warn);
}

.exec-state-tag--idle {
  color: var(--ds-text-dim);
}

.exec-pulse {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  animation: exec-pulse 1.4s ease-in-out infinite;
}

@keyframes exec-pulse {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

.exec-body {
  padding: 7px 10px 9px;
  background: var(--ds-bg-inset);
  border-top: 1px solid var(--ds-border-subtle);
}

.exec-section-label {
  margin: 0 0 4px;
  color: var(--ds-text-dim);
  font-size: 10px;
  letter-spacing: 0.03em;
  text-transform: uppercase;
}

.exec-section-label + .exec-pre {
  margin-bottom: 8px;
}

.exec-pre {
  margin: 0;
  max-height: 260px;
  overflow: auto;
  padding: 6px 8px;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-xs);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-size: 11px;
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
  overscroll-behavior: contain;
}

.exec-pre--error {
  border-color: var(--ds-err-border);
  color: var(--ds-text);
}

.exec-empty {
  color: var(--ds-text-dim);
  font-size: 11px;
}

.exec-file-link {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  border: 0;
  background: transparent;
  padding: 0;
  text-align: left;
  color: var(--ds-accent);
  font-size: 11px;
  cursor: pointer;
}

.exec-file-link:hover {
  text-decoration: underline;
}

.exec-cmd {
  margin-bottom: 6px;
  padding: 4px 8px;
  border-radius: var(--ds-radius-xs);
  background: var(--ds-bg-panel);
  border: 1px solid var(--ds-border-subtle);
  color: var(--ds-text);
  font-size: 11px;
  overflow-x: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

.exec-cmd-prompt {
  color: var(--ds-accent);
  user-select: none;
}

.exec-pre--term {
  max-height: 300px;
}

.exec-diff {
  max-height: 300px;
  overflow: auto;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-xs);
  background: var(--ds-bg-panel);
  font-size: 11px;
  line-height: 1.45;
}

.exec-diff-line {
  padding: 0 8px;
  white-space: pre-wrap;
  word-break: break-word;
}

.exec-diff-line--add {
  background: rgba(74, 222, 128, 0.12);
  color: var(--ds-ok, #4ade80);
}

.exec-diff-line--del {
  background: rgba(248, 113, 113, 0.12);
  color: var(--ds-err, #f87171);
}

.exec-diff-line--meta {
  color: var(--ds-text-dim);
  background: var(--ds-bg-inset);
}

.exec-diff-line--ctx {
  color: var(--ds-text-muted);
}

@media (prefers-reduced-motion: reduce) {
  .exec-pulse {
    animation: none;
    opacity: 0.8;
  }
}
</style>
