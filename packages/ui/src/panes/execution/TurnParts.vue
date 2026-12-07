<script setup lang="ts">
import { computed } from 'vue';
import { renderMarkdown } from '../../markdown';
import type { MessageNode, MessagePart } from '../../types';
import ExecutionGroup from './ExecutionGroup.vue';
import ReasoningBlock from './ReasoningBlock.vue';

const props = defineProps<{
  parts: readonly MessagePart[];
  message?: MessageNode;
  live?: boolean;
}>();

const rendered = computed(() =>
  props.parts.map((part, index) => ({
    part,
    index,
    html: part.part_type === 'text' ? renderMarkdown(part.text) : '',
  })),
);

const lastIndex = computed(() => props.parts.length - 1);
</script>

<template>
  <template v-for="entry in rendered" :key="entry.index">
    <ReasoningBlock
      v-if="entry.part.part_type === 'thinking' && entry.part.text.trim()"
      :text="entry.part.text"
      :live="live && entry.index === lastIndex"
    />
    <ExecutionGroup
      v-else-if="entry.part.part_type === 'tools' && entry.part.tool_calls?.length"
      :calls="entry.part.tool_calls"
      :message="message"
    />
    <div
      v-else-if="entry.part.part_type === 'text' && entry.part.text.trim()"
      class="msg-body md-body"
    >
      <div v-html="entry.html" /><span v-if="live && entry.index === lastIndex" class="stream-cursor" />
    </div>
  </template>
</template>
