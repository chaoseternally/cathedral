/**
 * Chat composer: draft, @ context references, workspace attachments, model and
 * reasoning selection, runtime-backed compaction settings and turn controls.
 * Every reference is validated against the daemon's workspace file listing.
 */
<script setup lang="ts">
import { locale, t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import type { ComposerActionContribution, SlashCommandContribution, SlotEntry } from '../plugins/types';
import { buildModelOptions, formatContextTokens, formatTokenCount } from '../modelCatalog';
import { isSubagentActive, subagentName } from '../subagents';
import { subagentsPluginEnabled } from '../plugins/enabledFlags';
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
import WorktreeEnable from './WorktreeEnable.vue';
import type { SelectOption } from '../SelectMenu.vue';
import { filterSelectOptions } from '../selectMenu';
import { CatButton, CatIcon, CatSelect, CatSwitch } from '../ui';
import type { CatSelectOption } from '../ui';
import { modelKey, parseModelKey } from '../lib/modelKey';
import { errorMessage } from '../lib/errors';
import ComposerResourceList from './ComposerResourceList.vue';
import ContextReferenceModal from '../components/ContextReferenceModal.vue';
import TextAttachmentModal from '../components/TextAttachmentModal.vue';
import SkillViewerModal from '../components/SkillViewerModal.vue';
import { parseBtwCommand } from '../btw';
import { useComposerContext } from './useComposerContext';
import { isSteerShortcut, shouldSubmitOnEnter, type QueuedSend } from '../composables/useSessions';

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
  queuedBySession,
  streamingBySession,
  sessions,
  availableModels,
  providers,
  contextBySession,
  subagentTasks,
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
/** `/btw` is a side chat only while the `cathedral-btw` plugin contributes its slash command. */
const btwCommandRegistered = computed(() =>
  pluginHost.slashCommands.value.some((entry) => entry.value.name === 'btw'),
);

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
  if (!model) return t('chatModel');
  const limit = formatContextTokens(model.context_limit);
  const window = limit ? ` · ${t('window')} ${limit}` : '';
  return `${model.name || model.id} · ${providerLabel.value}${window}`;
});

const thinkingModes = computed(() =>
  Array.isArray(currentModel.value?.thinking_modes) ? (currentModel.value?.thinking_modes as string[]) : [],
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

const ACP_PROVIDER_IDS = new Set(['agy-acp', 'codex-acp', 'opencode-acp']);
const selectedProviderId = computed(() => session.value?.provider || '');
const providerEntry = computed(() =>
  providers.value.find((provider) => provider.id === selectedProviderId.value),
);
const isSelectedAcpProvider = computed(
  () => Boolean(providerEntry.value?.is_acp) || ACP_PROVIDER_IDS.has(selectedProviderId.value),
);
const authRequired = computed(
  () => isSelectedAcpProvider.value && providerEntry.value?.auth_state === 'auth_required',
);

const acpAuthCheckedProviders = new Set<string>();
watch(
  () => session.value?.provider,
  (providerId) => {
    const entry = providers.value.find((provider) => provider.id === providerId);
    const isAcp = Boolean(entry?.is_acp) || (providerId ? ACP_PROVIDER_IDS.has(providerId) : false);
    if (!providerId || !isAcp) return;
    if (entry?.auth_state && entry.auth_state !== 'unknown') return;
    if (acpAuthCheckedProviders.has(providerId)) return;
    acpAuthCheckedProviders.add(providerId);
    void workspace.checkAcpAuth(providerId, true).catch(() => {});
  },
  { immediate: true },
);

const modelBlockReason = computed(() => {
  const selected = session.value;
  if (!selected) return t('chatMissing');
  if (!selected.model) return t('chooseAModelBeforeSending');
  if (!currentModel.value || currentModel.value.context_limit <= 0) {
    return t('savedModelUnavailableChooseAnother');
  }
  return '';
});
const images = computed<ImageDraft[]>(() => imageDrafts.value[props.sessionId] || []);
const texts = computed<TextDraft[]>(() => textDrafts.value[props.sessionId] || []);
const attachedSkills = computed<string[]>(() => skillDrafts.value[props.sessionId] || []);
const uploadState = computed(() => uploadProgress.value[props.sessionId]);
const hasImages = computed(() => images.value.length > 0);
const pasteViewer = ref<TextDraft | null>(null);
const visionState = computed(() => visionStateFor(currentModel.value?.supports_images));
const visionBlocked = computed(() => visionState.value === 'no');
const imageBlockReason = computed(() =>
  hasImages.value && visionBlocked.value
    ? t('unsupportedImagesHint')
    : '',
);
const authBlockReason = computed(() =>
  authRequired.value
    ? t('providerRequiresSignIn') + ' ' + (providerEntry.value?.auth_hint || t('signInViaTerminal'))
    : '',
);
const sendBlockReason = computed(
  () => modelBlockReason.value || authBlockReason.value || imageBlockReason.value,
);
const canSend = computed(
  () =>
    !sendBlockReason.value &&
    (draft.value.trim().length > 0 ||
      texts.value.length > 0 ||
      (hasImages.value && !visionBlocked.value)),
);
/** A `/btw <question>` draft: it bypasses the queue even mid-stream. */
const btwReady = computed(() => {
  if (!btwCommandRegistered.value) return false;
  const question = parseBtwCommand(draft.value);
  return question !== null && question !== '';
});
const canSteer = computed(() => isStreaming.value && (canSend.value || btwReady.value));
const idleDisabled = computed(() => !(canSend.value || btwReady.value) || idleSending.value);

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
  if (resource.kind === 'dir') return t('folder');
  if (resource.kind === 'session') return t('session');
  return t('file');
}

function referenceWarningText(resource: ComposerResource): string {
  const status = statusOf(resource);
  if (status === 'missing') {
    return t('referenceUnavailable');
  }
  if (status === 'truncated') return t('partiallyReadDueToSizeAnd');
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
    workspace.showNotice(t('thisModelDoesNotSupportImages'));
    return;
  }
  imageInput.value?.click();
}

async function addImageFiles(files: File[]) {
  if (visionBlocked.value) {
    workspace.showNotice(t('thisModelDoesNotSupportImages'));
    return;
  }
  const accepted = files.filter((file) => isSupportedImageType(file.type));
  if (accepted.length !== files.length) {
    workspace.showNotice(t('onlyGIFJPEGPNGAndWebP'));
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
    workspace.showNotice(t('pasteExceeds64KiBKeepIt'));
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
const settingsTriggerEl = ref<HTMLButtonElement | null>(null);
const settingsPanelEl = ref<HTMLElement | null>(null);
const settingsPanelStyle = ref<Record<string, string>>({});

function placeSettingsPanel() {
  const rect = settingsTriggerEl.value?.getBoundingClientRect();
  if (!rect) return;
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const width = Math.min(340, vw - 16);
  const left = Math.min(Math.max(8, rect.left), vw - width - 8);
  const above = rect.top - 8;
  const below = vh - rect.bottom - 8;
  const openUp = above >= below;
  settingsPanelStyle.value = openUp
    ? { left: `${left}px`, width: `${width}px`, bottom: `${vh - rect.top + 6}px`, top: 'auto' }
    : { left: `${left}px`, width: `${width}px`, top: `${rect.bottom + 6}px`, bottom: 'auto' };
}

let settingsOutside: ((event: PointerEvent) => void) | null = null;

function cleanupSettingsPanel() {
  if (settingsOutside) {
    document.removeEventListener('pointerdown', settingsOutside, true);
    settingsOutside = null;
  }
  window.removeEventListener('resize', placeSettingsPanel);
  window.removeEventListener('scroll', placeSettingsPanel, true);
}

function closeSettingsPanel(restoreFocus = false) {
  settingsOpen.value = false;
  cleanupSettingsPanel();
  if (restoreFocus) settingsTriggerEl.value?.focus();
}

async function openSettingsPanel() {
  settingsOpen.value = true;
  settingsOutside = (event: PointerEvent) => {
    const target = event.target as HTMLElement | null;
    if (
      !target ||
      settingsTriggerEl.value?.contains(target) ||
      settingsPanelEl.value?.contains(target) ||
      target.closest?.('.cat-select__panel')
    ) {
      return;
    }
    closeSettingsPanel();
  };
  document.addEventListener('pointerdown', settingsOutside, true);
  window.addEventListener('resize', placeSettingsPanel);
  window.addEventListener('scroll', placeSettingsPanel, true);
  void nextTick(placeSettingsPanel);
  if (compactionLoading.value) return;
  compactionLoading.value = true;
  try {
    await loadCompaction();
  } finally {
    compactionLoading.value = false;
  }
}

function toggleSettings() {
  if (settingsOpen.value) closeSettingsPanel();
  else void openSettingsPanel();
}

async function setAutoCompact(enabled: boolean) {
  if (compactionLoading.value || compactionSaving.value || autoCompactLocked.value) return;
  const previous = compactEnabled.value;
  compactEnabled.value = enabled;
  compactionSaving.value = true;
  try {
    await saveCompaction();
    if (compactStatus.value.startsWith(t('errorTitle'))) {
      compactEnabled.value = previous;
      workspace.showNotice(compactStatus.value);
    }
  } finally {
    compactionSaving.value = false;
  }
}

/* ---------- Context usage & active subagents (compact footer indicators) ---------- */

const context = computed(() => contextBySession.value[props.sessionId]);
const agentCtx = computed(() => workspace.agentContextBySession.value[props.sessionId]);
const agentOver = computed(() => {
  const agent = agentCtx.value;
  return Boolean(agent && agent.context_size > 0 && agent.used_tokens >= agent.context_size);
});
const overLimit = computed(() => (agentCtx.value ? agentOver.value : Boolean(context.value?.over_limit)));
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
const contextPercent = computed(() => {
  const agent = agentCtx.value;
  if (agent && agent.context_size > 0) return (agent.used_tokens / agent.context_size) * 100;
  return contextLimit.value > 0 ? (contextForecast.value / contextLimit.value) * 100 : 0;
});
const contextPercentLabel = computed(() => {
  const percent = contextPercent.value;
  if (percent <= 0) return '0%';
  if (percent < 0.1) return '<0,1%';
  return Math.round(percent) + '%';
});
const contextBarWidth = computed(() =>
  contextPercent.value <= 0 ? '0%' : Math.max(2, Math.min(100, contextPercent.value)) + '%',
);
const contextCompactLabel = computed(() => {
  const agent = agentCtx.value;
  if (agent && agent.context_size > 0) {
    return `${Math.round((agent.used_tokens / agent.context_size) * 100)}%`;
  }
  return contextLimit.value > 0 ? contextPercentLabel.value : `~${formatTokenCount(contextForecast.value)}`;
});
const contextNear = computed(() => !overLimit.value && contextPercent.value >= 90);
const showContextMeter = computed(() => {
  const agent = agentCtx.value;
  if (agent && agent.used_tokens > 0) return true;
  if (context.value && (contextForecast.value > 0 || overLimit.value)) return true;
  return false;
});
const contextTitle = computed(() => {
  const agent = agentCtx.value;
  if (agent && agent.used_tokens > 0) {
    let title = `${t('agentContext')}: ${agent.used_tokens.toLocaleString(locale.value)} / ${agent.context_size.toLocaleString(locale.value)} ${t('tokensLong')}`;
    if (agent.cost_amount > 0) title += ` · ${t('cost')} ${agent.cost_amount} ${agent.cost_currency}`;
    if (agentOver.value) title += ' ' + t('limitReached');
    return title;
  }
  const ctx = context.value;
  if (!ctx) return t('chatContextLabel');
  const source =
    ctx.limit_source === 'model' ? t('modelWindowLabel') : ctx.limit_source === 'env' ? t('envLimit') : t('configuredLimit');
  const base = `${t('forecast')}: ${contextForecast.value.toLocaleString(locale.value)}${
    contextLimit.value ? ' / ' + contextLimit.value.toLocaleString(locale.value) + ' (' + source + ')' : ''
  } ${t('tokensLong')}`;
  if (overLimit.value) {
    return base + (ctx.is_acp ? ' ' + t('overLimitACPManagesContext') : ' ' + t('overLimitSendingWillTriggerCompaction'));
  }
  return contextNear.value ? base + ' ' + t('nearLimit') : base;
});

const activeSubagents = computed(() =>
  subagentTasks.value.filter(
    (task) => task.session_id === props.sessionId && isSubagentActive(task.status),
  ),
);
const subagentsLabel = computed(() => {
  const tasks = activeSubagents.value;
  const names = tasks.map((task) => subagentName(task)).join(', ');
  return `${tasks.length} · ${names}`;
});

function openSubagentMonitor() {
  window.dispatchEvent(new Event('cathedral:open-subagents'));
}

const hasAnyChips = computed(
  () => hasImages.value || texts.value.length > 0 || attachedSkills.value.length > 0 || references.value.length > 0,
);

/* ---------- Draft and input ---------- */

const INPUT_MAX_HEIGHT = 160;

function resizeInput() {
  const input = inputEl.value;
  if (!input) return;
  input.style.height = 'auto';
  input.style.height = Math.min(INPUT_MAX_HEIGHT, Math.max(36, input.scrollHeight)) + 'px';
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
    closeSettingsPanel();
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
    [
      ...pluginHost.slashCommands.value.map((entry) => ({
        name: entry.value.name,
        description: entry.value.description,
        source: entry.value.source,
      })),
    ],
    workspace.acpCommandsBySession.value[props.sessionId] ?? [],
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
    workspace.showNotice(`${t('command')} /${entry.value.name}: ${errorMessage(error)}`);
  }
}

function runAction(action: SlotEntry<ComposerActionContribution>) {
  void action.value.run({ sessionId: props.sessionId, projectId: projectIdForActions() });
}

/* ---------- Submit and keys ---------- */

let lastSteer = { signature: '', at: 0 };

// The queue itself lives in useSessions so it survives this pane unmounting
// and drains from the store when a turn finishes; the composer only renders
// it and forwards the per-item actions.
const queuedSends = computed<QueuedSend[]>(() => queuedBySession.value[props.sessionId] || []);

function queuedItemLabel(item: QueuedSend): string {
  if (item.text) return item.text;
  const parts = [
    ...item.images.map((draft) => draft.name),
    ...item.texts.map((draft) => draft.name),
    ...item.skills.map((name) => '/' + name),
  ];
  return parts.join(' · ') || t('emptyAttachment');
}

function queuedItemMeta(item: QueuedSend): string {
  const parts: string[] = [];
  const attachmentCount = item.attachmentIds?.length || 0;
  if (item.images.length) parts.push(`${t('imagesCount')}: ${item.images.length}`);
  if (item.texts.length) parts.push(`${t('attachmentsCount')}: ${item.texts.length}`);
  else if (attachmentCount) parts.push(`${t('attachmentsCount')}: ${attachmentCount}`);
  if (item.skills.length) parts.push(`${t('skillsCount')}: ${item.skills.length}`);
  return parts.join(' · ');
}

const acpRetryLabel = computed(() => {
  const retry = workspace.retryBySession.value[props.sessionId];
  if (!retry) return '';
  let text = t('providerRetryingRequest');
  if (retry.attempt) text += ` (${t('attempt')} ${retry.attempt})`;
  if (retry.delay_ms > 0) text += ` · ${t('pause')} ~${Math.ceil(retry.delay_ms / 1000)} ${t('secUnit')}`;
  if (retry.message) text += `: ${retry.message}`;
  return text;
});

function sendQueuedNow(id: string) {
  lastSteer = { signature: queuedSends.value.find((item) => item.id === id)?.text || '', at: Date.now() };
  void workspace.sendQueuedNow(props.sessionId, id);
}

function editQueuedSend(id: string) {
  if (!workspace.editQueuedSend(props.sessionId, id)) return;
  nextTick(() => inputEl.value?.focus());
}

function cancelQueuedSend(id: string) {
  void workspace.removeQueuedSend(props.sessionId, id);
}

const acpControls = computed(() => workspace.acpControlsBySession.value[props.sessionId]);
const acpModes = computed(() => acpControls.value?.modes ?? []);
const acpCurrentMode = computed(() => acpControls.value?.current_mode_id ?? '');
const acpExtraConfigs = computed(() =>
  (acpControls.value?.config_options ?? []).filter(
    (opt) =>
      opt.category !== 'model' &&
      opt.id !== 'model' &&
      opt.category !== 'thought_level' &&
      opt.id !== 'thought_level' &&
      opt.category !== 'reasoning_effort' &&
      opt.category !== 'mode' &&
      opt.id !== 'mode',
  ),
);

const acpSettingsCount = computed(
  () => (acpModes.value.length ? 1 : 0) + acpExtraConfigs.value.length,
);

const acpModeOptions = computed<CatSelectOption[]>(() =>
  acpModes.value.map((mode) => ({ value: mode.id, label: mode.name || mode.id })),
);

function acpConfigOptions(opt: (typeof acpExtraConfigs.value)[number]): CatSelectOption[] {
  return (opt.options ?? []).map((choice) => ({ value: choice.value, label: choice.name || choice.value }));
}

function onAcpModeChange(val: string) {
  if (val) void workspace.setAcpMode(props.sessionId, val);
}

function toggleAcpBoolConfig(configId: string, current: unknown) {
  void workspace.setAcpConfig(props.sessionId, configId, !Boolean(current));
}

function onAcpSelectConfig(configId: string, val: string) {
  void workspace.setAcpConfig(props.sessionId, configId, val);
}

function submit(steer = false) {
  // `/btw <question>` is a side chat, never a queued or steered turn: it
  // runs beside the main turn (even while streaming) and the draft clears
  // as soon as it is accepted. A bare `/btw` keeps the draft and explains.
  // With `cathedral-btw` disabled its slash command is unregistered, so the
  // draft falls through to the ordinary send path below.
  const btw = btwCommandRegistered.value ? parseBtwCommand(draft.value) : null;
  if (btw !== null) {
    if (btw === '') {
      workspace.showNotice(t('enterAQuestionAfterBtw'));
      return;
    }
    workspace.updateDraft(props.sessionId, '');
    void workspace.startBtw(props.sessionId, btw);
    return;
  }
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
    if (steer) {
      // Cmd/Ctrl+Enter (or the explicit button): steer now. The daemon
      // stops the running turn softly (native) or cancels it with its
      // partial work preserved (ACP), then launches this message.
      void workspace.steerCurrentSend(props.sessionId, text, payloads.value);
      return;
    }
    // Queue for after this turn: the store uploads attachments, snapshots
    // text, references and skills into the persistent server queue, then
    // clears the composer. An attachment-only send queues the same way.
    const signature = [
      text,
      ...images.value.map((draft) => 'img:' + draft.key),
      ...texts.value.map((draft) => 'txt:' + draft.key),
      ...attachedSkills.value.map((name) => 'skill:' + name),
      ...payloads.value.map((ref) => 'ref:' + ref.kind + ':' + ref.target),
    ].join('|');
    const now = Date.now();
    if (lastSteer.signature === signature && now - lastSteer.at < 1200) return;
    lastSteer = { signature, at: now };
    void workspace.enqueueCurrentSend(props.sessionId, text, payloads.value);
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
  // While an IME composition is running, Enter confirms the candidate —
  // it must never submit, pick a slash entry, or dismiss a palette.
  if (event.isComposing || event.keyCode === 229) return;
  if (event.key === 'Escape' && settingsOpen.value) {
    event.preventDefault();
    closeSettingsPanel(true);
    return;
  }
  if (onMentionKey(event)) return;
  // A `/btw <question>` draft submits as a side chat even if the `/` palette
  // is open; bare `/btw` lets the open palette complete `/btw ` on Enter.
  if (shouldSubmitOnEnter(event) && btwReady.value) {
    event.preventDefault();
    submit();
    return;
  }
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
  if (isSteerShortcut(event)) {
    event.preventDefault();
    submit(true);
    return;
  }
  if (shouldSubmitOnEnter(event)) {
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

/* ---------- Combined model + thinking picker ----------
   One closed field shows "модель · усилие" (no context window — that lives in
   the context pane); opening it reveals both pickers side by side. Selecting
   a model keeps the panel open so thinking can follow; picking a thinking
   mode closes it. */
const modelPickerOpen = ref(false);
const modelQuery = ref('');
const modelTriggerEl = ref<HTMLButtonElement | null>(null);
const modelPanelEl = ref<HTMLElement | null>(null);
const modelSearchEl = ref<HTMLInputElement | null>(null);
const modelPanelStyle = ref<Record<string, string>>({});

const modelTriggerLabel = computed(() => {
  const model = currentModel.value;
  const base = model ? model.name || model.id : session.value?.model || t('model');
  return thinkingModes.value.length && thinkingValue.value ? `${base} · ${thinkingValue.value}` : base;
});
const modelTriggerTitle = computed(() =>
  thinkingModes.value.length && thinkingValue.value
    ? `${modelTitle.value} · ${t('effort')}: ${thinkingValue.value}`
    : modelTitle.value,
);
const filteredModels = computed(() => filterSelectOptions(modelOptions.value, modelQuery.value));
const groupedModels = computed(() => {
  const groups: { name: string | null; items: SelectOption[] }[] = [];
  for (const option of filteredModels.value) {
    const name = option.group || null;
    const last = groups[groups.length - 1];
    if (!last || last.name !== name) groups.push({ name, items: [option] });
    else last.items.push(option);
  }
  return groups;
});

function placeModelPanel() {
  const rect = modelTriggerEl.value?.getBoundingClientRect();
  if (!rect) return;
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const width = Math.min(520, vw - 16);
  const left = Math.min(Math.max(8, rect.left), vw - width - 8);
  const above = rect.top - 8;
  const below = vh - rect.bottom - 8;
  const openUp = above >= below;
  const maxH = Math.max(160, Math.min(340, openUp ? above : below));
  modelPanelStyle.value = openUp
    ? { left: `${left}px`, width: `${width}px`, bottom: `${vh - rect.top + 6}px`, top: 'auto', maxHeight: `${maxH}px` }
    : { left: `${left}px`, width: `${width}px`, top: `${rect.bottom + 6}px`, bottom: 'auto', maxHeight: `${maxH}px` };
}

let modelPickerOutside: ((event: PointerEvent) => void) | null = null;
function onModelPickerKey(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault();
    closeModelPicker(true);
  }
}
function cleanupModelPicker() {
  if (modelPickerOutside) {
    document.removeEventListener('pointerdown', modelPickerOutside, true);
    modelPickerOutside = null;
  }
  document.removeEventListener('keydown', onModelPickerKey, true);
  window.removeEventListener('resize', placeModelPanel);
  window.removeEventListener('scroll', placeModelPanel, true);
}
function closeModelPicker(restoreFocus = false) {
  modelPickerOpen.value = false;
  modelQuery.value = '';
  cleanupModelPicker();
  if (restoreFocus) modelTriggerEl.value?.focus();
}
function toggleModelPicker() {
  if (modelPickerOpen.value) {
    closeModelPicker();
    return;
  }
  if (!modelOptions.value.length) return;
  modelPickerOpen.value = true;
  modelQuery.value = '';
  modelPickerOutside = (event: PointerEvent) => {
    const target = event.target as Node;
    if (modelTriggerEl.value?.contains(target) || modelPanelEl.value?.contains(target)) return;
    closeModelPicker();
  };
  document.addEventListener('pointerdown', modelPickerOutside, true);
  document.addEventListener('keydown', onModelPickerKey, true);
  window.addEventListener('resize', placeModelPanel);
  window.addEventListener('scroll', placeModelPanel, true);
  void nextTick(() => {
    placeModelPanel();
    modelSearchEl.value?.focus();
  });
}
onBeforeUnmount(() => {
  cleanupModelPicker();
  cleanupSettingsPanel();
});

function chooseModel(key: string) {
  pickModel(key);
  modelQuery.value = '';
}
function chooseThinking(mode: string) {
  pickThinking(mode);
  closeModelPicker(true);
}

function cancelTurn() {
  void workspace.cancelTurn(props.sessionId);
}

function compact() {
  void workspace.compactSession(props.sessionId);
}
</script>

<template>
  <div class="composer-wrap">
    <div v-if="queuedSends.length" class="composer-queued">
      <div v-for="item in queuedSends" :key="item.id" class="composer-queued__row">
        <span class="composer-queued__badge mono">{{ t('queued') }}</span>
        <span class="composer-queued__text" :title="queuedItemLabel(item)">{{ queuedItemLabel(item) }}</span>
        <span v-if="queuedItemMeta(item)" class="composer-queued__meta mono">{{ queuedItemMeta(item) }}</span>
        <button
          type="button"
          class="composer-queued__btn composer-queued__btn--primary"
          :title="t('steerNowStopTheCurrentTurn')"
          @click="sendQueuedNow(item.id)"
        >
          {{ t('steerNow') }}
        </button>
        <button type="button" class="composer-queued__btn" @click="editQueuedSend(item.id)">{{ t('edit') }}</button>
        <button type="button" class="composer-queued__btn" @click="cancelQueuedSend(item.id)">{{ t('cancelAction') }}</button>
      </div>
    </div>

    <div v-if="acpRetryLabel" class="composer-vision-warn mono">{{ acpRetryLabel }}</div>

    <WorktreeEnable :session-id="sessionId" />

    <div class="composer-shell">
      <div v-if="mentionVisible" class="composer-popover">
        <ComposerResourceList
          list-id="composer-mention"
          :label="t('workspaceContext')"
          :resources="mentionMatches"
          :active-index="mentionIndex"
          :current-workspace="projectRoot"
          :empty-text="resourcesLoading && !mentionMatches.length ? t('loadingContext') : t('noResults')"
          @hover="mentionIndex = $event"
          @pick="chooseMention"
        />
      </div>

      <div v-else-if="slashOpen" class="composer-popover">
        <div
          id="composer-slash"
          class="composer-slash"
          role="listbox"
          :aria-label="t('skillsAndCommands')"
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
            <CatIcon :name="entry.kind === 'skill' ? 'sparkles' : 'file-text'" :size="13" class="composer-res-icon" />
            <span class="composer-slash-name mono">/{{ entry.name }}</span>
            <span class="composer-slash-desc">{{ entry.description }}</span>
            <span class="composer-slash-badge">{{ slashSourceBadge(entry) }}</span>
          </button>
        </div>
      </div>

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

      <div v-if="hasAnyChips" class="composer-chips">
        <template v-for="draft in images" :key="'img:' + draft.key">
          <div class="composer-image" :title="draft.name">
            <img :src="draft.previewUrl" :alt="draft.name" />
            <span class="composer-image-meta mono">{{ draft.name }} · {{ formatBytes(draft.size) }}</span>
            <span v-if="draft.attachmentId" class="composer-image-state ok">{{ t('done') }}</span>
            <span v-else-if="draft.error" class="composer-image-state error" :title="draft.error">{{ t('error') }}</span>
            <span v-else class="composer-image-state">{{ t('waitingState') }}</span>
            <button
              type="button"
              class="composer-image-remove"
              :aria-label="t('remove') + ' ' + draft.name"
              @click="removeImageDraft(sessionId, draft.key)"
            >
              <CatIcon name="close" :size="11" />
            </button>
          </div>
        </template>
        <span v-if="uploadState && uploadState.total" class="composer-upload-progress mono">
          {{ uploadState.done }}/{{ uploadState.total }}<template v-if="uploadState.failed"> · {{ uploadState.failed }} {{ t('failed') }}</template>
        </span>

        <span v-for="draft in texts" :key="'txt:' + draft.key" class="composer-text-attachment">
          <button
            type="button"
            class="composer-text-open"
            :title="t('open') + ' ' + draft.name"
            @click="openTextDraft(draft)"
          >
            <CatIcon name="file-text" :size="12" />
            <span class="composer-text-name mono">{{ textAttachmentLabel(draft.name, draft.bytes, draft.lines) }}</span>
          </button>
          <button
            type="button"
            class="composer-text-action"
            :title="t('insertBackIntoText')"
            @click="inlineTextDraft(draft)"
          >
            {{ t('insert') }}
          </button>
          <span v-if="draft.attachmentId" class="composer-image-state ok">{{ t('done') }}</span>
          <span v-else-if="draft.error" class="composer-image-state error" :title="draft.error">{{ t('error') }}</span>
          <button
            type="button"
            class="composer-ref-remove"
            :aria-label="t('remove') + ' ' + draft.name"
            @click="removeTextDraft(sessionId, draft.key)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>

        <span
          v-for="name in attachedSkills"
          :key="'skill:' + name"
          class="composer-skill"
          :class="{ missing: attachedSkillGaps.includes(name) }"
          :title="
            attachedSkillGaps.includes(name)
              ? t('skillMissingFromDiskSendingWill')
              : t('open') + ' ' + name
          "
        >
          <button
            type="button"
            class="composer-skill-open"
            :aria-label="t('open') + ' ' + skillChipLabel(name)"
            @click="openSkill(name)"
          >
            <CatIcon name="sparkles" :size="12" />
            <span class="composer-skill-name mono">{{ skillChipLabel(name) }}</span>
          </button>
          <button
            type="button"
            class="composer-ref-remove"
            :aria-label="t('remove') + ' ' + skillChipLabel(name)"
            @click="removeSkillDraft(sessionId, name)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>

        <span
          v-for="entry in references"
          :key="'ref:' + entry.resource.path"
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
            :aria-label="t('open') + ' ' + referenceLabel(entry.resource)"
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
            :aria-label="t('remove') + ' ' + referenceLabel(entry.resource)"
            @click="removeReference(entry.resource.path)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>
        <span v-if="referenceWarning && !referenceStatusLoading" class="composer-ref-warning">
          {{ t('someReferencesAreUnavailable') }}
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
        {{ t('thisModelDoesNotSupportImages') }}
      </div>
      <div v-else-if="visionState === 'unknown' && hasImages" class="composer-vision-warn">
        {{ t('imageSupportIsUnconfirmedForThis') }}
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
          :aria-label="t('messageAgent')"
          aria-autocomplete="list"
          :aria-activedescendant="mentionActiveId || slashActiveId"
          :placeholder="
            isStreaming
              ? t('addToQueueEnterToQueue')
              : t('describeATaskForContextFor')
          "
          @input="onDraftInput"
          @paste="onPaste"
          @keydown="onKeydown"
          @click="refreshMention(); refreshSlash()"
          @select="refreshMention(); refreshSlash()"
        />
      </div>

      <Teleport to="body">
        <div
          v-if="settingsOpen"
          ref="settingsPanelEl"
          class="composer-settings-popover ds-scope"
          :style="settingsPanelStyle"
          role="dialog"
          :aria-label="t('executionSettings')"
        >
          <div class="composer-settings-head">
            <strong>{{ t('executionSettings') }}</strong>
            <button type="button" class="composer-ref-remove" :aria-label="t('closeSettings')" @click="closeSettingsPanel(true)">
              <CatIcon name="close" :size="12" />
            </button>
          </div>
          <div v-if="currentModel" class="composer-settings-row">
            <span>{{ t('model') }}</span>
            <span class="mono">{{ modelTitle }}</span>
          </div>
          <div class="composer-settings-row">
            <span>{{ t('permissionMode') }}</span>
            <span class="mono">{{ t('daemonPolicy') }}</span>
          </div>
          <CatSwitch
            v-if="!compactionLoading"
            :model-value="compactEnabled"
            :label="t('automaticContextCompaction')"
            :description="t('compactTheBranchAtTheThreshold')"
            :disabled="autoCompactLocked || compactionSaving"
            @update:model-value="setAutoCompact"
          />
          <div v-else class="composer-settings-note">{{ t('loadingSettings') }}</div>
          <div v-if="autoCompactLocked" class="composer-settings-note">
            {{ t('environmentOverrideToggleLocked') }}
          </div>
          <div v-if="acpModes.length || acpExtraConfigs.length" class="composer-settings-section">
            <div class="composer-settings-section-title">{{ t('agentSettings') }}</div>
            <div v-if="acpModes.length" class="composer-settings-field">
              <span class="composer-settings-label">{{ t('mode') }}</span>
              <CatSelect
                :options="acpModeOptions"
                :model-value="acpCurrentMode"
                size="sm"
                compact
                :title="t('acpAgentMode')"
                :placeholder="acpCurrentMode || t('mode')"
                @update:model-value="onAcpModeChange"
              />
            </div>
            <template v-for="opt in acpExtraConfigs" :key="opt.id">
              <CatSwitch
                v-if="opt.type === 'boolean' || typeof opt.currentValue === 'boolean'"
                :model-value="Boolean(opt.currentValue)"
                :label="opt.name || opt.id"
                @update:model-value="() => toggleAcpBoolConfig(opt.id, opt.currentValue)"
              />
              <div v-else-if="opt.options && opt.options.length" class="composer-settings-field">
                <span class="composer-settings-label">{{ opt.name || opt.id }}</span>
                <CatSelect
                  :options="acpConfigOptions(opt)"
                  :model-value="String(opt.currentValue ?? '')"
                  size="sm"
                  compact
                  :title="opt.name || opt.id"
                  :placeholder="String(opt.currentValue ?? '')"
                  @update:model-value="(val) => onAcpSelectConfig(opt.id, val)"
                />
              </div>
            </template>
          </div>
          <div class="composer-settings-row">
            <span>{{ isAcp ? t('acpManagesItsOwnContext') : t('compactContextNow') }}</span>
            <CatButton v-if="!isAcp" variant="secondary" size="xs" :disabled="!context" @click="compact">
              {{ t('compactAction') }}
            </CatButton>
          </div>
        </div>
      </Teleport>

      <div v-if="sendBlockReason" class="composer-error-line mono">{{ sendBlockReason }}</div>

      <div class="composer-bottom">
        <div class="composer-tools">
          <button
            type="button"
            class="composer-tool"
            :title="t('attachImage')"
            :aria-label="t('attachImage')"
            :disabled="visionBlocked"
            @click="openImagePicker"
          >
            <CatIcon name="paperclip" :size="16" />
          </button>
          <button
            ref="settingsTriggerEl"
            type="button"
            class="composer-tool composer-tool--settings"
            :class="{ active: settingsOpen }"
            :title="acpSettingsCount ? `${t('agentExecutionSettings')} (${acpSettingsCount})` : t('executionSettings')"
            :aria-label="t('executionSettings')"
            :aria-expanded="settingsOpen"
            @click="toggleSettings"
          >
            <CatIcon name="sliders" :size="14" />
            <span v-if="acpSettingsCount" class="composer-tool-dot" aria-hidden="true" />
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
            :title="t('compactContextBeforeSending')"
            @click="compact"
          >
            {{ t('compactAction') }}
          </CatButton>
          <button
            v-if="showContextMeter"
            type="button"
            class="composer-ctx-btn mono"
            :class="{ warn: contextNear, danger: overLimit }"
            :title="contextTitle"
            :aria-label="t('chatContext') + ' ' + contextCompactLabel + t('openContextPanel')"
            @click="workspace.openContextTab(sessionId)"
          >
            <span class="chat-status-meter" aria-hidden="true"><span :style="{ width: contextBarWidth }" /></span>
            <span>{{ contextCompactLabel }}</span>
          </button>
          <button
            v-if="subagentsPluginEnabled && activeSubagents.length"
            type="button"
            class="composer-sub-btn"
            :title="t('activeSubagents') + ' ' + subagentsLabel"
            @click="openSubagentMonitor"
          >
            <span class="msg-live-dot" aria-hidden="true" />
            <CatIcon name="bot" :size="12" />
            <span class="mono">{{ activeSubagents.length }}</span>
          </button>
        </div>
        <div class="composer-controls">
          <div class="composer-model">
            <button
              ref="modelTriggerEl"
              type="button"
              class="model-picker-trigger"
              :disabled="!modelOptions.length"
              :title="modelTriggerTitle"
              :aria-expanded="modelPickerOpen"
              aria-haspopup="dialog"
              :aria-label="t('modelAndReasoningEffort')"
              @click="toggleModelPicker"
            >
              <span class="model-picker-trigger-label">{{ modelTriggerLabel }}</span>
              <CatIcon name="chevron-down" :size="13" class="model-picker-caret" :class="{ 'is-open': modelPickerOpen }" />
            </button>
            <Teleport to="body">
              <div
                v-if="modelPickerOpen"
                ref="modelPanelEl"
                class="model-picker-panel ds-scope"
                :style="modelPanelStyle"
                role="dialog"
                :aria-label="t('modelAndReasoningEffort')"
              >
                <div class="model-picker-models">
                  <div class="model-picker-search">
                    <CatIcon name="search" :size="13" />
                    <input
                      ref="modelSearchEl"
                      v-model="modelQuery"
                      type="text"
                      :placeholder="t('searchByModelOrProvider')"
                      :aria-label="t('modelSearchLabel')"
                      autocomplete="off"
                      spellcheck="false"
                    />
                  </div>
                  <div class="model-picker-list">
                    <template v-for="(group, gIdx) in groupedModels" :key="group.name ?? gIdx">
                      <div v-if="group.name" class="model-picker-group">{{ group.name }}</div>
                      <button
                        v-for="option in group.items"
                        :key="option.value"
                        type="button"
                        class="model-picker-opt"
                        :class="{ 'is-selected': option.value === selectedModelValue }"
                        :aria-selected="option.value === selectedModelValue"
                        role="option"
                        @click="chooseModel(option.value)"
                      >
                        <span class="model-picker-opt-label">{{ option.label }}</span>
                        <span v-if="option.hint" class="model-picker-opt-hint ds-mono">{{ option.hint }}</span>
                        <CatIcon v-if="option.value === selectedModelValue" name="check" :size="13" class="model-picker-opt-check" />
                      </button>
                    </template>
                    <div v-if="!filteredModels.length" class="model-picker-empty">{{ t('noResults') }}</div>
                  </div>
                </div>
                <div v-if="thinkingModes.length" class="model-picker-thinking">
                  <div class="model-picker-group">{{ t('reasoningEffort') }}</div>
                  <button
                    v-for="mode in thinkingModes"
                    :key="mode"
                    type="button"
                    class="model-picker-opt"
                    :class="{ 'is-selected': mode === thinkingValue }"
                    :aria-selected="mode === thinkingValue"
                    role="option"
                    @click="chooseThinking(mode)"
                  >
                    <span class="model-picker-opt-label">{{ mode }}</span>
                    <CatIcon v-if="mode === thinkingValue" name="check" :size="13" class="model-picker-opt-check" />
                  </button>
                </div>
              </div>
            </Teleport>
          </div>
          <div class="composer-submit">
            <template v-if="isStreaming">
              <CatButton
                variant="primary"
                size="sm"
                icon-only
                :disabled="!canSteer"
                :title="
                  btwReady
                    ? t('sideQuestionBtwEnter')
                    : canSteer
                      ? t('addToQueueEnter')
                      : sendBlockReason || t('nothingToSend')
                "
                :aria-label="t('addToQueue')"
                @click="submit"
              >
                <CatIcon name="send" :size="15" />
              </CatButton>
              <CatButton
                variant="danger"
                size="sm"
                icon-only
                :title="t('stopActiveTurn')"
                :aria-label="t('stopAction')"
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
              :title="btwReady ? t('sideQuestionBtwEnter') : sendBlockReason || t('sendEnter')"
              :aria-label="t('send')"
              @click="submit"
            >
              <CatIcon v-if="!idleSending" name="send" :size="15" />
            </CatButton>
          </div>
        </div>
      </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.model-picker-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  height: 28px;
  padding: 0 8px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid transparent;
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.model-picker-trigger:hover:not(:disabled) {
  border-color: transparent;
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.composer-ctx-btn,
.composer-sub-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 7px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid transparent;
  background: transparent;
  color: var(--ds-text-dim);
  font-size: 10.5px;
  white-space: nowrap;
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), border-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.composer-ctx-btn:hover,
.composer-sub-btn:hover {
  background: var(--ds-bg-hover);
  border-color: var(--ds-border);
  color: var(--ds-text);
}

.composer-ctx-btn.warn {
  color: var(--ds-warn);
}

.composer-ctx-btn.danger {
  color: var(--ds-err);
}

.composer-ctx-btn.warn .chat-status-meter > span {
  background: var(--ds-warn);
}

.composer-ctx-btn.danger .chat-status-meter > span {
  background: var(--ds-err);
}

.composer-sub-btn {
  color: var(--ds-accent);
}

.composer-queued {
  max-width: 72ch;
  margin: 0 auto 6px;
  padding: 7px 10px;
  border: 0;
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--ds-text-sm);
}

.composer-queued__row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  min-width: 0;
}

.composer-queued__meta {
  flex-shrink: 0;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
}

.composer-queued__badge {
  font-size: var(--ds-text-xs);
  padding: 1px 6px;
  border-radius: var(--ds-radius-pill);
  background: var(--ds-accent-soft);
  color: var(--ds-accent);
  flex-shrink: 0;
}

.composer-queued__text {
  flex: 1 1 140px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ds-text);
}

.composer-queued__btn {
  border: 0;
  background: transparent;
  color: var(--ds-text-muted);
  border-radius: var(--ds-radius-sm);
  padding: 2px 8px;
  font-size: var(--ds-text-xs);
  cursor: pointer;
  flex-shrink: 0;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.composer-queued__btn:hover {
  color: var(--ds-text);
  background: var(--ds-bg-hover);
}

.composer-queued__btn--primary {
  background: var(--ds-accent-soft);
  color: var(--ds-accent);
}

.composer-queued__btn--primary:hover {
  background: var(--ds-accent-soft);
  color: var(--ds-text);
}

.composer-tool--settings {
  position: relative;
}

.composer-tool-dot {
  position: absolute;
  top: 5px;
  right: 5px;
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--ds-accent);
}

.composer-settings-popover {
  position: fixed;
  z-index: 1900;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  box-shadow: var(--ds-shadow-popover);
  color: var(--ds-text);
  font-size: var(--ds-text-xs);
}

.composer-settings-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--ds-border-subtle, var(--ds-border));
}

.composer-settings-section-title {
  font-size: 10.5px;
  font-weight: 600;
  color: var(--ds-text-dim);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.composer-settings-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.composer-settings-label {
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
}

.model-picker-trigger:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.model-picker-trigger-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.model-picker-caret {
  flex: none;
  color: var(--ds-text-dim);
  transition: transform var(--ds-dur-fast) var(--ds-ease);
}

.model-picker-caret.is-open {
  transform: rotate(180deg);
}

.model-picker-panel {
  position: fixed;
  z-index: 2000;
  display: flex;
  overflow: hidden;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  box-shadow: var(--ds-shadow-popover);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
}

.model-picker-models {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
}

.model-picker-search {
  display: flex;
  align-items: center;
  gap: 7px;
  flex: none;
  padding: 7px 10px;
  border-bottom: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-dim);
}

.model-picker-search input {
  flex: 1;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  outline: none;
}

.model-picker-list {
  overflow-y: auto;
  padding: 4px;
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-height: 0;
}

.model-picker-thinking {
  display: flex;
  flex-direction: column;
  gap: 1px;
  flex: none;
  width: 172px;
  padding: 4px;
  overflow-y: auto;
  border-left: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.model-picker-group {
  padding: 6px 8px 3px;
  font-size: var(--ds-text-xs);
  font-weight: 600;
  color: var(--ds-text-dim);
}

.model-picker-opt {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  text-align: left;
  cursor: pointer;
}

.model-picker-opt:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.model-picker-opt.is-selected {
  color: var(--ds-text);
  font-weight: 500;
}

.model-picker-opt-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.model-picker-opt-hint {
  flex: none;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.model-picker-opt-check {
  flex: none;
  color: var(--ds-accent);
}

.model-picker-empty {
  padding: 12px 8px;
  text-align: center;
  font-size: var(--ds-text-sm);
  color: var(--ds-text-dim);
}

@media (max-width: 560px) {
  .model-picker-thinking {
    width: 132px;
  }
}

@media (max-width: 420px) {
  .model-picker-panel {
    flex-direction: column;
  }

  .model-picker-thinking {
    width: 100%;
    max-height: 45%;
    border-left: 0;
    border-top: 1px solid var(--ds-border);
  }
}
</style>
