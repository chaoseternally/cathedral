<script setup lang="ts">
import { computed } from 'vue';
import { resourceMeta, type ComposerResource } from '../composerMentions';
import { CatIcon } from '../ui';

const props = withDefaults(
  defineProps<{
    resources: readonly ComposerResource[];
    activeIndex: number;
    emptyText: string;
    label: string;
    listId?: string;
    /** `now` override so relative session ages stay deterministic in tests. */
    now?: number;
  }>(),
  {
    listId: '',
    now: 0,
  },
);

defineEmits<{
  hover: [index: number];
  pick: [resource: ComposerResource];
}>();

/** One row per resource; `Recent` is the only labelled section. */
const rows = computed(() =>
  props.resources.map((resource, index) => ({
    resource,
    index,
    group: resource.group === 'recent' ? 'Recent' : '',
    meta: resourceMeta(resource, props.now || Date.now()),
  })),
);

function iconFor(resource: ComposerResource): 'file-code' | 'folder' | 'message-square' {
  if (resource.kind === 'dir') return 'folder';
  if (resource.kind === 'session') return 'message-square';
  return 'file-code';
}

/** A session shows its title, a file or folder its workspace-relative path. */
function primaryLabel(resource: ComposerResource): string {
  return resource.kind === 'session' ? resource.title || resource.name : resource.path;
}
</script>

<template>
  <div :id="listId || undefined" class="composer-mentions" role="listbox" :aria-label="label">
    <div v-if="!resources.length" class="composer-empty">{{ emptyText }}</div>
    <template v-for="row in rows" :key="row.resource.path">
      <div v-if="row.group" class="composer-mention-group">{{ row.group }}</div>
      <button
        :id="listId ? listId + '-' + row.index : undefined"
        type="button"
        class="composer-res"
        :class="{ active: row.index === activeIndex }"
        role="option"
        :aria-selected="row.index === activeIndex"
        @mouseenter="$emit('hover', row.index)"
        @mousedown.prevent="$emit('pick', row.resource)"
      >
        <CatIcon :name="iconFor(row.resource)" :size="13" />
        <span class="composer-res-path mono">{{ primaryLabel(row.resource) }}</span>
        <span class="composer-res-kind">{{ row.meta }}</span>
      </button>
    </template>
  </div>
</template>
