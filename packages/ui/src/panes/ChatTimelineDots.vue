<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref } from 'vue';
import type { ChatTurnSummary } from '../chatWindow';

const props = defineProps<{
  turns: ChatTurnSummary[];
  activeIndex: number;
  mountedStartIndex?: number;
}>();

const emit = defineEmits<{ select: [messageId: string, turnIndex: number] }>();

const hoveredIndex = ref<number | null>(null);

const visible = computed(() => props.turns.length >= 2);

function isMounted(turn: ChatTurnSummary): boolean {
  return props.mountedStartIndex === undefined || turn.turnIndex >= props.mountedStartIndex;
}

function tooltip(turn: ChatTurnSummary): string {
  const parts = [turn.preview || t('emptyMessage'), turn.timeLabel];
  if (turn.statusLabel) parts.push(turn.statusLabel);
  return parts.filter(Boolean).join(' · ');
}
</script>

<template>
  <nav
    v-if="visible"
    class="chat-timeline-dots"
    :aria-label="t('conversationTurns')"
    @mouseleave="hoveredIndex = null"
  >
    <button
      v-for="(turn, i) in turns"
      :key="turn.messageId"
      type="button"
      class="chat-timeline-dot"
      :class="{
        'chat-timeline-dot--active': i === activeIndex,
        'chat-timeline-dot--error': turn.status === 'error',
        'chat-timeline-dot--interrupted': turn.status === 'interrupted' || turn.status === 'cancelled',
        'chat-timeline-dot--unmounted': !isMounted(turn),
      }"
      :aria-label="tooltip(turn)"
      :aria-current="i === activeIndex ? 'true' : undefined"
      @mouseenter="hoveredIndex = i"
      @focus="hoveredIndex = i"
      @blur="hoveredIndex = null"
      @click="emit('select', turn.messageId, turn.turnIndex)"
    >
      <span
        v-if="hoveredIndex === i"
        class="chat-timeline-tooltip"
        role="tooltip"
      >
        <span class="chat-timeline-tooltip__preview">{{ turn.preview || t('emptyMessage') }}</span>
        <span class="chat-timeline-tooltip__meta">
          {{ turn.timeLabel }}
          <template v-if="turn.statusLabel"> · {{ turn.statusLabel }}</template>
        </span>
      </span>
    </button>
  </nav>
</template>
