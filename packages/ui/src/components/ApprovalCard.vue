<script setup lang="ts">
import { localizeServerMessage, t } from '../i18n/index.ts';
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
  if (props.agent.kind === 'subagent') parts.push(`${t('taskLower')} ${shortId(props.approval.session_id)}`);
  if (props.agent.sessionId) parts.push(`${t('session')} ${shortId(props.agent.sessionId)}`);
  if (props.agent.sessionTitle) parts.push(`«${props.agent.sessionTitle}»`);
  return parts.join(' · ');
});

const lifecycle = computed(() => {
  switch (props.approval.phase) {
    case 'approved':
      return t('allowedAgentContinues');
    case 'denied':
      return t('denied');
    case 'expired':
      return t('requestExpired');
    case 'cancelled':
      return t('requestCancelled');
    case 'executing':
      return t('runningProgress');
    case 'completed':
      return t('completed');
    case 'failed':
      return t('executionFailed');
    default:
      return status.value.label;
  }
});

const hint = computed(() => {
  if (busy.value) return t('sendingDecision');
  if (actionable.value) return t('thisDecisionAppliesOnlyToThis');
  return lifecycle.value;
});
</script>

<template>
  <article
    class="approval-card"
    :class="[`approval-card--${approval.phase}`, { 'approval-card--actionable': actionable }]"
    role="group"
    :aria-label="title"
  >
    <header class="approval-head">
      <span class="approval-icon-chip"><CatIcon name="shield" :size="14" aria-hidden="true" /></span>
      <strong class="approval-title">{{ title }}</strong>
      <span v-if="!actionable && !busy" class="approval-status" :class="`approval-status--${approval.phase}`">{{ lifecycle }}</span>
    </header>

    <p class="approval-meta" :title="metadata">{{ metadata }}</p>

    <div v-if="approval.detail" class="approval-preview-block">
      <span class="approval-label">{{ previewLabel }}</span>
      <pre class="approval-preview"><code>{{ localizeServerMessage(approval.detail) }}</code></pre>
    </div>

    <p v-if="approval.error" class="approval-error" role="alert">{{ localizeServerMessage(approval.error) }}</p>

    <footer class="approval-foot">
      <div v-if="actionable || busy" class="approval-actions">
        <CatButton
          variant="primary"
          size="sm"
          :loading="busy && approval.submitted_allow !== false"
          :disabled="busy"
          @click="$emit('resolve', approval.id, true)"
        >
          {{ t('allowOnce') }}
        </CatButton>
        <CatButton
          variant="danger"
          size="sm"
          :loading="busy && approval.submitted_allow === false"
          :disabled="busy"
          @click="$emit('resolve', approval.id, false)"
        >
          {{ t('deny') }}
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
  gap: 8px;
  padding: 12px 13px;
  border: 1px solid var(--ds-warn-border);
  border-radius: var(--ds-radius-lg);
  background: var(--ds-warn-soft);
  color: var(--ds-text);
  font-size: 12.5px;
  box-shadow: var(--ds-shadow-raised);
}

/* Resolved requests recede: the decision is made, the record stays quiet. */
.approval-card:not(.approval-card--actionable):not(.approval-card--submitting):not(.approval-card--executing) {
  border-color: var(--ds-border);
  background: var(--ds-bg-panel);
  box-shadow: none;
}

.approval-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.approval-icon-chip {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  flex: none;
  border-radius: 8px;
  border: 1px solid var(--ds-warn-border);
  background: var(--ds-bg-elev);
  color: var(--ds-warn);
}

.approval-card:not(.approval-card--actionable):not(.approval-card--submitting):not(.approval-card--executing) .approval-icon-chip {
  border-color: var(--ds-border);
  color: var(--ds-text-dim);
}

.approval-title {
  overflow: hidden;
  font-size: 13px;
  font-weight: 650;
  letter-spacing: -0.005em;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.approval-status {
  flex: none;
  margin-left: auto;
  padding: 2px 8px;
  border-radius: 99px;
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-elev);
  color: var(--ds-text-muted);
  font-size: 10px;
  font-weight: 600;
  white-space: nowrap;
}

.approval-status--approved { border-color: var(--ds-ok-border); color: var(--ds-ok); }
.approval-status--denied,
.approval-status--failed { border-color: var(--ds-err-border); color: var(--ds-err); }

.approval-meta {
  overflow: hidden;
  margin: 0;
  color: var(--ds-text-muted);
  font-size: 11px;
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
  color: var(--ds-text-muted);
  font-size: 10.5px;
  line-height: 1.45;
}
</style>
