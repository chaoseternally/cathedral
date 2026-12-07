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
      <span v-if="call.detail" class="exec-detail" :title="call.detail">
        <span v-if="display.prefix" class="exec-detail-prefix">{{ display.prefix }}</span>{{ call.detail }}
      </span>
      <span class="exec-tail">
        <span v-if="duration" class="exec-duration mono">{{ duration }}</span>
        <span class="exec-status" :class="`exec-status--${status.tone}`">
          <span v-if="status.state === 'running'" class="exec-pulse" aria-hidden="true" />
          <CatIcon v-else-if="status.icon" :name="status.icon" :size="11" />
          {{ status.label }}
        </span>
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
  border-top: 1px solid var(--border-subtle, var(--border));
  font-size: 12px;
}

.exec-call:first-child {
  border-top: 0;
}

.exec-call > summary {
  display: flex;
  align-items: center;
  gap: 7px;
  min-height: 27px;
  padding: 3px 10px;
  cursor: pointer;
  user-select: none;
  list-style: none;
  color: var(--text-muted);
}

.exec-call > summary::-webkit-details-marker {
  display: none;
}

.exec-call > summary:hover {
  background: var(--bg-hover);
}

.exec-icon {
  display: inline-flex;
  flex: none;
  color: var(--text-dim);
}

.exec-call--failed .exec-icon {
  color: var(--err);
}

.exec-name {
  flex: none;
  max-width: 40%;
  overflow: hidden;
  font-family: "Geist Mono Variable", ui-monospace, monospace;
  font-size: 11.5px;
  color: var(--text);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.exec-detail {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-dim);
  font-size: 11px;
}

.exec-detail-prefix {
  color: var(--text-muted);
}

.exec-tail {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: none;
  margin-left: auto;
}

.exec-duration {
  color: var(--text-dim);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}

.exec-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 10.5px;
  white-space: nowrap;
}

.exec-status--run {
  color: var(--accent);
}

.exec-status--ok {
  color: var(--ok);
}

.exec-status--err {
  color: var(--err);
}

.exec-status--warn {
  color: var(--warn);
}

.exec-status--idle {
  color: var(--text-dim);
}

.exec-pulse {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  animation: exec-pulse 1.4s ease-in-out infinite;
}

@keyframes exec-pulse {
  0%,
  100% {
    opacity: 0.35;
  }
  50% {
    opacity: 1;
  }
}

.exec-body {
  padding: 7px 10px 9px;
  background: var(--bg);
  border-top: 1px solid var(--border-subtle, var(--border));
}

.exec-section-label {
  margin: 0 0 4px;
  color: var(--text-dim);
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
  border: 1px solid var(--border-subtle, var(--border));
  border-radius: 4px;
  background: var(--bg-panel);
  color: var(--text-muted);
  font-size: 11px;
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
  overscroll-behavior: contain;
}

.exec-pre--error {
  border-color: var(--err);
  color: var(--text);
}

.exec-empty {
  color: var(--text-dim);
  font-size: 11px;
}

@media (prefers-reduced-motion: reduce) {
  .exec-pulse {
    animation: none;
    opacity: 0.8;
  }
}
</style>
