<script setup lang="ts">
import { computed } from 'vue';
import { usePluginHost } from '../plugins/context';
import { renderMarkdown } from '../markdown';
import type { MessageNode } from '../types';
import ExecutionGroup from './execution/ExecutionGroup.vue';
import ReasoningBlock from './execution/ReasoningBlock.vue';

const props = defineProps<{ message: MessageNode }>();
const emit = defineEmits<{ fork: [messageId: string] }>();
const pluginHost = usePluginHost();
const customRenderer = computed(() => pluginHost.resolveMessageRenderer(props.message.author));

// Parsing Markdown is the expensive part of a chat list; keep it behind a
// computed so an untouched message is never reparsed while streaming or typing.
const html = computed(() => (props.message.author === 'assistant' ? renderMarkdown(props.message.content) : ''));
const authorLabel = computed(() =>
  props.message.author === 'user' ? 'Ты' : props.message.author === 'error' ? 'Ошибка' : 'Cathedral',
);
</script>

<template>
  <component v-if="customRenderer" :is="customRenderer" :message="message" />

  <article
    v-else
    class="msg"
    :class="{ 'msg-user': message.author === 'user', 'msg-error': message.author === 'error' }"
  >
    <div class="msg-meta">
      <strong>
        {{ authorLabel }}
        <span v-if="message.model" class="mono"> · {{ message.model }}</span>
      </strong>
      <span class="msg-meta-right">
        <span class="mono"
          >{{ message.author === 'error' ? 'не в контексте · ' : ''
          }}{{ message.created_at.slice(11, 16) }}</span
        >
        <button
          v-if="message.author !== 'error'"
          type="button"
          class="msg-fork"
          title="Ответвить диалог от этого сообщения"
          @click.stop="emit('fork', message.id)"
        >
          Fork
        </button>
      </span>
    </div>
    <ReasoningBlock v-if="message.thinking" :text="message.thinking" />
    <ExecutionGroup v-if="message.tool_calls?.length" :calls="message.tool_calls" :message="message" />
    <div v-if="message.author === 'assistant'" class="msg-body md-body" v-html="html" />
    <div v-else class="msg-body" style="white-space: pre-wrap">{{ message.content }}</div>
  </article>
</template>
