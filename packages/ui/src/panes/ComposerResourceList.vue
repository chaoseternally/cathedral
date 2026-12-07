<script setup lang="ts">
import type { ComposerResource } from '../composerMentions';
import { CatIcon } from '../ui';

withDefaults(
  defineProps<{
    resources: readonly ComposerResource[];
    activeIndex: number;
    emptyText: string;
    label: string;
    listId?: string;
  }>(),
  {
    listId: '',
  },
);

defineEmits<{
  hover: [index: number];
  pick: [resource: ComposerResource];
}>();
</script>

<template>
  <div :id="listId || undefined" class="composer-mentions" role="listbox" :aria-label="label">
    <div v-if="!resources.length" class="composer-empty">{{ emptyText }}</div>
    <button
      v-for="(resource, index) in resources"
      :id="listId ? listId + '-' + index : undefined"
      :key="resource.path"
      type="button"
      class="composer-res"
      :class="{ active: index === activeIndex }"
      role="option"
      :aria-selected="index === activeIndex"
      @mouseenter="$emit('hover', index)"
      @mousedown.prevent="$emit('pick', resource)"
    >
      <CatIcon :name="resource.kind === 'dir' ? 'folder' : 'file-code'" :size="13" />
      <span class="composer-res-path mono">{{ resource.path }}</span>
      <span class="composer-res-kind">{{ resource.kind === 'dir' ? 'папка' : 'файл' }}</span>
    </button>
  </div>
</template>
