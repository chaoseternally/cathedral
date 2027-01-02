<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, onBeforeUnmount, onMounted, ref, useId, useTemplateRef, watch } from 'vue';
import { CatIcon } from '../ui';
import { formatWidgetReply, useWidgetDoctor, type WidgetProbeOutcome } from './useWidgetDoctor';
import { buildWidgetSrcdoc, readThemeTokens } from './widgetSrcdoc';

const props = defineProps<{
  code: string;
  title?: string;
  closed: boolean;
  index?: number;
  sessionId?: string;
  messageId?: string;
  live?: boolean;
  onWidgetReply?: (text: string) => void;
}>();

const emit = defineEmits<{ repaired: [code: string] }>();

const MIN_HEIGHT = 48;
const MAX_HEIGHT = 760;
/** After `cathedral:ready`, a candidate counts clean only if it stays error-free this long. */
const PROBE_SETTLE_MS = 800;
const PROBE_TIMEOUT_MS = 4000;

const widgetId = `widget-${useId().replace(/[^a-zA-Z0-9_-]/g, '')}-${props.index ?? 0}`;
const iframeRef = useTemplateRef<HTMLIFrameElement>('iframeRef');

const height = ref(120);
const mode = ref<'preview' | 'code'>('preview');
/** Candidate currently being probed by the doctor, mounted over the original. */
const probingCode = ref<string | null>(null);
// Plain (non-reactive) token bag: live theme sync goes through postMessage,
// so a theme flip must not rebuild `srcdoc` and reload the widget. New
// mounts (probes, new blocks) simply read the latest bag.
let currentTokens = readThemeTokens();

function clampHeight(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return MIN_HEIGHT;
  return Math.min(MAX_HEIGHT, Math.max(MIN_HEIGHT, Math.round(value)));
}

// ---------------------------------------------------------------------------
// Doctor probe: mount a candidate, wait for its `ready`, then ~800ms quiet.
// ---------------------------------------------------------------------------

let probeResolve: ((outcome: WidgetProbeOutcome) => void) | null = null;
let probeSettleTimer: number | undefined;
let probeTimeoutTimer: number | undefined;

function clearProbeTimers() {
  if (probeSettleTimer !== undefined) window.clearTimeout(probeSettleTimer);
  if (probeTimeoutTimer !== undefined) window.clearTimeout(probeTimeoutTimer);
  probeSettleTimer = undefined;
  probeTimeoutTimer = undefined;
}

function settleProbe(outcome: WidgetProbeOutcome) {
  if (!probeResolve) return;
  const resolve = probeResolve;
  probeResolve = null;
  clearProbeTimers();
  if (!outcome.ok) probingCode.value = null;
  resolve(outcome);
}

function probeCandidate(candidate: string): Promise<WidgetProbeOutcome> {
  return new Promise<WidgetProbeOutcome>((resolve) => {
    if (probeResolve) settleProbe({ ok: false, error: 'Superseded by a newer repair attempt.' });
    probeResolve = resolve;
    probingCode.value = candidate;
    probeTimeoutTimer = window.setTimeout(() => {
      settleProbe({ ok: false, error: 'Widget did not become ready in time.' });
    }, PROBE_TIMEOUT_MS);
  });
}

function handleProbeReady(readyHeight: number) {
  if (!probeResolve) return;
  if (readyHeight <= 0) {
    settleProbe({ ok: false, error: 'Widget rendered empty (height 0).' });
    return;
  }
  if (probeSettleTimer !== undefined) window.clearTimeout(probeSettleTimer);
  probeSettleTimer = window.setTimeout(() => settleProbe({ ok: true, height: readyHeight }), PROBE_SETTLE_MS);
}

const doctor = useWidgetDoctor({
  code: () => props.code,
  sessionId: () => props.sessionId,
  messageId: () => props.messageId,
  live: () => props.live,
  probe: probeCandidate,
  onRepaired: (code) => emit('repaired', code),
});

// Once the outcome is settled the doctor's own state carries the code that
// should stay mounted (the repair) or none of it (back to the original).
watch(
  () => doctor.status.value,
  (status) => {
    if (status === 'repaired' || status === 'failed' || status === 'idle') probingCode.value = null;
  },
);

const effectiveCode = computed(() => probingCode.value ?? doctor.repairedCode.value ?? props.code);
const srcdoc = computed(() =>
  props.closed ? buildWidgetSrcdoc(effectiveCode.value, widgetId, currentTokens) : '',
);
const displayTitle = computed(() => props.title?.trim() || t('widget'));

const badgeLabel = computed(() => {
  switch (doctor.status.value) {
    case 'repairing':
      return `${t('repairing')} ${doctor.attempt.value}/${doctor.limit}`;
    case 'repaired':
      return t('fixed');
    case 'failed':
      return t('copyFailure');
    default:
      return '';
  }
});

const badgeTitle = computed(() => {
  if (doctor.status.value === 'failed') {
    return doctor.lastError.value
      ? `${t('automaticRepairFailed')}: ${doctor.lastError.value}`
      : t('automaticRepairFailed');
  }
  if (doctor.status.value === 'repaired') {
    return doctor.detail.value || t('widgetRepairedAutomatically');
  }
  return doctor.detail.value || badgeLabel.value;
});

// ---------------------------------------------------------------------------
// Iframe <-> host messages
// ---------------------------------------------------------------------------

/** Runtime error seen while the turn was still streaming; doctor runs it on settle. */
let pendingError: string | null = null;

function reportRuntimeError(message: string) {
  if (props.live) {
    pendingError = message;
    return;
  }
  void doctor.handleError(message);
}

watch(
  () => props.live,
  (live, previous) => {
    if (previous && !live && pendingError && props.closed) {
      const message = pendingError;
      pendingError = null;
      void doctor.handleError(message);
    }
  },
);

function onMessage(event: MessageEvent) {
  if (event.source !== iframeRef.value?.contentWindow) return;
  const data = event.data as
    | { type?: unknown; widgetId?: unknown; height?: unknown; message?: unknown; data?: unknown; label?: unknown }
    | null;
  if (!data || typeof data !== 'object' || data.widgetId !== widgetId) return;

  switch (data.type) {
    case 'cathedral:resize': {
      const next = Number(data.height);
      if (Number.isFinite(next) && next > 0) height.value = clampHeight(next);
      break;
    }
    case 'cathedral:ready': {
      const readyHeight = Number(data.height);
      if (probeResolve) {
        handleProbeReady(readyHeight);
      } else if (readyHeight <= 0) {
        if (props.closed) reportRuntimeError('Widget rendered empty (height 0).');
      } else {
        height.value = clampHeight(readyHeight);
      }
      break;
    }
    case 'cathedral:error': {
      const message = typeof data.message === 'string' && data.message ? data.message : 'Widget error';
      if (probeResolve) {
        settleProbe({ ok: false, error: message });
      } else if (props.closed) {
        reportRuntimeError(message);
      }
      break;
    }
    case 'cathedral:reply': {
      const text = formatWidgetReply(data.data, data.label);
      if (text) props.onWidgetReply?.(text);
      break;
    }
    default:
      break;
  }
}

// Live theme sync: Cathedral flips `data-theme`/`data-ds-theme` (and may
// toggle classes) on <html>; forward fresh tokens instead of rebuilding.
let themeObserver: MutationObserver | null = null;

function syncTheme() {
  currentTokens = readThemeTokens();
  iframeRef.value?.contentWindow?.postMessage(
    { type: 'cathedral:theme', widgetId, tokens: currentTokens },
    '*',
  );
}

watch(
  () => props.closed,
  (closed) => {
    if (closed) doctor.checkFailedCache();
  },
  { immediate: true },
);

onMounted(() => {
  window.addEventListener('message', onMessage);
  if (typeof MutationObserver !== 'undefined' && document.documentElement) {
    themeObserver = new MutationObserver(syncTheme);
    const themeRoot = document.querySelector('.app') ?? document.documentElement;
    themeObserver.observe(themeRoot, {
      attributes: true,
      attributeFilter: ['data-theme', 'data-ds-theme', 'class'],
    });
  }
  if (props.closed) doctor.checkFailedCache();
});

onBeforeUnmount(() => {
  window.removeEventListener('message', onMessage);
  themeObserver?.disconnect();
  clearProbeTimers();
  probeResolve = null;
});
</script>

<template>
  <div v-if="!closed" class="widget-card widget-card--streaming">
    <span class="widget-pulse" aria-hidden="true" />
    <span class="widget-streaming-text">
      {{ t('buildingWidget') }}<template v-if="title?.trim()"> {{ title.trim() }}</template>
    </span>
  </div>

  <div v-else class="widget-card">
    <div class="widget-head">
      <span class="widget-title" :title="displayTitle">{{ displayTitle }}</span>
      <span
        v-if="badgeLabel"
        class="widget-badge"
        :class="`widget-badge--${doctor.status.value}`"
        :title="badgeTitle"
      >
        <span v-if="doctor.status.value === 'repairing'" class="widget-spinner" aria-hidden="true" />
        <CatIcon v-else-if="doctor.status.value === 'repaired'" name="check" :size="11" />
        <CatIcon v-else-if="doctor.status.value === 'failed'" name="warn" :size="11" />
        {{ badgeLabel }}
      </span>
      <span class="widget-head-spacer" />
      <button
        v-if="doctor.status.value === 'failed'"
        type="button"
        class="widget-btn"
        :title="t('retryAutomaticRepair')"
        @click="doctor.retry()"
      >
        <CatIcon name="refresh" :size="11" />
        {{ t('retry') }}
      </button>
      <button
        type="button"
        class="widget-btn"
        :aria-pressed="mode === 'code'"
        :title="mode === 'preview' ? t('showWidgetCode') : t('showWidgetPreview')"
        @click="mode = mode === 'preview' ? 'code' : 'preview'"
      >
        <CatIcon :name="mode === 'preview' ? 'file-code' : 'eye'" :size="11" />
        {{ mode === 'preview' ? t('code') : t('preview') }}
      </button>
    </div>

    <div v-if="doctor.status.value === 'failed'" class="widget-error" role="alert">
      <span class="widget-error-text">
        {{ t('couldNotRepairWidget') }}<template v-if="doctor.lastError.value">: {{ doctor.lastError.value }}</template>
      </span>
      <button type="button" class="widget-btn" @click="doctor.retry()">
        <CatIcon name="refresh" :size="11" />
        {{ t('retry') }}
      </button>
    </div>

    <iframe
      v-show="mode === 'preview'"
      ref="iframeRef"
      class="widget-frame"
      sandbox="allow-scripts"
      :srcdoc="srcdoc"
      :style="{ height: `${height}px` }"
      :title="displayTitle"
      loading="lazy"
    />
    <pre v-if="mode === 'code'" class="widget-code"><code>{{ effectiveCode }}</code></pre>
  </div>
</template>

<style scoped>
.widget-card {
  margin: 8px 0;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--bg-elev);
  overflow: hidden;
}

.widget-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 8px 4px 10px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--border);
  font-size: 11.5px;
  color: var(--text-muted);
}

.widget-title {
  font-weight: 600;
  color: var(--text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.widget-head-spacer {
  flex: 1;
}

.widget-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 7px;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: transparent;
  color: var(--text-muted);
  font-size: 11px;
  cursor: pointer;
}

.widget-btn:hover {
  color: var(--accent);
  border-color: var(--border-strong);
}

.widget-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0 8px;
  border: 1px solid var(--border);
  border-radius: 99px;
  font-size: 10.5px;
  white-space: nowrap;
}

.widget-badge--repaired {
  color: var(--ok);
  border-color: var(--ok);
}

.widget-badge--failed {
  color: var(--err);
  border-color: var(--err);
}

.widget-badge--repairing {
  color: var(--accent);
  border-color: var(--accent);
}

.widget-spinner {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  border: 2px solid currentColor;
  border-top-color: transparent;
  animation: widget-spin 700ms linear infinite;
}

@keyframes widget-spin {
  to {
    transform: rotate(360deg);
  }
}

.widget-frame {
  display: block;
  width: 100%;
  border: 0;
  background: transparent;
  transition: height 160ms ease;
}

.widget-code {
  margin: 0;
  padding: 8px 10px;
  max-height: 400px;
  overflow: auto;
  font-size: 11.5px;
  line-height: 1.45;
}

.widget-error {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-bottom: 1px solid var(--border);
  background: var(--diff-del);
  color: var(--err);
  font-size: 11.5px;
}

.widget-error-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.widget-card--streaming {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  color: var(--text-dim);
  font-size: 12px;
}

.widget-pulse {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--accent);
  animation: widget-pulse 1.4s ease-in-out infinite;
}

@keyframes widget-pulse {
  0%,
  100% {
    opacity: 0.35;
  }
  50% {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .widget-frame {
    transition: none;
  }
  .widget-pulse,
  .widget-spinner {
    animation: none;
  }
}
</style>
