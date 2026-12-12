<script setup lang="ts">
import { computed } from 'vue';
import { usePluginHost } from './context';

const props = withDefaults(
  defineProps<{
    /** Named sub-slot, e.g. `cathedral-git:diff-toolbar`. */
    name: string;
    /** Passed through as props/attrs to every registered item. */
    context?: Record<string, unknown>;
  }>(),
  { context: undefined },
);

const host = usePluginHost();
const items = computed(() => host.slotItems(props.name).value);
</script>

<template>
  <component
    v-for="entry in items"
    :key="entry.seq"
    :is="entry.value.component"
    v-bind="props.context"
  />
</template>
