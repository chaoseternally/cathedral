<script setup lang="ts">
import { computed } from 'vue';
import { renderMarkdownBlocks } from '../../markdown';

const props = defineProps<{
  text: string;
  live?: boolean;
}>();

// Each top-level Markdown block renders in its own keyed wrapper so Vue only
// patches the trailing open block as tokens stream in, leaving completed
// blocks' DOM (text selection, copy button feedback, tables) untouched.
const blocks = computed(() => renderMarkdownBlocks(props.text));
</script>

<template>
  <div class="msg-body md-body">
    <div
      v-for="(html, idx) in blocks"
      :key="idx"
      class="md-block"
      v-html="html"
    /><span v-if="live" class="stream-cursor" />
  </div>
</template>
