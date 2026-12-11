<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../../context';
import { parseFileLineAttr, renderMarkdownBlocks } from '../../markdown';

const props = defineProps<{
  text: string;
  live?: boolean;
}>();

const workspace = useWorkspace();

// Each top-level Markdown block renders in its own keyed wrapper so Vue only
// patches the trailing open block as tokens stream in, leaving completed
// blocks' DOM (text selection, copy button feedback, tables) untouched.
const blocks = computed(() => renderMarkdownBlocks(props.text));

function onClick(event: MouseEvent | KeyboardEvent) {
  const target = (event.target as HTMLElement | null)?.closest?.('.md-file-ref') as HTMLElement | null;
  if (!target) return;
  const path = target.dataset.filePath;
  if (!path) return;
  event.preventDefault();
  event.stopPropagation();
  void workspace.openCodeTab(path, parseFileLineAttr(target.dataset.fileLine));
}
</script>

<template>
  <div class="msg-body md-body" @click="onClick" @keydown.enter="onClick">
    <div
      v-for="(html, idx) in blocks"
      :key="idx"
      class="md-block"
      v-html="html"
    /><span v-if="live" class="stream-cursor" />
  </div>
</template>

<style scoped>
.md-body :deep(.md-file-ref) {
  cursor: pointer;
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
  transition: color 120ms ease, border-color 120ms ease;
}

.md-body :deep(.md-file-ref:hover) {
  color: var(--accent);
}
</style>
