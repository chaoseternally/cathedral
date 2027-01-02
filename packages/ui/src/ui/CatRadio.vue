<script setup lang="ts">
import { computed, useId } from 'vue';

const props = withDefaults(
  defineProps<{
    value: string;
    name?: string;
    label?: string;
    description?: string;
    disabled?: boolean;
  }>(),
  {
    name: '',
    label: '',
    description: '',
    disabled: false,
  },
);

const model = defineModel<string>({ required: true });
const id = useId();
const checked = computed(() => model.value === props.value);
</script>

<template>
  <label
    :for="id"
    class="cat-radio"
    :class="{ 'is-checked': checked, 'is-disabled': disabled, 'has-desc': !!description }"
  >
    <input
      :id="id"
      v-model="model"
      type="radio"
      class="cat-radio__native"
      :name="name || undefined"
      :value="value"
      :disabled="disabled"
    />
    <span class="cat-radio__circle" aria-hidden="true">
      <span class="cat-radio__dot" />
    </span>
    <span v-if="label || description || $slots.default" class="cat-radio__copy">
      <span v-if="label || $slots.default" class="cat-radio__label">
        <slot>{{ label }}</slot>
      </span>
      <span v-if="description" class="cat-radio__desc">{{ description }}</span>
    </span>
  </label>
</template>

<style scoped>
.cat-radio {
  position: relative;
  display: flex;
  align-items: center;
  gap: 9px;
  cursor: pointer;
  user-select: none;
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  line-height: 1.35;
}

.cat-radio.has-desc {
  align-items: flex-start;
}

.cat-radio.is-disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.cat-radio__native {
  position: absolute;
  opacity: 0;
  width: 1px;
  height: 1px;
  margin: 0;
  pointer-events: none;
}

.cat-radio__circle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex: none;
  border-radius: 50%;
  border: 1.5px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  box-shadow: 0 1px 1.5px rgba(0, 0, 0, 0.08);
  transition:
    border-color 140ms var(--ds-ease),
    background-color 140ms var(--ds-ease),
    transform 100ms var(--ds-ease);
}

.cat-radio.has-desc .cat-radio__circle {
  margin-top: 2px;
}

.cat-radio:hover:not(.is-disabled) .cat-radio__circle {
  border-color: var(--ds-accent);
  background: var(--ds-accent-soft);
}

.cat-radio:active:not(.is-disabled) .cat-radio__circle {
  transform: scale(0.92);
}

.cat-radio__native:focus-visible + .cat-radio__circle {
  outline: 2px solid var(--ds-border-focus);
  outline-offset: 2px;
}

.cat-radio.is-checked .cat-radio__circle {
  border-color: var(--ds-accent);
  background: var(--ds-accent);
}

.cat-radio__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ds-accent-fg);
  opacity: 0;
  transform: scale(0.4);
  transition:
    opacity 120ms var(--ds-ease),
    transform 160ms cubic-bezier(0.34, 1.56, 0.64, 1);
}

.cat-radio.is-checked .cat-radio__dot {
  opacity: 1;
  transform: scale(1);
}

.cat-radio__copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.cat-radio__label {
  color: inherit;
}

.cat-radio__desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: 1.4;
}

@media (prefers-reduced-motion: reduce) {
  .cat-radio__circle,
  .cat-radio__dot {
    transition: none;
  }
}
</style>
