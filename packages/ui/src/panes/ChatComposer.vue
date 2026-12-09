/**
 * Chat composer: draft, @ context references, workspace attachments, model and
 * reasoning selection, runtime-backed compaction settings and turn controls.
 * Every reference is validated against the daemon's workspace file listing.
 */
<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import type { ComposerActionContribution, SlashCommandContribution, SlotEntry } from '../plugins/types';
import { buildModelOptions, formatContextTokens, formatTokenCount } from '../modelCatalog';
import {
  createDraftImage,
  draftLimitError,
  formatBytes,
  isSupportedImageType,
  validateImageFile,
  visionStateFor,
} from '../attachments';
import { matchDroppedResource, sessionIdOf } from '../composerMentions';
import {
  activeSlash,
  availableEntries,
  missingSkillNames,
  rankSlashEntries,
  removeSlashToken,
  skillChipLabel,
  slashEntries,
  slashSourceBadge,
  type SlashEntry,
  type SlashRange,
} from '../composerSkills';
import { loadSkills } from '../composerResources';
import {
  MAX_INLINE_BYTES,
  inspectPaste,
  textAttachmentLabel,
  textAttachmentName,
  TEXT_ATTACHMENT_MIME,
} from '../textAttachments';
import type { ImageDraft, SkillMeta, TextDraft } from '../types';
import type { ComposerResource, ExtractedMention, ResourceKind } from '../composerMentions';
import type { SelectOption } from '../SelectMenu.vue';
import SelectMenu from '../SelectMenu.vue';
import { CatButton, CatIcon, CatSwitch } from '../ui';
import { modelKey, parseModelKey } from '../lib/modelKey';
import { errorMessage } from '../lib/errors';
import ComposerResourceList from './ComposerResourceList.vue';
import ContextReferenceModal from '../components/ContextReferenceModal.vue';
import TextAttachmentModal from '../components/TextAttachmentModal.vue';
import SkillViewerModal from '../components/SkillViewerModal.vue';
import { useComposerContext } from './useComposerContext';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const {
  drafts,
  imageDrafts,
  textDrafts,
  skillDrafts,
  uploadProgress,
  addImageDrafts,
  removeImageDraft,
  addTextDraft,
  removeTextDraft,
  addSkillDraft,
  removeSkillDraft,
  setReferenceDrafts,
  streamingBySession,
  sessions,
  availableModels,
  providers,
  contextBySession,
  messagesBySession,
  compactionConfig,
  compactEnabled,
  compactStatus,
  loadCompaction,
  saveCompaction,
} = workspace;

const session = computed(() => sessions.value.find((item) => item.id === props.sessionId));
const draft = computed(() => drafts.value[props.sessionId] || '');
const stream = computed(() => streamingBySession.value[props.sessionId]);
const isStreaming = computed(() => Boolean(stream.value?.active));

const inputEl = ref<HTMLTextAreaElement | null>(null);
const pickerSearchEl = ref<HTMLInputElement | null>(null);
const imageInput = ref<HTMLInputElement | null>(null);
const idleSendingBySession = ref<Record<string, boolean>>({});
const idleSending = computed(() => Boolean(idleSendingBySession.value[props.sessionId]));

/* ---------- Model, reasoning and send guard ---------- */

const modelOptions = computed<SelectOption[]>(() => buildModelOptions(availableModels.value, providers.value));
const selectedModelValue = computed(() => modelKey(session.value?.provider || '', session.value?.model || ''));
const currentModel = computed(() => {
  const selected = session.value;
  if (!selected?.model) return undefined;
  return availableModels.value.find((model) => model.provider === selected.provider && model.id === selected.model);
});
const providerLabel = computed(() => {
  const model = currentModel.value;
  if (!model) return '';
  return providers.value.find((provider) => provider.id === model.provider)?.name || model.provider;
});
const modelTitle = computed(() => {
  const model = currentModel.value;
  if (!model) return 'Модель чата';
  const limit = formatContextTokens(model.context_limit);
  const window = limit ? ` · окно ${limit}` : '';
  return `${model.name || model.id} · ${providerLabel.value}${window}`;
});

const thinkingModes = computed(() =>
  Array.isArray(currentModel.value?.thinking_modes) ? (currentModel.value?.thinking_modes as string[]) : [],
);
const thinkingOptions = computed<SelectOption[]>(() =>
  thinkingModes.value.map((mode) => ({ value: mode, label: mode })),
);
const thinkingValue = computed(() => {
  const selected = session.value;
  const model = currentModel.value;
  if (!selected || !model) return '';
  const modes = Array.isArray(model.thinking_modes) ? model.thinking_modes : [];
  const chosen = (Array.isArray(selected.thinking_by_model) ? selected.thinking_by_model : []).find(
    (choice) => choice.model === model.id,
  )?.mode;
  if (chosen && modes.includes(chosen)) return chosen;
  if (model.default_thinking && modes.includes(model.default_thinking)) return model.default_thinking;
  return modes[0] || '';
});

const sendBlockReason = computed(() => {
  const selected = session.value;
  if (!selected) return 'Чат не найден';
  if (!selected.model) return 'Выберите модель перед отправкой';
  if (!currentModel.value || currentModel.value.context_limit <= 0) {
    return 'Сохранённая модель недоступна — выберите другую';
  }
  return '';
});
const images = computed<ImageDraft[]>(() => imageDrafts.value[props.sessionId] || []);
const texts = computed<TextDraft[]>(() => textDrafts.value[props.sessionId] || []);
const attachedSkills = computed<string[]>(() => skillDrafts.value[props.sessionId] || []);
const uploadState = computed(() => uploadProgress.value[props.sessionId]);
const hasImages = computed(() => images.value.length > 0);
/** The paste hint names the most recent converted paste. */
const lastPaste = computed<TextDraft | null>(() => texts.value[texts.value.length - 1] || null);
const pasteViewer = ref<TextDraft | null>(null);
const visionState = computed(() => visionStateFor(currentModel.value?.supports_images));
const visionBlocked = computed(() => visionState.value === 'no');
const canSend = computed(
  () =>
    !sendBlockReason.value &&
    (draft.value.trim().length > 0 ||
      texts.value.length > 0 ||
      (hasImages.value && !visionBlocked.value)),
);
const canSteer = computed(() => isStreaming.value && canSend.value);
const idleDisabled = computed(() => !canSend.value || idleSending.value);

/* ---------- Workspace context targets ---------- */

const projectId = computed(() => workspace.activeProject.value?.id || '');
const projectRoot = computed(() => workspace.activeProject.value?.root_path || '');
const {
  resources,
  resourcesLoading,
  references,
  payloads,
  referenceStatusLoading,
  referenceWarning,
  statusOf,
  mentionMatches,
  mentionVisible,
  mentionIndex,
  mentionActiveId,
  refreshMention,
  chooseMention,
  onMentionKey,
  dismissMention,
  insertResourcesAtCaret,
  insertTextAtCaret,
  removeReference,
  dropActive,
  onDragOver,
  onDragLeave,
  onDrop,
  resetPanels,
} = useComposerContext({
  draft,
  inputEl,
  pickerSearchEl,
  projectId,
  projectRoot,
  sessions: computed(() => workspace.sessions.value),
  sessionId: () => props.sessionId,
  updateDraft: (sessionId, text) => workspace.updateDraft(sessionId, text),
  showNotice: workspace.showNotice,
  resizeInput,
});

/** One reference chip opens the exact block the provider would receive. */
const referenceView = ref<{ kind: ResourceKind; target: string; label: string } | null>(null);

function referenceIcon(resource: ComposerResource): 'file-code' | 'folder' | 'message-square' {
  if (resource.kind === 'dir') return 'folder';
  if (resource.kind === 'session') return 'message-square';
  return 'file-code';
}

function referenceLabel(resource: ComposerResource): string {
  return resource.kind === 'session' ? resource.title || resource.name : resource.path;
}

function referenceKindLabel(resource: ComposerResource): string {
  if (resource.kind === 'dir') return 'папка';
  if (resource.kind === 'session') return 'сессия';
  return 'файл';
}

function referenceWarningText(resource: ComposerResource): string {
  const status = statusOf(resource);
  if (status === 'missing') {
    return 'Цель недоступна: файл, папка или сессия удалены, перемещены или вне рабочей области';
  }
  if (status === 'truncated') return 'Прочитано частично: действуют лимиты размера и глубины';
  return '';
}

function openReference(entry: ExtractedMention) {
  const resource = entry.resource;
  referenceView.value = {
    kind: resource.kind,
    target: resource.kind === 'session' ? sessionIdOf(resource) : resource.path,
    label: referenceLabel(resource),
  };
}

function openImagePicker() {
  if (visionBlocked.value) {
    workspace.showNotice('Эта модель не поддерживает изображения.');
    return;
  }
  imageInput.value?.click();
}

async function addImageFiles(files: File[]) {
  if (visionBlocked.value) {
    workspace.showNotice('Эта модель не поддерживает изображения.');
    return;
  }
  const accepted = files.filter((file) => isSupportedImageType(file.type));
  if (accepted.length !== files.length) {
    workspace.showNotice('Только GIF, JPEG, PNG и WebP.');
  }
  const sizeProblem = draftLimitError(
    images.value,
    accepted.length,
    accepted.reduce((sum, file) => sum + file.size, 0),
  );
  if (sizeProblem) {
    workspace.showNotice(sizeProblem);
    return;
  }
  const drafts: ImageDraft[] = [];
  for (const file of accepted) {
    const problem = validateImageFile(file);
    if (problem) {
      workspace.showNotice(`${file.name}: ${problem}`);
      continue;
    }
    try {
      drafts.push(await createDraftImage(file));
    } catch (error) {
      workspace.showNotice(errorMessage(error));
    }
  }
  if (drafts.length) addImageDrafts(props.sessionId, drafts);
}

function onImageInput(event: Event) {
  const input = event.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = '';
  void addImageFiles(files);
}

/** Converts a large clipboard paste into a text attachment. */
function addPastedText(text: string) {
  const inspection = inspectPaste(text);
  if (inspection.problem) {
    workspace.showNotice(inspection.problem);
    return;
  }
  const draft: TextDraft = {
    key: crypto.randomUUID(),
    name: textAttachmentName(text, texts.value.map((item) => item.name)),
    mime: TEXT_ATTACHMENT_MIME,
    content: text,
    bytes: inspection.bytes,
    lines: inspection.lines,
  };
  addTextDraft(props.sessionId, draft);
}

function onPaste(event: ClipboardEvent) {
  const items = Array.from(event.clipboardData?.items || []);
  const files = items
    .filter((item) => item.kind === 'file')
    .map((item) => item.getAsFile())
    .filter((file): file is File => Boolean(file));
  if (files.length === 0) {
    // Large plain-text pastes become attachments instead of freezing the
    // textarea; anything below the thresholds stays native inline text. A
    // rejected paste (binary, above 2 MiB) is swallowed with a notice instead
    // of being dumped into the input.
    const clipText = event.clipboardData?.getData('text/plain') || '';
    if (clipText) {
      const inspection = inspectPaste(clipText);
      if (inspection.large || inspection.problem) {
        event.preventDefault();
        addPastedText(clipText);
      }
    }
    return;
  }
  const imageFiles = files.filter((file) => file.type.startsWith('image/'));
  if (imageFiles.length > 0) {
    event.preventDefault();
    void addImageFiles(imageFiles);
    return;
  }
  event.preventDefault();
  const resource = matchDroppedResource(resources.value, files[0].name, projectRoot.value);
  if (resource) insertResourcesAtCaret([resource]);
  else workspace.showNotice('Only images are supported for clipboard paste.');
}

/* ---------- Text attachments (converted pastes) ---------- */

function openTextDraft(draft: TextDraft) {
  pasteViewer.value = draft;
}

function inlineTextDraft(draft: TextDraft) {
  if (draft.bytes > MAX_INLINE_BYTES) {
    workspace.showNotice('Вставка больше 64 KiB — оставьте её вложением.');
    return;
  }
  removeTextDraft(props.sessionId, draft.key);
  insertTextAtCaret(draft.content);
}

/* ---------- Compaction settings popover ---------- */

const settingsOpen = ref(false);
const compactionLoading = ref(false);
const compactionSaving = ref(false);
const autoCompactLocked = computed(() => Boolean(compactionConfig.value.env_override));

async function openSettingsPanel() {
  settingsOpen.value = true;
  if (compactionLoading.value) return;
  compactionLoading.value = true;
  try {
    await loadCompaction();
  } finally {
    compactionLoading.value = false;
  }
}

function toggleSettings() {
  if (settingsOpen.value) settingsOpen.value = false;
  else void openSettingsPanel();
}

async function setAutoCompact(enabled: boolean) {
  if (compactionLoading.value || compactionSaving.value || autoCompactLocked.value) return;
  const previous = compactEnabled.value;
  compactEnabled.value = enabled;
  compactionSaving.value = true;
  try {
    await saveCompaction();
    if (compactStatus.value.startsWith('Ошибка')) {
      compactEnabled.value = previous;
      workspace.showNotice(compactStatus.value);
    }
  } finally {
    compactionSaving.value = false;
  }
}

/* ---------- Context usage ---------- */

const context = computed(() => contextBySession.value[props.sessionId]);
const overLimit = computed(() => Boolean(context.value?.over_limit));
const isAcp = computed(() => Boolean(context.value?.is_acp));
const contextForecast = computed(() => {
  const ctx = context.value;
  if (!ctx) return 0;
  return ctx.forecast_tokens > 0 ? ctx.forecast_tokens : ctx.estimated_tokens;
});
const contextLimit = computed(() => {
  const ctx = context.value;
  if (!ctx) return 0;
  return ctx.limit_tokens > 0 ? ctx.limit_tokens : ctx.model_limit_tokens;
});
const nearLimit = computed(
  () => !overLimit.value && contextLimit.value > 0 && contextForecast.value / contextLimit.value >= 0.9,
);
const contextLabel = computed(() => {
  const ctx = context.value;
  if (!ctx) return (messagesBySession.value[props.sessionId] || []).length + ' msg · Контекст';
  const forecast = formatTokenCount(contextForecast.value);
  const limit = formatContextTokens(contextLimit.value);
  return limit ? `${forecast} / ${limit} tok` : `~${forecast} tok`;
});
const contextTitle = computed(() => {
  const ctx = context.value;
  if (!ctx) return 'Прогноз контекста ещё не загружен';
  const limit = contextLimit.value;
  const source =
    ctx.limit_source === 'model' ? 'окно модели' : ctx.limit_source === 'env' ? 'env-лимит' : 'лимит настроек';
  const base = `Прогноз следующей отправки: ${contextForecast.value.toLocaleString('ru-RU')}${
    limit ? ' / ' + limit.toLocaleString('ru-RU') + ' (' + source + ')' : ''
  } токенов`;
  if (overLimit.value) {
    return base + (isAcp.value ? ' · превышение: ACP управляет контекстом' : ' · превышение: отправка запустит сжатие');
  }
  if (nearLimit.value) return base + ' · близко к лимиту';
  return base;
});

/* ---------- Draft and input ---------- */

const INPUT_MAX_HEIGHT = 180;

function resizeInput() {
  const input = inputEl.value;
  if (!input) return;
  input.style.height = 'auto';
  input.style.height = Math.min(INPUT_MAX_HEIGHT, Math.max(52, input.scrollHeight)) + 'px';
}

watch(draft, () => nextTick(resizeInput));

/**
 * The token meter must price the resolved `@` blocks, not just the typed
 * draft: mirror every change of the extracted references (adding, removing
 * or the catalog resolving a token) into the session store, which re-runs
 * the debounced forecast with them.
 */
watch(
  payloads,
  (next) => setReferenceDrafts(props.sessionId, next),
  { deep: true },
);
watch(
  () => props.sessionId,
  () => {
    resetPanels();
    settingsOpen.value = false;
    slashRange.value = null;
    nextTick(resizeInput);
  },
);
watch(projectId, () => void ensureSkills(true));
onMounted(() => {
  nextTick(resizeInput);
  void ensureSkills();
});

function onDraftInput(event: Event) {
  const input = event.target as HTMLTextAreaElement;
  workspace.updateDraft(props.sessionId, input.value);
  resizeInput();
  refreshSlash();
}

/* ---------- Slash commands and plugin actions ---------- */

const composerActions = computed(() =>
  [...pluginHost.composerActions.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);

/* ---------- `/` palette: skills and prompt commands ---------- */

/** Discovered skills for the palette; refreshed when the project changes. */
const skills = ref<SkillMeta[]>([]);
let skillsRequest = 0;

async function ensureSkills(force = false) {
  const request = ++skillsRequest;
  try {
    const found = await loadSkills(projectId.value, force);
    if (request === skillsRequest) skills.value = found;
  } catch {
    // A workspace without skills is normal; the palette then lists prompts only.
  }
}

const skillViewer = ref<SkillMeta | null>(null);

/** `/` opens a palette only at the start of a line. */
const slashRange = ref<SlashRange | null>(null);
const slashDismissed = ref(false);
const slashIndex = ref(0);

const paletteEntries = computed<SlashEntry[]>(() =>
  slashEntries(
    skills.value,
    pluginHost.slashCommands.value.map((entry) => ({
      name: entry.value.name,
      description: entry.value.description,
      source: entry.value.source,
    })),
  ),
);
const slashMatches = computed(() => {
  const range = slashRange.value;
  if (!range) return [];
  return rankSlashEntries(availableEntries(paletteEntries.value, range), range.query);
});
const slashOpen = computed(
  () => Boolean(slashRange.value) && slashMatches.value.length > 0 && !slashDismissed.value,
);
const slashActiveId = computed(() => (slashOpen.value ? 'composer-slash-' + slashIndex.value : undefined));

watch(slashMatches, () => {
  if (slashIndex.value >= slashMatches.value.length) slashIndex.value = 0;
});

watch(slashIndex, (index) => {
  if (!slashOpen.value) return;
  void nextTick(() => {
    document.getElementById('composer-slash-' + index)?.scrollIntoView({ block: 'nearest' });
  });
});

/** Recomputes the `/` token from the live caret, like the @ mention refresh. */
function refreshSlash() {
  const input = inputEl.value;
  const text = draft.value;
  const caret = input && document.activeElement === input ? input.selectionStart ?? text.length : text.length;
  const found = activeSlash(text, caret);
  if (!found) {
    slashRange.value = null;
    return;
  }
  if (slashRange.value?.start !== found.start || slashRange.value?.query !== found.query) {
    slashDismissed.value = false;
    slashIndex.value = 0;
  }
  slashRange.value = found;
  void ensureSkills();
}

const attachedSkillGaps = computed(() =>
  missingSkillNames(attachedSkills.value, paletteEntries.value),
);

function projectIdForActions(): string {
  return workspace.activeProject.value?.id || '';
}

/** Opens the read-only viewer for one attached skill. */
function openSkill(name: string) {
  const known = skills.value.find((skill) => skill.name === name);
  skillViewer.value =
    known ||
    ({ name, description: '', source: 'project', location: '' } as SkillMeta);
}

function promptCommand(name: string): SlotEntry<SlashCommandContribution> | undefined {
  return pluginHost.slashCommands.value.find((entry) => entry.value.name === name);
}

/** Replaces the `/query` token in place and leaves the caret after it. */
async function replaceSlashToken(insertion: string) {
  const text = draft.value;
  const range = slashRange.value;
  const next = range ? removeSlashToken(text, range) : { text: '', caret: 0 };
  const merged = next.text.slice(0, next.caret) + insertion + next.text.slice(next.caret);
  slashRange.value = null;
  slashDismissed.value = true;
  workspace.updateDraft(props.sessionId, merged);
  await nextTick();
  const input = inputEl.value;
  if (!input) return;
  input.focus();
  const caret = next.caret + insertion.length;
  input.setSelectionRange(caret, caret);
  resizeInput();
}

/**
 * Picking a skill attaches a chip and removes `/query` from the textarea: a
 * skill is turn-level instruction, so it must not sit in the message the user
 * writes. Picking a prompt keeps the `/name ` token that submit() executes.
 */
async function chooseSlashEntry(entry: SlashEntry) {
  if (entry.kind === 'skill') {
    addSkillDraft(props.sessionId, entry.name);
    await replaceSlashToken('');
    return;
  }
  await replaceSlashToken(`/${entry.name} `);
}

async function runCommand(entry: SlotEntry<SlashCommandContribution>, args: string) {
  if (sendBlockReason.value) {
    workspace.showNotice(sendBlockReason.value);
    return;
  }
  slashDismissed.value = true;
  const before = draft.value;
  try {
    const result = await entry.value.execute(args, {
      sessionId: props.sessionId,
      projectId: projectIdForActions(),
    });
    if (result === false) return;
    if (draft.value === before) workspace.updateDraft(props.sessionId, '');
  } catch (error) {
    workspace.showNotice(`Команда /${entry.value.name}: ${errorMessage(error)}`);
  }
}

function runAction(action: SlotEntry<ComposerActionContribution>) {
  void action.value.run({ sessionId: props.sessionId, projectId: projectIdForActions() });
}

/* ---------- Submit and keys ---------- */

let lastSteer = { text: '', at: 0 };

function submit() {
  if (!canSend.value) return;
  const text = draft.value.trim();
  if (text.startsWith('/')) {
    const match = /^\/(\S+)(?:\s+([\s\S]*))?$/.exec(text);
    const command = match ? promptCommand(match[1]) : undefined;
    if (command && match) {
      void runCommand(command, match[2] || '');
      return;
    }
  }
  if (isStreaming.value) {
    const now = Date.now();
    if (lastSteer.text === text && now - lastSteer.at < 1200) return;
    lastSteer = { text, at: now };
    void workspace.sendChatMessage(props.sessionId, text, payloads.value);
    return;
  }
  const targetSessionId = props.sessionId;
  if (idleSendingBySession.value[targetSessionId]) return;
  idleSendingBySession.value = { ...idleSendingBySession.value, [targetSessionId]: true };
  void workspace.sendChatMessage(targetSessionId, text, payloads.value).finally(() => {
    const next = { ...idleSendingBySession.value };
    delete next[targetSessionId];
    idleSendingBySession.value = next;
  });
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && settingsOpen.value) {
    event.preventDefault();
    settingsOpen.value = false;
    return;
  }
  if (onMentionKey(event)) return;
  if (event.key === 'Escape' && dismissMention()) {
    event.preventDefault();
    return;
  }
  if (slashOpen.value) {
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      slashIndex.value = (slashIndex.value + 1) % slashMatches.value.length;
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      slashIndex.value = (slashIndex.value - 1 + slashMatches.value.length) % slashMatches.value.length;
      return;
    }
    if (event.key === 'Tab' || event.key === 'Enter') {
      event.preventDefault();
      const selected = slashMatches.value[slashIndex.value];
      if (selected) void chooseSlashEntry(selected);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      slashDismissed.value = true;
      return;
    }
  }
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault();
    submit();
    return;
  }
  if (['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) {
    nextTick(refreshMention);
    nextTick(refreshSlash);
  }
}

function pickModel(key: string) {
  const { provider, model } = parseModelKey(key);
  if (provider && model) void workspace.updateSessionModel(props.sessionId, provider, model);
}

function pickThinking(mode: string) {
  void workspace.updateSessionThinking(props.sessionId, mode);
}

function cancelTurn() {
  void workspace.cancelTurn(props.sessionId);
}

function compact() {
  void workspace.compactSession(props.sessionId);
}

function openContext() {
  void workspace.openContextTab(props.sessionId);
}
</script>

<template>
  <div class="composer-wrap">
    <div
      class="composer-box"
      :class="{ 'drag-over': dropActive }"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop"
    >
      <input
        ref="imageInput"
        class="composer-image-input"
        type="file"
        accept="image/gif,image/jpeg,image/png,image/webp"
        multiple
        aria-hidden="true"
        tabindex="-1"
        @change="onImageInput"
      />

      <div v-if="hasImages" class="composer-images" aria-label="Изображения к отправке">
        <div v-for="draft in images" :key="draft.key" class="composer-image" :title="draft.name">
          <img :src="draft.previewUrl" :alt="draft.name" />
          <span class="composer-image-meta mono">{{ draft.name }} · {{ formatBytes(draft.size) }}</span>
          <span v-if="draft.attachmentId" class="composer-image-state ok">готово</span>
          <span v-else-if="draft.error" class="composer-image-state error" :title="draft.error">ошибка</span>
          <span v-else class="composer-image-state">ожидает отправки</span>
          <button
            type="button"
            class="composer-image-remove"
            :aria-label="'Убрать ' + draft.name"
            @click="removeImageDraft(sessionId, draft.key)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </div>
        <span v-if="uploadState && uploadState.total" class="composer-upload-progress mono">
          {{ uploadState.done }}/{{ uploadState.total }}<template v-if="uploadState.failed"> · {{ uploadState.failed }} с ошибкой</template>
        </span>
      </div>
      <div v-if="texts.length" class="composer-text-attachments" aria-label="Текстовые вложения">
        <span v-for="draft in texts" :key="draft.key" class="composer-text-attachment">
          <button
            type="button"
            class="composer-text-open"
            :title="'Открыть ' + draft.name"
            @click="openTextDraft(draft)"
          >
            <CatIcon name="file-text" :size="12" />
            <span class="composer-text-name mono">{{ textAttachmentLabel(draft.name, draft.bytes, draft.lines) }}</span>
          </button>
          <button
            type="button"
            class="composer-text-action"
            title="Встроить обратно в текст"
            @click="inlineTextDraft(draft)"
          >
            Встроить
          </button>
          <span v-if="draft.attachmentId" class="composer-image-state ok">готово</span>
          <span v-else-if="draft.error" class="composer-image-state error" :title="draft.error">ошибка</span>
          <button
            type="button"
            class="composer-image-remove"
            :aria-label="'Убрать ' + draft.name"
            @click="removeTextDraft(sessionId, draft.key)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>
        <span v-if="lastPaste" class="composer-paste-hint">
          Вставка преобразована во вложение
          <button type="button" class="composer-paste-undo" @click="inlineTextDraft(lastPaste)">
            Встроить вместо вложения
          </button>
        </span>
      </div>
      <div v-if="attachedSkills.length" class="composer-skills" aria-label="Активированные скиллы">
        <span
          v-for="name in attachedSkills"
          :key="name"
          class="composer-skill"
          :class="{ missing: attachedSkillGaps.includes(name) }"
          :title="
            attachedSkillGaps.includes(name)
              ? 'Скилл не найден на диске: отправка будет отклонена'
              : 'Открыть ' + name
          "
        >
          <button
            type="button"
            class="composer-skill-open"
            :aria-label="'Открыть ' + skillChipLabel(name)"
            @click="openSkill(name)"
          >
            <CatIcon name="sparkles" :size="12" />
            <span class="composer-skill-name mono">{{ skillChipLabel(name) }}</span>
          </button>
          <button
            type="button"
            class="composer-ref-remove"
            :aria-label="'Убрать ' + skillChipLabel(name)"
            @click="removeSkillDraft(sessionId, name)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>
      </div>

      <SkillViewerModal
        v-if="skillViewer"
        :open="Boolean(skillViewer)"
        :name="skillViewer.name"
        :description="skillViewer.description"
        :source="skillViewer.source"
        :location="skillViewer.location"
        @close="skillViewer = null"
      />

      <TextAttachmentModal
        v-if="pasteViewer"
        :open="Boolean(pasteViewer)"
        :name="pasteViewer.name"
        :content="pasteViewer.content"
        :bytes="pasteViewer.bytes"
        :lines="pasteViewer.lines"
        @close="pasteViewer = null"
      />

      <div v-if="visionBlocked && hasImages" class="composer-vision-warn danger">
        Эта модель не поддерживает изображения.
      </div>
      <div v-else-if="visionState === 'unknown' && hasImages" class="composer-vision-warn">
        Vision support has not been confirmed for this model.
      </div>

      <div v-if="references.length" class="composer-refs" aria-label="Прикреплённый контекст">
        <span
          v-for="entry in references"
          :key="entry.resource.path"
          class="composer-ref"
          :class="{
            missing: statusOf(entry.resource) === 'missing',
            partial: statusOf(entry.resource) === 'truncated',
          }"
          :title="referenceWarningText(entry.resource) || referenceLabel(entry.resource)"
        >
          <button
            type="button"
            class="composer-ref-open"
            :aria-label="'Открыть ' + referenceLabel(entry.resource)"
            @click="openReference(entry)"
          >
            <CatIcon
              :name="
                statusOf(entry.resource) === 'missing' || statusOf(entry.resource) === 'truncated'
                  ? 'warn'
                  : referenceIcon(entry.resource)
              "
              :size="12"
            />
            <span class="composer-ref-path mono">{{ referenceLabel(entry.resource) }}</span>
            <span class="composer-ref-kind">{{ referenceKindLabel(entry.resource) }}</span>
          </button>
          <button
            type="button"
            class="composer-ref-remove"
            :aria-label="'Убрать ' + referenceLabel(entry.resource)"
            @click="removeReference(entry.resource.path)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>
        <span v-if="referenceWarning && !referenceStatusLoading" class="composer-ref-warning">
          Часть ссылок недоступна — модель получит явную пометку.
        </span>
      </div>

      <ContextReferenceModal
        v-if="referenceView"
        :open="Boolean(referenceView)"
        :session-id="sessionId"
        :kind="referenceView.kind"
        :target="referenceView.target"
        :label="referenceView.label"
        @close="referenceView = null"
      />

      <div class="composer-top">
        <textarea
          ref="inputEl"
          :value="draft"
          class="composer-input"
          rows="1"
          aria-label="Сообщение агенту"
          aria-autocomplete="list"
          :aria-activedescendant="mentionActiveId || slashActiveId"
          :placeholder="
            isStreaming
              ? 'Steer the agent... (Enter to send)'
              : 'Describe a task for your agent... (@ for context)'
          "
          @input="onDraftInput"
          @paste="onPaste"
          @keydown="onKeydown"
          @click="refreshMention(); refreshSlash()"
          @select="refreshMention(); refreshSlash()"
        />
      </div>

      <ComposerResourceList
        v-if="mentionVisible"
        list-id="composer-mention"
        label="Контекст рабочей области"
        :resources="mentionMatches"
        :active-index="mentionIndex"
        :empty-text="resourcesLoading && !mentionMatches.length ? 'Загрузка контекста…' : 'Ничего не найдено'"
        @hover="mentionIndex = $event"
        @pick="chooseMention"
      />

      <div
        v-if="slashOpen"
        id="composer-slash"
        class="composer-slash"
        role="listbox"
        aria-label="Скиллы и команды"
      >
        <button
          v-for="(entry, index) in slashMatches"
          :id="'composer-slash-' + index"
          :key="entry.kind + ':' + entry.name"
          type="button"
          class="composer-slash-item"
          :class="{ active: index === slashIndex }"
          role="option"
          :aria-selected="index === slashIndex"
          @mouseenter="slashIndex = index"
          @mousedown.prevent="chooseSlashEntry(entry)"
        >
          <CatIcon :name="entry.kind === 'skill' ? 'sparkles' : 'file-text'" :size="13" />
          <span class="composer-slash-name mono">/{{ entry.name }}</span>
          <span class="composer-slash-desc">{{ entry.description }}</span>
          <span class="composer-slash-badge mono">{{ slashSourceBadge(entry) }}</span>
        </button>
      </div>

      <div v-if="settingsOpen" class="composer-settings" aria-label="Настройки выполнения">
        <div class="composer-settings-head">
          <strong>Настройки выполнения</strong>
          <button type="button" class="composer-ref-remove" aria-label="Закрыть настройки" @click="settingsOpen = false">
            <CatIcon name="close" :size="12" />
          </button>
        </div>
        <div v-if="currentModel" class="composer-settings-row">
          <span>Модель</span>
          <span class="mono">{{ modelTitle }}</span>
        </div>
        <div class="composer-settings-row">
          <span>Режим прав</span>
          <span class="mono">политика демона</span>
        </div>
        <CatSwitch
          v-if="!compactionLoading"
          :model-value="compactEnabled"
          label="Авто-сжатие контекста"
          description="Глобальная настройка: сжимать ветку при достижении порога"
          :disabled="autoCompactLocked || compactionSaving"
          @update:model-value="setAutoCompact"
        />
        <div v-else class="composer-settings-note">Загрузка настроек…</div>
        <div v-if="autoCompactLocked" class="composer-settings-note">
          Переопределено env — переключатель заблокирован.
        </div>
        <div class="composer-settings-row">
          <span>{{ isAcp ? 'ACP управляет контекстом сам' : 'Сжать контекст сейчас' }}</span>
          <CatButton v-if="!isAcp" variant="secondary" size="xs" :disabled="!context" @click="compact">
            Компакт
          </CatButton>
        </div>
      </div>

      <div v-if="sendBlockReason" class="composer-error-line mono">{{ sendBlockReason }}</div>

      <div class="composer-bottom">
        <div class="composer-tools">
          <button
            type="button"
            class="composer-tool"
            title="Прикрепить изображение"
            aria-label="Прикрепить изображение"
            :disabled="visionBlocked"
            @click="openImagePicker"
          >
            <CatIcon name="paperclip" :size="14" />
          </button>
          <button
            type="button"
            class="composer-tool"
            :class="{ active: settingsOpen }"
            title="Настройки выполнения"
            aria-label="Настройки выполнения"
            @click="toggleSettings"
          >
            <CatIcon name="sliders" :size="14" />
          </button>
          <CatButton
            v-for="action in composerActions"
            :key="action.value.id"
            variant="secondary"
            size="xs"
            @click="runAction(action)"
          >
            <component :is="action.value.icon" v-if="action.value.icon" />
            {{ action.value.title }}
          </CatButton>
          <CatButton
            v-if="overLimit && !isAcp"
            variant="secondary"
            size="xs"
            class="btn-compact"
            title="Сжать контекст перед следующей отправкой"
            @click="compact"
          >
            Компакт
          </CatButton>
        </div>
        <div class="composer-controls">
          <SelectMenu
            class="composer-model"
            :model-value="selectedModelValue"
            :options="modelOptions"
            :disabled="!modelOptions.length"
            placeholder="Модель"
            :title="modelTitle"
            search-placeholder="Поиск по модели или провайдеру…"
            @update:model-value="pickModel"
          />
          <SelectMenu
            v-if="thinkingModes.length"
            class="composer-thinking"
            compact
            :model-value="thinkingValue"
            :options="thinkingOptions"
            placeholder="Reasoning"
            :title="'Усилие рассуждений: ' + providerLabel"
            @update:model-value="pickThinking"
          />
          <button
            type="button"
            class="ctx-btn composer-context mono"
            :class="{ danger: overLimit, warn: nearLimit }"
            :title="contextTitle"
            @click="openContext"
          >
            <span class="composer-context-label">{{ contextLabel }}</span>
          </button>
          <div class="composer-submit">
            <template v-if="isStreaming">
              <CatButton
                variant="primary"
                size="sm"
                icon-only
                :disabled="!canSteer"
                :title="canSteer ? 'Направить (Enter)' : sendBlockReason || 'Нечего отправлять'"
                aria-label="Направить"
                @click="submit"
              >
                <CatIcon name="send" :size="15" />
              </CatButton>
              <CatButton
                variant="danger"
                size="sm"
                icon-only
                title="Остановить активный ход"
                aria-label="Остановить"
                @click="cancelTurn"
              >
                <CatIcon name="stop" :size="13" />
              </CatButton>
            </template>
            <CatButton
              v-else
              variant="primary"
              size="sm"
              icon-only
              :disabled="idleDisabled"
              :loading="idleSending"
              :title="sendBlockReason || 'Отправить (Enter)'"
              aria-label="Отправить"
              @click="submit"
            >
              <CatIcon v-if="!idleSending" name="send" :size="15" />
            </CatButton>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
