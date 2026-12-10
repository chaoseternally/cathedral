<script setup lang="ts">
import { computed } from 'vue';
import { usePluginHost } from '../../plugins/context';
import { CatIcon } from '../../ui';
import type { MessageNode, ToolCallLog } from '../../types';
import { executionStatus, formatArguments, formatDuration, toolDisplay } from './toolMeta';

const props = defineProps<{ call: ToolCallLog; message?: MessageNode }>();
const pluginHost = usePluginHost();

const customRenderer = computed(() => pluginHost.resolveToolRenderer(props.call.tool));
const display = computed(() => toolDisplay(props.call.tool));
const status = computed(() => executionStatus(props.call.status));
const duration = computed(() => formatDuration(props.call.duration_ms));
const args = computed(() => formatArguments(props.call.arguments));
const output = computed(() => props.call.output || '');
</script>

<template>
  <component v-if="customRenderer" :is="customRenderer" :call="call" :message="message" />

  <details v-else class="exec-call" :class="`exec-call--${status.state}`">
    <summary>
      <span class="exec-icon"><CatIcon :name="display.icon" :size="13" /></span>
      <span class="exec-name">{{ display.label }}</span>
      <span v-if="call.detail" class="exec-detail mono" :title="call.detail">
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
      <template v-if="args">
        <div class="exec-section-label">Аргументы</div>
        <pre class="exec-pre mono">{{ args }}</pre>
      </template>
      <template v-if="output">
        <div class="exec-section-label">{{ status.state === 'failed' ? 'Ошибка' : 'Вывод' }}</div>
        <pre class="exec-pre mono" :class="{ 'exec-pre--error': status.state === 'failed' }">{{ output }}</pre>
      </template>
      <div v-if="!args && !output" class="exec-empty">Нет данных</div>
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

@media (prefers-reduced-motion: reduce) {
  .exec-pulse {
    animation: none;
    opacity: 0.8;
  }
}
</style>
