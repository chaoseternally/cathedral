<script setup lang="ts">
import { computed } from 'vue';
import { isUiFormCode } from '../../composerUiForm';
import { useWorkspace } from '../../context';
import { parseFileLineAttr, renderMarkdownBlocks } from '../../markdown';
import { widgetsPluginEnabled } from '../../plugins/builtins/widgetsPlugin';
import { groupWidgets, parseWidgetSegments } from '../../widgets/parseWidgets';
import UiBlock from '../../widgets/UiBlock.vue';
import WidgetBlock from '../../widgets/WidgetBlock.vue';

const props = defineProps<{
  text: string;
  live?: boolean;
  sessionId?: string;
  messageId?: string;
  onUiReply?: (values: Record<string, unknown>) => void;
  onWidgetReply?: (text: string) => void;
}>();

const workspace = useWorkspace();

// Interactive widgets are carved out before Markdown rendering so their
// fences never leak into the plain-text path; everything else renders as
// before, block by block, so streaming only patches the trailing block.
const segments = computed(() => {
  // While `cathedral-widgets` is disabled, `ui`/`widget` fences stay
  // ordinary Markdown code blocks: no interactive iframes, no repair.
  if (!widgetsPluginEnabled.value) return [{ kind: 'markdown' as const, text: props.text }];
  const parts = parseWidgetSegments(props.text);
  // The composer and submitted snapshot already show the form title.
  if (!props.live && props.onUiReply) {
    let end = parts.length - 1;
    const tail = parts[end];
    if (tail?.kind === 'markdown' && !tail.text.trim()) end--;
    const last = parts[end];
    if (end > 0 && last.kind === 'ui' && last.closed && isUiFormCode(last.code)) {
      parts.splice(end);
    }
  }
  return groupWidgets(parts);
});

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
    <template v-for="(segment, segIdx) in segments" :key="segIdx">
      <template v-if="segment.kind === 'markdown'">
        <div
          v-for="(html, idx) in renderMarkdownBlocks(segment.text)"
          :key="idx"
          class="md-block"
          v-html="html"
        />
      </template>
      <UiBlock
        v-else-if="segment.kind === 'group'"
        :blocks="segment.blocks"
        :read-only="!onUiReply"
        :live="live"
        :disabled="live"
        :on-reply="onUiReply"
      />
      <WidgetBlock
        v-else
        :key="`widget-${segment.index}`"
        :code="segment.code"
        :title="segment.title"
        :closed="segment.closed"
        :index="segment.index"
        :session-id="sessionId"
        :message-id="messageId"
        :live="live"
        :on-widget-reply="onWidgetReply"
      />
    </template>
    <span v-if="live" class="stream-cursor" />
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
