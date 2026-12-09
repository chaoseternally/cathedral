<script setup lang="ts">
/**
 * Read-only viewer of one resolved `@` reference. It shows exactly the block
 * the provider receives: a file body, a bounded directory tree with its
 * omission notices, or another session's metadata + original request + latest
 * exchange. The content comes from the daemon's resolver, so a missing or
 * inaccessible target is reported instead of guessed.
 */
import { computed, ref, watch } from 'vue';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import type { ContextRefPayload, ReferenceSnapshot } from '../types';
import { CatButton, CatIcon, CatModal } from '../ui';

const props = withDefaults(
  defineProps<{
    open: boolean;
    /** Session whose workspace the reference is resolved against. */
    sessionId: string;
    kind?: ContextRefPayload['kind'];
    target?: string;
    label?: string;
    /** A snapshot already stored on a finished message wins over a new read. */
    snapshot?: ReferenceSnapshot | null;
  }>(),
  { kind: 'file', target: '', label: '', snapshot: null },
);

const emit = defineEmits<{ (e: 'close'): void }>();

const resolved = ref<ReferenceSnapshot | null>(null);
const loading = ref(false);
const failed = ref('');

const current = computed(() => props.snapshot || resolved.value);
const status = computed(() => current.value?.status || '');
const title = computed(() => props.label || props.target || 'Ссылка');
const kindLabel = computed(() =>
  props.kind === 'dir' ? 'папка' : props.kind === 'session' ? 'сессия' : 'файл',
);
const body = computed(() => current.value?.content || '');
const missing = computed(() => status.value === 'missing');

async function load() {
  if (!props.open || props.snapshot) return;
  if (!props.target || !props.sessionId) return;
  loading.value = true;
  failed.value = '';
  resolved.value = null;
  try {
    const res = await api.resolveReferences(props.sessionId, [
      { kind: props.kind, target: props.target },
    ]);
    resolved.value = res.references?.[0] || null;
  } catch (err) {
    failed.value = 'Не удалось прочитать ссылку: ' + errorMessage(err);
  } finally {
    loading.value = false;
  }
}

watch(() => [props.open, props.target, props.kind, props.snapshot], load, { immediate: true });
</script>

<template>
  <CatModal :open="open" :title="title" :subtitle="kindLabel" size="lg" @close="emit('close')">
    <div class="ref-viewer" aria-label="Контекст ссылки">
      <div class="ref-viewer-meta">
        <span class="ref-viewer-kind mono">{{ kindLabel }}</span>
        <span class="ref-viewer-target mono" :title="target">{{ target }}</span>
        <span v-if="status" class="ref-viewer-status" :class="{ missing }">{{ status }}</span>
      </div>
      <p v-if="loading" class="ref-viewer-note">Загрузка…</p>
      <p v-else-if="failed" class="ref-viewer-note danger">{{ failed }}</p>
      <p v-else-if="missing" class="ref-viewer-note danger">
        Цель недоступна: файл, папка или сессия удалены, перемещены или лежат вне
        рабочей области. Отправка сообщения всё равно пройдёт — модель получит
        явную пометку об этом.
      </p>
      <pre v-else class="ref-viewer-body mono">{{ body }}</pre>
    </div>
    <template #footer>
      <CatButton variant="ghost" size="xs" @click="emit('close')">
        <CatIcon name="close" :size="12" />
        Закрыть
      </CatButton>
    </template>
  </CatModal>
</template>

<style scoped>
.ref-viewer {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}

.ref-viewer-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.ref-viewer-kind,
.ref-viewer-status {
  flex: none;
  padding: 1px 6px;
  border: 1px solid var(--ds-border);
  border-radius: 4px;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.ref-viewer-status.missing {
  border-color: var(--ds-err);
  color: var(--ds-err);
}

.ref-viewer-target {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}

.ref-viewer-note {
  margin: 0;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-sm);
}

.ref-viewer-note.danger {
  color: var(--ds-err);
}

.ref-viewer-body {
  margin: 0;
  max-height: 52vh;
  overflow: auto;
  padding: 10px;
  border: 1px solid var(--ds-border);
  border-radius: 6px;
  background: var(--ds-bg-inset);
  font-size: var(--ds-text-xs);
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
