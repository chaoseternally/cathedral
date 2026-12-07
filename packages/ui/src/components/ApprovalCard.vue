<script setup lang="ts">
import { computed } from 'vue';
import {
  approvalStatus,
  approvalTitle,
  canResolveApproval,
  isCommandApproval,
  type ApprovalAgent,
  type ApprovalEntry,
} from '../approvals';
import { toolDisplay } from '../panes/execution/toolMeta';
import { CatBadge, CatButton, CatIcon } from '../ui';

const props = defineProps<{
  approval: ApprovalEntry;
  agent: ApprovalAgent;
}>();

defineEmits<{ resolve: [id: string, allow: boolean] }>();

const status = computed(() => approvalStatus(props.approval));
const title = computed(() => approvalTitle(props.approval));
const command = computed(() => isCommandApproval(props.approval));
const icon = computed(() => toolDisplay(props.approval.tool).icon);
const busy = computed(() => props.approval.phase === 'submitting');
const actionable = computed(() => canResolveApproval(props.approval));

const agentLine = computed(() => {
  const agent = props.agent;
  if (agent.kind === 'subagent') return `сабагент · из «${agent.sessionTitle}»`;
  if (agent.sessionTitle) return `сессия · ${agent.sessionTitle}`;
  return agent.kind === 'unknown' ? 'источник неизвестен' : 'основной агент';
});

function clock(value: string): string {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return '';
  return date.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' });
}
</script>

<template>
  <article
    class="approval-card"
    :class="[`approval-card--${status.tone}`, `approval-card--${approval.phase}`]"
    role="group"
    :aria-label="`${title}: ${status.label}`"
  >
    <header class="approval-head">
      <span class="approval-icon" aria-hidden="true"><CatIcon :name="icon" :size="14" /></span>
      <div class="approval-heading">
        <strong class="approval-title">{{ title }} · {{ agent.name }}</strong>
        <span class="approval-agent">{{ agentLine }}</span>
      </div>
      <CatBadge :tone="status.tone" dot aria-live="polite">{{ status.label }}</CatBadge>
    </header>

    <div class="approval-meta">
      <span class="approval-chip mono">{{ approval.effect || approval.tool }}</span>
      <span v-if="approval.tool && approval.tool !== approval.effect" class="approval-chip mono">
        {{ approval.tool }}
      </span>
      <span v-if="clock(approval.created_at)" class="approval-time mono">
        {{ clock(approval.created_at) }}
      </span>
    </div>

    <pre v-if="command && approval.detail" class="approval-cmd"><code>{{ approval.detail }}</code></pre>
    <div v-else-if="approval.detail" class="approval-detail">{{ approval.detail }}</div>

    <p v-if="approval.error" class="approval-error" role="alert">{{ approval.error }}</p>

    <footer v-if="actionable || busy" class="approval-actions">
      <CatButton
        variant="ok"
        size="sm"
        :loading="busy && approval.submitted_allow !== false"
        :disabled="busy"
        @click="$emit('resolve', approval.id, true)"
      >
        <CatIcon v-if="!busy" name="check" :size="13" />
        Разрешить один раз
      </CatButton>
      <CatButton
        variant="danger"
        size="sm"
        :loading="busy && approval.submitted_allow === false"
        :disabled="busy"
        @click="$emit('resolve', approval.id, false)"
      >
        <CatIcon v-if="!busy" name="close" :size="13" />
        Отклонить
      </CatButton>
      <span v-if="busy" class="approval-hint">Отправляем решение…</span>
      <span v-else class="approval-hint">Решение применяется только к этому запросу</span>
    </footer>
  </article>
</template>

<style scoped>
.approval-card {
  display: flex;
  flex-direction: column;
  gap: 7px;
  padding: 9px 10px;
  border: 1px solid var(--ds-warn-border);
  border-radius: var(--radius);
  background: var(--bg-elev);
  font-size: 12px;
}

.approval-card--warn {
  border-color: var(--ds-warn-border);
  box-shadow: inset 2px 0 0 var(--ds-warn);
}

.approval-card--ok {
  border-color: var(--ds-ok-border);
}

.approval-card--err {
  border-color: var(--ds-err-border);
}

.approval-card--accent {
  border-color: var(--ds-accent-border);
  box-shadow: inset 2px 0 0 var(--ds-accent);
}

.approval-card--neutral {
  border-color: var(--border);
}

.approval-head {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  min-width: 0;
}

.approval-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  flex: none;
  border: 1px solid var(--border-subtle);
  border-radius: 5px;
  background: var(--bg-panel);
  color: var(--text-muted);
}

.approval-heading {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}

.approval-title {
  overflow: hidden;
  color: var(--text);
  font-size: 12px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.approval-agent {
  overflow: hidden;
  color: var(--text-dim);
  font-size: 10px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.approval-meta {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
}

.approval-chip {
  padding: 1px 5px;
  border: 1px solid var(--border-subtle);
  border-radius: 4px;
  background: var(--bg-panel);
  color: var(--text-muted);
  font-size: 9.5px;
}

.approval-time {
  margin-left: auto;
  color: var(--text-dim);
  font-size: 9.5px;
}

.approval-cmd {
  margin: 0;
  padding: 6px 8px;
  overflow-x: auto;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: var(--bg);
  color: var(--text);
  font-family: var(--ds-font-mono);
  font-size: 11px;
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
}

.approval-detail {
  color: var(--text-muted);
  font-size: 11px;
  line-height: 1.45;
  word-break: break-word;
}

.approval-error {
  margin: 0;
  padding: 4px 7px;
  border-radius: 4px;
  background: var(--err-soft);
  color: var(--err);
  font-size: 10.5px;
}

.approval-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.approval-hint {
  color: var(--text-dim);
  font-size: 9.5px;
}

@media (max-width: 560px) {
  .approval-hint {
    display: none;
  }

  .approval-actions :deep(.cat-btn) {
    flex: 1;
  }
}
</style>
