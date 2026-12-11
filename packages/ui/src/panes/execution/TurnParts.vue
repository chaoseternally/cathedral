<script setup lang="ts">
import { computed } from 'vue';
import { renderMarkdown } from '../../markdown';
import { groupToolCalls } from '../../turnParts';
import type { AcpChildSnapshot, MessageNode, MessagePart, ToolCallLog } from '../../types';
import AcpSubagentWidget from '../../components/AcpSubagentWidget.vue';
import ExecutionGroup from './ExecutionGroup.vue';
import ReasoningBlock from './ReasoningBlock.vue';

const props = defineProps<{
  parts: readonly MessagePart[];
  message?: MessageNode;
  sessionId?: string;
  live?: boolean;
}>();

const resolvedSessionId = computed(() => props.sessionId || props.message?.session_id || '');

type DisplaySegment =
  | { type: 'tools'; calls: ToolCallLog[] }
  | { type: 'child-group'; calls: ToolCallLog[] };

/** Coalesces consecutive single-tool segments back into one ExecutionGroup run. */
function displaySegments(part: MessagePart): DisplaySegment[] {
  const out: DisplaySegment[] = [];
  for (const segment of groupToolCalls(part.tool_calls ?? [])) {
    if (segment.type === 'tool') {
      const last = out[out.length - 1];
      if (last?.type === 'tools') last.calls.push(segment.call);
      else out.push({ type: 'tools', calls: [segment.call] });
    } else {
      out.push({ type: 'child-group', calls: segment.calls });
    }
  }
  return out;
}

const rendered = computed(() =>
  props.parts.map((part, index) => ({
    part,
    index,
    html: part.part_type === 'text' ? renderMarkdown(part.text) : '',
    segments: part.part_type === 'tools' ? displaySegments(part) : [],
  })),
);

const lastIndex = computed(() => props.parts.length - 1);

function childSnapshots(calls: readonly { child?: AcpChildSnapshot | null }[]): AcpChildSnapshot[] {
  return calls
    .map((call) => call.child)
    .filter((child): child is AcpChildSnapshot => Boolean(child));
}
</script>

<template>
  <template v-for="entry in rendered" :key="entry.index">
    <ReasoningBlock
      v-if="entry.part.part_type === 'thinking' && entry.part.text.trim()"
      :text="entry.part.text"
      :live="live && entry.index === lastIndex"
    />
    <template v-else-if="entry.part.part_type === 'tools' && entry.part.tool_calls?.length">
      <template v-for="(segment, segmentIndex) in entry.segments" :key="segmentIndex">
        <ExecutionGroup
          v-if="segment.type === 'tools'"
          :calls="segment.calls"
          :message="message"
        />
        <AcpSubagentWidget
          v-else
          :children="childSnapshots(segment.calls)"
          :session-id="resolvedSessionId"
        />
      </template>
    </template>
    <div
      v-else-if="entry.part.part_type === 'text' && entry.part.text.trim()"
      class="msg-body md-body"
    >
      <div v-html="entry.html" /><span v-if="live && entry.index === lastIndex" class="stream-cursor" />
    </div>
  </template>
</template>
