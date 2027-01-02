<script setup lang="ts">
import { locale, t } from '../i18n/index.ts';
import { computed, onBeforeUnmount, onMounted, ref, toRaw, useTemplateRef, watch } from 'vue';
import type { UiSource } from './parseWidgets';
import { createUiGroup, diffUi, type UiView } from './uiStream';
import { uiNumbers } from './uiNumbers';
import { mountUi } from './uiRuntime';
import type { UiNode } from './protocol';

const props = defineProps<{
  code?: string;
  blocks?: readonly UiSource[];
  live?: boolean;
  disabled?: boolean;
  readOnly?: boolean;
  initial?: Record<string, unknown>;
  onDraft?: (values: Record<string, unknown>) => void;
  onReply?: (values: Record<string, unknown>) => void;
}>();

const decode = createUiGroup();
const views = computed(() => decode(props.blocks ?? [
  { code: props.code ?? '', title: '', closed: true },
], !!props.live));
const root = useTemplateRef<HTMLElement>('root');
const failure = ref('');
const inactive = computed(() => props.disabled || props.live || props.blocks?.some(b => !b.closed));

let previous: UiView[] = [];
let appenders: Array<((children: UiNode[]) => void) | undefined> = [];
let numbers: ReturnType<typeof uiNumbers> | undefined;
let numbersLang = '';
let scheduled = 0;

function appendText(parent: HTMLElement, tag: 'strong' | 'div' | 'small', value: string) {
  const el = document.createElement(tag);
  el.textContent = value;
  parent.append(el);
  return el;
}

function getLabels(): Record<string, string> {
  return {
    choose: t('widgetChoose'),
    on: t('widgetOn'),
    off: t('widgetOff'),
    search: t('widgetSearch'),
    data: t('widgetData'),
    empty: t('noMatches'),
    info: t('widgetInfo'),
    done: t('doneStatus'),
    warn: t('widgetWarn'),
    failure: t('errorTitle'),
    submit: t('send'),
    error: t('widgetError'),
    form: t('replyForm'),
  };
}

function render() {
  scheduled = 0;
  const container = root.value;
  if (!container) return;
  const language = locale.value;
  if (numbersLang !== language || !numbers) {
    numbersLang = language;
    numbers = uiNumbers(language);
  }
  const labels = getLabels();
  const next = views.value;
  const patches = diffUi(previous, next);
  if (!patches.length && next.length === previous.length) return;

  try {
    while (container.childElementCount > next.length) container.lastElementChild?.remove();
    appenders.length = next.length;
    const inline = !!props.blocks;
    const initial = toRaw(props.initial);
    for (const patch of patches) {
      if ('append' in patch) {
        appenders[patch.index]?.(patch.append);
        continue;
      }
      const { index, view } = patch;
      const section = document.createElement('section');
      if (container.children[index]) container.children[index].replaceWith(section);
      else container.append(section);
      appenders[index] = undefined;
      if (view.title) appendText(section, 'strong', view.title);
      if (view.error) appendText(section, 'div', labels.error + ' ' + view.error).setAttribute('role', 'alert');
      if (view.note) appendText(section, 'small', view.note);
      if (!view.node) continue;
      if (inline && view.node.t === 'form') {
        if (!view.title) appendText(section, 'strong', view.node.title || labels.form);
        continue;
      }
      const body = document.createElement('div');
      section.append(body);
      appenders[index] = mountUi(
        body,
        view.node,
        numbers,
        (values) => {
          if (!inactive.value && !props.readOnly) props.onReply?.(values);
        },
        initial,
        props.readOnly || !!view.error,
        (values) => {
          if (!props.readOnly) props.onDraft?.(values);
        },
        labels,
      );
    }
    failure.value = '';
  } catch (err) {
    failure.value = err instanceof Error ? err.message : String(err);
  }
  previous = next;
}

function schedule() {
  if (!scheduled) scheduled = requestAnimationFrame(render);
}

watch(() => [props.blocks, props.code, props.live], schedule);
watch([locale, () => props.initial, () => props.readOnly], () => {
  previous = [];
  schedule();
});

onMounted(render);
onBeforeUnmount(() => {
  cancelAnimationFrame(scheduled);
});
</script>

<template>
  <div v-if="failure" role="alert">{{ t('widgetError') }} {{ failure }}</div>
  <div v-else class="ui-block-wrap">
    <div ref="root" class="ui-block" :inert="inactive" />
    <small v-if="disabled && !live">{{ t('sendingTemporarilyUnavailable') }}</small>
  </div>
</template>

<style scoped>
.ui-block-wrap {
  min-width: 0;
}

.ui-block {
  display: grid;
  gap: 12px;
  grid-template-columns: minmax(0, 1fr);
  padding: 4px 0;
  color: var(--text);
  font-family: var(--ds-font-sans, system-ui, sans-serif);
  font-size: 13px;
  line-height: 1.5;
  /* Alias the clean widget token names directly to Cathedral's active theme. */
  --surface: var(--bg-elev, var(--ds-bg-elev));
  --danger: var(--err, var(--ds-err));
  --font-sans: var(--ds-font-sans, system-ui, sans-serif);
  --font-mono: var(--ds-font-mono, ui-monospace, monospace);
}

.ui-block :deep(.cu-scroll table) {
  border-collapse: collapse;
  max-width: 100%;
  font-size: 12.5px;
}

.ui-block :deep(.cu-scroll th),
.ui-block :deep(.cu-scroll td) {
  border: 1px solid var(--border);
  padding: 6px 8px;
  text-align: left;
}

.ui-block :deep(.cu-scroll th) {
  color: var(--text-muted);
  font-weight: 600;
}
</style>
