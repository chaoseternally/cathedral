<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../../context';
import { CatButton, CatInput, CatSwitch } from '../../ui';

const workspace = useWorkspace();
const {
  compactionConfig,
  selectedModelLimit,
  selectedModelKey,
  compactEnabled,
  compactLimit,
  compactPercent,
  compactKeep,
  compactReserve,
  projectInstructions,
  compactStatus,
  saveCompaction,
  fmtTokenCount,
} = workspace;

const budgetLabel = computed(() =>
  selectedModelLimit.value > 0
    ? fmtTokenCount(selectedModelLimit.value) + ' (окно модели)'
    : Math.round(compactionConfig.value.limit_tokens / 1000) + 'k (запасной лимит)',
);
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Контекст и компактинг</h3>
      <p class="settings-sub">Лимит токенов и порог авто-сжатия хранятся в SQLite и переживают перезапуск демона.</p>
    </div>
  </div>

  <div v-if="compactionConfig.env_override" class="settings-callout-note">
    <strong>Переопределено через env:</strong>
    <span class="mono">
      CATHEDRAL_CONTEXT_LIMIT / CATHEDRAL_AUTOCOMPACT_RATIO / CATHEDRAL_AUTOCOMPACT_ENABLED /
      CATHEDRAL_COMPACT_KEEP_MESSAGES / CATHEDRAL_COMPACTION_RESERVE / CATHEDRAL_PROJECT_INSTRUCTIONS
    </span>
  </div>

  <div v-if="selectedModelLimit > 0" class="settings-meta-bar">
    <span>Окно контекста выбранной модели</span>
    <strong class="mono">{{ fmtTokenCount(selectedModelLimit) }} токенов</strong>
  </div>
  <div v-else-if="selectedModelKey" class="settings-meta-bar">
    <span>Окно контекста модели</span>
    <span>Провайдер не сообщил — счётчик покажет только расход</span>
  </div>

  <div class="ctx-switches">
    <CatSwitch
      v-model="compactEnabled"
      label="Авто-компактинг"
      description="Сжимать активную ветку при достижении порога, если в ней ≥ 4 сообщений"
    />

    <CatSwitch
      v-model="projectInstructions"
      label="Автозагрузка инструкций проекта (AGENTS.md / CLAUDE.md)"
      description="Подмешивать инструкции из корня рабочей папки в системный промпт новых ходов"
    />
  </div>

  <div class="field-grid--2">
    <CatInput
      :model-value="compactLimit"
      type="number"
      size="sm"
      mono
      suffix="ток."
      label="Запасной лимит контекста"
      :min="1000"
      :max="2000000"
      :step="1000"
      @update:model-value="(value) => (compactLimit = Number(value))"
    />
    <CatInput
      :model-value="compactPercent"
      type="number"
      size="sm"
      mono
      suffix="%"
      label="Порог авто-компактинга"
      :min="1"
      :max="100"
      :step="5"
      @update:model-value="(value) => (compactPercent = Number(value))"
    />
    <CatInput
      :model-value="compactKeep"
      type="number"
      size="sm"
      mono
      suffix="сообщ."
      label="Свежих сообщений дословно"
      :min="2"
      :max="40"
      :step="1"
      @update:model-value="(value) => (compactKeep = Number(value))"
    />
    <CatInput
      :model-value="compactReserve"
      type="number"
      size="sm"
      mono
      suffix="ток."
      label="Резерв на ответ"
      :min="0"
      :max="1000000"
      :step="256"
      @update:model-value="(value) => (compactReserve = Number(value))"
    />
  </div>

  <div class="ctx-footer">
    <CatButton variant="primary" size="sm" @click="saveCompaction">Сохранить</CatButton>
    <span v-if="compactStatus" class="ctx-status">{{ compactStatus }}</span>
    <span v-else class="ctx-summary mono">
      {{ budgetLabel }} · {{ Math.round(compactionConfig.autocompact_ratio * 100) }}% · хвост
      {{ compactionConfig.keep_recent_messages }} · резерв {{ compactionConfig.reserve_tokens }}
    </span>
  </div>
</template>

<style scoped>
.ctx-switches {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ctx-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding-top: 4px;
}

.ctx-status {
  font-size: var(--ds-text-sm);
  color: var(--ds-ok);
}

.ctx-summary {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}
</style>
