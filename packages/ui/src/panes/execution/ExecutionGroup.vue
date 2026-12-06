<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { CatIcon, type CatIconName } from '../../ui';
import type { MessageNode, ToolCallLog } from '../../types';
import ToolCallRow from './ToolCallRow.vue';
import { formatDuration, groupStatus, operationsLabel, toolDisplay, totalDuration } from './toolMeta';

const props = defineProps<{ calls: ToolCallLog[]; message?: MessageNode }>();

const status = computed(() => groupStatus(props.calls));
const countLabel = computed(() => operationsLabel(props.calls.length));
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

// Rows stay visible (compact) and only the group can be folded away. The
// group opens itself when a call starts running; finishing never collapses it
// under the user, so tool events cannot shift the conversation layout.
const expanded = ref(props.calls.length > 0);
watch(
  () => props.calls.some((call) => call.status === 'running'),
  (running) => {
    if (running) expanded.value = true;
  },
);
</script>

<template>
  <section class="exec-group" :class="`exec-group--${status.state}`">
    <button
      type="button"
      class="exec-group-head"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      <span class="exec-group-icons" aria-hidden="true">
        <CatIcon v-for="icon in uniqueIcons" :key="icon" :name="icon" :size="12" />
        <span v-if="extraIcons" class="exec-group-more">+{{ extraIcons }}</span>
      </span>
      <span class="exec-group-title">Выполнение</span>
      <span class="exec-group-count">{{ countLabel }}</span>
      <span class="exec-group-tail">
        <span v-if="total" class="exec-group-duration mono">{{ total }}</span>
        <span class="exec-status" :class="`exec-status--${status.tone}`">
          <span v-if="status.state === 'running'" class="exec-pulse" aria-hidden="true" />
          <CatIcon v-else-if="status.icon" :name="status.icon" :size="11" />
          {{ status.label }}
        </span>
        <CatIcon name="chevron-down" :size="13" class="exec-chevron" :class="{ 'exec-chevron--open': expanded }" />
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
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--bg-panel);
  overflow: hidden;
  font-size: 12px;
}

.exec-group--running {
  box-shadow: inset 2px 0 0 var(--accent);
}

.exec-group--failed {
  box-shadow: inset 2px 0 0 var(--err);
}

.exec-group--cancelled {
  box-shadow: inset 2px 0 0 var(--warn);
}

.exec-group-head {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  min-width: 0;
  padding: 5px 10px;
  border: 0;
  background: var(--bg-elev);
  color: var(--text-muted);
  text-align: left;
  cursor: pointer;
}

.exec-group-head:hover {
  background: var(--bg-hover);
}

.exec-group-icons {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex: none;
  color: var(--text-dim);
}

.exec-group-more {
  font-size: 9.5px;
  color: var(--text-dim);
}

.exec-group-title {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--text);
  font-size: 11.5px;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.exec-group-count {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--text-dim);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.exec-group-tail {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: none;
  margin-left: auto;
}

.exec-group-duration {
  color: var(--text-dim);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}

.exec-chevron {
  color: var(--text-dim);
  transition: transform 120ms ease;
}

.exec-chevron--open {
  transform: rotate(180deg);
}

.exec-group-body {
  border-top: 1px solid var(--border);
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

@media (prefers-reduced-motion: reduce) {
  .exec-chevron {
    transition: none;
  }

  .exec-pulse {
    animation: none;
    opacity: 0.8;
  }
}
</style>
