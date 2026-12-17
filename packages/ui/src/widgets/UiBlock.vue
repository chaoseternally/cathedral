<script setup lang="ts">
import { locale, t } from '../i18n/index.ts';
import { computed, onBeforeUnmount, onMounted, ref, toRaw, useId, useTemplateRef, watch } from 'vue';
import type { UiSource } from './parseWidgets';
import { createUiGroup, diffUi, type UiView } from './uiStream';
import { uiNumbers } from './uiNumbers';
import { mountUi } from './uiRuntime';
import { buildWidgetSrcdoc, readThemeTokens } from './widgetSrcdoc';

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
const frame = useTemplateRef<HTMLIFrameElement>('frame');
const widgetId = useId();
const height = ref(48);
const failure = ref('');
const inactive = computed(() => props.disabled || props.live || props.blocks?.some(b => !b.closed));

// Only application code enters srcdoc. The parent sends validated data and patch indices.
const srcdoc = buildWidgetSrcdoc(`<main style="display:grid;gap:12px;grid-template-columns:minmax(0,1fr)"></main><script>
  const makeNumbers = (${uiNumbers.toString()});
  let numbers;
  const mount = (${mountUi.toString()});
  const root = document.querySelector('main');
  const appenders = [];
  function text(parent, tag, value) {
    const el = document.createElement(tag);
    el.textContent = value;
    parent.append(el);
    return el;
  }
  window.addEventListener('message', event => {
    if (event.source !== parent || event.data?.type !== 'ui:patch') return;
    const {patches, count, initial, readOnly, inline, language, labels} = event.data;
    if (document.documentElement.lang !== language || !numbers) {
      document.documentElement.lang = language;
      numbers = makeNumbers(language);
    }
    while (root.childElementCount > count) root.lastElementChild.remove();
    appenders.length = count;
    for (const {index, append, view} of patches) {
      if (append) {
        appenders[index](append);
        continue;
      }
      const section = document.createElement('section');
      if (root.children[index]) root.children[index].replaceWith(section);
      else root.append(section);
      appenders[index] = undefined;
      if (view.title) text(section, 'strong', view.title);
      if (view.error) text(section, 'div', labels.error + ' ' + view.error).setAttribute('role', 'alert');
      if (view.note) text(section, 'small', view.note);
      if (!view.node) continue;
      if (inline && view.node.t === 'form') {
        if (!view.title) text(section, 'strong', view.node.title || labels.form);
        continue;
      }
      const body = document.createElement('div');
      section.append(body);
      appenders[index] = mount(body, view.node, numbers, values => window.cathedral.reply(values), initial, readOnly || !!view.error,
        values => parent.postMessage({type:'ui:draft', widgetId:${JSON.stringify(widgetId)}, values}, '*'), labels);
    }
  });
<\/script>`, widgetId, readThemeTokens());

let previous: UiView[] = [];
let ready = false;
let scheduled = 0;
function render() {
  scheduled = 0;
  const target = frame.value?.contentWindow;
  if (!target || !ready) return;
  const next = views.value;
  const patches = diffUi(previous, next);
  if (patches.length || next.length !== previous.length) {
    target.postMessage({
      language: locale.value, labels: {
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
      },
      type: 'ui:patch', patches, count: next.length, inline: !!props.blocks,
      initial: toRaw(props.initial), readOnly: props.readOnly,
    }, '*');
  }
  previous = next;
}

function schedule() {
  if (ready && !scheduled) scheduled = requestAnimationFrame(render);
}
watch(() => [props.blocks, props.code, props.live], schedule);
watch([locale, () => props.initial, () => props.readOnly], () => {
  previous = [];
  schedule();
});

function receive(event: MessageEvent) {
  if (!frame.value || event.source !== frame.value.contentWindow || event.data?.widgetId !== widgetId) return;
  const msg = event.data;
  switch (msg.type) {
    case 'cathedral:ready':
      previous = [];
      ready = true;
      schedule();
      break;
    case 'cathedral:resize':
      if (Number.isFinite(msg.height)) height.value = Math.min(760, Math.max(48, msg.height));
      break;
    case 'cathedral:error':
      failure.value = String(msg.message);
      break;
    case 'ui:draft':
      if (!props.readOnly) props.onDraft?.(msg.values);
      break;
    case 'cathedral:reply':
      if (!inactive.value && !props.readOnly) props.onReply?.(msg.data);
  }
}

const observer = new MutationObserver(() => {
  frame.value?.contentWindow?.postMessage({ type: 'cathedral:theme', widgetId, tokens: readThemeTokens() }, '*');
});
onMounted(() => {
  window.addEventListener('message', receive);
  observer.observe(document.documentElement, {
    attributes: true, attributeFilter: ['data-theme', 'data-ds-theme', 'class'],
  });
});
onBeforeUnmount(() => {
  cancelAnimationFrame(scheduled);
  window.removeEventListener('message', receive);
  observer.disconnect();
});
</script>

<template>
  <div v-if="failure" role="alert">{{ t('widgetError') }} {{ failure }}</div>
  <div v-else>
    <iframe ref="frame" sandbox="allow-scripts" :srcdoc="srcdoc" :inert="inactive"
      :style="{ height: height + 'px' }" :title="blocks?.[0]?.title || t('widget')" />
    <small v-if="disabled && !live">{{ t('sendingTemporarilyUnavailable') }}</small>
  </div>
</template>

<style scoped>
iframe { display: block; width: 100%; border: 0; }
</style>
