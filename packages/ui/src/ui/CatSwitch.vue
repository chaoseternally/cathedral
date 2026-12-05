<script setup lang="ts">
const props = withDefaults(
  defineProps<{
    modelValue: boolean;
    label?: string;
    description?: string;
    disabled?: boolean;
  }>(),
  {
    label: '',
    description: '',
    disabled: false,
  },
);

const emit = defineEmits<{
  (e: 'update:modelValue', value: boolean): void;
}>();

function toggle() {
  if (props.disabled) return;
  emit('update:modelValue', !props.modelValue);
}
</script>

<template>
  <button
    type="button"
    role="switch"
    class="cat-switch-row"
    :class="{ 'is-checked': modelValue, 'is-disabled': disabled, 'is-bare': !label && !description }"
    :aria-checked="modelValue"
    :disabled="disabled"
    @click="toggle"
  >
    <span v-if="label || description" class="cat-switch-copy">
      <span v-if="label" class="cat-switch-label">{{ label }}</span>
      <span v-if="description" class="cat-switch-desc">{{ description }}</span>
    </span>
    <span class="cat-switch-track" aria-hidden="true">
      <span class="cat-switch-thumb" />
    </span>
  </button>
</template>

<style scoped>
.cat-switch-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  width: 100%;
  padding: 10px 12px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-switch-row.is-bare {
  width: auto;
  padding: 0;
  border: 0;
  background: transparent;
}

.cat-switch-row:hover:not(:disabled):not(.is-bare) {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-elev);
}

.cat-switch-row.is-disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.cat-switch-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.cat-switch-label {
  font-size: var(--ds-text-base);
  font-weight: 500;
  color: var(--ds-text);
}

.cat-switch-desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: var(--ds-leading-normal);
}

.cat-switch-track {
  position: relative;
  width: 34px;
  height: 20px;
  border-radius: var(--ds-radius-pill);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-active);
  flex: none;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), border-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-switch-thumb {
  position: absolute;
  top: 2px;
  left: 2px;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  background: var(--ds-text-muted);
  transition: transform var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.is-checked .cat-switch-track {
  background: var(--ds-accent);
  border-color: var(--ds-accent);
}

.is-checked .cat-switch-thumb {
  transform: translateX(14px);
  background: var(--ds-accent-fg);
}
</style>
