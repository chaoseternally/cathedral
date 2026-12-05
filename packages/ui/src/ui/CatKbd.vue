<script setup lang="ts">
defineProps<{
  keys?: string[];
}>();
</script>

<template>
  <span class="cat-kbd-group">
    <template v-if="keys && keys.length">
      <kbd v-for="k in keys" :key="k" class="cat-kbd ds-mono">{{ k }}</kbd>
    </template>
    <kbd v-else class="cat-kbd ds-mono"><slot /></kbd>
  </span>
</template>

<style scoped>
.cat-kbd-group {
  display: inline-flex;
  align-items: center;
  gap: 3px;
}

.cat-kbd {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 19px;
  height: 19px;
  padding: 0 5px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid var(--ds-border-strong);
  border-bottom-width: 2px;
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-size: 10.5px;
  font-weight: 500;
  line-height: 1;
}
</style>
