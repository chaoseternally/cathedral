<script setup lang="ts">
import { inject, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { FitAddon } from '@xterm/addon-fit';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { api } from './api';
import { terminalFocusKey } from './terminalFocus';
import type { TerminalExit, TerminalReady, TerminalResize } from './types';

const props = defineProps<{ terminalId: string }>();

type Status = 'connecting' | 'open' | 'reconnecting' | 'exited' | 'lost' | 'missing' | 'failed';

const hostEl = ref<HTMLDivElement | null>(null);
const status = ref<Status>('connecting');
const exitCode = ref<number | null>(null);
const notice = ref('');
const encoder = new TextEncoder();
const RETRY_WINDOW_MS = 60_000;
let term: Terminal | undefined;
let fitAddon: FitAddon | undefined;
let observer: ResizeObserver | undefined;
let fitSuspended = false;
let socket: WebSocket | undefined;
let disposed = false;
let retryTimer: number | undefined;
let connectTimer: number | undefined;
let retryDeadline = 0;
let retryAttempt = 0;

function palette(el: HTMLElement) {
  const style = getComputedStyle(el);
  const read = (name: string, fallback: string) => style.getPropertyValue(name).trim() || fallback;
  return {
    background: read('--bg-panel', '#0a0b0b'),
    foreground: read('--text', '#e8e6e3'),
    cursor: read('--accent', '#95bcb6'),
    cursorAccent: read('--accent-fg', '#0a0b0b'),
    selectionBackground: read('--bg-active', '#22282a'),
  };
}

function fitToPane() {
  if (!fitSuspended) fitAddon?.fit();
}

function sendResize() {
  if (!term || socket?.readyState !== WebSocket.OPEN) return;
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
  let replaying = false;

  ws.onmessage = (event) => {
    if (socket !== ws || !term) return;
    if (typeof event.data === 'string') {
      const msg = JSON.parse(event.data) as TerminalReady | TerminalExit;
      if (msg.type === 'ready') {
        // Replay at the old PTY size, then fit to this pane and send its size.
        replaying = true;
        fitSuspended = true;
        term.reset();
        term.resize(msg.cols, msg.rows);
      } else if (msg.type === 'exit') {
        exitCode.value = msg.code;
        status.value = 'exited';
      }
      return;
    }
    const data = new Uint8Array(event.data as ArrayBuffer);
    if (!replaying) {
      term.write(data);
      return;
    }
    replaying = false;
    // xterm parses writes asynchronously, so keep the replay grid until it
    // has applied the snapshot. Later live writes are already queued behind it.
    term.write(data, () => {
      if (socket !== ws) return;
      window.clearTimeout(connectTimer);
      fitSuspended = false;
      fitToPane();
      if (status.value === 'exited') return;
      retryAttempt = 0;
      retryDeadline = 0;
      sendResize();
      status.value = 'open';
      notice.value = '';
    });
  };

  ws.onclose = async () => {
    if (socket !== ws) return;
    window.clearTimeout(connectTimer);
    if (disposed || status.value === 'exited') return;
    socket = undefined;
    fitSuspended = false;
    fitToPane();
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
if (terminalFocus) {
  watch([terminalFocus, status], ([request, state]) => {
    if (!request || request.terminalId !== props.terminalId || state !== 'open') return;
    terminalFocus.value = undefined;
    // Loading the emulator and attaching to the PTY are asynchronous; don't
    // take focus back if the user has since moved to another control.
    if (document.activeElement === request.origin) term?.focus();
  }, { flush: 'post' });
}

onMounted(() => {
  if (!props.terminalId) {
    status.value = 'missing';
    notice.value = 'Терминал не привязан к проекту.';
    return;
  }
  try {
    const host = hostEl.value;
    if (!host) return;
    term = new Terminal({
      fontSize: 12.5,
      fontFamily: '"Geist Mono Variable", "Geist Mono", ui-monospace, monospace',
      cursorBlink: true,
      cursorInactiveStyle: 'none',
      scrollback: 2000,
      theme: palette(host),
    });
    fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(host);
    term.onData((data) => {
      if (status.value === 'open' && socket?.readyState === WebSocket.OPEN) socket.send(encoder.encode(data));
    });
    term.onBinary((data) => {
      if (status.value === 'open' && socket?.readyState === WebSocket.OPEN) {
        socket.send(Uint8Array.from(data, (byte) => byte.charCodeAt(0)));
      }
    });
    term.onResize(() => {
      if (status.value === 'open') sendResize();
    });
    observer = new ResizeObserver(fitToPane);
    observer.observe(host);
    fitToPane();
    connect();
  } catch (err) {
    status.value = 'failed';
    notice.value = 'Не удалось открыть xterm.js: ' + (err instanceof Error ? err.message : String(err));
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
