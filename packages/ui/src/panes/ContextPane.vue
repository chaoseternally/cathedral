<script setup lang="ts">
import { locale, t } from '../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { CatButton, CatIcon } from '../ui';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const { contextBySession, sessions, availableModels, messagesBySession } = workspace;

const context = computed(() => contextBySession.value[props.sessionId]);
const session = computed(() => sessions.value.find((item) => item.id === props.sessionId));
const messages = computed(() => messagesBySession.value[props.sessionId] || []);
const extraBlocks = computed(() => {
  const blocks = context.value?.extra_blocks;
  return Array.isArray(blocks) ? blocks : [];
});
const extraBlocksTokens = computed(() =>
  typeof context.value?.extra_blocks_tokens === 'number' ? context.value.extra_blocks_tokens : 0,
);
const pendingTokens = computed(() => ({
  skills: context.value?.skills_tokens || 0,
  references: context.value?.references_tokens || 0,
  texts: context.value?.text_attachments_tokens || 0,
}));

const used = computed(() => {
  const ctx = context.value;
  if (!ctx) return 0;
  return ctx.forecast_tokens > 0 ? ctx.forecast_tokens : ctx.measured_tokens > 0 ? ctx.measured_tokens : ctx.estimated_tokens;
});
const limit = computed(() => {
  const ctx = context.value;
  if (!ctx) return 0;
  return ctx.limit_tokens > 0 ? ctx.limit_tokens : ctx.model_limit_tokens;
});
const percent = computed(() => (limit.value > 0 ? (used.value / limit.value) * 100 : 0));
const percentLabel = computed(() => {
  if (percent.value <= 0) return '0%';
  if (percent.value < 0.1) return '<0,1%';
  return percent.value.toLocaleString(locale.value, { maximumFractionDigits: percent.value < 10 ? 1 : 0 }) + '%';
});
const barStyle = computed(() => {
  const width = percent.value <= 0 ? '0%' : Math.max(0.6, Math.min(100, percent.value)) + '%';
  const background = percent.value >= 90 ? 'var(--err)' : percent.value >= 70 ? 'var(--warn)' : 'var(--ok)';
  return { width, background };
});

const headerLabel = computed(() => {
  if (!context.value) return messages.value.length + ' ' + t('msgContext');
  const forecast = context.value.forecast_tokens > 0 ? context.value.forecast_tokens : used.value;
  return limit.value > 0
    ? fmt(forecast) + ' / ' + fmt(limit.value) + ' tok'
    : '~' + fmt(forecast) + ' tok';
});

const measuredLabel = computed(() => {
  const ctx = context.value;
  if (!ctx) return '—';
  if (ctx.measured_tokens > 0) {
    const cached = ctx.measured_cache_read_tokens ?? 0;
    const cachedPart = cached > 0 ? ', ' + fmt(cached) + ' cached' : '';
    return fmt(ctx.measured_tokens) + ' tok (' + fmt(ctx.measured_input_tokens) + ' in' + cachedPart + ' + ' + fmt(ctx.measured_output_tokens) + ' out)';
  }
  if (ctx.branch_messages <= 0) return t('noRequestsYet');
  return t('providerOmittedUsage');
});

const compactedLabel = computed(() => {
  const ctx = context.value;
  if (!ctx || ctx.compacted_count <= 0) return t('none');
  return fmt(ctx.summary_tokens) + ' ' + t('tokCompacted') + ' ' + ctx.compacted_count + ' ' + t('of') + ' ' + ctx.branch_messages;
});

const limitLabel = computed(() => {
  const ctx = context.value;
  if (!ctx) return t('compactionBudget');
  if (ctx.limit_source === 'model') return t('compactionBudgetModelWindow');
  if (ctx.limit_source === 'env') return t('compactionBudgetEnv');
  return t('compactionBudgetSettings');
});

const modelWindowLabel = computed(() => {
  const ctx = context.value;
  if (!ctx) return '—';
  if (ctx.model_limit_tokens > 0) return fmt(ctx.model_limit_tokens) + ' tok · ' + (ctx.model || t('modelLower'));
  return t('providerDidNotReport');
});

const thinkingLabel = computed(() => {
  const selected = session.value;
  if (!selected?.model) return t('unsupported');
  const model = availableModels.value.find(
    (item) => item.provider === selected.provider && item.id === selected.model,
  );
  const modes = Array.isArray(model?.thinking_modes) ? model.thinking_modes : [];
  const chosen = (Array.isArray(selected.thinking_by_model) ? selected.thinking_by_model : []).find(
    (choice) => choice.model === model?.id,
  )?.mode;
  if (chosen && modes.includes(chosen)) return chosen;
  return modes[0] || t('unsupported');
});

function fmt(n: number | undefined): string {
  return Math.round(n || 0).toLocaleString(locale.value);
}
</script>

<template>
  <div class="pane-scroll ctx-pane">
    <div class="ctx-title-row">
      <strong>{{ t('contextPrefix') }} {{ session?.title }}</strong>
      <span
        class="mono"
        :title="
          context?.measured_tokens
            ? t('lastProviderRequestMeasurement')
            : t('nextRequestEstimateNotMeasured')
        "
      >
        {{ headerLabel }} · {{ percentLabel }}
      </span>
    </div>
    <div
      class="ctx-bar"
      role="progressbar"
      :aria-valuenow="Math.round(percent)"
      aria-valuemin="0"
      aria-valuemax="100"
      :aria-label="t('contextUsage') + ' ' + percentLabel"
    >
      <div :style="barStyle" />
    </div>
    <table class="kv mono">
      <tr>
        <td>{{ t('lastRequestMeasured') }}</td>
        <td>{{ measuredLabel }}</td>
      </tr>
      <tr>
        <td>{{ t('nextRequestEstimateIncludingDraft') }}</td>
        <td>~{{ fmt(context?.forecast_tokens) }} tok</td>
      </tr>
      <tr>
        <td>{{ t('historyAndReserveEstimate') }}</td>
        <td>~{{ fmt(context?.estimated_tokens) }} tok</td>
      </tr>
      <tr>
        <td>System + SKILL.md</td>
        <td>{{ fmt(context?.system_tokens) }} tok</td>
      </tr>
      <tr v-if="pendingTokens.skills">
        <td>{{ t('draftSkillsFullSKILLMd') }}</td>
        <td>{{ fmt(pendingTokens.skills) }} tok</td>
      </tr>
      <tr v-if="pendingTokens.references">
        <td>{{ t('draftReferencesFilesFoldersSessions') }}</td>
        <td>{{ fmt(pendingTokens.references) }} tok</td>
      </tr>
      <tr v-if="pendingTokens.texts">
        <td>{{ t('draftTextAttachments') }}</td>
        <td>{{ fmt(pendingTokens.texts) }} tok</td>
      </tr>
      <tr>
        <td>Tools + MCP schemas</td>
        <td>{{ fmt(context?.tools_tokens) }} tok</td>
      </tr>
      <tr>
        <td>{{ t('recentHistoryInModel') }}</td>
        <td>{{ fmt(context?.history_tokens) }} tok</td>
      </tr>
      <tr>
        <td>{{ t('compactionSummary') }}</td>
        <td>{{ compactedLabel }}</td>
      </tr>
      <tr>
        <td>{{ t('responseReserve') }}</td>
        <td>{{ fmt(context?.reserve_tokens) }} tok</td>
      </tr>
      <tr>
        <td>{{ t('modelContextWindow') }}</td>
        <td>{{ modelWindowLabel }}</td>
      </tr>
      <tr>
        <td>{{ limitLabel }}</td>
        <td>{{ fmt(context?.limit_tokens) }} tok</td>
      </tr>
      <tr>
        <td>{{ t('remainingBudget') }}</td>
        <td>{{ fmt(context?.available_tokens) }} tok</td>
      </tr>
      <tr>
        <td>{{ t('chatModel') }}</td>
        <td>{{ session?.model || t('unselected') }} · {{ session?.provider || '—' }}</td>
      </tr>
      <tr>
        <td>Thinking</td>
        <td>{{ thinkingLabel }}</td>
      </tr>
    </table>
    <p class="ctx-note">
      {{ t('theMeterUsesTheSelectedModel') }}
    </p>
    <details v-if="extraBlocks.length" class="thinking-block" style="margin-top: 12px">
      <summary>
        <span>{{ t('contextPortBlocks') }}</span>
        <span class="mono">{{ fmt(extraBlocksTokens) }} tok</span>
      </summary>
      <div v-for="block in extraBlocks" :key="block.id" style="margin-top: 10px">
        <div class="mono">
          <strong>{{ block.title }}</strong>
          <span style="color: var(--ds-text-dim)"> · {{ block.source }}</span>
        </div>
        <div class="thinking-body" style="white-space: pre-wrap">{{ block.content }}</div>
      </div>
    </details>
    <details v-if="context?.system_prompt" class="thinking-block" style="margin-top: 12px">
      <summary>
        <span>{{ t('assembledSystemPromptIncludingBasePrompt') }}</span>
        <span class="mono">{{ fmt(context.system_prompt.length) }} {{ t('charsPrefix') }} {{ fmt(context.system_tokens) }} tok</span>
      </summary>
      <div class="thinking-body" style="white-space: pre-wrap">{{ context.system_prompt }}</div>
    </details>
    <details v-if="context?.summary" class="thinking-block" style="margin-top: 12px">
      <summary>
        <span>{{ t('compactedContextSummary') }}</span>
        <span class="mono">{{ context.summary.length }} {{ t('chars') }}</span>
      </summary>
      <div class="thinking-body">{{ context.summary }}</div>
    </details>
    <div class="ctx-actions">
      <CatButton variant="primary" size="sm" @click="workspace.compactSession(sessionId)">{{ t('compactContext') }}</CatButton>
      <CatButton variant="secondary" size="sm" @click="workspace.openBranchesModal()">
        <CatIcon name="branch" :size="13" />
        {{ t('conversationBranchesAltB') }}
      </CatButton>
    </div>
  </div>
</template>
