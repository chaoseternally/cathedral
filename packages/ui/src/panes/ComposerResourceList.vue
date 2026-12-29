<script setup lang="ts">
import { computed } from 'vue';
import { relativeAge, type ComposerResource } from '../composerMentions';
import { CatIcon } from '../ui';

const props = withDefaults(
  defineProps<{
    resources: readonly ComposerResource[];
    activeIndex: number;
    emptyText: string;
    label: string;
    listId?: string;
    currentWorkspace?: string;
    /** `now` override so relative session ages stay deterministic in tests. */
    now?: number;
  }>(),
  {
    listId: '',
    currentWorkspace: '',
    now: 0,
  },
);

defineEmits<{
  hover: [index: number];
  pick: [resource: ComposerResource];
}>();

function workspaceName(raw: string): string {
  const clean = (raw || '').replace(/\/+$/, '');
  if (!clean) return '';
  return clean.slice(clean.lastIndexOf('/') + 1) || clean;
}

function rowMeta(resource: ComposerResource, now: number, activeWsName: string): string {
  if (resource.kind !== 'session') return '';
  const parts: string[] = [];
  const age = relativeAge(resource.updatedAt || '', now);
  if (age) parts.push(age);
  const ws = workspaceName(resource.workspace || '');
  if (ws && ws !== activeWsName) parts.push(ws);
  return parts.join(' · ');
}

/** One row per resource; section headers appear only once at each section boundary. */
const rows = computed(() => {
  const now = props.now || Date.now();
  const activeWsName = workspaceName(props.currentWorkspace);
  let prevSection: '' | 'recent' | 'workspace' = '';
  return props.resources.map((resource, index) => {
    const section = resource.group === 'recent' ? 'recent' : 'workspace';
    let group = '';
    if (section === 'recent' && prevSection !== 'recent') {
      group = 'Recent';
    } else if (section === 'workspace' && prevSection === 'recent') {
      group = 'Workspace';
    }
    prevSection = section;
    return {
      resource,
      index,
      group,
      meta: rowMeta(resource, now, activeWsName),
    };
  });
});

function iconFor(resource: ComposerResource): 'file-code' | 'folder' | 'message-square' {
  if (resource.kind === 'dir') return 'folder';
  if (resource.kind === 'session') return 'message-square';
  return 'file-code';
}

/** A session shows its title; a folder gets a trailing slash; a file shows its relative path. */
function primaryLabel(resource: ComposerResource): string {
  if (resource.kind === 'session') return resource.title || resource.name;
  if (resource.kind === 'dir') return resource.path.endsWith('/') ? resource.path : resource.path + '/';
  return resource.path;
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
        <CatIcon :name="iconFor(row.resource)" :size="13" class="composer-res-icon" />
        <span class="composer-res-path" :class="{ mono: row.resource.kind !== 'session' }">{{ primaryLabel(row.resource) }}</span>
        <span v-if="row.meta" class="composer-res-kind">{{ row.meta }}</span>
      </button>
    </template>
  </div>
</template>
