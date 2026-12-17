<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { CatButton, CatModal } from '../ui';
import {
  REWIND_MODES,
  canRestorePrompt,
  formatPreviewChange,
  previewStatusLabel,
  previewTotals,
} from '../checkpoints';
import type { CheckpointPreview, MessageNode, RewindMode } from '../types';

const props = withDefaults(
  defineProps<{
    open: boolean;
    preview: CheckpointPreview | null;
    target: MessageNode | null;
    busy?: boolean;
    error?: string;
  }>(),
  { busy: false, error: '' },
);

const emit = defineEmits<{
  confirm: [payload: { mode: RewindMode; restorePrompt: boolean }];
  close: [];
}>();

const mode = ref<RewindMode>('both');
const restorePrompt = ref(false);

watch(
  () => props.open,
  (open) => {
    if (open) {
      mode.value = 'both';
      restorePrompt.value = false;
    }
  },
  { immediate: true },
);

const showRestorePrompt = computed(() => canRestorePrompt(props.target, mode.value));
const totals = computed(() => (props.preview ? previewTotals(props.preview) : null));

function confirm() {
  if (props.busy || !props.preview) return;
  emit('confirm', { mode: mode.value, restorePrompt: showRestorePrompt.value && restorePrompt.value });
}
</script>

<template>
  <CatModal
    :open="open"
    :title="t('rewindToThisTurn')"
    :subtitle="target ? t('filesWillBeComparedWithTheir') : undefined"
    size="md"
    @close="emit('close')"
  >
    <p v-if="error" class="rewind-error" role="alert">{{ error }}</p>
    <template v-else-if="preview && totals">
      <div v-if="preview.files.length" class="rewind-files">
        <div class="rewind-files-head mono">
          <span>{{ totals.files }} {{ t('fileS') }}</span>
          <span class="rewind-add">+{{ totals.additions }}</span>
          <span class="rewind-del">−{{ totals.deletions }}</span>
        </div>
        <ul class="rewind-file-list">
          <li v-for="file in preview.files" :key="file.path" class="rewind-file mono">
            <span class="rewind-file-path">{{ file.path }}</span>
            <span class="rewind-file-status">{{ previewStatusLabel(file.status) }}</span>
            <span class="rewind-file-change">{{ formatPreviewChange(file) }}</span>
          </li>
        </ul>
      </div>
      <p v-else class="rewind-clean">{{ t('filesMatchTheCheckpointRewindingWill') }}</p>

      <div class="rewind-modes" role="radiogroup" :aria-label="t('rewindMode')">
        <label v-for="entry in REWIND_MODES" :key="entry.mode" class="rewind-mode">
          <input v-model="mode" type="radio" name="rewind-mode" :value="entry.mode" :disabled="busy" />
          <span>
            <strong>{{ entry.label }}</strong>
            <span class="rewind-mode-hint">{{ entry.hint }}</span>
          </span>
        </label>
      </div>

      <label v-if="showRestorePrompt" class="rewind-check">
        <input v-model="restorePrompt" type="checkbox" :disabled="busy" />
        {{ t('restorePromptToInput') }}
      </label>
    </template>
    <p v-else class="rewind-clean mono">{{ t('calculatingChanges') }}</p>

    <template #footer>
      <CatButton variant="ghost" size="sm" :disabled="busy" @click="emit('close')">{{ t('cancel') }}</CatButton>
      <CatButton variant="primary" size="sm" :disabled="busy || !preview" :loading="busy" @click="confirm">
        {{ t('rewind') }}
      </CatButton>
    </template>
  </CatModal>
</template>

<style scoped>
.rewind-error {
  margin: 0;
  color: var(--ds-err-fg);
  font-size: var(--ds-text-sm);
}
.rewind-clean {
  margin: 0;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-sm);
}
.rewind-files {
  display: flex;
  flex-direction: column;
  gap: 6px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-lg);
  padding: 10px 12px;
  background: var(--ds-bg-panel);
}
.rewind-files-head {
  display: flex;
  gap: 10px;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}
.rewind-add {
  color: var(--ds-diff-add);
}
.rewind-del {
  color: var(--ds-diff-del);
}
.rewind-file-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 220px;
  overflow-y: auto;
}
.rewind-file {
  display: flex;
  align-items: baseline;
  gap: 10px;
  font-size: var(--ds-text-xs);
}
.rewind-file-path {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rewind-file-status {
  color: var(--ds-text-dim);
  white-space: nowrap;
}
.rewind-file-change {
  white-space: nowrap;
  color: var(--ds-text-dim);
}
.rewind-modes {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.rewind-mode {
  display: flex;
  gap: 8px;
  align-items: flex-start;
  cursor: pointer;
  font-size: var(--ds-text-sm);
}
.rewind-mode-hint {
  display: block;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}
.rewind-check {
  display: flex;
  gap: 8px;
  align-items: center;
  cursor: pointer;
  font-size: var(--ds-text-sm);
}
</style>
