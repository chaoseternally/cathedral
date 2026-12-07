<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../../context';
import { CatBadge, CatButton, CatInput, CatSwitch } from '../../ui';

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
    : Math.round(compactionConfig.value.limit_tokens / 1000) + 'k (настройка)',
);
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Контекст и компактинг</h3>
      <p class="settings-sub">Лимит токенов и порог авто-сжатия хранятся в SQLite и переживают перезапуск демона.</p>
    </div>
  </div>

  <CatBadge
    v-if="compactionConfig.env_override"
    tone="warn"
    size="md"
    style="align-self: flex-start; white-space: normal; height: auto; padding: 4px 9px"
  >
    Активны env-override: CATHEDRAL_CONTEXT_LIMIT / CATHEDRAL_AUTOCOMPACT_RATIO / CATHEDRAL_AUTOCOMPACT_ENABLED /
    CATHEDRAL_COMPACT_KEEP_MESSAGES / CATHEDRAL_COMPACTION_RESERVE / CATHEDRAL_PROJECT_INSTRUCTIONS
  </CatBadge>
  <CatBadge v-if="selectedModelLimit > 0" tone="neutral" size="md" style="align-self: flex-start">
    Окно контекста выбранной модели: {{ fmtTokenCount(selectedModelLimit) }} токенов — показывается в счётчике чата
  </CatBadge>
  <CatBadge v-else-if="selectedModelKey" tone="neutral" size="md" style="align-self: flex-start">
    Провайдер не сообщил окно модели — счётчик покажет только расход
  </CatBadge>

  <CatSwitch
    v-model="compactEnabled"
    label="Авто-компактинг"
    description="Сжимать активную ветку при достижении порога, если в ней ≥ 4 сообщений"
  />

  <CatSwitch
    v-model="projectInstructions"
    label="Автозагрузка инструкций проекта (AGENTS.md / CLAUDE.md)"
    description="Подмешивать AGENTS.md и CLAUDE.md из корня рабочей папки в системный промпт новых ходов"
  />

  <div class="field-grid">
    <CatInput
      :model-value="compactLimit"
      type="number"
      size="sm"
      mono
      label="Запасной лимит контекста (токенов)"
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
      label="Порог авто-компактинга (%)"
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
      label="Резерв на ответ (токенов)"
      :min="0"
      :max="1000000"
      :step="256"
      @update:model-value="(value) => (compactReserve = Number(value))"
    />
  </div>

  <div class="card-actions">
    <CatButton variant="primary" size="sm" @click="saveCompaction">Сохранить</CatButton>
    <span v-if="compactStatus" style="margin-left: auto; font-size: 12px; color: var(--ok)">{{ compactStatus }}</span>
  </div>

  <p class="settings-sub">
    Бюджет компактинга: {{ budgetLabel }} токенов · порог
    {{ Math.round(compactionConfig.autocompact_ratio * 100) }}% · хвост
    {{ compactionConfig.keep_recent_messages }} сообщ. · резерв {{ compactionConfig.reserve_tokens }} ток. ·
    {{ compactionConfig.autocompact_enabled ? 'включён' : 'выключен' }}
  </p>
</template>
