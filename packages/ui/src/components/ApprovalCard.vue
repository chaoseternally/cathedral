<script setup lang="ts">
import { computed } from 'vue';
import {
  approvalPreviewLabel,
  approvalStatus,
  approvalTitle,
  canResolveApproval,
  type ApprovalAgent,
  type ApprovalEntry,
} from '../approvals';
import { CatButton, CatIcon } from '../ui';

const props = defineProps<{
  approval: ApprovalEntry;
  agent: ApprovalAgent;
}>();

defineEmits<{ resolve: [id: string, allow: boolean] }>();

const status = computed(() => approvalStatus(props.approval));
const title = computed(() => approvalTitle(props.approval));
const previewLabel = computed(() => approvalPreviewLabel(props.approval));
const busy = computed(() => props.approval.phase === 'submitting');
const actionable = computed(() => canResolveApproval(props.approval));

const actionType = computed(() => {
  const tool = props.approval.tool;
  const effect = props.approval.effect;
  if (tool && effect && tool !== effect) return `${tool} · ${effect}`;
  return tool || effect || 'tool';
});

function shortId(value: string): string {
  if (!value) return '—';
  return value.length > 12 ? `${value.slice(0, 10)}…` : value;
}

const metadata = computed(() => {
  const parts = [props.agent.name, actionType.value];
  if (props.agent.kind === 'subagent') parts.push(`задача ${shortId(props.approval.session_id)}`);
  if (props.agent.sessionId) parts.push(`сессия ${shortId(props.agent.sessionId)}`);
  if (props.agent.sessionTitle) parts.push(`«${props.agent.sessionTitle}»`);
  return parts.join(' · ');
});

const lifecycle = computed(() => {
  switch (props.approval.phase) {
    case 'approved':
      return 'Разрешено · агент продолжает работу';
    case 'denied':
      return 'Отклонено';
    case 'expired':
      return 'Запрос истёк';
    case 'cancelled':
      return 'Запрос отменён';
    case 'executing':
      return 'Выполняется…';
    case 'completed':
      return 'Выполнено';
    case 'failed':
      return 'Ошибка выполнения';
    default:
      return status.value.label;
  }
});

const hint = computed(() => {
  if (busy.value) return 'Отправляем решение…';
  if (actionable.value) return 'Согласование действует только для этого запроса.';
  return lifecycle.value;
});
</script>

<template>
  <article class="approval-card" role="group" :aria-label="title">
    <header class="approval-head">
      <CatIcon name="shield" :size="14" class="approval-icon" aria-hidden="true" />
      <strong class="approval-title">{{ title }}</strong>
    </header>

    <p class="approval-meta" :title="metadata">{{ metadata }}</p>

    <div v-if="approval.detail" class="approval-preview-block">
      <span class="approval-label">{{ previewLabel }}</span>
      <pre class="approval-preview"><code>{{ approval.detail }}</code></pre>
    </div>

    <p v-if="approval.error" class="approval-error" role="alert">{{ approval.error }}</p>

    <footer class="approval-foot">
      <div v-if="actionable || busy" class="approval-actions">
        <CatButton
          variant="primary"
          size="sm"
          :loading="busy && approval.submitted_allow !== false"
          :disabled="busy"
          @click="$emit('resolve', approval.id, true)"
        >
          Разрешить один раз
        </CatButton>
        <CatButton
          variant="danger"
          size="sm"
          :loading="busy && approval.submitted_allow === false"
          :disabled="busy"
          @click="$emit('resolve', approval.id, false)"
        >
          Отклонить
        </CatButton>
      </div>
      <p class="approval-hint" aria-live="polite">{{ hint }}</p>
    </footer>
  </article>
</template>

<style scoped>
.approval-card {
  display: flex;
  flex-direction: column;
  gap: 7px;
  padding: 9px 10px;
  border: 1px solid var(--ds-border);
  border-radius: var(--radius);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-size: 12px;
}

.approval-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.approval-icon {
  flex: none;
  color: var(--ds-text-dim);
}

.approval-title {
  overflow: hidden;
  font-size: 12px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.approval-meta {
  overflow: hidden;
  margin: 0;
  color: var(--ds-text-dim);
  font-size: 10px;
  line-height: 1.4;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.approval-preview-block {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.approval-label {
  color: var(--ds-text-dim);
  font-family: var(--ds-font-mono);
  font-size: 9px;
  font-weight: 600;
  letter-spacing: 0.06em;
  text-transform: uppercase;
}

.approval-preview {
  margin: 0;
  padding: 7px 9px;
  overflow-x: auto;
  border: 0;
  border-radius: 4px;
  background: var(--ds-bg);
  color: var(--ds-text);
  font-family: var(--ds-font-mono);
  font-size: 11px;
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
}

.approval-error {
  margin: 0;
  padding: 4px 7px;
  border-radius: 4px;
  background: var(--ds-err-soft);
  color: var(--ds-err);
  font-size: 10.5px;
}

.approval-foot {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.approval-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.approval-hint {
  margin: 0;
  color: var(--ds-text-dim);
  font-size: 9.5px;
  line-height: 1.4;
}
</style>
