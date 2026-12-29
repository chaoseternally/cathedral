<script setup lang="ts">
import { localizeServerMessage, t } from '../i18n/index.ts';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { BtwState } from '../btw';
import { CatButton, CatIcon } from '../ui';
import MarkdownStream from './execution/MarkdownStream.vue';

/**
 * The one-shot side-chat overlay: sits above the composer, streams the
 * answer beside the main turn, and disappears on close (Esc or the ×).
 * A new `/btw` replaces it wholesale; nothing here is persisted.
 */
const props = defineProps<{ state: BtwState }>();
const emit = defineEmits<{ close: []; cancel: [] }>();

const running = computed(() => props.state.status === 'running');
const copied = ref(false);

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault();
    emit('close');
  }
}

onMounted(() => window.addEventListener('keydown', onKeydown));
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown));

async function copyAnswer() {
  try {
    await navigator.clipboard.writeText(props.state.text);
    copied.value = true;
    window.setTimeout(() => {
      copied.value = false;
    }, 1200);
  } catch {
    copied.value = false;
  }
}
</script>

<template>
  <div class="btw-wrap">
    <section class="btw-overlay" :aria-label="t('sideQuestionBtw')">
      <header class="btw-head">
        <span class="btw-badge mono">/btw</span>
        <span class="btw-question">{{ state.question }}</span>
        <span class="btw-head-actions">
          <CatButton
            v-if="running"
            variant="danger"
            size="xs"
            :title="t('stopSideQuestion')"
            @click="emit('cancel')"
          >
            <CatIcon name="stop" :size="11" />
            {{ t('stop') }}
          </CatButton>
          <button type="button" class="btw-icon-btn" :aria-label="t('close')" :title="t('closeEsc')" @click="emit('close')">
            <CatIcon name="close" :size="13" />
          </button>
        </span>
      </header>

      <div v-if="state.tools.length" class="btw-tools">
        <span v-for="(tool, index) in state.tools" :key="tool.call_id || index" class="btw-tool mono">
          <span class="btw-tool-name">{{ tool.tool }}</span>
          <span v-if="tool.detail" class="btw-tool-detail">{{ tool.detail }}</span>
          <span class="btw-tool-status" :class="tool.status">{{ tool.status }}</span>
        </span>
      </div>

      <div class="btw-body">
        <div v-if="running && !state.text" class="btw-waiting">
          <span class="btw-spinner" aria-hidden="true" />
          <span>{{ t('thinking') }}</span>
        </div>
        <MarkdownStream v-else-if="state.text" :text="state.text" :live="running" />
        <p v-else-if="state.status === 'cancelled'" class="btw-note">{{ t('sideQuestionStopped') }}</p>
        <p v-else-if="state.status === 'done'" class="btw-note">{{ t('emptyResponse') }}</p>
        <p v-if="state.status === 'error'" class="btw-error">{{ localizeServerMessage(state.error) }}</p>
      </div>

      <footer class="btw-foot">
        <span v-if="running" class="btw-status mono">{{ t('runningAlongsideTheMainTurn') }}</span>
        <span v-else-if="state.status === 'cancelled'" class="btw-status mono">{{ t('stoppedStatus') }}</span>
        <span v-else-if="state.status === 'done'" class="btw-status mono">{{ t('doneOmittedFromHistory') }}</span>
        <span class="btw-foot-actions">
          <CatButton variant="secondary" size="xs" :disabled="!state.text" @click="copyAnswer">
            <CatIcon name="copy" :size="11" />
            {{ copied ? t('copySuccess') : t('copy') }}
          </CatButton>
          <CatButton variant="secondary" size="xs" @click="emit('close')">{{ t('close') }}</CatButton>
        </span>
      </footer>
    </section>
  </div>
</template>

<style scoped>
.btw-wrap {
  flex: none;
  padding: 0 20px;
  display: flex;
  justify-content: center;
}
.btw-overlay {
  width: 100%;
  max-width: 72ch;
  border: 1px solid var(--accent-border);
  border-radius: var(--ds-radius-lg);
  background: var(--bg-elev);
  box-shadow: var(--ds-shadow-raised);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.btw-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--border-subtle);
}
.btw-badge {
  flex: none;
  font-size: var(--ds-text-xs);
  font-weight: 500;
  color: var(--ds-accent);
  background: var(--ds-accent-soft);
  border: 0;
  border-radius: var(--ds-radius-pill);
  padding: 1px 7px;
}
.btw-question {
  flex: 1;
  min-width: 0;
  font-size: 13px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.btw-head-actions,
.btw-foot-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: none;
}
.btw-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: 1px solid transparent;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
}
.btw-icon-btn:hover {
  background: var(--bg-hover);
  color: var(--text);
}
.btw-tools {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  padding: 8px 12px 0;
}
.btw-tool {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
  background: var(--ds-bg-panel);
  border: 0;
  border-radius: var(--ds-radius-pill);
  padding: 2px 8px;
}
.btw-tool-name {
  color: var(--text);
  font-weight: 600;
}
.btw-tool-detail {
  max-width: 40ch;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.btw-tool-status.running {
  color: var(--warn);
}
.btw-tool-status.ok {
  color: var(--ok);
}
.btw-tool-status.error {
  color: var(--err);
}
.btw-body {
  max-height: 320px;
  overflow-y: auto;
  padding: 10px 14px 12px;
  font-size: 13.5px;
}
.btw-waiting {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--text-muted);
}
.btw-spinner {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  border: 2px solid var(--accent-soft);
  border-top-color: var(--accent);
  animation: btw-spin 0.8s linear infinite;
}
@keyframes btw-spin {
  to {
    transform: rotate(360deg);
  }
}
.btw-note {
  margin: 0;
  color: var(--text-muted);
}
.btw-error {
  margin: 8px 0 0;
  color: var(--err);
  white-space: pre-wrap;
}
.btw-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 7px 12px;
  border-top: 1px solid var(--border-subtle);
}
.btw-status {
  font-size: 11px;
  color: var(--text-dim);
}
</style>
