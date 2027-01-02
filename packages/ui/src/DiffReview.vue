<script setup lang="ts">
import { localizeSessionTitle, t } from './i18n/index.ts';
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, useTemplateRef, watch } from 'vue';
import { api } from './api';
import PluginSlot from './plugins/PluginSlot.vue';
import { CatButton, CatCheckbox, CatIcon, CatSelect, CatTextarea } from './ui';
import type { CatSelectOption } from './ui';
import {
  FILE_HEADER_HEIGHT,
  buildDiffCommentMessage,
  buildDiffLayout,
  commentCount,
  fileDiffKey,
  isCommentStale,
  formatBytes,
  hunkSnippet,
  makeDiffComment,
  rowsInWindow,
  sectionsInWindow,
  type DiffRow,
  type DiffSection,
} from './diffReview';
import type { DiffComment, DiffFile, DiffHunk, DiffJumpRequest, DiffViewState, GitCommit, Session } from './types';
import type { Token } from './highlight';

const props = defineProps<{
  files: DiffFile[];
  loading: boolean;
  error: string;
  truncated: boolean;
  projectId: string;
  comments: DiffComment[];
  sessions: Session[];
  defaultSessionId: string;
  variant: 'single' | 'full' | 'commit';
  tabId?: string;
  viewState?: DiffViewState;
  jumpRequest?: DiffJumpRequest | null;
  busy?: boolean;
  commit?: GitCommit | null;
}>();

const emit = defineEmits<{
  (e: 'open-code', path: string): void;
  (e: 'open-diff', path: string, scope: string): void;
  (e: 'stage-file', path: string): void;
  (e: 'unstage-file', path: string): void;
  (e: 'discard-file', path: string): void;
  (e: 'update-view-state', patch: Partial<DiffViewState>): void;
  (e: 'save-comment', comment: DiffComment): void;
  (e: 'update-comment', id: string, text: string): void;
  (e: 'delete-comment', id: string): void;
  (e: 'send-comments', payload: { sessionId: string; text: string; commentIds: string[] }): void;
}>();

const OVERSCAN_PX = 240;
const OUTLINE_STORAGE_KEY = 'cathedral.diff.outlineOpen';

function readOutlineOpen(): boolean {
  try {
    return window.localStorage.getItem(OUTLINE_STORAGE_KEY) !== '0';
  } catch {
    return true;
  }
}

const outlineOpen = ref(readOutlineOpen());
const jumpedKey = ref<string | null>(null);
let jumpHighlightTimer: ReturnType<typeof setTimeout> | undefined;
let lastHandledJumpSeq = 0;

const localCollapsedFiles = ref<Record<string, boolean>>({});
const localViewedFiles = ref<Record<string, boolean>>({});
const localScopeFilter = ref<'all' | 'staged' | 'unstaged'>('all');
const collapsedFiles = computed<Record<string, boolean>>(() =>
  props.viewState ? props.viewState.collapsedFiles : localCollapsedFiles.value,
);
const viewedFiles = computed<Record<string, boolean>>(() =>
  props.viewState ? props.viewState.viewedFiles : localViewedFiles.value,
);
const scopeFilter = computed<'all' | 'staged' | 'unstaged'>(() =>
  props.viewState ? props.viewState.scopeFilter : localScopeFilter.value,
);
const pendingDiscardKey = ref<string | null>(null);
const scrollEl = useTemplateRef<HTMLElement>('scrollEl');
const scrollTop = ref(props.viewState?.scrollTop || 0);
const viewport = ref(600);
const highlighter = shallowRef<{ languageForPath(path: string): string; highlightLine(line: string, lang: string): Token[] } | null>(null);
const compose = ref<{ file: DiffFile; hunk: DiffHunk; text: string } | null>(null);
const targetSessionId = ref(props.defaultSessionId || props.sessions[0]?.id || '');
const sessionOptions = computed<CatSelectOption[]>(() =>
  props.sessions.map((session) => ({ value: session.id, label: localizeSessionTitle(session.title) || session.id })),
);
const sending = ref(false);
const sendError = ref('');
const staleIds = ref<Record<string, boolean>>({});
let raf = 0;
let observer: ResizeObserver | null = null;
let tokenCache = new Map<string, Token[]>();
let restoredInitialScroll = false;

const isCommitView = computed(() => props.variant === 'commit');

const filteredFiles = computed(() => {
  if (props.variant !== 'full' || scopeFilter.value === 'all') return props.files;
  return props.files.filter((f) =>
    scopeFilter.value === 'staged' ? f.diff_scope === 'staged' : f.diff_scope !== 'staged',
  );
});

const stagedCount = computed(() => props.files.filter((f) => f.diff_scope === 'staged').length);
const unstagedCount = computed(() => props.files.filter((f) => f.diff_scope !== 'staged').length);

const hasCollapsed = computed(() =>
  filteredFiles.value.some((f) => collapsedFiles.value[fileDiffKey(f.path, f.diff_scope)]),
);
const hasExpanded = computed(() =>
  filteredFiles.value.some((f) => !collapsedFiles.value[fileDiffKey(f.path, f.diff_scope)]),
);
const showOutline = computed(() => props.variant !== 'single' && filteredFiles.value.length > 1);
const viewedCount = computed(
  () => filteredFiles.value.filter((f) => viewedFiles.value[fileDiffKey(f.path, f.diff_scope)]).length,
);

/** Context handed to `cathedral-git:diff-toolbar` sub-slot items. */
const diffToolbarContext = computed(() => ({
  projectId: props.projectId,
  variant: props.variant,
  truncated: props.truncated,
  loading: props.loading,
  fileCount: filteredFiles.value.length,
}));

const layout = computed(() => buildDiffLayout(filteredFiles.value, collapsedFiles.value));
const visibleSections = computed(() =>
  sectionsInWindow(layout.value.sections, scrollTop.value, viewport.value, OVERSCAN_PX),
);
const activeSectionKey = computed(() => {
  const sections = layout.value.sections;
  if (!sections.length) return '';
  const probe = scrollTop.value + 16;
  let active = sections[0];
  for (const s of sections) {
    if (s.top <= probe) active = s;
    else break;
  }
  return fileDiffKey(active.file.path, active.file.diff_scope);
});
const staleCount = computed(() => Object.keys(staleIds.value).length);

watch(
  () => props.tabId,
  async () => {
    localCollapsedFiles.value = {};
    localViewedFiles.value = {};
    localScopeFilter.value = 'all';
    scrollTop.value = props.viewState?.scrollTop || 0;
    pendingDiscardKey.value = null;
    restoredInitialScroll = false;
    await nextTick();
    restoreScroll();
  },
);

watch(
  () => props.defaultSessionId,
  (value) => {
    if (!targetSessionId.value) targetSessionId.value = value;
  },
);
watch(
  () => props.sessions,
  (list) => {
    if (!targetSessionId.value && list.length > 0) targetSessionId.value = list[0].id;
  },
);

function restoreScroll() {
  const el = scrollEl.value;
  if (!el) return;
  const target = props.viewState?.scrollTop ?? scrollTop.value;
  const maxScroll = Math.max(0, el.scrollHeight - el.clientHeight);
  const clamped = Math.min(Math.max(0, target), maxScroll);
  el.scrollTop = clamped;
  scrollTop.value = clamped;
  viewport.value = Math.max(160, el.clientHeight);
  restoredInitialScroll = true;
}

function attachScroll(preservePosition = false) {
  const el = scrollEl.value;
  observer?.disconnect();
  if (!el) return;
  observer?.observe(el);
  viewport.value = Math.max(160, el.clientHeight);
  if (!restoredInitialScroll) {
    restoreScroll();
  } else if (preservePosition) {
    const maxScroll = Math.max(0, el.scrollHeight - el.clientHeight);
    const clamped = Math.min(Math.max(0, scrollTop.value), maxScroll);
    if (el.scrollTop !== clamped) el.scrollTop = clamped;
    scrollTop.value = clamped;
  } else {
    scrollTop.value = el.scrollTop;
  }
}

function measure() {
  const el = scrollEl.value;
  if (el) viewport.value = Math.max(160, el.clientHeight);
}

function onScroll() {
  if (raf) return;
  raf = requestAnimationFrame(() => {
    raf = 0;
    const el = scrollEl.value;
    if (el) {
      scrollTop.value = el.scrollTop;
      viewport.value = Math.max(160, el.clientHeight);
      emit('update-view-state', { scrollTop: el.scrollTop });
    }
  });
}

function setCollapsedMap(next: Record<string, boolean>) {
  if (!props.viewState) localCollapsedFiles.value = next;
  emit('update-view-state', { collapsedFiles: next });
  nextTick(measure);
}

function toggleFile(file: DiffFile) {
  const key = fileDiffKey(file.path, file.diff_scope);
  setCollapsedMap({
    ...collapsedFiles.value,
    [key]: !collapsedFiles.value[key],
  });
}

function expandAllFiles() {
  setCollapsedMap({});
}

function collapseAllFiles() {
  const next: Record<string, boolean> = { ...collapsedFiles.value };
  for (const f of filteredFiles.value) {
    next[fileDiffKey(f.path, f.diff_scope)] = true;
  }
  setCollapsedMap(next);
}

function setScopeFilter(next: 'all' | 'staged' | 'unstaged') {
  if (scopeFilter.value === next) return;
  if (!props.viewState) localScopeFilter.value = next;
  emit('update-view-state', { scopeFilter: next });
  nextTick(() => attachScroll(true));
}

function toggleOutline() {
  outlineOpen.value = !outlineOpen.value;
  try {
    window.localStorage.setItem(OUTLINE_STORAGE_KEY, outlineOpen.value ? '1' : '0');
  } catch {
    // ignore storage errors
  }
}

function toggleViewed(file: DiffFile) {
  const key = fileDiffKey(file.path, file.diff_scope);
  const nextViewed = !viewedFiles.value[key];
  const nextViewedMap = { ...viewedFiles.value, [key]: nextViewed };
  const nextCollapsedMap = { ...collapsedFiles.value, [key]: nextViewed };
  if (!props.viewState) {
    localViewedFiles.value = nextViewedMap;
    localCollapsedFiles.value = nextCollapsedMap;
  }
  emit('update-view-state', {
    viewedFiles: nextViewedMap,
    collapsedFiles: nextCollapsedMap,
  });
  nextTick(measure);
}

function fileDirName(path: string): string {
  const idx = path.lastIndexOf('/');
  return idx > 0 ? path.slice(0, idx) : '';
}

function fileBaseName(path: string): string {
  const idx = path.lastIndexOf('/');
  return idx >= 0 ? path.slice(idx + 1) : path;
}

function scrollToFile(path: string, scope?: string) {
  const sections = layout.value.sections;
  const target =
    sections.find((s) => s.file.path === path && (!scope || s.file.diff_scope === scope)) ||
    sections.find((s) => s.file.path === path);
  if (!target) return false;
  const el = scrollEl.value;
  if (!el) return false;
  el.scrollTop = target.top;
  scrollTop.value = target.top;
  emit('update-view-state', { scrollTop: target.top });
  const key = fileDiffKey(target.file.path, target.file.diff_scope);
  jumpedKey.value = key;
  if (jumpHighlightTimer) clearTimeout(jumpHighlightTimer);
  jumpHighlightTimer = setTimeout(() => {
    if (jumpedKey.value === key) jumpedKey.value = null;
  }, 1200);
  return true;
}

async function applyPendingJump() {
  const req = props.jumpRequest;
  if (!req || req.seq === lastHandledJumpSeq) return;
  await nextTick();
  if (scrollToFile(req.path, req.scope)) {
    lastHandledJumpSeq = req.seq;
  }
}

function requestDiscard(file: DiffFile) {
  pendingDiscardKey.value = fileDiffKey(file.path, file.diff_scope);
}

function confirmDiscard(file: DiffFile) {
  pendingDiscardKey.value = null;
  emit('discard-file', file.path);
}

function cancelDiscard() {
  pendingDiscardKey.value = null;
}

function formatCommitDate(iso: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function visibleRows(section: DiffSection): DiffRow[] {
  const top = scrollTop.value - section.bodyTop;
  const bottom = scrollTop.value + viewport.value - section.bodyTop;
  return rowsInWindow(section.rows, top, bottom, 10);
}

function bodyWidth(section: DiffSection): number {
  return Math.max(720, section.maxLineLength * 6.9 + 96);
}

function langFor(path: string): string {
  return highlighter.value?.languageForPath(path) || 'plain';
}

function tokensFor(text: string, lang: string): Token[] {
  if (!highlighter.value || lang === 'plain') return [{ text, kind: 'plain' }];
  const key = lang + '\u0000' + text;
  const cached = tokenCache.get(key);
  if (cached) return cached;
  const tokens = highlighter.value.highlightLine(text, lang);
  if (tokenCache.size > 6000) tokenCache = new Map();
  tokenCache.set(key, tokens);
  return tokens;
}

function hunkComments(file: DiffFile, hunk: DiffHunk): DiffComment[] {
  return props.comments.filter(
    (comment) => comment.path === file.path && comment.scope === file.diff_scope && comment.hunk_index === hunk.index,
  );
}

function startCompose(file: DiffFile, hunk: DiffHunk) {
  compose.value = { file, hunk, text: '' };
  nextTick(() => {
    const textarea = document.querySelector<HTMLTextAreaElement>('.diff-compose textarea');
    textarea?.focus();
  });
}

function addComment() {
  const draft = compose.value;
  if (!draft || !draft.text.trim()) return;
  emit(
    'save-comment',
    makeDiffComment({
      path: draft.file.path,
      old_path: draft.file.old_path,
      scope: draft.file.diff_scope,
      hunk: draft.hunk,
      text: draft.text,
    }),
  );
  compose.value = null;
}

function editComment(comment: DiffComment, event: Event) {
  const value = (event.target as HTMLTextAreaElement).value;
  emit('update-comment', comment.id, value);
}

function fileDiffStats(file: DiffFile): { add: number; del: number } {
  let add = 0;
  let del = 0;
  for (const hunk of file.hunks || []) {
    for (const line of hunk.lines || []) {
      if (line.startsWith('+')) add++;
      else if (line.startsWith('-')) del++;
    }
  }
  return { add, del };
}

function rowKey(section: DiffSection, row: DiffRow, index: number): string {
  return section.fileIndex + ':' + row.kind + ':' + row.hunkIndex + ':' + index;
}

async function sendComments(forceWithStale: boolean) {
  if (sending.value || !targetSessionId.value || props.comments.length === 0) return;
  sending.value = true;
  sendError.value = '';
  const current = new Map<string, DiffFile[]>();
  try {
    for (const comment of props.comments) {
      const key = fileDiffKey(comment.path, comment.scope);
      if (current.has(key)) continue;
      const res = await api.projectGitDiff(props.projectId, comment.scope, comment.path);
      current.set(key, res.files);
    }
  } catch (err) {
    sending.value = false;
    sendError.value = t('couldNotCheckWhetherTheDiff') + ' ' + (err instanceof Error ? err.message : String(err));
    return;
  }
  const stale: Record<string, boolean> = {};
  for (const comment of props.comments) {
    if (isCommentStale(comment, current.get(fileDiffKey(comment.path, comment.scope)) || [])) {
      stale[comment.id] = true;
    }
  }
  staleIds.value = stale;
  if (Object.keys(stale).length > 0 && !forceWithStale) {
    sending.value = false;
    return;
  }
  const text = buildDiffCommentMessage(
    props.comments.map((comment) => ({ comment, stale: Boolean(stale[comment.id]) })),
  );
  emit('send-comments', {
    sessionId: targetSessionId.value,
    text,
    commentIds: props.comments.map((comment) => comment.id),
  });
  sending.value = false;
  staleIds.value = {};
  compose.value = null;
}

watch(
  () => [props.loading, props.files],
  async () => {
    await nextTick();
    attachScroll(true);
    void applyPendingJump();
  },
);

watch(
  () => props.jumpRequest?.seq,
  () => {
    void applyPendingJump();
  },
);

onMounted(async () => {
  observer = new ResizeObserver(measure);
  await nextTick();
  attachScroll(false);
  void applyPendingJump();
  const mod = await import('./highlight');
  highlighter.value = markRaw(mod.highlighter);
});

onBeforeUnmount(() => {
  if (raf) cancelAnimationFrame(raf);
  if (jumpHighlightTimer) clearTimeout(jumpHighlightTimer);
  observer?.disconnect();
});
</script>

<template>
  <div class="diff-pane">
    <div class="file-banner">
      <span class="mono diff-banner-title">
        <button
          v-if="showOutline"
          type="button"
          class="diff-outline-toggle"
          :class="{ active: outlineOpen }"
          :title="t('diffOutlineToggle')"
          :aria-label="t('diffOutlineToggle')"
          @click="toggleOutline"
        >
          <CatIcon name="files" :size="12" />
        </button>
        <template v-if="variant === 'commit'">
          {{ commit?.short_sha || 'Commit' }}
        </template>
        <template v-else-if="variant === 'full'">
          Full Diff
        </template>
        <template v-else>
          {{ files[0]?.path || 'Diff' }}
        </template>
        <template v-if="filteredFiles.length > 1"> {{ t('files') }} {{ filteredFiles.length }}</template>
        <span v-if="variant !== 'single' && viewedCount > 0" class="diff-viewed-progress">
          {{ viewedCount }}/{{ filteredFiles.length }} {{ t('diffViewedProgress') }}
        </span>
      </span>
      <span class="tb-left">
        <span v-if="variant === 'full' && files.length > 0" class="diff-scope-filter" role="group">
          <button
            type="button"
            class="diff-filter-btn"
            :class="{ active: scopeFilter === 'all' }"
            @click="setScopeFilter('all')"
          >
            {{ t('gitFilterAll') }} ({{ files.length }})
          </button>
          <button
            type="button"
            class="diff-filter-btn"
            :class="{ active: scopeFilter === 'staged' }"
            @click="setScopeFilter('staged')"
          >
            {{ t('staged') }} ({{ stagedCount }})
          </button>
          <button
            type="button"
            class="diff-filter-btn"
            :class="{ active: scopeFilter === 'unstaged' }"
            @click="setScopeFilter('unstaged')"
          >
            {{ t('changes') }} ({{ unstagedCount }})
          </button>
        </span>
        <CatButton
          v-if="filteredFiles.length > 1 && hasExpanded"
          variant="secondary"
          size="xs"
          @click="collapseAllFiles"
        >
          {{ t('collapseAll') }}
        </CatButton>
        <CatButton
          v-if="hasCollapsed"
          variant="secondary"
          size="xs"
          @click="expandAllFiles"
        >
          {{ t('expandAll') }}
        </CatButton>
        <span v-if="truncated" class="file-meta warn">{{ t('diffTruncated') }}</span>
        <PluginSlot name="cathedral-git:diff-toolbar" :context="diffToolbarContext" />
      </span>
    </div>

    <div v-if="isCommitView && commit" class="commit-meta-bar">
      <div class="commit-meta-top">
        <strong class="commit-meta-subject">{{ commit.subject }}</strong>
        <span v-for="refName in commit.refs" :key="refName" class="commit-ref-badge mono">{{ refName }}</span>
      </div>
      <div class="commit-meta-sub mono">
        <span>{{ commit.sha.slice(0, 10) }}</span>
        <span>·</span>
        <span>{{ commit.author }}</span>
        <template v-if="commit.date">
          <span>·</span>
          <span>{{ formatCommitDate(commit.date) }}</span>
        </template>
      </div>
      <pre v-if="commit.body" class="commit-meta-body mono">{{ commit.body }}</pre>
    </div>

    <div v-if="loading && filteredFiles.length === 0" class="code-empty">{{ t('loadingDiff') }}</div>
    <div v-else-if="error && filteredFiles.length === 0" class="code-empty err">{{ error }}</div>
    <div v-else-if="filteredFiles.length === 0" class="code-empty">{{ t('noChangesInThisGroup') }}</div>
    <div v-else class="diff-body-wrap">
      <aside v-if="showOutline && outlineOpen" class="diff-outline">
        <button
          v-for="section in layout.sections"
          :key="'outline:' + fileDiffKey(section.file.path, section.file.diff_scope)"
          type="button"
          class="diff-outline-item"
          :class="{
            active: activeSectionKey === fileDiffKey(section.file.path, section.file.diff_scope),
            viewed: viewedFiles[fileDiffKey(section.file.path, section.file.diff_scope)],
          }"
          :title="section.file.path"
          @click="scrollToFile(section.file.path, section.file.diff_scope)"
        >
          <span class="diff-outline-check">
            <CatIcon
              v-if="viewedFiles[fileDiffKey(section.file.path, section.file.diff_scope)]"
              name="check"
              :size="11"
            />
            <span
              v-else
              class="diff-outline-dot"
              :class="{ staged: section.file.diff_scope === 'staged' }"
            />
          </span>
          <span class="diff-outline-names mono">
            <span class="diff-outline-base">{{ fileBaseName(section.file.path) }}</span>
            <span v-if="fileDirName(section.file.path)" class="diff-outline-dir">{{ fileDirName(section.file.path) }}</span>
          </span>
          <span v-if="!section.file.is_binary" class="diff-outline-stats mono">
            <span v-if="fileDiffStats(section.file).add" class="vd-stat-add">+{{ fileDiffStats(section.file).add }}</span>
            <span v-if="fileDiffStats(section.file).del" class="vd-stat-del">−{{ fileDiffStats(section.file).del }}</span>
          </span>
        </button>
      </aside>
      <div ref="scrollEl" class="vd-scroll" @scroll.passive="onScroll">
        <div class="vd-content" :style="{ height: layout.totalHeight + 'px' }">
          <div
            v-for="section in visibleSections"
            :key="fileDiffKey(section.file.path, section.file.diff_scope)"
            class="vd-section"
            :class="{ 'is-jumped': jumpedKey === fileDiffKey(section.file.path, section.file.diff_scope) }"
            :style="{ top: section.top + 'px', height: section.height + 'px' }"
          >
            <div class="vd-head" :style="{ height: FILE_HEADER_HEIGHT + 'px' }">
              <button
                type="button"
                class="vd-caret"
                :title="collapsedFiles[fileDiffKey(section.file.path, section.file.diff_scope)] ? t('expandFile') : t('collapseFile')"
                @click="toggleFile(section.file)"
              >
                <CatIcon
                  :name="collapsedFiles[fileDiffKey(section.file.path, section.file.diff_scope)] ? 'chevron-right' : 'chevron-down'"
                  :size="12"
                />
              </button>
              <span class="vd-path mono" :title="section.file.path">{{ section.file.path }}</span>
              <span v-if="section.file.old_path" class="vd-rename mono" :title="section.file.old_path">← {{ section.file.old_path }}</span>
              <span v-if="!isCommitView" class="vd-scope mono" :class="{ 'is-staged': section.file.diff_scope === 'staged' }">
                {{ section.file.diff_scope === 'staged' ? t('staged') : t('changes') }}
              </span>
              <span v-if="!section.file.is_binary" class="vd-stats mono">
                <span v-if="fileDiffStats(section.file).add" class="vd-stat-add">+{{ fileDiffStats(section.file).add }}</span>
                <span v-if="fileDiffStats(section.file).del" class="vd-stat-del">−{{ fileDiffStats(section.file).del }}</span>
              </span>
              <span v-if="section.file.is_binary" class="vd-badge">binary</span>
              <span v-if="section.file.size" class="vd-meta mono">{{ formatBytes(section.file.size) }}</span>
              <span class="vd-spacer" />
              <span v-if="!isCommitView && commentCount(comments, section.file.path, section.file.diff_scope)" class="vd-count">
                {{ t('commentsCount') }} {{ commentCount(comments, section.file.path, section.file.diff_scope) }}
              </span>
              <span
                v-if="variant !== 'single'"
                class="vd-viewed-pill"
                :class="{ checked: viewedFiles[fileDiffKey(section.file.path, section.file.diff_scope)] }"
              >
                <CatCheckbox
                  size="sm"
                  tone="ok"
                  :model-value="Boolean(viewedFiles[fileDiffKey(section.file.path, section.file.diff_scope)])"
                  :label="t('diffViewed')"
                  @update:model-value="toggleViewed(section.file)"
                />
              </span>
              <template v-if="!isCommitView">
              <template v-if="section.file.diff_scope === 'staged'">
                <CatButton
                  variant="ghost"
                  size="xs"
                  :disabled="busy"
                  :title="t('unstage')"
                  @click="emit('unstage-file', section.file.path)"
                >
                  − {{ t('unstage') }}
                </CatButton>
              </template>
              <template v-else>
                <CatButton
                  variant="ghost"
                  size="xs"
                  :disabled="busy"
                  :title="t('stage')"
                  @click="emit('stage-file', section.file.path)"
                >
                  + {{ t('stage') }}
                </CatButton>
                <template v-if="pendingDiscardKey === fileDiffKey(section.file.path, section.file.diff_scope)">
                  <CatButton
                    variant="danger"
                    size="xs"
                    :disabled="busy"
                    @click="confirmDiscard(section.file)"
                  >
                    {{ t('confirmDiscard') }}
                  </CatButton>
                  <CatButton variant="ghost" size="xs" @click="cancelDiscard">
                    {{ t('cancel') }}
                  </CatButton>
                </template>
                <CatButton
                  v-else
                  variant="ghost"
                  size="xs"
                  :disabled="busy"
                  :title="t('discardChanges')"
                  @click="requestDiscard(section.file)"
                >
                  {{ t('discard') }}
                </CatButton>
              </template>
            </template>
            <CatButton
              v-if="variant === 'full'"
              variant="ghost"
              size="xs"
              @click="emit('open-diff', section.file.path, section.file.diff_scope)"
            >
              Diff
            </CatButton>
            <CatButton variant="secondary" size="xs" @click="emit('open-code', section.file.path)">{{ t('original') }}</CatButton>
          </div>

          <div
            v-if="section.bodyHeight > 0"
            class="vd-body"
            :style="{ height: section.bodyHeight + 'px' }"
          >
            <div
              v-for="(row, index) in visibleRows(section)"
              :key="rowKey(section, row, index)"
              class="vd-row"
              :class="['kind-' + row.kind, row.lineKind ? 'ln-' + row.lineKind : '']"
              :style="{ top: row.top + 'px', height: row.height + 'px', minWidth: bodyWidth(section) + 'px' }"
            >
              <template v-if="row.kind === 'line'">
                <span class="vd-old mono">{{ row.oldNo ?? '' }}</span>
                <span class="vd-new mono">{{ row.newNo ?? '' }}</span>
                <span class="vd-text mono"><span v-for="(tok, i) in tokensFor(row.text, langFor(section.file.path))" :key="i" :class="'tok-' + tok.kind">{{ tok.text }}</span></span>
              </template>
              <template v-else-if="row.kind === 'hunk'">
                <span class="vd-hunk-head mono">{{ row.text }}</span>
                <button
                  v-if="!isCommitView"
                  type="button"
                  class="vd-comment-btn"
                  :title="hunkComments(section.file, section.file.hunks[row.hunkIndex || 0]).length ? t('blockComments') : t('commentOnBlock')"
                  @click="startCompose(section.file, section.file.hunks[row.hunkIndex || 0])"
                >
                  {{ hunkComments(section.file, section.file.hunks[row.hunkIndex || 0]).length ? t('comments') + ' ' + hunkComments(section.file, section.file.hunks[row.hunkIndex || 0]).length : t('comment') }}
                </button>
              </template>
              <template v-else>
                <span class="vd-text mono">{{ row.text }}</span>
              </template>
            </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div v-if="!isCommitView && compose" class="diff-compose">
      <div class="diff-compose-head mono">
        <span>{{ compose.file.path }} · hunk {{ compose.hunk.index + 1 }}</span>
        <CatButton variant="ghost" size="xs" icon-only :aria-label="t('close')" @click="compose = null">
          <CatIcon name="close" :size="12" />
        </CatButton>
      </div>
      <pre class="compose-snippet mono">{{ hunkSnippet(compose.hunk, 6) }}</pre>
      <CatTextarea v-model="compose.text" :rows="3" mono :placeholder="t('commentOnDiffBlock')" />
      <div class="diff-compose-actions">
        <CatButton variant="primary" size="sm" :disabled="!compose.text.trim()" @click="addComment">{{ t('addComment') }}</CatButton>
      </div>
    </div>

    <div v-if="!isCommitView && comments.length" class="comment-tray">
      <div class="tray-head">
        <strong>{{ t('diffComments') }}{{ comments.length }})</strong>
        <label class="tray-target">
          <span>{{ t('destinationChat') }}</span>
          <CatSelect
            v-model="targetSessionId"
            :options="sessionOptions"
            size="sm"
            compact
            :placeholder="t('noChats')"
            :disabled="!sessions.length"
            class="tray-target-select"
          />
        </label>
      </div>
      <div class="tray-list">
        <div v-for="comment in comments" :key="comment.id" class="tray-item">
          <div class="tray-meta mono">
            <span>{{ comment.path }} · {{ comment.scope }} · hunk {{ comment.hunk_index + 1 }}</span>
            <span v-if="staleIds[comment.id]" class="stale-badge">{{ t('blockChanged') }}</span>
          </div>
          <textarea :value="comment.text" class="diff-textarea mono" rows="2" @change="editComment(comment, $event)" />
          <div class="tray-item-actions">
            <CatButton variant="ghost" size="xs" icon-only :title="t('deleteComment')" :aria-label="t('deleteComment')" @click="emit('delete-comment', comment.id)">
              <CatIcon name="trash" :size="12" />
            </CatButton>
          </div>
        </div>
      </div>
      <div class="tray-actions">
        <span v-if="sendError" class="err">{{ sendError }}</span>
        <span v-else-if="staleCount" class="stale-hint">
          {{ t('changedBlocks') }} {{ staleCount }}{{ t('confirmToSendTheOriginalSnippet') }}
        </span>
        <CatButton
          variant="primary"
          size="sm"
          :disabled="sending || !targetSessionId"
          @click="sendComments(false)"
        >
          {{ sending ? t('checking') : t('sendToAgent') }}
        </CatButton>
        <CatButton
          v-if="staleCount"
          variant="secondary"
          size="sm"
          :disabled="sending || !targetSessionId"
          @click="sendComments(true)"
        >
          {{ t('sendWithOriginalSnippet') }}
        </CatButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
.vd-stats {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 10.5px;
  flex: none;
}

.vd-stat-add {
  color: var(--ds-ok);
}

.vd-stat-del {
  color: var(--ds-err);
}

.vd-scope.is-staged {
  color: var(--ds-ok);
}

.diff-scope-filter {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border: 0;
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
}

.diff-filter-btn {
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
  padding: 2px 7px;
  cursor: pointer;
}

.diff-filter-btn:hover {
  color: var(--ds-text);
  background: var(--ds-bg-hover);
}

.diff-filter-btn.active {
  background: var(--ds-bg-elev);
  color: var(--ds-text);
  font-weight: 500;
}

.commit-meta-bar {
  padding: 8px 12px;
  border-bottom: 1px solid var(--border);
  background: var(--bg-panel);
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.commit-meta-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.commit-meta-subject {
  font-size: 12.5px;
  color: var(--text);
}

.commit-ref-badge {
  font-size: 10px;
  padding: 1px 6px;
  border-radius: var(--ds-radius-pill);
  border: 0;
  background: var(--ds-accent-soft);
  color: var(--ds-accent);
}

.commit-meta-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--text-muted);
}

.commit-meta-body {
  margin: 4px 0 0;
  padding: 6px 8px;
  font-size: 11px;
  color: var(--text-muted);
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  white-space: pre-wrap;
  max-height: 120px;
  overflow: auto;
}

.diff-banner-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.diff-outline-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-muted);
  cursor: pointer;
}

.diff-outline-toggle:hover,
.diff-outline-toggle.active {
  color: var(--ds-text);
  background: var(--ds-bg-hover);
}

.diff-viewed-progress {
  font-size: var(--ds-text-xs);
  padding: 1px 6px;
  border-radius: var(--ds-radius-pill);
  background: var(--ds-ok-soft);
  color: var(--ds-ok);
}

.diff-body-wrap {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
}

.diff-outline {
  width: 220px;
  flex: none;
  border-right: 1px solid var(--border);
  background: var(--bg-panel);
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 4px;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.diff-outline-item {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--text);
  padding: 4px 6px;
  border-radius: var(--radius);
  text-align: left;
  cursor: pointer;
}

.diff-outline-item:hover {
  background: var(--bg-hover);
}

.diff-outline-item.active {
  background: var(--bg-active, var(--bg-hover));
  box-shadow: inset 2px 0 0 var(--accent);
}

.diff-outline-item.viewed {
  opacity: 0.62;
}

.diff-outline-check {
  flex: none;
  width: 12px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ds-ok);
}

.diff-outline-dot {
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: var(--ds-warn);
}

.diff-outline-dot.staged {
  background: var(--ds-ok);
}

.diff-outline-names {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  line-height: 1.2;
}

.diff-outline-base {
  font-size: 11px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.diff-outline-dir {
  font-size: 9.5px;
  color: var(--text-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.diff-outline-stats {
  flex: none;
  display: inline-flex;
  gap: 3px;
  font-size: 9.5px;
}

.vd-viewed-pill {
  flex: none;
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px 0 5px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg-panel);
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
  cursor: pointer;
  user-select: none;
  transition:
    color var(--ds-dur-fast) var(--ds-ease),
    background-color var(--ds-dur-fast) var(--ds-ease),
    border-color var(--ds-dur-fast) var(--ds-ease);
}

.vd-viewed-pill:hover {
  color: var(--ds-text);
  background: var(--ds-bg-hover);
  border-color: var(--ds-border-strong);
}

.vd-viewed-pill.checked {
  color: var(--ds-ok);
  background: var(--ds-ok-soft);
  border-color: var(--ds-ok-border);
}

.vd-section.is-jumped > .vd-head {
  box-shadow: inset 0 0 0 1px var(--accent);
}
</style>
