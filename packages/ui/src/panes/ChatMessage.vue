<script setup lang="ts">
import { computed } from 'vue';
import { usePluginHost } from '../plugins/context';
import { renderMarkdown } from '../markdown';
import type { MessageNode } from '../types';

const props = defineProps<{ message: MessageNode }>();
const emit = defineEmits<{ fork: [messageId: string] }>();
const pluginHost = usePluginHost();
const customRenderer = computed(() => pluginHost.resolveMessageRenderer(props.message.author));

function callRenderer(tool: string) {
  return pluginHost.resolveToolRenderer(tool);
}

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
    <details v-if="message.thinking" class="thinking-block">
      <summary>
        <span>Рассуждение</span>
        <span class="mono">{{ message.thinking.length }} симв.</span>
      </summary>
      <div class="thinking-body">{{ message.thinking }}</div>
    </details>
    <template v-for="(call, idx) in message.tool_calls || []" :key="call.call_id || idx">
      <component
        v-if="callRenderer(call.tool)"
        :is="callRenderer(call.tool)"
        :call="call"
        :message="message"
      />
      <details v-else class="thinking-block">
        <summary>
          <span class="mono">{{ call.tool }}({{ call.detail }})</span>
          <span class="mono">{{ call.status }}</span>
        </summary>
        <div v-if="call.output" class="thinking-body mono">{{ call.output }}</div>
      </details>
    </template>
    <div v-if="message.author === 'assistant'" class="msg-body md-body" v-html="html" />
    <div v-else class="msg-body" style="white-space: pre-wrap">{{ message.content }}</div>
  </article>
</template>
