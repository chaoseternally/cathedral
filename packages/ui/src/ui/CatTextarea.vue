<script setup lang="ts">
import { computed, useId } from 'vue';

const props = withDefaults(
  defineProps<{
    label?: string;
    placeholder?: string;
    hint?: string;
    error?: string;
    rows?: number;
    mono?: boolean;
    disabled?: boolean;
    spellcheck?: boolean;
    inputId?: string;
    ariaDescribedby?: string;
  }>(),
  {
    label: '',
    placeholder: '',
    hint: '',
    error: '',
    rows: 4,
    mono: false,
    disabled: false,
    spellcheck: false,
    inputId: '',
    ariaDescribedby: '',
  },
);

const model = defineModel<string>({ required: true });

const fallbackId = useId();
const id = computed(() => props.inputId || fallbackId);
const describedBy = computed(() => {
  const parts: string[] = [];
  if (props.ariaDescribedby) parts.push(props.ariaDescribedby);
  if (props.error || props.hint) parts.push(`${id.value}-msg`);
  return parts.length ? parts.join(' ') : undefined;
});
</script>

<template>
  <div class="cat-field" :class="{ 'is-disabled': disabled, 'has-error': !!error }">
    <label v-if="label" :for="id" class="cat-field__label">{{ label }}</label>
    <textarea
      :id="id"
      class="cat-textarea"
      :class="{ 'ds-mono': mono }"
      :rows="rows"
      :value="model"
      :placeholder="placeholder"
      :disabled="disabled"
      :aria-invalid="!!error || undefined"
      :aria-describedby="describedBy"
      :spellcheck="spellcheck"
      autocomplete="off"
      autocapitalize="off"
      @input="model = ($event.target as HTMLTextAreaElement).value"
    />
    <p v-if="error" :id="`${id}-msg`" class="cat-field__error">{{ error }}</p>
    <p v-else-if="hint" :id="`${id}-msg`" class="cat-field__hint">{{ hint }}</p>
  </div>
</template>

<style scoped>
.cat-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}

.cat-field__label {
  font-size: var(--ds-text-xs);
  font-weight: 500;
  color: var(--ds-text-dim);
}

.cat-textarea {
  width: 100%;
  padding: 9px 11px;
  border-radius: var(--ds-radius-md);
  border: 1px solid transparent;
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-family: var(--ds-font-sans);
  font-size: var(--ds-text-base);
  line-height: var(--ds-leading-normal);
  resize: none;
  outline: none;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-textarea.ds-mono {
  font-family: var(--ds-font-mono);
  font-size: var(--ds-text-sm);
}

.cat-textarea::placeholder {
  color: var(--ds-text-dim);
}

.cat-textarea:hover:not(:disabled) {
  border-color: var(--ds-border-subtle);
  background: var(--ds-bg-hover);
}

.cat-textarea:focus {
  border-color: var(--ds-border-focus);
  background: var(--ds-bg);
}

.cat-textarea:focus-visible {
  outline: none;
}

.has-error .cat-textarea {
  border-color: var(--ds-err);
}

.cat-textarea:disabled {
  opacity: 0.55;
  background: var(--ds-bg-panel);
  cursor: not-allowed;
  resize: none;
}

.cat-field__hint {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.cat-field__error {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-err);
}
</style>
