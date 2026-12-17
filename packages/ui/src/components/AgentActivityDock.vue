<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref } from 'vue';
import { acpChildDisplayTitle, acpChildStatsLine, acpChildStatusMeta } from '../acpChildDisplay';
import { acpChildIsEnded, collectAcpChildren } from '../acpChildren';
import { useWorkspace } from '../context';
import { isSubagentActive, subagentDurationLabel, subagentName, subagentPreview } from '../subagents';
import type { AcpChildSnapshot, SubagentTask } from '../types';
import { CatIcon } from '../ui';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();

const expanded = ref(false);
const cancelling = ref('');

const nativeTasks = computed<SubagentTask[]>(() =>
  workspace.subagentTasks.value.filter((task) => task.session_id === props.sessionId),
);

const acpChildren = computed<AcpChildSnapshot[]>(() => {
  const messages = workspace.messagesBySession.value[props.sessionId] ?? [];
  const live = workspace.acpChildrenBySession.value[props.sessionId] ?? [];
  const streamTools = workspace.streamingBySession.value[props.sessionId]?.tools ?? [];
  const overlay = [...live];
  for (const call of streamTools) {
    if (call.child && call.child.id && !overlay.some((item) => item.id === call.child!.id)) {
      overlay.push(call.child);
    }
  }
  return collectAcpChildren(messages, overlay);
});

const totalCount = computed(() => nativeTasks.value.length + acpChildren.value.length);

const runningCount = computed(() => {
  const nativeRunning = nativeTasks.value.filter((t) => isSubagentActive(t.status)).length;
  const acpRunning = acpChildren.value.filter((c) => !acpChildIsEnded(c)).length;
  return nativeRunning + acpRunning;
});

const failedCount = computed(() => {
  const nativeFailed = nativeTasks.value.filter((t) => t.status === 'failed').length;
  const acpFailed = acpChildren.value.filter((c) => c.status === 'failed' || c.status === 'interrupted').length;
  return nativeFailed + acpFailed;
});

const summaryLabel = computed(() => {
  const parts: string[] = [];
  if (runningCount.value > 0) parts.push(`${t('runningCount')}: ${runningCount.value}`);
  if (failedCount.value > 0) parts.push(`${t('errorCount')}: ${failedCount.value}`);
  const done = totalCount.value - runningCount.value - failedCount.value;
  if (done > 0) parts.push(`${t('done')}: ${done}`);
  return parts.join(' · ');
});

function openAcpChild(child: AcpChildSnapshot) {
  if (!child.id) return;
  workspace.openTab({
    id: 'acp-child:' + child.id,
    kind: 'acp-child',
    title: acpChildDisplayTitle(child) || 'Subagent',
    sessionId: props.sessionId,
    scope: child.id,
  });
}

async function cancelNative(task: SubagentTask) {
  if (cancelling.value) return;
  cancelling.value = task.id;
  try {
    await workspace.cancelSubagentTask(task.id);
  } finally {
    cancelling.value = '';
  }
}
</script>

<template>
  <div v-if="totalCount > 0" class="activity-dock-wrap">
    <section class="activity-dock" :class="{ 'is-open': expanded }">
      <button
        type="button"
        class="activity-dock__bar"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <span class="activity-dock__lead">
          <span
            class="activity-dock__dot"
            :class="{
              'is-running': runningCount > 0,
              'is-error': runningCount === 0 && failedCount > 0,
            }"
            aria-hidden="true"
          />
          <CatIcon name="bot" :size="13" />
          <span class="activity-dock__title">{{ t('subagents') }} {{ totalCount }}</span>
        </span>
        <span class="activity-dock__summary mono">{{ summaryLabel }}</span>
        <CatIcon :name="expanded ? 'chevron-down' : 'chevron-right'" :size="12" />
      </button>

      <div v-if="expanded" class="activity-dock__list">
        <div
          v-for="child in acpChildren"
          :key="`acp:${child.id}`"
          class="activity-dock__row"
        >
          <span
            class="activity-dock__dot"
            :class="{
              'is-running': !acpChildIsEnded(child),
              'is-error': child.status === 'failed' || child.status === 'interrupted',
            }"
            aria-hidden="true"
          />
          <span class="activity-dock__badge mono">ACP</span>
          <span class="activity-dock__name" :title="acpChildDisplayTitle(child)">
            {{ acpChildDisplayTitle(child) }}
          </span>
          <span v-if="acpChildStatsLine(child)" class="activity-dock__meta mono">
            {{ acpChildStatsLine(child) }}
          </span>
          <span class="activity-dock__status mono">
            {{ acpChildStatusMeta(child.status).label }}
          </span>
          <button
            type="button"
            class="activity-dock__action"
            @click="openAcpChild(child)"
          >
            {{ t('open') }}
          </button>
        </div>

        <div
          v-for="task in nativeTasks"
          :key="`sub:${task.id}`"
          class="activity-dock__row"
        >
          <span
            class="activity-dock__dot"
            :class="{
              'is-running': isSubagentActive(task.status),
              'is-error': task.status === 'failed',
            }"
            aria-hidden="true"
          />
          <span class="activity-dock__badge mono">{{ subagentName(task) }}</span>
          <span class="activity-dock__name" :title="task.prompt">
            {{ subagentPreview(task) }}
          </span>
          <span v-if="subagentDurationLabel(task, Date.now())" class="activity-dock__meta mono">
            {{ subagentDurationLabel(task, Date.now()) }}
          </span>
          <span class="activity-dock__status mono">{{ task.status }}</span>
          <button
            v-if="isSubagentActive(task.status)"
            type="button"
            class="activity-dock__action"
            :disabled="cancelling === task.id"
            @click="cancelNative(task)"
          >
            {{ t('stop') }}
          </button>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.activity-dock-wrap {
  flex: none;
  padding: 4px 20px 2px;
  background: transparent;
}

.activity-dock {
  max-width: 72ch;
  margin: 0 auto;
  border: 1px solid var(--border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--bg-elev);
  font-size: 12px;
  overflow: hidden;
}

.activity-dock__bar {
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

.activity-dock__bar:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.activity-dock__lead {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: 500;
  color: var(--text);
}

.activity-dock__summary {
  margin-left: auto;
  font-size: 11px;
  color: var(--text-dim);
}

.activity-dock__dot {
  width: 7px;
  height: 7px;
  border-radius: 999px;
  background: var(--ok, #4ade80);
  flex-shrink: 0;
}

.activity-dock__dot.is-running {
  background: var(--accent);
  animation: dock-pulse 1.4s ease-in-out infinite;
}

.activity-dock__dot.is-error {
  background: var(--err, #f87171);
}

@keyframes dock-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.35; }
}

.activity-dock__list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 4px 10px 8px;
  max-height: 180px;
  overflow-y: auto;
  border-top: 1px solid var(--border-subtle);
}

.activity-dock__row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 6px;
  border-radius: 6px;
}

.activity-dock__row:hover {
  background: var(--bg-hover);
}

.activity-dock__badge {
  font-size: 10.5px;
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--bg);
  border: 1px solid var(--border-subtle);
  color: var(--text-muted);
  flex-shrink: 0;
}

.activity-dock__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text);
}

.activity-dock__meta,
.activity-dock__status {
  font-size: 11px;
  color: var(--text-dim);
  flex-shrink: 0;
}

.activity-dock__action {
  border: 1px solid var(--border-subtle);
  background: var(--bg);
  color: var(--text-muted);
  border-radius: 4px;
  padding: 2px 7px;
  font-size: 11px;
  cursor: pointer;
  flex-shrink: 0;
}

.activity-dock__action:hover {
  color: var(--text);
  border-color: var(--border-strong);
}
</style>
