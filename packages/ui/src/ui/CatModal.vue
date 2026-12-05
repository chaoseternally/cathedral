<script setup lang="ts">
import { ref, watch } from 'vue';
import CatButton from './CatButton.vue';
import CatIcon from './CatIcon.vue';

const props = withDefaults(
  defineProps<{
    open: boolean;
    title: string;
    subtitle?: string;
    size?: 'sm' | 'md' | 'lg';
    theme?: string;
  }>(),
  {
    subtitle: '',
    size: 'md',
    theme: '',
  },
);

const emit = defineEmits<{
  (e: 'close'): void;
}>();

const dialogEl = ref<HTMLDialogElement | null>(null);

watch(
  () => props.open,
  (isOpen) => {
    const el = dialogEl.value;
    if (!el) return;
    if (isOpen && !el.open) el.showModal();
    else if (!isOpen && el.open) el.close();
  },
  { flush: 'post' },
);

function onBackdropClick(event: MouseEvent) {
  if (event.target === dialogEl.value) emit('close');
}
</script>

<template>
  <dialog
    ref="dialogEl"
    class="cat-modal ds-scope"
    :class="`cat-modal--${size}`"
    :data-ds-theme="theme || undefined"
    @cancel.prevent="emit('close')"
    @click="onBackdropClick"
  >
    <div class="cat-modal__head">
      <div class="cat-modal__titles">
        <h3 class="cat-modal__title">{{ title }}</h3>
        <p v-if="subtitle" class="cat-modal__sub">{{ subtitle }}</p>
      </div>
      <CatButton variant="ghost" size="xs" icon-only aria-label="Закрыть" @click="emit('close')">
        <CatIcon name="close" :size="14" />
      </CatButton>
    </div>
    <div class="cat-modal__body">
      <slot />
    </div>
    <div v-if="$slots.footer" class="cat-modal__foot">
      <slot name="footer" />
    </div>
  </dialog>
</template>

<style scoped>
.cat-modal {
  padding: 0;
  border-radius: var(--ds-radius-xl);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-text);
  box-shadow: var(--ds-shadow-dialog);
  overflow: hidden;
  max-height: calc(100vh - 48px);
}

.cat-modal[open] {
  display: flex;
  flex-direction: column;
}

.cat-modal::backdrop {
  background: var(--ds-backdrop);
}

.cat-modal--sm {
  width: min(440px, calc(100vw - 32px));
}

.cat-modal--md {
  width: min(560px, calc(100vw - 32px));
}

.cat-modal--lg {
  width: min(740px, calc(100vw - 32px));
}

.cat-modal__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 13px 16px;
  background: var(--ds-bg-panel);
  border-bottom: 1px solid var(--ds-border);
}

.cat-modal__titles {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.cat-modal__title {
  margin: 0;
  font-size: var(--ds-text-md);
  font-weight: 600;
  color: var(--ds-text);
}

.cat-modal__sub {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.cat-modal__body {
  padding: 16px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.cat-modal__foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 16px;
  border-top: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}
</style>
