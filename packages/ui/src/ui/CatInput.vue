<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, useId } from 'vue';
import CatIcon from './CatIcon.vue';

const props = withDefaults(
  defineProps<{
    type?: 'text' | 'password' | 'search' | 'email' | 'url' | 'number';
    label?: string;
    placeholder?: string;
    hint?: string;
    error?: string;
    size?: 'sm' | 'md';
    mono?: boolean;
    suffix?: string;
    disabled?: boolean;
    clearable?: boolean;
    autocomplete?: string;
    min?: number | string;
    max?: number | string;
    step?: number | string;
  }>(),
  {
    type: 'text',
    label: '',
    placeholder: '',
    hint: '',
    error: '',
    size: 'md',
    mono: false,
    suffix: '',
    disabled: false,
    clearable: false,
    autocomplete: 'off',
    min: undefined,
    max: undefined,
    step: undefined,
  },
);

const model = defineModel<string | number>({ required: true });
const id = useId();
const revealed = ref(false);
const resolvedType = computed(() => {
  if (props.type === 'password') return revealed.value ? 'text' : 'password';
  return props.type;
});
</script>

<template>
  <div class="cat-field" :class="{ 'is-disabled': disabled, 'has-error': !!error }">
    <label v-if="label" :for="id" class="cat-field__label">{{ label }}</label>
    <div class="cat-input-shell" :class="[`cat-input-shell--${size}`]">
      <span v-if="type === 'search'" class="cat-input-shell__lead">
        <CatIcon name="search" :size="14" />
      </span>
      <input
        :id="id"
        class="cat-input-el"
        :class="{ 'ds-mono': mono, 'ds-tnum': type === 'number' }"
        :type="resolvedType"
        :value="model"
        :placeholder="placeholder"
        :disabled="disabled"
        :autocomplete="autocomplete"
        :min="min"
        :max="max"
        :step="step"
        :aria-invalid="!!error || undefined"
        :aria-describedby="error || hint ? `${id}-msg` : undefined"
        spellcheck="false"
        @input="model = ($event.target as HTMLInputElement).value"
      />
      <span v-if="suffix" class="cat-input-shell__suffix ds-mono">{{ suffix }}</span>
      <button
        v-if="clearable && model !== '' && !disabled"
        type="button"
        class="cat-input-shell__btn"
        :aria-label="t('clear')"
        @click="model = ''"
      >
        <CatIcon name="close" :size="13" />
      </button>
      <button
        v-if="type === 'password' && !disabled"
        type="button"
        class="cat-input-shell__btn"
        :aria-label="revealed ? t('hideValue') : t('showValue')"
        @click="revealed = !revealed"
      >
        <CatIcon :name="revealed ? 'eye-off' : 'eye'" :size="14" />
      </button>
    </div>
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

.cat-input-shell {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 0 9px;
  border-radius: var(--ds-radius-md);
  border: 1px solid transparent;
  background: var(--ds-bg-panel);
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-input-shell--sm {
  height: var(--ds-ctrl-sm);
  font-size: var(--ds-text-sm);
}

.cat-input-shell--md {
  height: var(--ds-ctrl-md);
  font-size: var(--ds-text-base);
}

.cat-input-shell:hover:not(.is-disabled) {
  border-color: var(--ds-border-subtle);
  background: var(--ds-bg-hover);
}

.cat-input-shell:focus-within {
  border-color: var(--ds-border-focus);
  background: var(--ds-bg);
}

.has-error .cat-input-shell {
  border-color: var(--ds-err);
}

.is-disabled .cat-input-shell {
  opacity: 0.55;
  background: var(--ds-bg-panel);
  cursor: not-allowed;
}

.cat-input-shell__lead {
  display: inline-flex;
  color: var(--ds-text-dim);
  flex: none;
}

.cat-input-el {
  flex: 1;
  min-width: 0;
  height: 100%;
  border: 0;
  background: transparent;
  color: var(--ds-text);
  font: inherit;
  outline: none;
}

.cat-input-el:focus-visible {
  outline: none;
}

.cat-input-el::placeholder {
  color: var(--ds-text-dim);
}

.cat-input-el:disabled {
  cursor: not-allowed;
}

.cat-input-el[type="number"] {
  -moz-appearance: textfield;
  appearance: textfield;
}

.cat-input-el[type="number"]::-webkit-inner-spin-button,
.cat-input-el[type="number"]::-webkit-outer-spin-button {
  -webkit-appearance: none;
  margin: 0;
}

.cat-input-shell__suffix {
  flex: none;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  user-select: none;
}

.cat-input-shell__btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-dim);
  cursor: pointer;
  flex: none;
}

.cat-input-shell__btn:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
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
