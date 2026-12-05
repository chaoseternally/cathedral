<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { api } from './api';
import {
  parseTerminalConfig,
  terminalConfigLimit,
  terminalPaletteKeys,
  type TerminalConfigIssue,
} from './terminalConfig';
import type { ITheme } from 'ghostty-web';

const props = defineProps<{
  saved: string;
  loading?: boolean;
  loadError?: string;
}>();

const emit = defineEmits<{
  (e: 'applied', config: string): void;
  (e: 'retry'): void;
}>();

const MAX_VISIBLE_ISSUES = 30;

const EXAMPLE = `# размер и шрифт
font-size = 13
font-family = "JetBrains Mono"

# цвета
background = #0a0b0b
foreground = #e8e6e3
cursor-color = #95bcb6

# палитра ANSI
palette = 1=#e06c75
palette = 2=#9fc08b`;

const draft = ref(props.saved);
const saving = ref(false);
const status = ref('');
const saveError = ref('');

watch(
  () => props.saved,
  (value) => {
    draft.value = value;
  },
);

watch(draft, () => {
  status.value = '';
  saveError.value = '';
});

const parsed = computed(() => parseTerminalConfig(draft.value));

const issueGroups = computed(() => {
  const errors: TerminalConfigIssue[] = [];
  const warnings: TerminalConfigIssue[] = [];
  for (const issue of parsed.value.issues) (issue.severity === 'error' ? errors : warnings).push(issue);
  return { errors, warnings, ordered: [...errors, ...warnings] };
});
const errors = computed(() => issueGroups.value.errors);
const visibleIssues = computed(() => issueGroups.value.ordered.slice(0, MAX_VISIBLE_ISSUES));
const hiddenIssues = computed(() => Math.max(0, issueGroups.value.ordered.length - MAX_VISIBLE_ISSUES));

// An invalid draft shows the last saved appearance instead of a partial one.
const savedOptions = computed(() => {
  const result = parseTerminalConfig(props.saved);
  return result.issues.some((i) => i.severity === 'error') ? {} : result.options;
});
const previewOptions = computed(() => (errors.value.length ? savedOptions.value : parsed.value.options));

const dirty = computed(() => draft.value !== props.saved);
const byteCount = computed(() => {
  if (draft.value.length > terminalConfigLimit) return draft.value.length;
  return new TextEncoder().encode(draft.value).byteLength;
});
const overLimit = computed(() => byteCount.value > terminalConfigLimit);

const canApply = computed(
  () =>
    !saving.value &&
    !props.loading &&
    !props.loadError &&
    errors.value.length === 0 &&
    !overLimit.value &&
    dirty.value,
);

function issueLine(issue: TerminalConfigIssue): string {
  return issue.line > 0 ? `Строка ${issue.line}:` : 'Конфиг:';
}

async function apply() {
  if (!canApply.value) return;
  saving.value = true;
  status.value = '';
  saveError.value = '';
  const raw = draft.value; // send exactly what the user typed: no trim, no rewrite
  try {
    const res = await api.saveTerminalConfig(raw);
    emit('applied', res.config);
    status.value = 'Применено — новые терминальные вкладки используют этот конфиг';
  } catch (err) {
    saveError.value = 'Не удалось применить: ' + (err instanceof Error ? err.message : String(err));
  } finally {
    saving.value = false;
  }
}

// Unconfigured core colors follow the app palette (same CSS vars the terminal
// host reads); ANSI entries mirror ghostty-web 0.4 renderer defaults.
const FALLBACK_THEME: ITheme = {
  background: 'var(--bg-panel)',
  foreground: 'var(--text)',
  cursor: 'var(--accent)',
  cursorAccent: 'var(--accent-fg)',
  selectionBackground: 'var(--bg-active)',
  selectionForeground: 'var(--text)',
  black: '#000000',
  red: '#cd3131',
  green: '#0dbc79',
  yellow: '#e5e510',
  blue: '#2472c8',
  magenta: '#bc3fbc',
  cyan: '#11a8cd',
  white: '#e5e5e5',
  brightBlack: '#666666',
  brightRed: '#f14c4c',
  brightGreen: '#23d18b',
  brightYellow: '#f5f543',
  brightBlue: '#3b8eea',
  brightMagenta: '#d670d6',
  brightCyan: '#29b8db',
  brightWhite: '#ffffff',
};

const previewTheme = computed<ITheme>(() => ({ ...FALLBACK_THEME, ...(previewOptions.value.theme || {}) }));
const previewFontSize = computed(() => previewOptions.value.fontSize || 12.5);
const previewFontFamily = computed(
  () => previewOptions.value.fontFamily || '"Geist Mono Variable", "Geist Mono", ui-monospace, monospace',
);
const cursorStyle = computed(() => previewOptions.value.cursorStyle || 'block');
const cursorBlink = computed(() => previewOptions.value.cursorBlink !== false);
const showSelection = computed(() => Boolean(previewOptions.value.theme?.selectionBackground));

type PreviewSegment = { text: string; color?: keyof ITheme };
const previewLines = computed<PreviewSegment[][]>(() => [
  [{ text: '~/workspace', color: 'blue' }, { text: ' $ git status' }],
  [{ text: 'On branch main', color: 'green' }],
  [{ text: 'deleted: ', color: 'red' }, { text: 'src/old.ts' }],
  [{ text: 'modified: ', color: 'yellow' }, { text: 'src/main.ts' }],
]);

const previewStyle = computed(() => ({
  background: previewTheme.value.background,
  borderColor: previewTheme.value.selectionBackground,
}));
const bodyStyle = computed(() => ({
  fontFamily: previewFontFamily.value,
  fontSize: `${previewFontSize.value}px`,
  lineHeight: '1.45',
  color: previewTheme.value.foreground,
}));
const selectionStyle = computed(() => ({
  background: previewTheme.value.selectionBackground,
  color: previewTheme.value.selectionForeground,
}));
const cursorStyleObj = computed(() => ({ background: previewTheme.value.cursor }));

function segmentStyle(segment: PreviewSegment) {
  return segment.color ? { color: previewTheme.value[segment.color] } : undefined;
}
</script>

<template>
  <section class="tcs">
    <div class="settings-section-head">
      <div>
        <h3>Терминал</h3>
        <p class="settings-sub">
          Конфиг Ghostty в формате <code>key = value</code>. Применяется к новым терминальным вкладкам;
          уже запущенные оболочки не перезапускаются.
        </p>
      </div>
    </div>

    <div v-if="loading" class="tcs-state">Загрузка конфига…</div>
    <div v-else-if="loadError" class="tcs-state tcs-state-error">
      <span>{{ loadError }}</span>
      <button type="button" class="btn" @click="emit('retry')">Повторить</button>
    </div>

    <template v-else>
      <label class="tcs-label" for="tcs-config-input">Конфиг Ghostty</label>
      <textarea
        id="tcs-config-input"
        v-model="draft"
        class="cat-textarea tcs-input"
        rows="10"
        spellcheck="false"
        autocomplete="off"
        autocapitalize="off"
        aria-label="Конфиг Ghostty"
        aria-describedby="tcs-issues tcs-meta"
        :placeholder="EXAMPLE"
        :disabled="saving"
      />

      <div id="tcs-meta" class="tcs-meta mono">
        <span :class="{ 'tcs-limit-error': overLimit }">{{ byteCount }} / {{ terminalConfigLimit }} байт</span>
        <span v-if="dirty" class="tcs-dirty">не сохранено</span>
      </div>

      <ul id="tcs-issues" class="tcs-issues" aria-live="polite">
        <li
          v-for="(issue, index) in visibleIssues"
          :key="index"
          class="tcs-issue"
          :class="'tcs-issue-' + issue.severity"
        >
          <span class="tcs-issue-line mono">{{ issueLine(issue) }}</span>
          <span class="tcs-issue-msg">{{ issue.message }}</span>
        </li>
        <li v-if="hiddenIssues" class="tcs-issue tcs-issue-more">и ещё {{ hiddenIssues }}</li>
      </ul>

      <div class="card-actions">
        <button type="button" class="btn btn-primary" :disabled="!canApply" @click="apply">
          {{ saving ? 'Применение…' : 'Применить' }}
        </button>
        <span v-if="status" class="tcs-status" role="status">{{ status }}</span>
        <span v-if="saveError" class="tcs-status tcs-status-error" role="alert">{{ saveError }}</span>
      </div>

      <div class="tcs-preview-block">
        <div class="tcs-preview" :style="previewStyle" aria-hidden="true">
          <div class="tcs-preview-body" :style="bodyStyle">
            <div v-for="(line, index) in previewLines" :key="index">
              <span v-for="(segment, s) in line" :key="s" :style="segmentStyle(segment)">{{ segment.text }}</span>
            </div>
            <div v-if="showSelection" class="tcs-preview-select" :style="selectionStyle">
              changes not staged for commit
            </div>
            <div class="tcs-cursor-line">
              <span
                class="tcs-cursor"
                :class="['tcs-cursor-' + cursorStyle, { 'tcs-cursor-blink': cursorBlink }]"
                :style="cursorStyleObj"
              />
            </div>
          </div>
        </div>
        <div class="tcs-palette" aria-hidden="true">
          <span
            v-for="key in terminalPaletteKeys"
            :key="key"
            class="tcs-swatch"
            :style="{ background: previewTheme[key] }"
            :title="key"
          />
        </div>
      </div>
    </template>
  </section>
</template>

<style scoped>
.tcs {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
}

.tcs-label {
  font-size: 12px;
  font-weight: 500;
  color: var(--text-muted);
}

.tcs-input {
  min-height: 150px;
  max-height: 40vh;
  resize: vertical;
}

.tcs-state {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  color: var(--text-dim);
}

.tcs-state-error {
  color: var(--err);
  flex-wrap: wrap;
}

.tcs-meta {
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 11px;
  color: var(--text-dim);
}

.tcs-limit-error,
.tcs-status-error {
  color: var(--err);
}

.tcs-dirty {
  color: var(--warn);
}

.tcs-issues {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
  max-height: 132px;
  overflow-y: auto;
  scrollbar-width: thin;
  scrollbar-color: var(--border-strong) var(--bg-elev);
}

.tcs-issue {
  display: flex;
  gap: 8px;
  font-size: 11.5px;
  line-height: 1.4;
}

.tcs-issue-line {
  flex: none;
  font-size: 11px;
  color: var(--text-dim);
}

.tcs-issue-msg {
  min-width: 0;
  overflow-wrap: anywhere;
}

.tcs-issue-error .tcs-issue-msg {
  color: var(--err);
}

.tcs-issue-warning .tcs-issue-msg {
  color: var(--warn);
}

.tcs-issue-more {
  padding-left: 2px;
  font-size: 11px;
  color: var(--text-dim);
}

.tcs-status {
  margin-left: auto;
  font-size: 12px;
  color: var(--ok);
}

.tcs-preview-block {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.tcs-preview {
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  padding: 10px 12px;
  max-height: 168px;
  overflow: hidden;
}

.tcs-preview-body > div {
  white-space: pre;
}

.tcs-preview-select {
  display: inline-block;
  padding: 0 2px;
  border-radius: 2px;
}

.tcs-cursor-line {
  display: flex;
  align-items: flex-end;
  height: 1.45em;
}

.tcs-cursor {
  display: inline-block;
}

.tcs-cursor-block {
  width: 0.62em;
  height: 1.2em;
}

.tcs-cursor-bar {
  width: 2px;
  height: 1.2em;
}

.tcs-cursor-underline {
  width: 0.62em;
  height: 2px;
  align-self: flex-end;
}

.tcs-cursor-blink {
  animation: tcs-blink 1.06s steps(1, end) infinite;
}

@keyframes tcs-blink {
  0%,
  49% {
    opacity: 1;
  }
  50%,
  100% {
    opacity: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .tcs-cursor-blink {
    animation: none;
  }
}

.tcs-palette {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.tcs-swatch {
  width: 18px;
  height: 14px;
  border-radius: 3px;
  border: 1px solid var(--border);
}
</style>
