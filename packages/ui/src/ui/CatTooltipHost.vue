<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue';

const SHOW_DELAY_MS = 260;
const WARM_WINDOW_MS = 220;
const MARGIN_PX = 8;
const GAP_PX = 7;

const visible = ref(false);
const text = ref('');
const placement = ref<'top' | 'bottom'>('bottom');
const tooltipStyle = ref<Record<string, string>>({});
const inheritedTheme = ref('blooming-dark');
const teleportTarget = ref<HTMLElement | string>('body');
const tipEl = ref<HTMLElement | null>(null);

let activeTarget: HTMLElement | null = null;
let showTimer: number | null = null;
let lastHiddenAt = 0;

function clearShowTimer() {
  if (showTimer !== null) {
    window.clearTimeout(showTimer);
    showTimer = null;
  }
}

function restoreNativeTitle(el: HTMLElement | null) {
  if (!el) return;
  const saved = el.dataset.catNativeTitle;
  if (saved !== undefined) {
    if (!el.hasAttribute('title')) el.setAttribute('title', saved);
    delete el.dataset.catNativeTitle;
  }
}

function readTooltipText(el: HTMLElement): string {
  const explicit = el.getAttribute('data-tooltip');
  if (explicit && explicit.trim()) return explicit.trim();
  const title = el.getAttribute('title');
  if (title && title.trim()) return title.trim();
  const stashed = el.dataset.catNativeTitle;
  if (stashed && stashed.trim()) return stashed.trim();
  return '';
}

function findTooltipHost(start: EventTarget | null): HTMLElement | null {
  if (!(start instanceof Element)) return null;
  let cur: Element | null = start;
  while (cur) {
    if (cur instanceof HTMLElement) {
      if (cur.tagName === 'IFRAME') return null;
      if (cur.hasAttribute('data-tooltip-suppress')) return null;
      const content = readTooltipText(cur);
      if (content) return cur;
    }
    cur = cur.parentElement;
  }
  return null;
}

function detectTheme(el: HTMLElement) {
  const host = el.closest<HTMLElement>('[data-ds-theme], [data-theme]');
  inheritedTheme.value =
    host?.getAttribute('data-ds-theme') || host?.getAttribute('data-theme') || 'blooming-dark';
}

function updateTeleportTarget(el: HTMLElement) {
  const dialog = el.closest<HTMLDialogElement>('dialog[open]');
  teleportTarget.value = dialog ?? 'body';
}

function placeTooltip() {
  const target = activeTarget;
  const tip = tipEl.value;
  if (!target || !tip || !target.isConnected) {
    hide(true);
    return;
  }
  const rect = target.getBoundingClientRect();
  if (rect.width === 0 && rect.height === 0) {
    hide(true);
    return;
  }
  const tipRect = tip.getBoundingClientRect();
  const vw = window.innerWidth;
  const vh = window.innerHeight;

  const belowSpace = vh - rect.bottom - GAP_PX - MARGIN_PX;
  const aboveSpace = rect.top - GAP_PX - MARGIN_PX;
  const showAbove = belowSpace < tipRect.height && aboveSpace > belowSpace;
  placement.value = showAbove ? 'top' : 'bottom';

  let left = rect.left + rect.width / 2 - tipRect.width / 2;
  left = Math.max(MARGIN_PX, Math.min(vw - tipRect.width - MARGIN_PX, left));

  let top = showAbove
    ? rect.top - tipRect.height - GAP_PX
    : rect.bottom + GAP_PX;
  top = Math.max(MARGIN_PX, Math.min(vh - tipRect.height - MARGIN_PX, top));

  tooltipStyle.value = {
    left: `${Math.round(left)}px`,
    top: `${Math.round(top)}px`,
  };
}

function showFor(el: HTMLElement, immediate = false) {
  const content = readTooltipText(el);
  if (!content) return;

  if (activeTarget && activeTarget !== el) {
    restoreNativeTitle(activeTarget);
  }
  activeTarget = el;

  // Synchronously strip native `title` before the browser's tooltip timer fires.
  const currentTitle = el.getAttribute('title');
  if (currentTitle !== null) {
    el.dataset.catNativeTitle = currentTitle;
    el.removeAttribute('title');
  }

  detectTheme(el);
  updateTeleportTarget(el);
  text.value = content;
  clearShowTimer();

  const warm = Date.now() - lastHiddenAt < WARM_WINDOW_MS;
  const reveal = () => {
    if (activeTarget !== el || !el.isConnected) return;
    const fresh = readTooltipText(el);
    if (!fresh) {
      hide(true);
      return;
    }
    text.value = fresh;
    visible.value = true;
    void nextTick(() => placeTooltip());
  };

  if (immediate || visible.value || warm) {
    reveal();
  } else {
    showTimer = window.setTimeout(reveal, SHOW_DELAY_MS);
  }
}

function hide(immediate = false) {
  clearShowTimer();
  if (visible.value) {
    visible.value = false;
    lastHiddenAt = immediate ? 0 : Date.now();
  }
  restoreNativeTitle(activeTarget);
  activeTarget = null;
}

function onPointerOver(event: PointerEvent) {
  if (event.pointerType === 'touch') return;
  const host = findTooltipHost(event.target);
  if (!host) {
    if (activeTarget) hide();
    return;
  }
  if (host === activeTarget) return;
  showFor(host);
}

function onPointerOut(event: PointerEvent) {
  if (!activeTarget) return;
  const related = event.relatedTarget as Node | null;
  if (related && activeTarget.contains(related)) return;
  const nextHost = findTooltipHost(related);
  if (nextHost) {
    showFor(nextHost);
    return;
  }
  hide();
}

function onFocusIn(event: FocusEvent) {
  const target = event.target;
  if (!(target instanceof HTMLElement)) return;
  if (!target.matches(':focus-visible')) return;
  const host = findTooltipHost(target);
  if (host) showFor(host, true);
}

function onFocusOut() {
  hide(true);
}

function onPointerDown() {
  hide(true);
}

function onScroll() {
  if (visible.value || activeTarget) hide(true);
}

function onKeyDown(event: KeyboardEvent) {
  if (event.key === 'Escape' && (visible.value || activeTarget)) {
    hide(true);
  }
}

function onWindowBlur() {
  hide(true);
}

onMounted(() => {
  document.addEventListener('pointerover', onPointerOver, true);
  document.addEventListener('pointerout', onPointerOut, true);
  document.addEventListener('pointerdown', onPointerDown, true);
  document.addEventListener('focusin', onFocusIn, true);
  document.addEventListener('focusout', onFocusOut, true);
  document.addEventListener('scroll', onScroll, true);
  document.addEventListener('keydown', onKeyDown, true);
  window.addEventListener('blur', onWindowBlur);
  window.addEventListener('resize', onScroll);
});

onBeforeUnmount(() => {
  hide(true);
  document.removeEventListener('pointerover', onPointerOver, true);
  document.removeEventListener('pointerout', onPointerOut, true);
  document.removeEventListener('pointerdown', onPointerDown, true);
  document.removeEventListener('focusin', onFocusIn, true);
  document.removeEventListener('focusout', onFocusOut, true);
  document.removeEventListener('scroll', onScroll, true);
  document.removeEventListener('keydown', onKeyDown, true);
  window.removeEventListener('blur', onWindowBlur);
  window.removeEventListener('resize', onScroll);
});
</script>

<template>
  <Teleport :to="teleportTarget">
    <div
      v-if="visible && text"
      ref="tipEl"
      role="tooltip"
      class="cat-tooltip ds-scope"
      :class="`cat-tooltip--${placement}`"
      :data-ds-theme="inheritedTheme"
      :style="tooltipStyle"
    >
      {{ text }}
    </div>
  </Teleport>
</template>

<style>
.cat-tooltip {
  position: fixed;
  z-index: 9999;
  max-width: min(360px, calc(100vw - 16px));
  padding: 5px 9px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-text);
  box-shadow: var(--ds-shadow-popover);
  font-family: var(--ds-font-sans);
  font-size: var(--ds-text-xs);
  line-height: 1.45;
  white-space: pre-line;
  word-break: break-word;
  pointer-events: none;
  user-select: none;
  animation: cat-tooltip-in 110ms var(--ds-ease-out, cubic-bezier(0.16, 1, 0.3, 1));
}

@keyframes cat-tooltip-in {
  from {
    opacity: 0;
    transform: translateY(2px) scale(0.98);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

.cat-tooltip--top {
  animation-name: cat-tooltip-in-top;
}

@keyframes cat-tooltip-in-top {
  from {
    opacity: 0;
    transform: translateY(-2px) scale(0.98);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .cat-tooltip {
    animation: none;
  }
}
</style>
