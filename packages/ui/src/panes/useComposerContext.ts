import { t } from '../i18n/index.ts';
import { computed, nextTick, onMounted, ref, watch, type ComputedRef, type Ref } from 'vue';
import { nextActiveIndex } from '../selectMenu';
import { loadWorkspaceFiles } from '../composerResources';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import {
  activeMention,
  extractMentions,
  insertMention,
  loadRecentReferences,
  matchDroppedResource,
  normalizeDroppedPath,
  rankResources,
  rankUnified,
  referenceKey,
  referencePayloads,
  rememberReference,
  resourceTargets,
  sessionResources,
  type ComposerResource,
  type MentionRange,
  type ReferencePayload,
  type SessionReferenceSource,
} from '../composerMentions';

export interface ComposerContextOptions {
  draft: Ref<string>;
  inputEl: Ref<HTMLTextAreaElement | null>;
  pickerSearchEl: Ref<HTMLInputElement | null>;
  projectId: ComputedRef<string>;
  projectRoot: ComputedRef<string>;
  /** Other chats offerable as `@ses:<id>` references. */
  sessions: ComputedRef<readonly SessionReferenceSource[]>;
  sessionId: () => string;
  updateDraft: (sessionId: string, text: string) => void;
  showNotice: (text: string) => void;
  resizeInput: () => void;
}

/**
 * Composer-owned context: the workspace resource catalog, @ mention token,
 * attachment picker and drag-and-drop. Every path is matched against the
 * daemon's workspace listing before it can become a reference; sessions come
 * from the chat list and are resolved server-side when the turn is sent.
 */
export function useComposerContext(options: ComposerContextOptions) {
  const workspaceFiles = ref<string[]>([]);
  const extraResources = ref<ComposerResource[]>([]);
  const resourcesLoading = ref(false);
  const recentKeys = ref<string[]>([]);
  const resources = computed(() => {
    const base = [
      ...resourceTargets(workspaceFiles.value),
      ...sessionResources(options.sessions.value, options.sessionId()),
    ];
    if (!extraResources.value.length) return base;
    const seen = new Set(base.map((item) => item.path));
    return [...base, ...extraResources.value.filter((item) => !seen.has(item.path))];
  });
  const resourceByPath = computed(() => {
    const map = new Map<string, ComposerResource>();
    for (const resource of resources.value) map.set(resource.path, resource);
    return map;
  });
  const references = computed(() => extractMentions(options.draft.value, resourceByPath.value));
  const payloads = computed<ReferencePayload[]>(() => referencePayloads(references.value));
  let resourcesRequest = 0;

  async function ensureResources(force = false) {
    const request = ++resourcesRequest;
    resourcesLoading.value = true;
    try {
      const files = await loadWorkspaceFiles(options.projectId.value, force);
      if (request === resourcesRequest) workspaceFiles.value = files;
    } catch (err) {
      if (request === resourcesRequest) {
        options.showNotice(t('couldNotLoadProjectFiles') + ' ' + errorMessage(err));
      }
    } finally {
      if (request === resourcesRequest) resourcesLoading.value = false;
    }
  }

  /* ---------- @ mentions ---------- */

  const mentionRange = ref<MentionRange | null>(null);
  const mentionIndex = ref(0);
  const mentionDismissedAt = ref(-1);
  const mentionMatches = computed(() =>
    rankUnified(resources.value, mentionRange.value?.query || '', 10, recentKeys.value),
  );
  const mentionVisible = computed(
    () => Boolean(mentionRange.value) && mentionRange.value!.start !== mentionDismissedAt.value,
  );
  const mentionOpen = computed(() => mentionVisible.value && mentionMatches.value.length > 0);
  const mentionActiveId = computed(() =>
    mentionOpen.value ? 'composer-mention-' + mentionIndex.value : undefined,
  );

  watch(mentionMatches, () => {
    if (mentionIndex.value >= mentionMatches.value.length) mentionIndex.value = 0;
  });

  function refreshMention() {
    const input = options.inputEl.value;
    if (!input) return;
    const found = activeMention(input.value, input.selectionStart ?? 0);
    if (!found) {
      mentionRange.value = null;
      return;
    }
    if (mentionRange.value?.start !== found.start) {
      mentionDismissedAt.value = -1;
      mentionIndex.value = 0;
    }
    mentionRange.value = found;
    void ensureResources();
  }

  function scrollMentionActive() {
    document.getElementById('composer-mention-' + mentionIndex.value)?.scrollIntoView({ block: 'nearest' });
  }

  async function chooseMention(resource: ComposerResource) {
    const input = options.inputEl.value;
    const range = mentionRange.value;
    if (!input || !range) return;
    const next = insertMention(input.value, range, resource.path);
    mentionRange.value = null;
    mentionDismissedAt.value = -1;
    recentKeys.value = rememberReference(options.projectId.value, resource);
    options.updateDraft(options.sessionId(), next.text);
    await nextTick();
    input.focus();
    input.setSelectionRange(next.caret, next.caret);
    mentionRange.value = null;
    options.resizeInput();
  }

  async function startMention() {
    pickerOpen.value = false;
    const input = options.inputEl.value;
    const text = options.draft.value;
    const caret = input && document.activeElement === input ? input.selectionStart ?? text.length : text.length;
    const before = text.slice(0, caret);
    const after = text.slice(caret);
    const needsSpace = before.length > 0 && !/\s$/.test(before);
    const insertion = (needsSpace ? ' ' : '') + '@';
    options.updateDraft(options.sessionId(), before + insertion + after);
    await nextTick();
    const nextCaret = before.length + insertion.length;
    input?.focus();
    input?.setSelectionRange(nextCaret, nextCaret);
    options.resizeInput();
    refreshMention();
  }

  /* ---------- Attachment picker ---------- */

  const pickerOpen = ref(false);
  const pickerQuery = ref('');
  const pickerIndex = ref(0);
  const pickerMatches = computed(() => rankResources(resources.value, pickerQuery.value, 12));

  watch(pickerMatches, () => {
    if (pickerIndex.value >= pickerMatches.value.length) pickerIndex.value = 0;
  });

  function openPicker() {
    mentionRange.value = null;
    pickerOpen.value = true;
    pickerQuery.value = '';
    pickerIndex.value = 0;
    void ensureResources();
    nextTick(() => options.pickerSearchEl.value?.focus());
  }

  function closePicker() {
    pickerOpen.value = false;
    options.inputEl.value?.focus();
  }

  function onPickerKey(event: KeyboardEvent) {
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      pickerIndex.value = nextActiveIndex(pickerIndex.value, pickerMatches.value.length, 1);
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      pickerIndex.value = nextActiveIndex(pickerIndex.value, pickerMatches.value.length, -1);
      return;
    }
    if (event.key === 'Enter' || event.key === 'Tab') {
      event.preventDefault();
      const selected = pickerMatches.value[pickerIndex.value];
      if (selected) choosePicked(selected);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      closePicker();
    }
  }

  function choosePicked(resource: ComposerResource) {
    insertResourcesAtCaret([resource]);
    pickerOpen.value = false;
    nextTick(() => options.inputEl.value?.focus());
  }

  function insertResourcesAtCaret(items: readonly ComposerResource[]) {
    if (!items.length) return;
    for (const item of items) recentKeys.value = rememberReference(options.projectId.value, item);
    const input = options.inputEl.value;
    const text = options.draft.value;
    const caret = input && document.activeElement === input ? input.selectionStart ?? text.length : text.length;
    const before = text.slice(0, caret);
    const after = text.slice(caret);
    const lead = before.length > 0 && !/\s$/.test(before) ? ' ' : '';
    const tokens = items.map((item) => '@' + item.path).join(' ');
    const trailing = after.length === 0 || !/^\s/.test(after) ? ' ' : '';
    const insertion = lead + tokens + trailing;
    options.updateDraft(options.sessionId(), before + insertion + after);
    const nextCaret = before.length + insertion.length;
    nextTick(() => {
      const el = options.inputEl.value;
      el?.focus();
      el?.setSelectionRange(nextCaret, nextCaret);
      mentionRange.value = null;
      options.resizeInput();
    });
  }

  /**
   * Inserts free text at the caret. Used when a converted paste is unwrapped
   * back into the input ("Встроить обратно").
   */
  function insertTextAtCaret(text: string) {
    if (!text) return;
    const input = options.inputEl.value;
    const current = options.draft.value;
    const caret = input && document.activeElement === input ? input.selectionStart ?? current.length : current.length;
    const before = current.slice(0, caret);
    const after = current.slice(caret);
    options.updateDraft(options.sessionId(), before + text + after);
    const nextCaret = before.length + text.length;
    nextTick(() => {
      const el = options.inputEl.value;
      el?.focus();
      el?.setSelectionRange(nextCaret, nextCaret);
      options.resizeInput();
    });
  }

  function removeReference(path: string) {    const tokens = references.value
      .filter((entry) => entry.resource.path === path)
      .sort((a, b) => b.start - a.start);
    if (!tokens.length) return;
    let text = options.draft.value;
    for (const token of tokens) {
      let start = token.start;
      let end = token.end;
      if (text[end] === ' ') end += 1;
      else if (start > 0 && /\s/.test(text[start - 1])) start -= 1;
      text = text.slice(0, start) + text.slice(end);
    }
    options.updateDraft(options.sessionId(), text);
    nextTick(options.resizeInput);
  }

  /* ---------- Reference resolution preflight ---------- */

  /**
   * Resolution state of every attached reference, keyed by kind and target.
   * The daemon resolves each one exactly as a turn would, so a deleted file or
   * an inaccessible session is flagged on its chip before the user sends.
   */
  const referenceStatus = ref<Record<string, 'ok' | 'missing' | 'truncated'>>({});
  const referenceStatusLoading = ref(false);
  let referenceStatusTimer: ReturnType<typeof setTimeout> | undefined;
  let referenceStatusRequest = 0;

  function statusKey(resource: ComposerResource): string {
    return resource.kind + ':' + (resource.kind === 'session' ? resource.sessionId || '' : resource.path);
  }

  function statusOf(resource: ComposerResource): 'ok' | 'missing' | 'truncated' | '' {
    return referenceStatus.value[statusKey(resource)] || '';
  }

  async function refreshReferenceStatus() {
    const wanted = payloads.value;
    if (!wanted.length) {
      referenceStatus.value = {};
      return;
    }
    const request = ++referenceStatusRequest;
    referenceStatusLoading.value = true;
    try {
      const res = await api.resolveReferences(options.sessionId(), wanted);
      if (request !== referenceStatusRequest) return;
      const next: Record<string, 'ok' | 'missing' | 'truncated'> = {};
      for (const item of res.references || []) {
        next[item.reference_kind + ':' + item.target] = item.status;
      }
      referenceStatus.value = next;
    } catch {
      if (request === referenceStatusRequest) referenceStatus.value = {};
    } finally {
      if (request === referenceStatusRequest) referenceStatusLoading.value = false;
    }
  }

  /** True when at least one attached target is gone or only partially read. */
  const referenceWarning = computed(() =>
    references.value.some((entry) => {
      const status = statusOf(entry.resource);
      return status === 'missing' || status === 'truncated';
    }),
  );

  watch(payloads, () => {
    window.clearTimeout(referenceStatusTimer);
    referenceStatusTimer = window.setTimeout(() => void refreshReferenceStatus(), 350);
  });

  /* ---------- Drag and drop ---------- */

  const dropActive = ref(false);

  function hasDropPayload(event: DragEvent): boolean {
    const types = event.dataTransfer?.types;
    if (!types) return false;
    return types.includes('Files') || types.includes('application/x-cathedral-path');
  }

  function onDragOver(event: DragEvent) {
    if (!hasDropPayload(event)) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy';
    dropActive.value = true;
  }

  function onDragLeave(event: DragEvent) {
    const box = event.currentTarget as HTMLElement | null;
    const next = event.relatedTarget as Node | null;
    if (box && next && box.contains(next)) return;
    dropActive.value = false;
  }

  function matchDropCandidates(candidates: readonly string[]): ComposerResource[] {
    const matched: ComposerResource[] = [];
    for (const candidate of candidates) {
      const resource = matchDroppedResource(resources.value, candidate, options.projectRoot.value);
      if (resource && !matched.some((item) => item.path === resource.path)) matched.push(resource);
    }
    return matched;
  }

  async function resolveExplicitDrop(
    candidates: readonly string[],
    explicitKind: 'file' | 'dir' | '',
  ): Promise<ComposerResource[]> {
    const paths: string[] = [];
    for (const candidate of candidates) {
      const path = normalizeDroppedPath(candidate, options.projectRoot.value);
      if (path && !paths.includes(path)) paths.push(path);
    }
    if (!paths.length) return [];
    const wanted = paths.flatMap((target) =>
      explicitKind
        ? [{ kind: explicitKind, target }]
        : [
            { kind: 'file' as const, target },
            { kind: 'dir' as const, target },
          ],
    );
    try {
      const res = await api.resolveReferences(options.sessionId(), wanted);
      const resolved: ComposerResource[] = [];
      for (const item of res.references || []) {
        if (item.status === 'missing') continue;
        if (item.reference_kind !== 'file' && item.reference_kind !== 'dir') continue;
        if (resolved.some((entry) => entry.path === item.target)) continue;
        const idx = item.target.lastIndexOf('/');
        resolved.push({
          path: item.target,
          name: idx >= 0 ? item.target.slice(idx + 1) : item.target,
          kind: item.reference_kind,
        });
      }
      if (resolved.length) {
        const seen = new Set(extraResources.value.map((entry) => entry.path));
        const additions = resolved.filter((entry) => !seen.has(entry.path));
        if (additions.length) extraResources.value = [...extraResources.value, ...additions];
      }
      return resolved;
    } catch {
      return [];
    }
  }

  async function onDrop(event: DragEvent) {
    if (!hasDropPayload(event)) return;
    event.preventDefault();
    dropActive.value = false;
    await ensureResources();
    const data = event.dataTransfer;
    const candidates: string[] = [];
    const custom = data?.getData('application/x-cathedral-path') || '';
    const customKindRaw = data?.getData('application/x-cathedral-kind') || '';
    const customKind = customKindRaw === 'dir' || customKindRaw === 'file' ? customKindRaw : '';
    const plain = data?.getData('text/plain') || '';
    const textCandidates: string[] = [];
    if (custom) textCandidates.push(custom);
    else if (plain) textCandidates.push(...plain.split('\n'));
    candidates.push(...textCandidates);
    if (data?.files?.length) {
      for (const file of Array.from(data.files)) candidates.push(file.name);
    }
    let matched = matchDropCandidates(candidates);
    if (!matched.length && candidates.length) {
      await ensureResources(true);
      matched = matchDropCandidates(candidates);
    }
    if (!matched.length && textCandidates.length) {
      matched = await resolveExplicitDrop(textCandidates, custom ? customKind : '');
    }
    if (!matched.length) {
      options.showNotice(t('couldNotAttachPathMissingFrom'));
      return;
    }
    insertResourcesAtCaret(matched);
  }

  /* ---------- Keyboard and lifecycle ---------- */

  function onMentionKey(event: KeyboardEvent): boolean {
    if (!mentionOpen.value) return false;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      mentionIndex.value = nextActiveIndex(mentionIndex.value, mentionMatches.value.length, 1);
      nextTick(scrollMentionActive);
      return true;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      mentionIndex.value = nextActiveIndex(mentionIndex.value, mentionMatches.value.length, -1);
      nextTick(scrollMentionActive);
      return true;
    }
    if (event.key === 'Tab' || event.key === 'Enter') {
      event.preventDefault();
      const selected = mentionMatches.value[mentionIndex.value];
      if (selected) void chooseMention(selected);
      return true;
    }
    return false;
  }

  function dismissMention(): boolean {
    if (!mentionVisible.value) return false;
    mentionDismissedAt.value = mentionRange.value?.start ?? -1;
    return true;
  }

  function resetPanels() {
    mentionRange.value = null;
    mentionDismissedAt.value = -1;
    pickerOpen.value = false;
    dropActive.value = false;
  }

  watch(
    options.projectId,
    () => {
      workspaceFiles.value = [];
      extraResources.value = [];
      recentKeys.value = loadRecentReferences(options.projectId.value);
      referenceStatus.value = {};
      void ensureResources();
    },
  );
  watch(options.draft, () => {
    mentionDismissedAt.value = -1;
    nextTick(() => refreshMention());
  });
  onMounted(() => {
    recentKeys.value = loadRecentReferences(options.projectId.value);
    void ensureResources();
  });

  return {
    resources,
    resourcesLoading,
    references,
    payloads,
    referenceStatus,
    referenceStatusLoading,
    referenceWarning,
    statusOf,
    refreshReferenceStatus,
    mentionMatches,
    mentionVisible,
    mentionIndex,
    mentionActiveId,
    refreshMention,
    chooseMention,
    startMention,
    onMentionKey,
    dismissMention,
    pickerOpen,
    pickerQuery,
    pickerIndex,
    pickerMatches,
    openPicker,
    closePicker,
    onPickerKey,
    choosePicked,
    insertResourcesAtCaret,
    insertTextAtCaret,
    removeReference,
    dropActive,
    onDragOver,
    onDragLeave,
    onDrop,
    resetPanels,
  };
}
