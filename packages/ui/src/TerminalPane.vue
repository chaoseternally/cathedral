<script setup lang="ts">
import { inject, onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue';
import { FitAddon, Ghostty, Terminal } from 'ghostty-web';
import { api } from './api';
import PluginSlot from './plugins/PluginSlot.vue';
import { terminalFocusKey } from './terminalFocus';
import { sidebarResizingKey } from './sidebarResize';
import { terminalAppearanceKey } from './terminalConfig';
import { mutedTerminalTheme } from './terminalPalette';
import type { ITerminalOptions } from 'ghostty-web';
import type { TerminalExit, TerminalReady, TerminalResize } from './types';

const props = withDefaults(defineProps<{ terminalId: string; visible?: boolean }>(), { visible: true });

type Status = 'connecting' | 'open' | 'reconnecting' | 'exited' | 'lost' | 'missing' | 'failed';

const hostEl = useTemplateRef<HTMLDivElement>('hostEl');
const status = ref<Status>('connecting');
const exitCode = ref<number | null>(null);
const notice = ref('');
const sidebarResizing = inject(sidebarResizingKey);
const encoder = new TextEncoder();
const RETRY_WINDOW_MS = 60_000;
let term: Terminal | undefined;
let fitAddon: FitAddon | undefined;
let observer: ResizeObserver | undefined;
let socket: WebSocket | undefined;
let disposed = false;
let retryTimer: number | undefined;
let connectTimer: number | undefined;
let retryDeadline = 0;
let retryAttempt = 0;

function fitToPane() {
  // Keep the existing canvas while the sidebar moves: resizing the Ghostty
  // grid recreates the canvas backing store and repaints the terminal.
  // Also skip pre-open resizes: ws.onmessage replays the PTY snapshot and
  // fits immediately after, avoiding a ~6s ghostty-web WASM resize stall on
  // freshly allocated 80x24 instances.
  if (sidebarResizing?.value || status.value !== 'open' || !props.visible) return;
  const size = fitAddon?.proposeDimensions();
  if (!term || !size) return;
  if (term.cols !== size.cols || term.rows !== size.rows) term.resize(size.cols, size.rows);
}

watch(() => props.visible, (visible) => {
  if (visible) fitToPane();
}, { flush: 'post' });

if (sidebarResizing) {
  watch(sidebarResizing, (resizing) => {
    if (!resizing) fitToPane();
  }, { flush: 'post' });
}

function sendResize() {
  if (sidebarResizing?.value || !term || socket?.readyState !== WebSocket.OPEN) return;
  const frame: TerminalResize = { type: 'resize', cols: term.cols, rows: term.rows };
  socket.send(JSON.stringify(frame));
}

function scheduleRetry() {
  const now = performance.now();
  if (!retryDeadline) retryDeadline = now + RETRY_WINDOW_MS;
  const remaining = retryDeadline - now;
  if (remaining <= 0) {
    status.value = 'lost';
    notice.value = 'Соединение потеряно. Если демон не перезапускался, оболочка продолжает работать.';
    return;
  }
  status.value = 'reconnecting';
  const delay = Math.min(5000, 300 * 2 ** Math.min(retryAttempt++, 4));
  retryTimer = window.setTimeout(connect, Math.min(delay, remaining));
}

function connect() {
  if (disposed || !term) return;
  const timeout = retryDeadline ? Math.min(5000, retryDeadline - performance.now()) : 5000;
  if (timeout <= 0) {
    scheduleRetry();
    return;
  }
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const ws = new WebSocket(`${proto}//${location.host}/ws/terminals/${encodeURIComponent(props.terminalId)}`);
  ws.binaryType = 'arraybuffer';
  socket = ws;
  connectTimer = window.setTimeout(() => ws.close(), timeout);
  let replaySize: TerminalReady | undefined;

  ws.onmessage = (event) => {
    if (socket !== ws || !term) return;
    if (typeof event.data === 'string') {
      const msg = JSON.parse(event.data) as TerminalReady | TerminalExit;
      if (msg.type === 'ready') {
        replaySize = msg;
      } else if (msg.type === 'exit') {
        exitCode.value = msg.code;
        status.value = 'exited';
      }
      return;
    }
    const data = new Uint8Array(event.data as ArrayBuffer);
    if (!replaySize) {
      if (data.byteLength > 0) term.write(data);
    } else {
      // Apply the old grid and the snapshot together so a ResizeObserver
      // callback cannot fit the pane between the ready and snapshot frames.
      term.reset();
      term.resize(replaySize.cols, replaySize.rows);
      // ghostty-web 0.4.0 alloc(0) returns -1, which throws RangeError in Uint8Array.set.
      if (data.byteLength > 0) term.write(data);
      replaySize = undefined;
      window.clearTimeout(connectTimer);
      retryAttempt = 0;
      retryDeadline = 0;
      // Don't rely on onResize: the fitted dimensions may not have changed.
      status.value = 'open';
      notice.value = '';
      fitToPane();
      sendResize();
    }
  };

  ws.onclose = async () => {
    if (socket !== ws) return;
    window.clearTimeout(connectTimer);
    socket = undefined;
    if (disposed || status.value === 'exited') return;
    retryDeadline ||= performance.now() + RETRY_WINDOW_MS;
    status.value = 'reconnecting';
    // An unsuccessful upgrade is opaque in browsers. Check if the daemon
    // still knows the terminal before retrying an ID from a saved layout.
    const exists = await api.terminalExists(props.terminalId).catch(() => true);
    if (disposed) return;
    if (!exists) {
      status.value = 'missing';
      notice.value = 'Терминал больше недоступен. Открой новую вкладку терминала.';
      return;
    }
    scheduleRetry();
  };
}

function manualReconnect() {
  retryAttempt = 0;
  retryDeadline = 0;
  status.value = 'reconnecting';
  connect();
}

const terminalFocus = inject(terminalFocusKey);
const appearance = inject(terminalAppearanceKey);
if (terminalFocus) {
  watch([terminalFocus, status, () => props.visible], ([request, state, visible]) => {
    if (!request || request.terminalId !== props.terminalId || state !== 'open' || !visible) return;
    terminalFocus.value = undefined;
    // Loading the emulator and attaching to the PTY are asynchronous; don't
    // take focus back if the user has since moved to another control.
    if (document.activeElement === request.origin) term?.focus();
  }, { flush: 'post' });
}

onMounted(async () => {
  if (!props.terminalId) {
    status.value = 'missing';
    notice.value = 'Терминал не привязан к проекту.';
    return;
  }
  try {
    // Give each terminal its own Ghostty WASM instance so freeing/resetting
    // one terminal cannot corrupt or stall resize() in another terminal
    // (ghostty-web 0.4.0 shared-heap resize stall) and closed tabs release
    // their linear memory back to GC.
    const ghostty = await Ghostty.load();
    const host = hostEl.value;
    if (disposed || !host) return;
    // Snapshot the provided profile: running shells keep their appearance even
    // if the user saves a new config (a new tab/view picks up the new options).
    const overrides: ITerminalOptions = appearance ? { ...appearance.value } : {};
    const theme = { ...mutedTerminalTheme, ...(overrides.theme || {}) };
    host.style.backgroundColor = theme.background ?? mutedTerminalTheme.background!;
    term = new Terminal({
      fontSize: 12.5,
      fontFamily: '"Geist Mono Variable", "Geist Mono", ui-monospace, monospace',
      cursorBlink: true,
      scrollback: 2000,
      ...overrides,
      theme,
      ghostty,
    });
    fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(host);
    term.onData((data) => {
      if (status.value === 'open' && socket?.readyState === WebSocket.OPEN) socket.send(encoder.encode(data));
    });
    term.onResize(() => {
      if (status.value === 'open') sendResize();
    });
    observer = new ResizeObserver(fitToPane);
    observer.observe(host);
    connect();
  } catch (err) {
    status.value = 'failed';
    notice.value = 'Не удалось загрузить ghostty-web: ' + (err instanceof Error ? err.message : String(err));
  }
});

onBeforeUnmount(() => {
  disposed = true;
  window.clearTimeout(retryTimer);
  window.clearTimeout(connectTimer);
  socket?.close();
  socket = undefined;
  observer?.disconnect();
  term?.dispose();
});
</script>

<template>
  <div class="terminal-pane">
    <PluginSlot name="cathedral-terminal:header-actions" :context="{ terminalId: props.terminalId }" />
    <div ref="hostEl" class="terminal-host" />
    <div v-if="status !== 'open'" class="terminal-state" :class="'terminal-' + status">
      <span v-if="status === 'connecting'">Подключение к терминалу…</span>
      <span v-else-if="status === 'reconnecting'">Переподключение…</span>
      <span v-else-if="status === 'exited'">Процесс завершён с кодом {{ exitCode }}</span>
      <template v-else>
        <span>{{ notice }}</span>
        <button v-if="status === 'lost'" type="button" class="btn" @click="manualReconnect">Переподключиться</button>
      </template>
    </div>
  </div>
</template>
