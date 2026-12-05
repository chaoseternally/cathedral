<script setup lang="ts">
withDefaults(
  defineProps<{
    surface?: 'panel' | 'elev' | 'subtle';
    padding?: 'none' | 'sm' | 'md' | 'lg';
    interactive?: boolean;
  }>(),
  {
    surface: 'panel',
    padding: 'md',
    interactive: false,
  },
);
</script>

<template>
  <div
    class="cat-card"
    :class="[
      `cat-card--${surface}`,
      `cat-card--pad-${padding}`,
      { 'is-interactive': interactive },
    ]"
  >
    <div v-if="$slots.header" class="cat-card__header">
      <slot name="header" />
    </div>
    <div class="cat-card__body">
      <slot />
    </div>
    <div v-if="$slots.footer" class="cat-card__footer">
      <slot name="footer" />
    </div>
  </div>
</template>

<style scoped>
.cat-card {
  display: flex;
  flex-direction: column;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border);
  overflow: hidden;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-card--panel {
  background: var(--ds-bg-panel);
}

.cat-card--elev {
  background: var(--ds-bg-elev);
}

.cat-card--subtle {
  background: var(--ds-bg);
  border-color: var(--ds-border-subtle);
}

.cat-card.is-interactive:hover {
  border-color: var(--ds-border-strong);
}

.cat-card__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--ds-space-3);
  padding: var(--ds-space-3) var(--ds-space-4);
  border-bottom: 1px solid var(--ds-border);
  background: var(--ds-bg-elev);
}

.cat-card__footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--ds-space-2);
  padding: var(--ds-space-3) var(--ds-space-4);
  border-top: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.cat-card--pad-none .cat-card__body {
  padding: 0;
}

.cat-card--pad-sm .cat-card__body {
  padding: var(--ds-space-3);
}

.cat-card--pad-md .cat-card__body {
  padding: var(--ds-space-4);
}

.cat-card--pad-lg .cat-card__body {
  padding: var(--ds-space-5);
}
</style>
