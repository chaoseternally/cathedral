<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { CatIcon, type CatIconName } from '../../ui';
import type { MessageNode, ToolCallLog } from '../../types';
import ToolCallRow from './ToolCallRow.vue';
import {
  formatDuration,
  groupStatus,
  summarizeToolGroup,
  toolDisplay,
  toolVisual,
  totalDuration,
} from './toolMeta';

const props = defineProps<{ calls: ToolCallLog[]; message?: MessageNode }>();

const status = computed(() => groupStatus(props.calls));
const countLabel = computed(() => summarizeToolGroup(props.calls));
const total = computed(() => formatDuration(totalDuration(props.calls)));
const uniqueIcons = computed(() => {
  const seen = new Set<CatIconName>();
  for (const call of props.calls) {
    seen.add(toolDisplay(call.tool).icon);
    if (seen.size === 4) break;
  }
  return [...seen];
});
const extraIcons = computed(() => {
  const seen = new Set(props.calls.map((call) => toolDisplay(call.tool).icon));
  return Math.max(0, seen.size - uniqueIcons.value.length);
});

const isQuietReadOnly = computed(
  () =>
    props.calls.length > 0 &&
    status.value.state === 'completed' &&
    props.calls.every((call) => {
      const v = toolVisual(call.tool);
      return v === 'read' || v === 'search';
    }),
);

const userToggled = ref(false);
const expanded = ref(props.calls.length > 0 && !isQuietReadOnly.value);
watch(
  () => [props.calls.some((call) => call.status === 'running'), isQuietReadOnly.value] as const,
  ([running, quiet]) => {
    if (running) {
      expanded.value = true;
    } else if (!userToggled.value && quiet) {
      expanded.value = false;
    }
  },
);

function toggleExpanded() {
  userToggled.value = true;
  expanded.value = !expanded.value;
}
</script>

<template>
  <section class="exec-group" :class="`exec-group--${status.state}`">
    <button
      type="button"
      class="exec-group-head"
      :aria-expanded="expanded"
      @click="toggleExpanded"
    >
      <span class="exec-group-icons" aria-hidden="true">
        <CatIcon v-for="icon in uniqueIcons" :key="icon" :name="icon" :size="12" />
        <span v-if="extraIcons" class="exec-group-more">+{{ extraIcons }}</span>
      </span>
      <span class="exec-group-title">{{ countLabel }}</span>
      <span class="exec-group-tail">
        <span v-if="total" class="exec-group-duration mono">{{ total }}</span>
        <span v-if="status.state !== 'completed'" class="exec-status" :class="`exec-status--${status.tone}`">
          <span v-if="status.state === 'running'" class="exec-pulse" aria-hidden="true" />
          <CatIcon v-else-if="status.icon" :name="status.icon" :size="11" />
          {{ status.label }}
        </span>
        <CatIcon v-else name="check" :size="12" class="exec-done-ico" :aria-label="t('completed')" />
        <CatIcon name="chevron-down" :size="12" class="exec-chevron" :class="{ 'exec-chevron--open': expanded }" />
      </span>
    </button>
    <div v-show="expanded" class="exec-group-body">
      <ToolCallRow
        v-for="(call, index) in calls"
        :key="call.call_id || index"
        :call="call"
        :message="message"
      />
    </div>
  </section>
</template>

<style scoped>
.exec-group {
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
  font-size: 12px;
}

.exec-group--running {
  border-color: var(--ds-accent-border);
}

.exec-group--failed {
  border-color: var(--ds-err-border);
}

.exec-group--cancelled {
  border-color: var(--ds-warn-border);
}

.exec-group-head {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-width: 0;
  min-height: 30px;
  padding: 4px 10px;
  border: 0;
  background: transparent;
  color: var(--ds-text-muted);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.exec-group-head:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.exec-group-icons {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  color: var(--ds-text-dim);
}

.exec-group-more {
  font-size: 9.5px;
  color: var(--ds-text-dim);
}

.exec-group-title {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--ds-text-muted);
  font-size: 11.5px;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.exec-group-head:hover .exec-group-title {
  color: var(--ds-text);
}

.exec-group-tail {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: none;
  margin-left: auto;
}

.exec-group-duration {
  color: var(--ds-text-dim);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}

.exec-done-ico {
  color: var(--ds-ok);
  opacity: 0.8;
}

.exec-chevron {
  color: var(--ds-text-dim);
  transition: transform 120ms ease;
}

.exec-chevron--open {
  transform: rotate(180deg);
}

.exec-group-body {
  border-top: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg);
}

.exec-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 7px;
  border-radius: var(--ds-radius-pill);
  border: 1px solid var(--ds-border);
  font-size: 10.5px;
  font-weight: 550;
  white-space: nowrap;
}

.exec-status--run {
  color: var(--ds-accent);
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
}

.exec-status--err {
  color: var(--ds-err);
  border-color: var(--ds-err-border);
  background: var(--ds-err-soft);
}

.exec-status--warn {
  color: var(--ds-warn);
  border-color: var(--ds-warn-border);
  background: var(--ds-warn-soft);
}

.exec-status--idle {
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

@media (prefers-reduced-motion: reduce) {
  .exec-chevron { transition: none; }
  .exec-pulse { animation: none; opacity: 0.8; }
}
</style>
