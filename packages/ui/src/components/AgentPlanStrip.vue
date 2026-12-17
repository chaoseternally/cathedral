<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref } from 'vue';
import { useWorkspace } from '../context';
import type { AcpPlanEntry } from '../types';
import { CatIcon } from '../ui';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();

const expanded = ref(false);

const entries = computed<AcpPlanEntry[]>(() => workspace.acpPlanBySession.value[props.sessionId] ?? []);
const completedCount = computed(() => entries.value.filter((item) => item.status === 'completed').length);
const activeEntry = computed(() => entries.value.find((item) => item.status === 'in_progress'));
const allDone = computed(() => entries.value.length > 0 && completedCount.value === entries.value.length);

function statusIcon(status: string): 'check' | 'play' | 'clock' {
  switch (status) {
    case 'completed':
      return 'check';
    case 'in_progress':
      return 'play';
    default:
      return 'clock';
  }
}
</script>

<template>
  <div v-if="entries.length > 0" class="plan-strip-wrap">
    <section class="plan-strip" :class="{ 'is-open': expanded, 'is-done': allDone }">
      <button
        type="button"
        class="plan-strip__bar"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <span class="plan-strip__lead">
          <span
            class="plan-strip__dot"
            :class="{ 'is-running': Boolean(activeEntry), 'is-done': allDone }"
            aria-hidden="true"
          />
          <CatIcon name="layers" :size="13" />
          <span class="plan-strip__title">{{ t('plan') }}</span>
          <span class="plan-strip__count mono">{{ completedCount }}/{{ entries.length }}</span>
        </span>
        <span v-if="!expanded && activeEntry" class="plan-strip__current" :title="activeEntry.content">
          {{ activeEntry.content }}
        </span>
        <CatIcon class="plan-strip__chev" :name="expanded ? 'chevron-down' : 'chevron-right'" :size="12" />
      </button>

      <ol v-if="expanded" class="plan-strip__list">
        <li
          v-for="(entry, index) in entries"
          :key="index"
          class="plan-strip__item"
          :class="`is-${entry.status}`"
        >
          <span class="plan-strip__mark" aria-hidden="true">
            <CatIcon :name="statusIcon(entry.status)" :size="12" />
          </span>
          <span class="plan-strip__text">{{ entry.content }}</span>
          <span v-if="entry.priority" class="plan-strip__priority mono">{{ entry.priority }}</span>
        </li>
      </ol>
    </section>
  </div>
</template>

<style scoped>
.plan-strip-wrap {
  flex: none;
  padding: 4px 20px 2px;
  background: transparent;
}

.plan-strip {
  max-width: 72ch;
  margin: 0 auto;
  border: 1px solid var(--border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--bg-elev);
  font-size: 12px;
  overflow: hidden;
}

.plan-strip__bar {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  text-align: left;
  font-size: 12px;
}

.plan-strip__bar:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.plan-strip__lead {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: 500;
  color: var(--text);
  flex-shrink: 0;
}

.plan-strip__count {
  font-size: 11px;
  color: var(--text-dim);
}

.plan-strip__current {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-muted);
  font-size: 11.5px;
}

.plan-strip__chev {
  margin-left: auto;
  flex-shrink: 0;
}

.plan-strip__dot {
  width: 7px;
  height: 7px;
  border-radius: 999px;
  background: var(--text-dim);
  flex-shrink: 0;
}

.plan-strip__dot.is-running {
  background: var(--accent);
  animation: plan-pulse 1.4s ease-in-out infinite;
}

.plan-strip__dot.is-done {
  background: var(--ok, #4ade80);
}

@keyframes plan-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.35; }
}

.plan-strip__list {
  list-style: none;
  margin: 0;
  padding: 6px 12px 8px;
  display: flex;
  flex-direction: column;
  gap: 5px;
  max-height: 200px;
  overflow-y: auto;
  border-top: 1px solid var(--border-subtle);
}

.plan-strip__item {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  color: var(--text-muted);
  line-height: 1.4;
}

.plan-strip__item.is-in_progress {
  color: var(--text);
  font-weight: 500;
}

.plan-strip__item.is-completed {
  color: var(--text-dim);
  text-decoration: line-through;
}

.plan-strip__mark {
  display: inline-flex;
  align-items: center;
  margin-top: 2px;
  flex-shrink: 0;
}

.plan-strip__item.is-in_progress .plan-strip__mark {
  color: var(--accent);
}

.plan-strip__item.is-completed .plan-strip__mark {
  color: var(--ok, #4ade80);
}

.plan-strip__text {
  flex: 1 1 auto;
  min-width: 0;
  word-break: break-word;
}

.plan-strip__priority {
  font-size: 10px;
  padding: 1px 5px;
  border-radius: 4px;
  border: 1px solid var(--border-subtle);
  color: var(--text-dim);
  flex-shrink: 0;
}
</style>
