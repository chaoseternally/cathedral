<script setup lang="ts">
import { t } from '../i18n/index.ts';
/**
 * Read-only viewer for one activated skill: name, source badge, the SKILL.md
 * location, its description and the complete rendered body the model receives.
 * The body comes from the message snapshot when there is one, otherwise from
 * the `cathedral-skills` plugin route
 * (`GET /api/plugins/cathedral-skills/api/skills/:name`); it is never
 * truncated. The renderer is the composer's own zero-dependency Markdown one.
 */
import { computed, ref, watch } from 'vue';
import { api } from '../api';
import { renderMarkdown } from '../markdown';
import type { SkillDetail } from '../types';
import { CatButton, CatIcon, CatModal } from '../ui';

const props = withDefaults(
  defineProps<{
    open: boolean;
    name: string;
    /** Known metadata, so the header renders before the body arrives. */
    description?: string;
    source?: string;
    location?: string;
    /**
     * Snapshotted body of a finished turn. When present it wins over the live
     * file: history shows exactly what the provider received, even if the skill
     * on disk was edited or deleted since.
     */
    content?: string;
  }>(),
  { description: '', source: '', location: '', content: '' },
);

const emit = defineEmits<{ (e: 'close'): void }>();

const detail = ref<SkillDetail | null>(null);
const loading = ref(false);
const failed = ref('');

const title = computed(() => detail.value?.name || props.name);
const source = computed(() => detail.value?.source || props.source);
const location = computed(() => detail.value?.location || props.location);
const description = computed(() => detail.value?.description || props.description);
const body = computed(() => props.content || detail.value?.content || '');
const rendered = computed(() => (body.value ? renderMarkdown(body.value) : ''));

async function load() {
  if (!props.open || !props.name || props.content) return;
  loading.value = true;
  failed.value = '';
  detail.value = null;
  try {
    detail.value = await api.skill(props.name);
  } catch {
    failed.value = t('couldNotReadSkillItMay');
  } finally {
    loading.value = false;
  }
}

watch(() => [props.open, props.name, props.content], load, { immediate: true });
</script>

<template>
  <CatModal :open="open" :title="title" :subtitle="description" size="lg" @close="emit('close')">
    <div class="skill-viewer" :aria-label="t('skill')">
      <div class="skill-viewer-meta">
        <span v-if="source" class="skill-viewer-source mono">{{ source }}</span>
        <span v-if="location" class="skill-viewer-path mono" :title="location">{{ location }}</span>
      </div>
      <p v-if="loading" class="skill-viewer-note">{{ t('loading') }}</p>
      <p v-else-if="failed" class="skill-viewer-note danger">{{ failed }}</p>
      <div v-else class="skill-viewer-body" v-html="rendered" />
    </div>
    <template #footer>
      <CatButton variant="ghost" size="xs" @click="emit('close')">
        <CatIcon name="close" :size="12" />
        {{ t('close') }}
      </CatButton>
    </template>
  </CatModal>
</template>

<style scoped>
.skill-viewer {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}

.skill-viewer-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.skill-viewer-source {
  flex: none;
  padding: 1px 6px;
  border: 1px solid var(--ds-border);
  border-radius: 4px;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.skill-viewer-path {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}

.skill-viewer-note {
  margin: 0;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-sm);
}

.skill-viewer-note.danger {
  color: var(--ds-err);
}

.skill-viewer-body {
  max-height: min(60vh, 520px);
  overflow: auto;
  padding: 10px 12px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  line-height: 1.55;
}

.skill-viewer-body :deep(pre) {
  overflow: auto;
  margin: 8px 0;
}
</style>
