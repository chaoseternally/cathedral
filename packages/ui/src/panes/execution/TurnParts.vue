<script setup lang="ts">
import { localizeAssistantMarkers, t } from '../../i18n/index.ts';
import { computed, ref } from 'vue';
import { groupToolCalls } from '../../turnParts';
import type { AcpChildSnapshot, MessageNode, MessagePart, ToolCallLog } from '../../types';
import AcpSubagentWidget from '../../components/AcpSubagentWidget.vue';
import { CatIcon } from '../../ui';
import ExecutionGroup from './ExecutionGroup.vue';
import MarkdownStream from './MarkdownStream.vue';
import ReasoningBlock from './ReasoningBlock.vue';
import { formatDuration, summarizeToolGroup } from './toolMeta';

const props = defineProps<{
  parts: readonly MessagePart[];
  message?: MessageNode;
  sessionId?: string;
  messageId?: string;
  live?: boolean;
  onUiReply?: (values: Record<string, unknown>) => void;
  onWidgetReply?: (text: string) => void;
}>();

const resolvedSessionId = computed(() => props.sessionId || props.message?.session_id || '');
const resolvedMessageId = computed(() => props.messageId || props.message?.id || '');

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
    segments: part.part_type === 'tools' ? displaySegments(part) : [],
  })),
);

const lastIndex = computed(() => props.parts.length - 1);

const workOpen = ref(false);

/**
 * When a finished turn has multiple non-text work steps (thinking/tools) before
 * its final text reply, fold them into a single disclosure above the answer
 * (matching Projector's AgentWork pattern) while keeping live turns expanded.
 */
const splitWork = computed(() => {
  if (props.live) return null;
  const items = rendered.value;
  let lastTextIdx = -1;
  for (let i = items.length - 1; i >= 0; i -= 1) {
    if (items[i].part.part_type === 'text' && items[i].part.text.trim()) {
      lastTextIdx = i;
      break;
    }
  }
  if (lastTextIdx <= 0) return null;
  const workItems = items.slice(0, lastTextIdx);
  const allToolCalls: ToolCallLog[] = [];
  let hasError = false;
  let totalDurationMs = 0;
  for (const item of workItems) {
    if (item.part.part_type === 'tools' && item.part.tool_calls?.length) {
      for (const call of item.part.tool_calls) {
        allToolCalls.push(call);
        if (call.status === 'error' || call.status === 'denied') hasError = true;
        if (call.duration_ms && call.duration_ms > 0) totalDurationMs += call.duration_ms;
      }
    }
  }
  if (hasError) return null;
  if (workItems.length < 2 && allToolCalls.length < 3) return null;
  const summaryParts: string[] = [];
  if (allToolCalls.length > 0) {
    summaryParts.push(summarizeToolGroup(allToolCalls));
  } else {
    summaryParts.push(`${t('reasoning')} (${workItems.length})`);
  }
  if (totalDurationMs >= 1000) {
    summaryParts.push(formatDuration(totalDurationMs));
  }
  return {
    work: workItems,
    tail: items.slice(lastTextIdx),
    label: summaryParts.join(' · '),
  };
});

function childSnapshots(calls: readonly { child?: AcpChildSnapshot | null }[]): AcpChildSnapshot[] {
  return calls
    .map((call) => call.child)
    .filter((child): child is AcpChildSnapshot => Boolean(child));
}
</script>

<template>
  <template v-if="splitWork">
    <div class="agent-work" :class="{ 'is-open': workOpen }">
      <button
        type="button"
        class="agent-work__toggle"
        :aria-expanded="workOpen"
        @click="workOpen = !workOpen"
      >
        <CatIcon :name="workOpen ? 'chevron-down' : 'chevron-right'" :size="12" />
        <span class="agent-work__label">{{ splitWork.label }}</span>
      </button>
      <div v-if="workOpen" class="agent-work__body">
        <template v-for="entry in splitWork.work" :key="entry.index">
          <ReasoningBlock
            v-if="entry.part.part_type === 'thinking' && entry.part.text.trim()"
            :text="entry.part.text"
            :live="false"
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
          <MarkdownStream
            v-else-if="entry.part.part_type === 'text' && entry.part.text.trim()"
            :text="localizeAssistantMarkers(entry.part.text)"
            :live="false"
            :session-id="resolvedSessionId || undefined"
            :message-id="resolvedMessageId || undefined"
            :on-ui-reply="onUiReply"
            :on-widget-reply="onWidgetReply"
          />
        </template>
      </div>
    </div>

    <template v-for="entry in splitWork.tail" :key="entry.index">
      <MarkdownStream
        v-if="entry.part.part_type === 'text' && entry.part.text.trim()"
        :text="localizeAssistantMarkers(entry.part.text)"
        :live="false"
        :session-id="resolvedSessionId || undefined"
        :message-id="resolvedMessageId || undefined"
        :on-ui-reply="onUiReply"
        :on-widget-reply="onWidgetReply"
      />
    </template>
  </template>

  <template v-else>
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
      <MarkdownStream
        v-else-if="entry.part.part_type === 'text' && entry.part.text.trim()"
        :text="localizeAssistantMarkers(entry.part.text)"
        :live="live && entry.index === lastIndex"
        :session-id="resolvedSessionId || undefined"
        :message-id="resolvedMessageId || undefined"
        :on-ui-reply="onUiReply"
        :on-widget-reply="onWidgetReply"
      />
    </template>
  </template>
</template>

<style scoped>
.agent-work {
  margin: 4px 0 8px;
}

.agent-work__toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  min-width: 0;
  padding: 3px 8px;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg-panel);
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.agent-work__toggle:hover {
  color: var(--ds-text);
  background: var(--ds-bg-hover);
}

.agent-work__label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.agent-work__body {
  margin-top: 6px;
  padding-left: 10px;
  border-left: 1.5px solid var(--ds-border-subtle);
}
</style>
