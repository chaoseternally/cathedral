<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { api } from '../../api';
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import { CatButton, CatInput, CatSwitch, CatTextarea } from '../../ui';

const workspace = useWorkspace();
const {
  activeProject,
  compactionConfig,
  selectedModelLimit,
  selectedModelKey,
  compactEnabled,
  compactLimit,
  compactPercent,
  compactKeep,
  compactReserve,
  compactModelKey,
  compactThinking,
  compactionModelOptions,
  compactionThinkingOptions,
  projectInstructions,
  globalSystemPrompt,
  compactStatus,
  saveCompaction,
  refreshContextsForLoaded,
  fmtTokenCount,
} = workspace;

const projectSystemPrompt = ref(activeProject.value?.system_prompt ?? '');
const projectPromptSaving = ref(false);
const projectPromptStatus = ref('');

watch(
  () => [activeProject.value?.id, activeProject.value?.system_prompt] as const,
  ([, prompt]) => {
    projectSystemPrompt.value = prompt ?? '';
    projectPromptStatus.value = '';
  },
);

async function saveProjectPrompt() {
  const project = activeProject.value;
  if (!project) return;
  projectPromptSaving.value = true;
  projectPromptStatus.value = '';
  try {
    const res = await api.saveProjectSystemPrompt(project.id, projectSystemPrompt.value);
    project.system_prompt = res.system_prompt;
    projectSystemPrompt.value = res.system_prompt;
    projectPromptStatus.value = t('savedAppliesToNewTurns');
    await refreshContextsForLoaded();
  } catch (err) {
    projectPromptStatus.value = t('saveFailed') + ' ' + (err instanceof Error ? err.message : String(err));
  } finally {
    projectPromptSaving.value = false;
  }
}

const budgetLabel = computed(() =>
  selectedModelLimit.value > 0
    ? fmtTokenCount(selectedModelLimit.value) + ' ' + t('modelWindow')
    : Math.round(compactionConfig.value.limit_tokens / 1000) + t('kFallbackLimit'),
);
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('contextAndCompaction') }}</h3>
      <p class="settings-sub">{{ t('sqliteStoresTheTokenLimitAnd') }}</p>
    </div>
  </div>

  <div v-if="compactionConfig.env_override" class="settings-callout-note">
    <strong>{{ t('environmentOverride') }}</strong>
    <span class="mono">
      CATHEDRAL_CONTEXT_LIMIT / CATHEDRAL_AUTOCOMPACT_RATIO / CATHEDRAL_AUTOCOMPACT_ENABLED /
      CATHEDRAL_COMPACT_KEEP_MESSAGES / CATHEDRAL_COMPACTION_RESERVE / CATHEDRAL_PROJECT_INSTRUCTIONS
    </span>
  </div>

  <div class="ctx-rows">
    <div v-if="selectedModelLimit > 0" class="ctx-row">
      <div class="ctx-row-copy">
        <span class="ctx-row-label">{{ t('selectedModelContextWindow') }}</span>
      </div>
      <strong class="mono ctx-row-stat">{{ fmtTokenCount(selectedModelLimit) }} {{ t('tokensLong') }}</strong>
    </div>
    <div v-else-if="selectedModelKey" class="ctx-row">
      <div class="ctx-row-copy">
        <span class="ctx-row-label">{{ t('modelContextWindow') }}</span>
      </div>
      <span class="ctx-row-dim">{{ t('providerDidNotReportALimit') }}</span>
    </div>

    <CatSwitch
      v-model="compactEnabled"
      :label="t('autoCompaction')"
      :description="t('compactTheActiveBranchAtThe')"
    />

    <CatSwitch
      v-model="projectInstructions"
      :label="t('loadProjectInstructionsAutomaticallyAGENTSMd')"
      :description="t('includeInstructionsFromTheWorkspaceRoot')"
    />

    <div class="ctx-row">
      <span class="ctx-row-label">{{ t('fallbackContextLimit') }}</span>
      <div class="ctx-row-control">
        <CatInput
          :model-value="compactLimit"
          type="number"
          size="sm"
          mono
          :suffix="t('tokens')"
          :aria-label="t('fallbackContextLimit')"
          :min="1000"
          :max="2000000"
          :step="1000"
          @update:model-value="(value) => (compactLimit = Number(value))"
        />
      </div>
    </div>

    <div class="ctx-row">
      <span class="ctx-row-label">{{ t('autoCompactionThreshold') }}</span>
      <div class="ctx-row-control">
        <CatInput
          :model-value="compactPercent"
          type="number"
          size="sm"
          mono
          suffix="%"
          :aria-label="t('autoCompactionThreshold')"
          :min="1"
          :max="100"
          :step="5"
          @update:model-value="(value) => (compactPercent = Number(value))"
        />
      </div>
    </div>

    <div class="ctx-row">
      <span class="ctx-row-label">{{ t('recentMessagesKeptVerbatim') }}</span>
      <div class="ctx-row-control">
        <CatInput
          :model-value="compactKeep"
          type="number"
          size="sm"
          mono
          :suffix="t('msgs')"
          :aria-label="t('recentMessagesKeptVerbatim')"
          :min="2"
          :max="40"
          :step="1"
          @update:model-value="(value) => (compactKeep = Number(value))"
        />
      </div>
    </div>

    <div class="ctx-row">
      <span class="ctx-row-label">{{ t('responseReserve') }}</span>
      <div class="ctx-row-control">
        <CatInput
          :model-value="compactReserve"
          type="number"
          size="sm"
          mono
          :suffix="t('tokens')"
          :aria-label="t('responseReserve')"
          :min="0"
          :max="1000000"
          :step="256"
          @update:model-value="(value) => (compactReserve = Number(value))"
        />
      </div>
    </div>

    <div class="ctx-row">
      <div class="ctx-row-copy">
        <span class="ctx-row-label">{{ t('compactionModel') }}</span>
        <span class="ctx-row-dim">{{ t('compactionModelDescription') }}</span>
      </div>
      <div class="ctx-row-control-wide">
        <SelectMenu
          v-model="compactModelKey"
          :options="compactionModelOptions"
          :placeholder="t('compactionModelUseSession')"
          :search-placeholder="t('searchByModelOrProvider')"
          :title="t('compactionModel')"
        />
      </div>
    </div>

    <div v-if="compactionThinkingOptions.length > 0" class="ctx-row">
      <span class="ctx-row-label">{{ t('compactionThinking') }}</span>
      <div class="ctx-row-control-wide">
        <SelectMenu
          v-model="compactThinking"
          :options="compactionThinkingOptions"
          :placeholder="t('defaultThinkingAuto')"
          :title="t('compactionThinking')"
          :searchable="false"
        />
      </div>
    </div>
  </div>

  <div class="ctx-prompts">
    <CatTextarea
      v-model="globalSystemPrompt"
      size="sm"
      :rows="3"
      :label="t('globalSystemPrompt')"
      :placeholder="t('globalSystemPromptPlaceholder')"
    />
  </div>

  <div class="ctx-footer">
    <CatButton variant="primary" size="sm" @click="saveCompaction">{{ t('save') }}</CatButton>
    <span v-if="compactStatus" class="ctx-status">{{ compactStatus }}</span>
    <span v-else class="ctx-summary mono">
      {{ budgetLabel }} · {{ Math.round(compactionConfig.autocompact_ratio * 100) }}{{ t('recent') }}
      {{ compactionConfig.keep_recent_messages }} {{ t('reserve') }} {{ compactionConfig.reserve_tokens }}
    </span>
  </div>

  <div v-if="activeProject" class="ctx-project-prompt">
    <CatTextarea
      v-model="projectSystemPrompt"
      size="sm"
      :rows="3"
      :label="`${t('projectSystemPrompt')} (${activeProject.name})`"
      :placeholder="t('projectSystemPromptPlaceholder')"
    />
    <div class="ctx-footer">
      <CatButton variant="secondary" size="sm" :disabled="projectPromptSaving" @click="saveProjectPrompt">
        {{ t('saveProjectPrompt') }}
      </CatButton>
      <span v-if="projectPromptStatus" class="ctx-status">{{ projectPromptStatus }}</span>
    </div>
  </div>
</template>

<style scoped>
.ctx-rows {
  display: flex;
  flex-direction: column;
}

.ctx-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 10px 0;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.ctx-row:last-child {
  border-bottom: 0;
}

.ctx-row-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.ctx-row-label {
  font-size: var(--ds-text-sm);
  font-weight: 500;
  color: var(--ds-text);
}

.ctx-row-stat {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.ctx-row-dim {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.ctx-row-control {
  width: 152px;
  flex: none;
}

.ctx-row-control-wide {
  width: 260px;
  max-width: 100%;
  flex: none;
}

.ctx-prompts,
.ctx-project-prompt {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-top: 14px;
  border-top: 1px solid var(--ds-border-subtle);
}

.ctx-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.ctx-status {
  font-size: var(--ds-text-xs);
  color: var(--ds-ok);
}

.ctx-summary {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}
</style>
