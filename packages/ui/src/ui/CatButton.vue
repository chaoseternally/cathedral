<script setup lang="ts">
export type CatButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'ok';
export type CatButtonSize = 'xs' | 'sm' | 'md';

withDefaults(
  defineProps<{
    variant?: CatButtonVariant;
    size?: CatButtonSize;
    type?: 'button' | 'submit' | 'reset';
    disabled?: boolean;
    loading?: boolean;
    active?: boolean;
    iconOnly?: boolean;
    block?: boolean;
  }>(),
  {
    variant: 'secondary',
    size: 'sm',
    type: 'button',
    disabled: false,
    loading: false,
    active: false,
    iconOnly: false,
    block: false,
  },
);
</script>

<template>
  <button
    :type="type"
    class="cat-btn"
    :class="[
      `cat-btn--${variant}`,
      `cat-btn--${size}`,
      {
        'is-loading': loading,
        'is-active': active,
        'is-icon': iconOnly,
        'is-block': block,
      },
    ]"
    :disabled="disabled || loading"
    :aria-busy="loading || undefined"
  >
    <span v-if="loading" class="cat-btn__spinner" aria-hidden="true" />
    <slot />
  </button>
</template>

<style scoped>
.cat-btn {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  font-family: var(--ds-font-sans);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  user-select: none;
  border-radius: var(--ds-radius-md);
  border: 1px solid transparent;
  cursor: pointer;
  transition:
    background-color var(--ds-dur-fast) var(--ds-ease),
    border-color var(--ds-dur-fast) var(--ds-ease),
    color var(--ds-dur-fast) var(--ds-ease);
}

.cat-btn--xs {
  height: var(--ds-ctrl-xs);
  padding: 0 8px;
  font-size: var(--ds-text-xs);
  border-radius: var(--ds-radius-sm);
}

.cat-btn--sm {
  height: var(--ds-ctrl-sm);
  padding: 0 10px;
  font-size: var(--ds-text-sm);
}

.cat-btn--md {
  height: var(--ds-ctrl-md);
  padding: 0 14px;
  font-size: var(--ds-text-base);
}

.cat-btn.is-icon {
  padding: 0;
}

.cat-btn.is-icon.cat-btn--xs {
  width: var(--ds-ctrl-xs);
}

.cat-btn.is-icon.cat-btn--sm {
  width: var(--ds-ctrl-sm);
}

.cat-btn.is-icon.cat-btn--md {
  width: var(--ds-ctrl-md);
}

.cat-btn.is-block {
  width: 100%;
}

/* Variants */
.cat-btn--primary {
  background: var(--ds-accent);
  border-color: var(--ds-accent);
  color: var(--ds-accent-fg);
  font-weight: 600;
}

.cat-btn--primary:hover:not(:disabled) {
  background: var(--ds-accent-hover);
  border-color: var(--ds-accent-hover);
}

.cat-btn--primary:active:not(:disabled),
.cat-btn--primary.is-active {
  background: var(--ds-accent-active);
  border-color: var(--ds-accent-active);
}

.cat-btn--secondary {
  background: var(--ds-bg-elev);
  border-color: var(--ds-border);
  color: var(--ds-text);
}

.cat-btn--secondary:hover:not(:disabled) {
  background: var(--ds-bg-hover);
  border-color: var(--ds-border-strong);
}

.cat-btn--secondary:active:not(:disabled),
.cat-btn--secondary.is-active {
  background: var(--ds-bg-active);
  border-color: var(--ds-border-strong);
}

.cat-btn--ghost {
  background: transparent;
  border-color: transparent;
  color: var(--ds-text-muted);
}

.cat-btn--ghost:hover:not(:disabled) {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.cat-btn--ghost:active:not(:disabled),
.cat-btn--ghost.is-active {
  background: var(--ds-bg-active);
  border-color: var(--ds-border);
  color: var(--ds-text);
}

.cat-btn--ok {
  background: var(--ds-ok);
  border-color: var(--ds-ok);
  color: var(--ds-ok-fg);
  font-weight: 600;
}

.cat-btn--ok:hover:not(:disabled) {
  filter: brightness(1.06);
}

.cat-btn--danger {
  background: transparent;
  border-color: var(--ds-err-border);
  color: var(--ds-err);
}

.cat-btn--danger:hover:not(:disabled) {
  background: var(--ds-err-soft);
  border-color: var(--ds-err);
}

.cat-btn--danger:active:not(:disabled),
.cat-btn--danger.is-active {
  background: var(--ds-err);
  border-color: var(--ds-err);
  color: var(--ds-err-fg);
}

.cat-btn:focus-visible {
  outline: 2px solid var(--ds-border-focus);
  outline-offset: 2px;
}

.cat-btn:active:not(:disabled) {
  transform: translateY(0.5px);
}

.cat-btn:disabled {
  opacity: 0.48;
  cursor: not-allowed;
}

@media (prefers-reduced-motion: reduce) {
  .cat-btn:active:not(:disabled) {
    transform: none;
  }
}

.cat-btn__spinner {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  border: 1.75px solid currentColor;
  border-right-color: transparent;
  animation: cat-spin 640ms linear infinite;
}

@keyframes cat-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
