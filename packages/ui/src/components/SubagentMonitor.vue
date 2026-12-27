<script setup lang="ts">
import { locale, localizeSessionTitle, t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';
import { CatIcon } from '../ui';
import { executionStatus } from '../panes/execution/toolMeta';
import {
  countSubagents,
  isSubagentActive,
  sortSubagents,
  subagentDurationLabel,
  subagentModel,
  subagentName,
  subagentPreview,
} from '../subagents';
import {
  isPluginJobActive,
  pluginJobDurationLabel,
  pluginJobProgress,
  pluginJobProgressLabel,
  sortPluginJobs,
} from '../pluginJobs';
import type { PluginJob, SubagentTask } from '../types';

const workspace = useWorkspace();
const {
  subagentTasks,
  pluginJobs,
  sessions,
  refreshSubagentTasks,
  loadPluginJobs,
  cancelSubagentTask,
  cancelPluginJob,
  openChatTab,
  showNotice,
} = workspace;

const FINISHED_PAGE = 5;

const open = ref(false);
const selectedId = ref('');
const showAllFinished = ref(false);
const cancelling = ref('');
const now = ref(Date.now());

const rootEl = useTemplateRef<HTMLElement>('rootEl');
const triggerEl = useTemplateRef<HTMLButtonElement>('triggerEl');
const panelEl = useTemplateRef<HTMLElement>('panelEl');
const panelStyle = ref<Record<string, string>>({});

const counts = computed(() => countSubagents(subagentTasks.value));
const ordered = computed(() => sortSubagents(subagentTasks.value));
const orderedPluginJobs = computed(() => sortPluginJobs(pluginJobs.value));
const activePluginJobs = computed(() => orderedPluginJobs.value.filter((job) => isPluginJobActive(job.status)));
const active = computed(() => ordered.value.filter((task) => isSubagentActive(task.status)));
const finished = computed(() => ordered.value.filter((task) => !isSubagentActive(task.status)));
const visibleFinished = computed(() =>
  showAllFinished.value ? finished.value : finished.value.slice(0, FINISHED_PAGE),
);
const selected = computed(() => subagentTasks.value.find((task) => task.id === selectedId.value) || null);
const sessionTitles = computed(() => new Map(sessions.value.map((session) => [session.id, localizeSessionTitle(session.title)])));

const stateLabel = computed(() => {
  if (counts.value.active === 0) return counts.value.finished ? t('idle') : '';
  const parts: string[] = [];
  if (counts.value.running) parts.push(`${counts.value.running} ${t('runningCount')}`);
  if (counts.value.queued) parts.push(`${counts.value.queued} ${t('queuedState')}`);
  return parts.join(' · ');
});

const timeline = computed(() => {
  const task = selected.value;
  if (!task) return [];
  const items: { label: string; at: string; state: 'done' | 'current' | 'error' | 'muted' }[] = [
    { get label() { return t('created'); }, at: task.created_at, state: 'done' },
  ];
  if (task.started_at) items.push({ get label() { return t('started'); }, at: task.started_at, state: 'done' });
  if (isSubagentActive(task.status)) {
    items.push({
      label: task.status === 'queued' ? t('waitingForASlot') : t('runningStatus'),
      at: '',
      state: 'current',
    });
  } else {
    const status = executionStatus(task.status);
    items.push({
      label: status.label,
      at: task.finished_at,
      state: task.status === 'failed' ? 'error' : task.status === 'cancelled' ? 'muted' : 'done',
    });
  }
  return items;
});

function sentence(value: string): string {
  return value ? value.charAt(0).toUpperCase() + value.slice(1) : value;
}

function parentTitle(task: SubagentTask): string {
  return sessionTitles.value.get(task.session_id) || t('anotherChat');
}

function formatClock(value: string): string {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleTimeString(locale.value, { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

async function openParent(task: SubagentTask) {
  const parent = sessions.value.find((session) => session.id === task.session_id);
  if (!parent) {
    showNotice(t('parentChatMissing'));
    return;
  }
  close();
  try {
    await openChatTab(parent);
  } catch {
    showNotice(t('couldNotOpenParentChat'));
  }
}

const cancellingPluginJob = ref('');

async function stopPluginJob(job: PluginJob) {
  if (cancellingPluginJob.value) return;
  cancellingPluginJob.value = job.id;
  try {
    await cancelPluginJob(job.id);
  } finally {
    cancellingPluginJob.value = '';
  }
}

function refreshAllJobs() {
  void refreshSubagentTasks();
  void loadPluginJobs();
}

async function stopTask(task: SubagentTask) {
  if (cancelling.value) return;
  cancelling.value = task.id;
  try {
    await cancelSubagentTask(task.id);
  } finally {
    cancelling.value = '';
  }
}

function placePanel() {
  const rect = rootEl.value?.getBoundingClientRect();
  if (!rect) return;
  const viewportW = window.innerWidth;
  const viewportH = window.innerHeight;
  const width = Math.min(368, viewportW - 16);
  const left = Math.min(Math.max(8, rect.right - width), viewportW - width - 8);
  const below = viewportH - rect.bottom - 8;
  const above = rect.top - 8;
  const openUp = below < 260 && above > below;
  const available = Math.max(220, Math.min(560, openUp ? above : below));
  panelStyle.value = openUp
    ? {
        left: `${left}px`,
        width: `${width}px`,
        bottom: `${viewportH - rect.top + 6}px`,
        top: 'auto',
        maxHeight: `${available}px`,
      }
    : {
        left: `${left}px`,
        width: `${width}px`,
        top: `${rect.bottom + 6}px`,
        bottom: 'auto',
        maxHeight: `${available}px`,
      };
}

let outsideHandler: ((event: PointerEvent) => void) | null = null;

function onPanelKeydown(event: KeyboardEvent) {
  if (event.key !== 'Escape') return;
  event.preventDefault();
  close(true);
}

function removeOutside() {
  if (outsideHandler) {
    document.removeEventListener('pointerdown', outsideHandler, true);
    outsideHandler = null;
  }
  document.removeEventListener('keydown', onPanelKeydown, true);
  window.removeEventListener('resize', placePanel);
}

function addOutside() {
  removeOutside();
  outsideHandler = (event: PointerEvent) => {
    const target = event.target as Node;
    if (rootEl.value?.contains(target) || panelEl.value?.contains(target)) return;
    close();
  };
  document.addEventListener('pointerdown', outsideHandler, true);
  document.addEventListener('keydown', onPanelKeydown, true);
  window.addEventListener('resize', placePanel);
}

function openPanel() {
  open.value = true;
  selectedId.value = '';
  showAllFinished.value = false;
  addOutside();
  void nextTick(() => {
    placePanel();
    panelEl.value?.focus();
  });
  refreshAllJobs();
}

function close(restoreFocus = false) {
  open.value = false;
  selectedId.value = '';
  removeOutside();
  if (restoreFocus) triggerEl.value?.focus();
}

function toggle() {
  if (open.value) close();
  else openPanel();
}

let tickTimer = 0;
let refreshTimer = 0;

function stopTickTimer() {
  window.clearInterval(tickTimer);
  tickTimer = 0;
}

function stopRefreshTimer() {
  window.clearInterval(refreshTimer);
  refreshTimer = 0;
}

function stopTimers() {
  stopTickTimer();
  stopRefreshTimer();
}

watch(
  () => counts.value.active > 0,
  (hasActive) => {
    stopRefreshTimer();
    if (!hasActive) return;
    // WS keeps the store fresh; this poll recovers a missed finish after a
    // short disconnect or a daemon restart.
    refreshTimer = window.setInterval(() => {
      void refreshSubagentTasks();
    }, 10000);
  },
  { immediate: true },
);

watch(
  () => open.value && (counts.value.active > 0 || activePluginJobs.value.length > 0),
  (needsTicks) => {
    stopTickTimer();
    if (!needsTicks) return;
    now.value = Date.now();
    tickTimer = window.setInterval(() => {
      now.value = Date.now();
    }, 1000);
  },
  { immediate: true },
);

function onVisibilityChange() {
  if (!document.hidden) void refreshSubagentTasks();
}

/** The per-chat status widget asks the global monitor to open (e.g. from ChatPane). */
function onOpenRequest() {
  if (!open.value) openPanel();
}

onMounted(() => {
  refreshAllJobs();
  document.addEventListener('visibilitychange', onVisibilityChange);
  window.addEventListener('cathedral:open-subagents', onOpenRequest);
});

onBeforeUnmount(() => {
  stopTimers();
  removeOutside();
  document.removeEventListener('visibilitychange', onVisibilityChange);
  window.removeEventListener('cathedral:open-subagents', onOpenRequest);
});
</script>

<template>
  <span ref="rootEl" class="sa-root">
    <button
      ref="triggerEl"
      type="button"
      class="sa-trigger"
      :class="{ 'sa-trigger--busy': counts.active > 0 }"
      :aria-expanded="open"
      aria-haspopup="dialog"
      :title="`${t('subagentsGroup')}: ${counts.active} ${t('activeCount')}, ${counts.finished} ${t('finishedCount')}`"
      @click="toggle"
    >
      <CatIcon name="bot" :size="14" class="sa-trigger-icon" />
      <span class="sa-trigger-label">{{ t('agents') }}</span>
      <span v-if="counts.active" class="sa-trigger-count mono">{{ counts.active }}</span>
      <span v-if="stateLabel" class="sa-trigger-state">{{ stateLabel }}</span>
    </button>

    <Teleport to="body">
      <div
        v-if="open"
        ref="panelEl"
        class="sa-panel"
        :style="panelStyle"
        role="dialog"
        :aria-label="t('subagentsGroup')"
        tabindex="-1"
      >
        <header class="sa-head">
          <div class="sa-head-title">
            <CatIcon name="bot" :size="14" />
            <strong>{{ t('subagentsGroup') }}</strong>
            <span class="sa-head-count mono">{{ counts.active }} / {{ subagentTasks.length }}</span>
          </div>
          <button
            type="button"
            class="sa-icon-btn"
            :title="t('refresh')"
            :aria-label="t('refreshSubagents')"
            @click="refreshAllJobs()"
          >
            <CatIcon name="refresh" :size="13" />
          </button>
        </header>

        <template v-if="!selected">
          <div v-if="subagentTasks.length || orderedPluginJobs.length" class="sa-scroll">
            <section v-if="orderedPluginJobs.length" class="sa-section">
              <div class="sa-section-head">
                <span>{{ t('pluginJobs') }}</span>
                <span class="mono">{{ activePluginJobs.length }} / {{ orderedPluginJobs.length }}</span>
              </div>
              <div v-for="job in orderedPluginJobs" :key="job.id" class="sa-row sa-plugin-job">
                <span class="sa-row-icon"><CatIcon name="bot" :size="13" /></span>
                <span class="sa-row-main">
                  <span class="sa-row-line">
                    <span class="sa-name">{{ job.title }}</span>
                    <span class="sa-status" :class="`sa-status--${executionStatus(job.status).tone}`">
                      <span v-if="!executionStatus(job.status).icon" class="sa-dot" :class="{ 'sa-dot--pulse': job.status === 'running' }" />
                      {{ executionStatus(job.status).label }}
                    </span>
                    <span v-if="pluginJobDurationLabel(job, now)" class="sa-row-time mono">
                      {{ pluginJobDurationLabel(job, now) }}
                    </span>
                  </span>
                  <span class="sa-row-task">{{ job.detail || job.error || job.plugin_id }}</span>
                  <span v-if="isPluginJobActive(job.status) || job.progress" class="sa-plugin-progress">
                    <span class="sa-plugin-progress-bar" :style="{ width: `${pluginJobProgress(job)}%` }" />
                  </span>
                  <span class="sa-row-parent">
                    {{ job.plugin_id }}<template v-if="isPluginJobActive(job.status)"> · {{ pluginJobProgressLabel(job) }}</template>
                  </span>
                </span>
                <button
                  v-if="isPluginJobActive(job.status)"
                  type="button"
                  class="sa-icon-btn sa-plugin-stop"
                  :title="`${t('stopTask')} «${job.title}»`"
                  :aria-label="`${t('stopTask')} ${job.title}`"
                  :disabled="cancellingPluginJob === job.id"
                  @click.stop="stopPluginJob(job)"
                >
                  <CatIcon name="stop" :size="12" />
                </button>
              </div>
            </section>

            <section v-if="active.length" class="sa-section">
              <div class="sa-section-head">
                <span>{{ t('active') }}</span>
                <span class="mono">{{ active.length }}</span>
              </div>
              <button
                v-for="task in active"
                :key="task.id"
                type="button"
                class="sa-row"
                @click="selectedId = task.id"
              >
                <span class="sa-row-icon"><CatIcon name="bot" :size="13" /></span>
                <span class="sa-row-main">
                  <span class="sa-row-line">
                    <span class="sa-name">{{ subagentName(task) }}</span>
                    <span class="sa-status" :class="`sa-status--${executionStatus(task.status).tone}`">
                      <CatIcon
                        v-if="executionStatus(task.status).icon"
                        :name="executionStatus(task.status).icon || 'info'"
                        :size="10"
                      />
                      <span v-else class="sa-dot" :class="{ 'sa-dot--pulse': task.status === 'running' }" />
                      {{ executionStatus(task.status).label }}
                    </span>
                    <span v-if="subagentDurationLabel(task, now)" class="sa-row-time mono">
                      {{ subagentDurationLabel(task, now) }}
                    </span>
                  </span>
                  <span class="sa-row-task">{{ subagentPreview(task) }}</span>
                  <span class="sa-row-parent">{{ t('from') }}{{ parentTitle(task) }}»</span>
                </span>
                <CatIcon name="arrow-right" :size="12" class="sa-row-arrow" />
              </button>
            </section>

            <section v-if="finished.length" class="sa-section">
              <div class="sa-section-head">
                <span>{{ t('finishedGroup') }}</span>
                <span class="mono">{{ finished.length }}</span>
              </div>
              <button
                v-for="task in visibleFinished"
                :key="task.id"
                type="button"
                class="sa-row"
                @click="selectedId = task.id"
              >
                <span class="sa-row-icon"><CatIcon name="bot" :size="13" /></span>
                <span class="sa-row-main">
                  <span class="sa-row-line">
                    <span class="sa-name">{{ subagentName(task) }}</span>
                    <span class="sa-status" :class="`sa-status--${executionStatus(task.status).tone}`">
                      <CatIcon v-if="executionStatus(task.status).icon" :name="executionStatus(task.status).icon || 'info'" :size="10" />
                      <span v-else class="sa-dot" />
                      {{ executionStatus(task.status).label }}
                    </span>
                    <span class="sa-row-time mono">{{ subagentDurationLabel(task, now) }}</span>
                  </span>
                  <span class="sa-row-task">{{ subagentPreview(task) }}</span>
                  <span class="sa-row-parent">{{ t('from') }}{{ parentTitle(task) }}»</span>
                </span>
                <CatIcon name="arrow-right" :size="12" class="sa-row-arrow" />
              </button>
              <button
                v-if="finished.length > FINISHED_PAGE"
                type="button"
                class="sa-more"
                @click="showAllFinished = !showAllFinished"
              >
                {{ showAllFinished ? t('collapse') : `${t('showEvery')} (${finished.length})` }}
              </button>
            </section>
          </div>

          <div v-else class="sa-empty">
            <span class="sa-empty-icon"><CatIcon name="bot" :size="20" /></span>
            <strong>{{ t('noSubagents') }}</strong>
            <p>{{ t('theMainAgentStartsThemVia') }} <code>subagent_spawn</code>.</p>
          </div>
        </template>

        <template v-if="selected">
          <div class="sa-detail">
            <button type="button" class="sa-back" @click="selectedId = ''">
              <CatIcon name="arrow-left" :size="12" />
              {{ t('allAgents') }}
            </button>

            <div class="sa-detail-head">
              <span class="sa-avatar"><CatIcon name="bot" :size="16" /></span>
              <div class="sa-detail-title">
                <strong>{{ subagentName(selected) }}</strong>
                <span>{{ parentTitle(selected) }} {{ t('childAgent') }}</span>
              </div>
              <span class="sa-status" :class="`sa-status--${executionStatus(selected.status).tone}`">
                <CatIcon
                  v-if="executionStatus(selected.status).icon"
                  :name="executionStatus(selected.status).icon || 'info'"
                  :size="10"
                />
                <span v-else class="sa-dot" :class="{ 'sa-dot--pulse': selected.status === 'running' }" />
                {{ executionStatus(selected.status).label }}
              </span>
            </div>

            <div class="sa-detail-scroll">
              <dl class="sa-meta">
                <dt>{{ t('model') }}</dt>
                <dd class="mono">{{ subagentModel(selected) || '—' }}</dd>
                <dt>{{ selected.status === 'queued' ? t('waiting') : t('duration') }}</dt>
                <dd>{{ subagentDurationLabel(selected, now) || '—' }}</dd>
                <dt>{{ t('created') }}</dt>
                <dd class="mono">{{ formatClock(selected.created_at) }}</dd>
                <template v-if="selected.started_at">
                  <dt>{{ t('started') }}</dt>
                  <dd class="mono">{{ formatClock(selected.started_at) }}</dd>
                </template>
                <template v-if="selected.finished_at">
                  <dt>{{ t('finished') }}</dt>
                  <dd class="mono">{{ formatClock(selected.finished_at) }}</dd>
                </template>
              </dl>

              <section class="sa-block">
                <h4>{{ t('conversation') }}</h4>
                <div class="sa-turn">
                  <span class="sa-turn-role">{{ t('assignment') }}</span>
                  <p class="sa-text">{{ selected.prompt }}</p>
                </div>
                <div v-if="selected.result_text" class="sa-turn sa-turn--answer">
                  <span class="sa-turn-role">{{ subagentName(selected) }}</span>
                  <p class="sa-text">{{ selected.result_text }}</p>
                </div>
                <div v-else-if="selected.error_text" class="sa-turn sa-turn--error">
                  <span class="sa-turn-role">{{ t('errorTitle') }}</span>
                  <p class="sa-text">{{ selected.error_text }}</p>
                </div>
                <p v-else class="sa-pending">
                  {{ selected.status === 'queued' ? t('waitingForAnAvailableSlot') : t('waitingForReply') }}
                </p>
              </section>

              <section class="sa-block">
                <h4>{{ t('timeline') }}</h4>
                <ol class="sa-timeline">
                  <li v-for="item in timeline" :key="item.label + item.at" :class="`sa-tl--${item.state}`">
                    <span class="sa-tl-dot" />
                    <span class="sa-tl-label">{{ item.label }}</span>
                    <span class="sa-tl-at mono">{{ item.at ? formatClock(item.at) : '' }}</span>
                  </li>
                </ol>
              </section>
            </div>

            <div class="sa-actions">
              <button
                v-if="isSubagentActive(selected.status)"
                type="button"
                class="sa-action sa-action--danger"
                :disabled="cancelling === selected.id"
                @click="stopTask(selected)"
              >
                <CatIcon name="stop" :size="12" />
                {{
                  cancelling === selected.id
                    ? t('stopping')
                    : selected.status === 'queued'
                      ? t('removeFromQueue')
                      : t('stopAction')
                }}
              </button>
              <button type="button" class="sa-action" @click="openParent(selected)">
                <CatIcon name="chat" :size="12" />
                {{ t('openChat') }}
              </button>
            </div>
          </div>
        </template>
      </div>
    </Teleport>
  </span>
</template>

<style scoped>
.sa-root {
  position: relative;
  display: inline-flex;
}

.sa-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 9px;
  border-radius: var(--radius);
  border: 1px solid var(--border);
  background: var(--bg-elev);
  color: var(--text-muted);
  font-size: 11.5px;
  cursor: pointer;
  white-space: nowrap;
}

.sa-trigger:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.sa-trigger--busy {
  color: var(--text);
  border-color: var(--accent-border);
}

.sa-trigger--busy .sa-trigger-icon {
  color: var(--accent);
}

.sa-trigger-count {
  min-width: 15px;
  height: 15px;
  padding: 0 5px;
  border-radius: 99px;
  background: var(--accent);
  color: var(--accent-fg);
  font-size: 9.5px;
  font-weight: 700;
  line-height: 15px;
  text-align: center;
}

.sa-trigger-state {
  color: var(--text-dim);
  font-size: 10.5px;
}

@media (max-width: 1180px) {
  .sa-trigger-state {
    display: none;
  }
}

@media (max-width: 900px) {
  .sa-trigger {
    padding: 0 7px;
  }
  .sa-trigger-label {
    display: none;
  }
}

.sa-trigger--busy .sa-trigger-state {
  color: var(--text-muted);
}

.sa-panel {
  position: fixed;
  z-index: 80;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border: 1px solid var(--border-strong);
  border-radius: var(--ds-radius-lg);
  background: var(--bg-elev);
  box-shadow: var(--ds-shadow-popover);
  color: var(--text);
  font-size: 12px;
}

.sa-panel:focus {
  outline: none;
}

.sa-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex: none;
  padding: 7px 10px;
  border-bottom: 1px solid var(--border);
  background: var(--bg-panel);
}

.sa-head-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.sa-head-title strong {
  font-size: 11.5px;
  font-weight: 600;
}

.sa-head-count {
  color: var(--text-dim);
  font-size: 10px;
}

.sa-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: var(--radius);
  background: transparent;
  color: var(--text-dim);
  cursor: pointer;
}

.sa-icon-btn:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.sa-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
}

.sa-section {
  padding: 4px 0;
}

.sa-section + .sa-section {
  border-top: 1px solid var(--border-subtle);
}

.sa-section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 5px 10px 3px;
  color: var(--text-dim);
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.04em;
  text-transform: uppercase;
}

.sa-row {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  width: 100%;
  padding: 6px 10px;
  border: 0;
  border-radius: 0;
  background: transparent;
  color: var(--text);
  text-align: left;
  cursor: pointer;
}

.sa-row:hover {
  background: var(--bg-hover);
}

.sa-row-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  margin-top: 1px;
  border-radius: 5px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-panel);
  color: var(--text-dim);
  flex: none;
}

.sa-row-main {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}

.sa-row-line {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.sa-name {
  overflow: hidden;
  color: var(--text);
  font-size: 11.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  font-size: 10px;
  white-space: nowrap;
}

.sa-status--run {
  color: var(--accent);
}

.sa-status--ok {
  color: var(--ok);
}

.sa-status--err {
  color: var(--err);
}

.sa-status--warn {
  color: var(--warn);
}

.sa-status--idle {
  color: var(--text-dim);
}

.sa-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex: none;
}

.sa-dot--pulse {
  animation: sa-pulse 1.4s ease-in-out infinite;
}

.sa-row-time {
  margin-left: auto;
  color: var(--text-dim);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
  flex: none;
}

.sa-row-task {
  overflow: hidden;
  color: var(--text-muted);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-row-parent {
  overflow: hidden;
  color: var(--text-dim);
  font-size: 9.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-row-arrow {
  margin-top: 4px;
  color: var(--text-dim);
  flex: none;
}

.sa-plugin-job {
  cursor: default;
}

.sa-plugin-job:hover {
  background: transparent;
}

.sa-plugin-stop {
  flex: none;
  margin-top: 1px;
}

.sa-plugin-stop:hover:not(:disabled) {
  color: var(--err);
}

.sa-plugin-progress {
  display: block;
  height: 4px;
  margin-top: 3px;
  border-radius: 99px;
  background: var(--border-subtle);
  overflow: hidden;
}

.sa-plugin-progress-bar {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--accent);
  transition: width 200ms ease;
}

.sa-more {
  width: calc(100% - 20px);
  margin: 4px 10px 6px;
  padding: 4px;
  border: 1px dashed var(--border);
  border-radius: var(--radius);
  background: transparent;
  color: var(--text-dim);
  font-size: 10.5px;
  cursor: pointer;
}

.sa-more:hover {
  border-color: var(--border-strong);
  color: var(--text);
}

.sa-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 24px 18px;
  text-align: center;
}

.sa-empty-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  margin-bottom: 2px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg-panel);
  color: var(--text-dim);
}

.sa-empty strong {
  font-size: 12px;
  font-weight: 600;
}

.sa-empty p {
  margin: 0;
  color: var(--text-dim);
  font-size: 10.5px;
}

.sa-empty code {
  color: var(--text-muted);
  font-family: var(--ds-font-mono);
  font-size: 10px;
}

.sa-detail {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.sa-back {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  align-self: flex-start;
  margin: 6px 8px 0;
  padding: 3px 5px;
  border: 0;
  border-radius: var(--radius);
  background: transparent;
  color: var(--text-dim);
  font-size: 10.5px;
  cursor: pointer;
}

.sa-back:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.sa-detail-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px 8px;
  border-bottom: 1px solid var(--border);
}

.sa-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 7px;
  border: 1px solid var(--border);
  background: var(--bg-panel);
  color: var(--accent);
  flex: none;
}

.sa-detail-title {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}

.sa-detail-title strong {
  overflow: hidden;
  font-size: 12px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-detail-title span {
  overflow: hidden;
  color: var(--text-dim);
  font-size: 9.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-detail-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 8px 10px;
}

.sa-meta {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 3px 10px;
  margin: 0 0 10px;
  font-size: 10.5px;
}

.sa-meta dt {
  color: var(--text-dim);
}

.sa-meta dd {
  margin: 0;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-block + .sa-block {
  margin-top: 12px;
}

.sa-block h4 {
  margin: 0 0 5px;
  color: var(--text-dim);
  font-size: 9.5px;
  font-weight: 600;
  letter-spacing: 0.04em;
  text-transform: uppercase;
}

.sa-turn {
  padding: 7px 8px;
  border: 1px solid var(--border-subtle);
  border-radius: 6px;
  background: var(--bg-panel);
}

.sa-turn + .sa-turn,
.sa-turn + .sa-pending {
  margin-top: 6px;
}

.sa-turn--answer {
  border-color: var(--border);
  background: var(--bg-elev);
}

.sa-turn--error {
  border-color: var(--err-border);
  background: var(--err-soft);
}

.sa-turn-role {
  display: block;
  margin-bottom: 3px;
  color: var(--text-dim);
  font-size: 9px;
  letter-spacing: 0.04em;
  text-transform: uppercase;
}

.sa-text {
  margin: 0;
  color: var(--text);
  font-size: 11px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.sa-pending {
  margin: 0;
  padding: 7px 2px;
  color: var(--text-dim);
  font-size: 10.5px;
}

.sa-timeline {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.sa-timeline li {
  display: flex;
  align-items: baseline;
  gap: 7px;
  font-size: 10.5px;
}

.sa-tl-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--text-dim);
  flex: none;
}

.sa-tl--done .sa-tl-dot {
  background: var(--ok);
}

.sa-tl--current .sa-tl-dot {
  background: var(--accent);
  animation: sa-pulse 1.4s ease-in-out infinite;
}

.sa-tl--error .sa-tl-dot {
  background: var(--err);
}

.sa-tl--muted .sa-tl-dot {
  background: var(--text-dim);
}

.sa-tl-label {
  color: var(--text-muted);
}

.sa-tl-at {
  margin-left: auto;
  color: var(--text-dim);
  font-size: 9.5px;
}

.sa-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
  padding: 7px 10px;
  border-top: 1px solid var(--border);
  background: var(--bg-panel);
}

.sa-action {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--radius);
  border: 1px solid var(--border);
  background: var(--bg-elev);
  color: var(--text-muted);
  font-size: 10.5px;
  cursor: pointer;
}

.sa-action:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.sa-action:disabled {
  opacity: 0.55;
  cursor: default;
}

.sa-action--danger {
  margin-right: auto;
  border-color: var(--err-border);
  color: var(--err);
}

.sa-action--danger:hover {
  background: var(--err-soft);
  color: var(--err);
}

@keyframes sa-pulse {
  0%,
  100% {
    opacity: 0.35;
  }
  50% {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .sa-dot--pulse,
  .sa-tl--current .sa-tl-dot {
    animation: none;
  }
}

@media (max-width: 1050px) {
  .sa-trigger-state {
    display: none;
  }
}

@media (max-width: 820px) {
  .sa-trigger-label {
    display: none;
  }
}
</style>
