<script setup lang="ts">
import { t } from '../i18n/index.ts';
/**
 * Read-only viewer for one text attachment (a converted large paste). The body
 * is monospace and never truncated; the header carries the exact size and line
 * count. Content either comes from the composer draft or is fetched from the
 * daemon for an attachment already stored on a message.
 */
import { computed, ref, watch } from 'vue';
import { CatButton, CatIcon, CatModal } from '../ui';

const props = withDefaults(
  defineProps<{
    open: boolean;
    name: string;
    content?: string;
    /** Streamed text body URL, used when the draft text is not available. */
    src?: string;
    bytes?: number;
    lines?: number;
  }>(),
  { content: '', src: '', bytes: 0, lines: 0 },
);

const emit = defineEmits<{ (e: 'close'): void }>();

const loaded = ref('');
const loading = ref(false);
const failed = ref('');

const body = computed(() => props.content || loaded.value);
const metadata = computed(() => {
  const parts: string[] = [];
  if (props.bytes > 0) parts.push(formatBytes(props.bytes));
  if (props.lines > 0) parts.push(`${props.lines} ${t('lines')}`);
  return parts.join(' · ');
});

function formatBytes(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KiB`;
  return `${bytes} B`;
}

async function load() {
  if (!props.open || props.content || !props.src) return;
  loading.value = true;
  failed.value = '';
  loaded.value = '';
  try {
    const res = await fetch(props.src);
    if (!res.ok) throw new Error(String(res.status));
    loaded.value = await res.text();
  } catch {
    failed.value = t('couldNotReadAttachmentText');
  } finally {
    loading.value = false;
  }
}

watch(() => [props.open, props.src, props.content], load, { immediate: true });
</script>

<template>
  <CatModal :open="open" :title="name" :subtitle="metadata" size="lg" @close="emit('close')">
    <pre class="text-attachment-body mono">{{ loading ? t('loading') : failed || body }}</pre>
    <template #footer>
      <CatButton variant="ghost" size="xs" @click="emit('close')">
        <CatIcon name="close" :size="12" />
        {{ t('close') }}
      </CatButton>
    </template>
  </CatModal>
</template>

<style scoped>
.text-attachment-body {
  margin: 0;
  max-height: min(60vh, 520px);
  overflow: auto;
  padding: 10px 12px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-size: var(--ds-text-xs);
  line-height: 1.5;
  white-space: pre;
  tab-size: 2;
}
</style>
