<script setup lang="ts">
import { useId } from 'vue';

const props = withDefaults(
  defineProps<{
    label?: string;
    description?: string;
    disabled?: boolean;
    size?: 'sm' | 'md';
    tone?: 'accent' | 'ok';
    ariaLabel?: string;
  }>(),
  {
    label: '',
    description: '',
    disabled: false,
    size: 'md',
    tone: 'accent',
    ariaLabel: '',
  },
);

const model = defineModel<boolean>({ required: true });
const id = useId();
</script>

<template>
  <label
    :for="id"
    class="cat-checkbox"
    :class="[
      `cat-checkbox--${size}`,
      `cat-checkbox--${tone}`,
      {
        'is-checked': model,
        'is-disabled': disabled,
        'is-bare': !label && !description && !$slots.default,
        'has-desc': !!description,
      },
    ]"
  >
    <input
      :id="id"
      v-model="model"
      type="checkbox"
      class="cat-checkbox__native"
      :disabled="disabled"
      :aria-label="ariaLabel || undefined"
    />
    <span class="cat-checkbox__box" aria-hidden="true">
      <svg
        class="cat-checkbox__mark"
        viewBox="0 0 12 12"
        fill="none"
        stroke="currentColor"
        stroke-width="2.1"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="M2.3 6.3 4.9 8.9 9.7 3.3" />
      </svg>
    </span>
    <span v-if="label || description || $slots.default" class="cat-checkbox__copy">
      <span v-if="label || $slots.default" class="cat-checkbox__label">
        <slot>{{ label }}</slot>
      </span>
      <span v-if="description" class="cat-checkbox__desc">{{ description }}</span>
    </span>
  </label>
</template>

<style scoped>
.cat-checkbox {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  user-select: none;
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  line-height: 1.35;
}

.cat-checkbox.has-desc {
  align-items: flex-start;
}

.cat-checkbox--sm {
  gap: 6px;
  font-size: var(--ds-text-xs);
  line-height: 1.25;
}

.cat-checkbox.is-bare {
  gap: 0;
}

.cat-checkbox.is-disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.cat-checkbox__native {
  position: absolute;
  opacity: 0;
  width: 1px;
  height: 1px;
  margin: 0;
  pointer-events: none;
}

.cat-checkbox__box {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex: none;
  border-radius: 5px;
  border: 1.5px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-accent-fg);
  box-shadow: 0 1px 1.5px rgba(0, 0, 0, 0.08);
  transition:
    background-color 140ms var(--ds-ease),
    border-color 140ms var(--ds-ease),
    box-shadow 140ms var(--ds-ease),
    transform 100ms var(--ds-ease);
}

.cat-checkbox.has-desc .cat-checkbox__box {
  margin-top: 2px;
}

.cat-checkbox--sm .cat-checkbox__box {
  width: 14px;
  height: 14px;
  border-radius: 4px;
}

.cat-checkbox--sm.has-desc .cat-checkbox__box {
  margin-top: 1px;
}

.cat-checkbox:hover:not(.is-disabled) .cat-checkbox__box {
  border-color: var(--ds-accent);
  background: var(--ds-accent-soft);
}

.cat-checkbox--ok:hover:not(.is-disabled) .cat-checkbox__box {
  border-color: var(--ds-ok);
  background: var(--ds-ok-soft);
}

.cat-checkbox:active:not(.is-disabled) .cat-checkbox__box {
  transform: scale(0.92);
}

.cat-checkbox__native:focus-visible + .cat-checkbox__box {
  outline: 2px solid var(--ds-border-focus);
  outline-offset: 2px;
}

.cat-checkbox.is-checked .cat-checkbox__box {
  border-color: var(--ds-accent);
  background: var(--ds-accent);
  color: var(--ds-accent-fg);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14);
}

.cat-checkbox--ok.is-checked .cat-checkbox__box {
  border-color: var(--ds-ok);
  background: var(--ds-ok);
  color: var(--ds-ok-fg);
}

.cat-checkbox.is-checked:hover:not(.is-disabled) .cat-checkbox__box {
  border-color: var(--ds-accent-hover);
  background: var(--ds-accent-hover);
}

.cat-checkbox--ok.is-checked:hover:not(.is-disabled) .cat-checkbox__box {
  border-color: var(--ds-ok);
  background: var(--ds-ok);
  filter: brightness(1.06);
}

.cat-checkbox__mark {
  width: 10px;
  height: 10px;
  opacity: 0;
  transform: scale(0.55);
  transition:
    opacity 120ms var(--ds-ease),
    transform 160ms cubic-bezier(0.34, 1.56, 0.64, 1);
}

.cat-checkbox--sm .cat-checkbox__mark {
  width: 9px;
  height: 9px;
}

.cat-checkbox.is-checked .cat-checkbox__mark {
  opacity: 1;
  transform: scale(1);
}

.cat-checkbox__copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.cat-checkbox__label {
  color: inherit;
}

.cat-checkbox__desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: 1.4;
}

@media (prefers-reduced-motion: reduce) {
  .cat-checkbox__box,
  .cat-checkbox__mark {
    transition: none;
  }
}
</style>
