<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { onMounted } from 'vue';
import { useWorkspace } from '../context';
import { cronStatusTone, cronWorkspaceName, relativeTime } from '../crons';
import type { CronJob } from '../types';
import { CatButton, CatEmptyState, CatIcon, CatSwitch } from '../ui';

const workspace = useWorkspace();
const { crons, loadCrons, openCronModal, runCronNow, cancelCronRun, toggleCronEnabled } = workspace;

onMounted(() => {
  void loadCrons();
});

function statusTone(cron: CronJob) {
  return cronStatusTone(cron);
}

function metaLine(cron: CronJob): string {
  const parts: string[] = [cron.schedule];
  const workspaceName = cronWorkspaceName(cron);
  if (workspaceName) parts.push(workspaceName);
  if (!cron.enabled) parts.push(t('paused'));
  else if (cron.last_run_at) parts.push(relativeTime(cron.last_run_at));
  return parts.filter(Boolean).join(' · ');
}

function openCron(cron: CronJob) {
  openCronModal(cron.id, cron.last_run_at || cron.running_run_id ? 'runs' : 'settings');
}

async function onToggle(cron: CronJob) {
  await toggleCronEnabled(cron);
}

function onRunToggle(cron: CronJob) {
  if (cron.running_run_id) void cancelCronRun(cron.id, cron.running_run_id);
  else void runCronNow(cron.id);
}
</script>

<template>
  <CatEmptyState
    v-if="!crons.length"
    icon="clock"
    :title="t('noScheduledTasksYet')"
    :description="t('createATaskToRunAn')"
  >
    <CatButton variant="primary" size="sm" @click="openCronModal(null, 'settings')">
      <CatIcon name="plus" :size="12" />
      {{ t('newScheduledTask') }}
    </CatButton>
  </CatEmptyState>

  <div
    v-for="cron in crons"
    :key="cron.id"
    class="list-item cron-row"
    role="button"
    tabindex="0"
    :title="cron.name"
    @click="openCron(cron)"
    @keydown.enter="openCron(cron)"
    @keydown.space.prevent="openCron(cron)"
  >
    <span class="dot cron-dot" :class="statusTone(cron)" aria-hidden="true" />
    <span class="item-main">
      <span class="item-title cron-name">{{ cron.name }}</span>
      <span class="item-sub mono cron-meta">{{ metaLine(cron) }}</span>
    </span>
    <span class="cron-actions" @click.stop @keydown.stop>
      <button
        type="button"
        class="cron-action"
        :title="cron.running_run_id ? t('stop') : t('runNowAction')"
        :aria-label="cron.running_run_id ? t('stopScheduledTask') : t('runScheduledTaskNow')"
        @click.stop="onRunToggle(cron)"
      >
        <CatIcon :name="cron.running_run_id ? 'stop' : 'play'" :size="11" />
      </button>
      <span class="cron-enable" :title="cron.enabled ? t('disableSchedule') : t('enableSchedule')">
        <CatSwitch
          :model-value="cron.enabled"
          :aria-label="t('enableSchedule')"
          @update:model-value="onToggle(cron)"
        />
      </span>
    </span>
  </div>
</template>

<style scoped>
.cron-row {
  cursor: pointer;
  align-items: flex-start;
}

.cron-dot {
  margin-top: 5px;
}

.cron-dot.running {
  background: var(--ds-accent);
  animation: cron-pulse 1.4s ease-in-out infinite;
}

.cron-dot.ok {
  background: var(--ds-ok);
}

.cron-dot.err {
  background: var(--ds-err);
}

.cron-dot.muted {
  background: var(--ds-text-dim);
}

@keyframes cron-pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .cron-dot.running {
    animation: none;
  }
}

.cron-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cron-meta {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cron-actions {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
}

.cron-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-muted);
  cursor: pointer;
}

.cron-action:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.cron-enable {
  display: inline-flex;
}

.cron-enable :deep(.cat-switch-row) {
  transform: scale(0.85);
}
</style>
