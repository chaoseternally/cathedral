<script setup lang="ts">
import { t } from './i18n/index.ts';
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, useTemplateRef, watch } from 'vue';
import type { FileView } from './types';
import { ROW_HEIGHT, formatBytes, scrollTopForLine } from './diffReview';
import type { Token } from './highlight';
import { CatButton } from './ui';

const props = withDefaults(
  defineProps<{
    path: string;
    view: FileView | null;
    loading: boolean;
    error: string;
    /** 1-based line to scroll to and highlight (file citation target). */
    line?: number;
  }>(),
  { line: undefined },
);

const emit = defineEmits<{
  (e: 'open-diff', path: string): void;
}>();

const MAX_LINE_CHARS = 2000;
const OVERSCAN = 12;

const scrollEl = useTemplateRef<HTMLElement>('scrollEl');
const scrollTop = ref(0);
const viewport = ref(600);
const highlighter = shallowRef<{ languageForPath(path: string): string; highlightLine(line: string, lang: string): Token[] } | null>(null);
let raf = 0;
let observer: ResizeObserver | null = null;
let tokenCache = new Map<string, Token[]>();
const language = ref('plain');

const lines = computed(() => {
  if (!props.view || props.view.is_binary) return [] as string[];
  return props.view.content.split('\n').map((line) => {
    const clean = line.endsWith('\r') ? line.slice(0, -1) : line;
    return clean.length > MAX_LINE_CHARS ? clean.slice(0, MAX_LINE_CHARS) + ` … [${t('truncated')}, ${clean.length} ${t('chars')}]` : clean;
  });
});

const totalHeight = computed(() => lines.value.length * ROW_HEIGHT);
const maxLineLength = computed(() => {
  let max = 40;
  for (const line of lines.value) {
    if (line.length > max) max = line.length;
    if (max > 12000) break;
  }
  return max;
});
const contentWidth = computed(() => Math.max(0, maxLineLength.value * 6.9 + 88));
const range = computed(() => {
  const start = Math.max(0, Math.floor(scrollTop.value / ROW_HEIGHT) - OVERSCAN);
  const end = Math.min(lines.value.length, start + Math.ceil(viewport.value / ROW_HEIGHT) + OVERSCAN * 2);
  return { start, end };
});

function attachScroll() {
  const el = scrollEl.value;
  observer?.disconnect();
  if (!el) return;
  observer?.observe(el);
  viewport.value = Math.max(120, el.clientHeight);
}

function measure() {
  const el = scrollEl.value;
  if (el) viewport.value = Math.max(120, el.clientHeight);
}

function onScroll() {
  if (raf) return;
  raf = requestAnimationFrame(() => {
    raf = 0;
    const el = scrollEl.value;
    if (el) {
      scrollTop.value = el.scrollTop;
      viewport.value = Math.max(120, el.clientHeight);
    }
  });
}

function tokensFor(text: string): Token[] {
  const hl = highlighter.value;
  if (!hl || language.value === 'plain') return [{ text, kind: 'plain' }];
  const key = language.value + '\u0000' + text;
  const cached = tokenCache.get(key);
  if (cached) return cached;
  const tokens = hl.highlightLine(text, language.value);
  if (tokenCache.size > 5000) tokenCache = new Map();
  tokenCache.set(key, tokens);
  return tokens;
}

function scrollToTargetLine() {
  const top = scrollTopForLine(props.line, lines.value.length);
  scrollTop.value = top;
  const el = scrollEl.value;
  if (el) el.scrollTop = top;
}

watch(
  () => [props.view, props.path, props.loading, props.line],
  async () => {
    tokenCache = new Map();
    await nextTick();
    attachScroll();
    scrollToTargetLine();
    if (!highlighter.value) {
      const mod = await import('./highlight');
      highlighter.value = markRaw(mod.highlighter);
    }
    language.value = highlighter.value?.languageForPath(props.path) || 'plain';
  },
  { immediate: true },
);

onMounted(() => {
  observer = new ResizeObserver(measure);
  attachScroll();
});

onBeforeUnmount(() => {
  if (raf) cancelAnimationFrame(raf);
  observer?.disconnect();
});
</script>

<template>
  <div class="code-pane">
    <div class="file-banner mono">
      <span class="file-banner-path">{{ path }}</span>
      <span class="tb-left">
        <span v-if="view" class="file-meta">{{ formatBytes(view.size) }}<template v-if="view.truncated"> {{ t('partiallyRead') }}</template></span>
        <CatButton variant="secondary" size="xs" @click="emit('open-diff', path)">{{ t('openDiff') }}</CatButton>
      </span>
    </div>

    <div v-if="loading" class="code-empty">{{ t('loadingFile') }}</div>
    <div v-else-if="error" class="code-empty err">{{ error }}</div>
    <div v-else-if="view?.is_binary" class="code-empty binary">
      <strong>{{ t('binaryFile') }}</strong>
      <span class="mono">{{ formatBytes(view.size) }} {{ t('textUnavailable') }}</span>
    </div>
    <div v-else ref="scrollEl" class="code-scroll" @scroll.passive="onScroll">
      <div class="code-inner" :style="{ height: totalHeight + 'px', minWidth: contentWidth + 'px' }">
        <div
          v-for="n in range.end - range.start"
          :key="range.start + n"
          class="cv-row mono"
          :class="{ 'cv-row-target': props.line === range.start + n }"
          :style="{ top: (range.start + n - 1) * ROW_HEIGHT + 'px' }"
        >
          <span class="cv-ln">{{ range.start + n }}</span>
          <span class="cv-text"><span v-for="(tok, i) in tokensFor(lines[range.start + n - 1] || '')" :key="i" :class="'tok-' + tok.kind">{{ tok.text }}</span></span>
        </div>
      </div>
    </div>
  </div>
</template>
