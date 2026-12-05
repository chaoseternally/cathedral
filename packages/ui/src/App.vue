<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, provide, reactive, ref, shallowRef, watch } from 'vue';
import { api, connectWS } from './api';
import SelectMenu, { type SelectOption } from './SelectMenu.vue';
import SplitPane, { type LayoutNode, type TabItem } from './SplitPane.vue';
import TerminalConfigSettings from './TerminalConfigSettings.vue';
import { parseTerminalConfig, terminalAppearanceKey } from './terminalConfig';
import type { ITerminalOptions } from 'ghostty-web';
import { loadTreeIcons, treeIconUrl, type PreparedManifest } from './treeIcons';
import { nextLayoutSeq, parseWorkspaceLayout, serializeWorkspaceLayout } from './projectLayout';
import { buildModelOptions, formatContextTokens } from './modelCatalog';
import { terminalFocusKey, type TerminalFocusRequest } from './terminalFocus';
import { sidebarResizingKey } from './sidebarResize';
import { terminalSlotsKey } from './terminalSlots';
import { CatBadge, CatButton, CatEmptyState, CatIcon, CatInput, CatSwitch, CatTextarea } from './ui';
import type {
  BackgroundJob,
  CompactionConfig,
  ContextInfo,
  CronJob,
  DiffComment,
  DiffFile,
  FileView,
  GitStatus,
  McpServer,
  MessageNode,
  FsDir,
  ModelInfo,
  PendingApproval,
  Project,
  ProviderStatus,
  Role,
  Session,
  SkillMeta,
  StreamState,
  SubagentTask,
  TreeNode,
} from './types';

let seq = 2;
let termSeq = 1;
let projectActivation = 0;

type AppTheme = 'blooming-dark' | 'blooming-light';
const THEME_STORAGE_KEY = 'cathedral.theme';

function loadStoredTheme(): AppTheme {
  try {
    const raw = localStorage.getItem(THEME_STORAGE_KEY);
    if (raw === 'blooming-light' || raw === 'fuji-morning') return 'blooming-light';
  } catch {
    // ignore storage errors
  }
  return 'blooming-dark';
}

const theme = ref<AppTheme>(loadStoredTheme());
const leftOpen = ref(true);
const leftWidth = ref(245);
const sidebarResizing = ref(false);
provide(sidebarResizingKey, sidebarResizing);
const leftTab = ref<'chats' | 'files' | 'git' | 'jobs'>('chats');
const activePaneId = ref('p1');
const dragTab = ref<{ tabId: string; fromPaneId: string } | null>(null);

const sessions = ref<Session[]>([]);
const roles = ref<Role[]>([]);
const providers = ref<ProviderStatus[]>([]);
const availableModels = ref<ModelInfo[]>([]);
const modelErrors = ref<Record<string, string>>({});
const modelsLoading = ref(false);
const selectedModelKey = ref('');
const treeChildren = ref<Record<string, TreeNode[]>>({});
const treeLoading = ref<Record<string, boolean>>({});
const treeError = ref<Record<string, string>>({});
const expandedDirs = ref<Set<string>>(new Set());
const treeStatus = ref('');
const ctxMenu = ref<{ x: number; y: number; target: { kind: 'panel' | 'dir' | 'file'; path: string } | null } | null>(null);
const EXPAND_ALL_LIMIT = 2000;
const iconManifest = shallowRef<PreparedManifest | null>(null);
const iconCache = new Map<string, string>();
let iconsRequested = false;
const gitStatus = ref<GitStatus | null>(null);
const isGitRepo = ref(true);
const gitCommitMessage = ref('');
const gitError = ref('');
const gitBusy = ref(false);
const gitHead = ref('');
const stagedFiles = computed(() => gitStatus.value?.staged || []);
const unstagedFiles = computed(() => gitStatus.value?.unstaged || []);
const gitChangeCount = computed(() => stagedFiles.value.length + unstagedFiles.value.length);
const canCommit = computed(
  () => stagedFiles.value.length > 0 && gitCommitMessage.value.trim().length > 0 && !gitBusy.value,
);
const defaultChatSessionId = computed(() => {
  const pane = findLeaf(layoutRoot.value, activePaneId.value);
  const active = pane?.tabs.find((tab) => tab.kind === 'chat' && tab.sessionId);
  if (active?.sessionId) return active.sessionId;
  for (const leaf of collectLeaves(layoutRoot.value)) {
    const chat = leaf.tabs.find((tab) => tab.kind === 'chat' && tab.sessionId);
    if (chat?.sessionId) return chat.sessionId;
  }
  return sessions.value[0]?.id || '';
});
const projects = ref<Project[]>([]);
const activeProject = ref<Project | null>(null);
const pickerOpen = ref(false);
const pickerFilter = ref('');
const pickerIndex = ref(0);
const pickerError = ref('');
const pickerPath = ref('');
const pickerBusy = ref(false);
const fsPath = ref('');
const fsParent = ref('');
const fsDirs = ref<FsDir[]>([]);
const fsLoading = ref(false);
const fsError = ref('');
let layoutTimer: number | undefined;
let lastSavedLayout = '';
let layoutReady = false;
const TerminalPane = defineAsyncComponent(() => import('./TerminalPane.vue'));
const terminalFocus = shallowRef<TerminalFocusRequest>();
provide(terminalFocusKey, terminalFocus);
const terminalSlotMap = reactive(new Map<string, HTMLElement>());
provide(terminalSlotsKey, {
  register(tabId, el) {
    terminalSlotMap.set(tabId, el);
  },
  unregister(tabId, el) {
    if (terminalSlotMap.get(tabId) === el) terminalSlotMap.delete(tabId);
  },
});
const openTerminalTabs = computed(() => {
  const seen = new Set<string>();
  const tabs: TabItem[] = [];
  for (const leaf of collectLeaves(layoutRoot.value)) {
    for (const tab of leaf.tabs) {
      if (tab.kind === 'terminal' && !seen.has(tab.id)) {
        seen.add(tab.id);
        tabs.push(tab);
      }
    }
  }
  return tabs;
});
const PROJECT_STORAGE_KEY = 'cathedral.project';
const messagesBySession = ref<Record<string, MessageNode[]>>({});
const draftsBySession = ref<Record<string, string>>({});
const streamingBySession = ref<Record<string, StreamState>>({});
const contextBySession = ref<Record<string, ContextInfo>>({});
const contextRequests = new Map<string, symbol>();
const pendingApprovals = ref<PendingApproval[]>([]);
const skills = ref<SkillMeta[]>([]);
const mcpServers = ref<McpServer[]>([]);
const crons = ref<CronJob[]>([]);
const jobs = ref<BackgroundJob[]>([]);
const subagentTasks = ref<SubagentTask[]>([]);
const branchNodes = ref<MessageNode[]>([]);
const activeBranchHead = ref('');
const activeBranchSessionId = ref('');
const fileViews = ref<Record<string, FileView>>({});
const fileLoading = ref<Record<string, boolean>>({});
const fileErrors = ref<Record<string, string>>({});
const diffFiles = ref<Record<string, DiffFile[]>>({});
const diffLoading = ref<Record<string, boolean>>({});
const diffErrors = ref<Record<string, string>>({});
const diffTruncated = ref<Record<string, boolean>>({});
const fullDiffFiles = ref<DiffFile[]>([]);
const fullDiffLoading = ref(false);
const fullDiffError = ref('');
const fullDiffTruncated = ref(false);
const diffComments = ref<DiffComment[]>([]);
const uiNotice = ref('');
let noticeTimer: number | undefined;

function showNotice(text: string) {
  uiNotice.value = text;
  window.clearTimeout(noticeTimer);
  noticeTimer = window.setTimeout(() => {
    uiNotice.value = '';
  }, 5000);
}
const renamingId = ref('');
const renameDraft = ref('');
const renameInput = ref<HTMLInputElement | HTMLInputElement[] | null>(null);

function parseModelKey(key: string): { provider: string; model: string } {
  const idx = key.indexOf('::');
  if (idx === -1) return { provider: '', model: key };
  return { provider: key.slice(0, idx), model: key.slice(idx + 2) };
}

function sessionModelOf(sessionId: string): { provider: string; model: string } {
  const session = sessions.value.find((item) => item.id === sessionId);
  return { provider: session?.provider || '', model: session?.model || '' };
}

async function refreshSessionContext(sessionId: string) {
  const { provider, model } = sessionModelOf(sessionId);
  const draft = draftsBySession.value[sessionId] || '';
  const request = Symbol();
  contextRequests.set(sessionId, request);
  try {
    const ctx = await api.sessionContext(sessionId, provider, model, draft);
    if (contextRequests.get(sessionId) === request) {
      contextBySession.value[sessionId] = ctx;
    }
  } finally {
    if (contextRequests.get(sessionId) === request) contextRequests.delete(sessionId);
  }
}

const forecastTimers = new Map<string, number>();
function scheduleForecast(sessionId: string) {
  window.clearTimeout(forecastTimers.get(sessionId));
  forecastTimers.set(
    sessionId,
    window.setTimeout(() => {
      forecastTimers.delete(sessionId);
      refreshSessionContext(sessionId).catch(() => {});
    }, 300),
  );
}

watch(
  draftsBySession,
  (drafts) => {
    for (const sessionId of Object.keys(drafts)) scheduleForecast(sessionId);
  },
  { deep: true },
);

watch(
  sessions,
  () => {
    for (const session of sessions.value) {
      if (draftsBySession.value[session.id] !== undefined) scheduleForecast(session.id);
    }
  },
  { deep: true },
);

function updateDraft(sessionId: string, text: string) {
  draftsBySession.value = { ...draftsBySession.value, [sessionId]: text };
}

function normalizeSession(session: Session): Session {
  return {
    ...session,
    thinking_by_model: Array.isArray(session.thinking_by_model) ? session.thinking_by_model : [],
  };
}

async function updateSessionModel(sessionId: string, provider: string, model: string) {
  try {
    const updated = normalizeSession(await api.updateSession(sessionId, { provider, model }));
    sessions.value = sessions.value.map((session) => (session.id === sessionId ? updated : session));
    await refreshSessionContext(sessionId);
  } catch (err) {
    showNotice('Модель недоступна: ' + errorMessage(err));
    await refreshSessionContext(sessionId);
  }
}

async function updateSessionThinking(sessionId: string, thinking: string) {
  try {
    const updated = normalizeSession(await api.updateSession(sessionId, { thinking }));
    sessions.value = sessions.value.map((session) => (session.id === sessionId ? updated : session));
  } catch (err) {
    showNotice('Режим thinking недоступен: ' + errorMessage(err));
  }
}

async function sendChatMessage(sessionId: string, text: string) {
  const sent = await sendMessage(sessionId, text);
  if (sent && draftsBySession.value[sessionId] === text) {
    const next = { ...draftsBySession.value };
    delete next[sessionId];
    draftsBySession.value = next;
    refreshSessionContext(sessionId).catch(() => {});
  }
}

function applyCompactionConfig(cfg: CompactionConfig) {
  compactionConfig.value = cfg;
  compactLimit.value = cfg.limit_tokens;
  compactPercent.value = Math.round(cfg.autocompact_ratio * 100);
  compactEnabled.value = cfg.autocompact_enabled;
  compactKeep.value = cfg.keep_recent_messages;
  compactReserve.value = cfg.reserve_tokens;
}

async function saveCompaction() {
  const rawLimit = Number(compactLimit.value);
  const rawPercent = Number(compactPercent.value);
  const rawKeep = Number(compactKeep.value);
  const rawReserve = Number(compactReserve.value);
  const limit = Math.max(1000, Math.min(2000000, Math.round(Number.isFinite(rawLimit) && rawLimit > 0 ? rawLimit : 128000)));
  const percent = Math.max(1, Math.min(100, Math.round(Number.isFinite(rawPercent) && rawPercent > 0 ? rawPercent : 80)));
  const keep = Math.max(2, Math.min(40, Math.round(Number.isFinite(rawKeep) && rawKeep > 0 ? rawKeep : 6)));
  const reserve = Math.max(0, Math.min(1000000, Math.round(Number.isFinite(rawReserve) && rawReserve >= 0 ? rawReserve : 1024)));
  compactStatus.value = '';
  try {
    const cfg = await api.saveCompactionConfig({
      limit_tokens: limit,
      autocompact_ratio: percent / 100,
      autocompact_enabled: compactEnabled.value,
      keep_recent_messages: keep,
      reserve_tokens: reserve,
    });
    applyCompactionConfig(cfg);
    compactStatus.value = 'Сохранено — применяется к новым ходам';
    for (const sid of Object.keys(contextBySession.value)) {
      refreshSessionContext(sid).catch(() => {});
    }
  } catch (err) {
    compactStatus.value = 'Ошибка сохранения: ' + (err instanceof Error ? err.message : String(err));
  }
}

const layoutRoot = ref<LayoutNode>({
  type: 'leaf',
  id: 'p1',
  activeTabId: null,
  tabs: [],
});

// Settings & Branches modals
const settingsOpen = ref(false);
const settingsTab = ref<'providers' | 'chat' | 'roles' | 'context' | 'sync' | 'skills' | 'theme' | 'terminal'>('providers');
const terminalConfigRaw = ref('');
const terminalConfigLoading = ref(false);
const terminalConfigError = ref('');

// Appearance is derived from the saved profile only; a corrupted saved config
// (e.g. edited outside the UI) falls back to the terminal defaults.
const terminalConfigOptions = computed<ITerminalOptions>(() => {
  const result = parseTerminalConfig(terminalConfigRaw.value);
  return result.issues.some((i) => i.severity === 'error') ? {} : result.options;
});
provide(terminalAppearanceKey, terminalConfigOptions);

async function loadTerminalConfig(): Promise<void> {
  terminalConfigLoading.value = true;
  terminalConfigError.value = '';
  try {
    const res = await api.terminalConfig();
    terminalConfigRaw.value = res.config;
  } catch (err) {
    terminalConfigError.value = 'Не удалось загрузить конфиг терминала: ' + errorMessage(err);
  } finally {
    terminalConfigLoading.value = false;
  }
}

function onTerminalConfigApplied(config: string) {
  terminalConfigRaw.value = config;
  terminalConfigError.value = '';
}
const defaultModelKey = ref('');
const defaultSaving = ref(false);
const defaultStatus = ref('');
const branchesOpen = ref(false);
const includeSecrets = ref(false);
const syncBundle = ref('');
const syncStatus = ref('');
const newRoleName = ref('');
const newRoleProvider = ref('opencode-go');
const newRoleModel = ref('');
const opencodeBaseUrl = ref('');
const opencodeKey = ref('');
const codexToken = ref('');
const providerStatusMsg = ref('');
const newCronName = ref('');
const newCronSched = ref('0 3 * * *');
const newCronPrompt = ref('');
const newRoleThinking = ref('');
const compactionConfig = ref<CompactionConfig>({
  limit_tokens: 128000,
  autocompact_ratio: 0.8,
  autocompact_enabled: true,
  keep_recent_messages: 6,
  reserve_tokens: 1024,
  env_override: false,
});
const compactLimit = ref<number | string>(128000);
const compactPercent = ref<number | string>(80);
const compactEnabled = ref(true);
const compactKeep = ref<number | string>(6);
const compactReserve = ref<number | string>(1024);
const compactStatus = ref('');

const defaultModelOptions = computed<SelectOption[]>(() => [
  { value: '', label: 'Не задана — новый чат ждёт выбора модели' },
  ...buildModelOptions(availableModels.value, providers.value),
]);

const roleProviderOptions = computed<SelectOption[]>(() =>
  providers.value.map((p) => ({ value: p.id, label: p.name, hint: p.configured ? undefined : 'не настроен' })),
);

const roleModelOptions = computed<SelectOption[]>(() =>
  availableModels.value
    .filter((model) => model.provider === newRoleProvider.value && model.context_limit > 0)
    .map((model) => ({
      value: model.id,
      label: model.name || model.id,
      hint: formatContextTokens(model.context_limit),
    })),
);

const roleThinkingOptions = computed<SelectOption[]>(() => {
  const model = availableModels.value.find(
    (item) => item.provider === newRoleProvider.value && item.id === newRoleModel.value,
  );
  return [
    { value: '', label: 'Без thinking' },
    ...(model?.thinking_modes ?? []).map((mode) => ({ value: mode, label: mode })),
  ];
});

function providerName(id: string): string {
  return providers.value.find((p) => p.id === id)?.name || id;
}

function modelName(provider: string, id: string): string {
  return availableModels.value.find((m) => m.provider === provider && m.id === id)?.name || id;
}

watch(newRoleProvider, () => {
  if (!roleModelOptions.value.some((option) => option.value === newRoleModel.value)) newRoleModel.value = '';
});

watch(newRoleModel, () => {
  if (!roleThinkingOptions.value.some((option) => option.value === newRoleThinking.value)) newRoleThinking.value = '';
});

// The first configured provider may expose no models; once the catalog is
// loaded, start role creation on a provider that actually has one.
let roleDefaultsApplied = false;
watch([providers, availableModels], () => {
  if (roleDefaultsApplied || !providers.value.length || !availableModels.value.length) return;
  roleDefaultsApplied = true;
  if (roleModelOptions.value.length > 0 || newRoleModel.value) return;
  const provider = providers.value.find((p) =>
    availableModels.value.some((model) => model.provider === p.id && model.context_limit > 0),
  );
  if (provider) newRoleProvider.value = provider.id;
});

const selectedModelLimit = computed(() => {
  const { provider, model } = parseModelKey(selectedModelKey.value);
  const hit = availableModels.value.find((m) => m.provider === provider && m.id === model);
  return hit?.context_limit || 0;
});

function fmtTokenCount(n: number | undefined): string {
  return Math.round(n || 0).toLocaleString('ru-RU');
}

const themes: { id: AppTheme; name: string; swatches: string[] }[] = [
  { id: 'blooming-dark', name: 'Blooming Dark', swatches: ['#0a0b0b', '#181b1e', '#95bcb6', '#8fc185', '#ebeae6'] },
  { id: 'blooming-light', name: 'Blooming Light', swatches: ['#f6f5f1', '#ffffff', '#2d6a63', '#2c6b46', '#16191b'] },
];

function applyTheme(t: AppTheme) {
  theme.value = t;
  document.documentElement.dataset.theme = t;
  document.documentElement.dataset.dsTheme = t;
  try {
    localStorage.setItem(THEME_STORAGE_KEY, t);
  } catch {
    // ignore storage errors
  }
}

function openDesignSystem() {
  window.open('?design-system', '_blank', 'noopener,noreferrer');
}

/* ---------- Split Tree Helpers ---------- */
function collectLeaves(node: LayoutNode, out: Extract<LayoutNode, { type: 'leaf' }>[] = []) {
  if (node.type === 'leaf') out.push(node);
  else { collectLeaves(node.a, out); collectLeaves(node.b, out); }
  return out;
}

function findLeaf(node: LayoutNode, id: string): Extract<LayoutNode, { type: 'leaf' }> | null {
  if (node.type === 'leaf') return node.id === id ? node : null;
  return findLeaf(node.a, id) || findLeaf(node.b, id);
}

function hasNodeId(node: LayoutNode, id: string): boolean {
  if (node.id === id) return true;
  if (node.type === 'leaf') return false;
  return hasNodeId(node.a, id) || hasNodeId(node.b, id);
}

function nextNodeId(prefix: 'p' | 'sp'): string {
  let id: string;
  do {
    id = prefix + seq++;
  } while (hasNodeId(layoutRoot.value, id));
  return id;
}

function findSplit(node: LayoutNode, id: string): Extract<LayoutNode, { type: 'split' }> | null {
  if (node.type === 'leaf') return null;
  if (node.id === id) return node;
  return findSplit(node.a, id) || findSplit(node.b, id);
}

function replaceNode(root: LayoutNode, targetId: string, repl: LayoutNode): LayoutNode {
  if (root.id === targetId) return repl;
  if (root.type === 'leaf') return root;
  return { ...root, a: replaceNode(root.a, targetId, repl), b: replaceNode(root.b, targetId, repl) };
}

function removeLeaf(root: LayoutNode, leafId: string): LayoutNode {
  if (root.type === 'leaf') return root;
  if (root.a.type === 'leaf' && root.a.id === leafId) return root.b;
  if (root.b.type === 'leaf' && root.b.id === leafId) return root.a;
  return { ...root, a: removeLeaf(root.a, leafId), b: removeLeaf(root.b, leafId) };
}

function selectTab(paneId: string, tabId: string) {
  const pane = findLeaf(layoutRoot.value, paneId);
  const tab = pane?.tabs.find((t) => t.id === tabId);
  if (!pane || !tab) return;
  pane.activeTabId = tab.id;
  activePaneId.value = pane.id;
  terminalFocus.value = tab.terminalId ? { terminalId: tab.terminalId, origin: document.activeElement } : undefined;
}

function openTab(spec: TabItem) {
  const leaves = collectLeaves(layoutRoot.value);
  for (const p of leaves) {
    const existing = p.tabs.find((t) => t.id === spec.id);
    if (existing) {
      p.activeTabId = existing.id;
      activePaneId.value = p.id;
      return;
    }
  }
  const pane = findLeaf(layoutRoot.value, activePaneId.value) || leaves[0];
  pane.tabs.push(spec);
  pane.activeTabId = spec.id;
  activePaneId.value = pane.id;
}

async function closeTab(paneId: string, tabId: string) {
  const pane = findLeaf(layoutRoot.value, paneId);
  if (!pane) return;
  const idx = pane.tabs.findIndex((t) => t.id === tabId);
  if (idx === -1) return;
  const closing = pane.tabs[idx];
  if (closing.kind !== 'terminal' || !closing.terminalId) {
    removeTab(pane, idx);
    return;
  }
  const projectId = activeProject.value?.id;
  try {
    await api.closeTerminal(closing.terminalId);
  } catch (err) {
    showNotice('Не удалось завершить терминал: ' + errorMessage(err));
    return;
  }
  if (activeProject.value?.id !== projectId) return;
  for (const leaf of collectLeaves(layoutRoot.value)) {
    const currentIdx = leaf.tabs.findIndex((tab) => tab.id === tabId);
    if (currentIdx !== -1) {
      removeTab(leaf, currentIdx);
      break;
    }
  }
}

function removeTab(pane: Extract<LayoutNode, { type: 'leaf' }>, idx: number) {
  const tabId = pane.tabs[idx].id;
  pane.tabs.splice(idx, 1);
  const leaves = collectLeaves(layoutRoot.value);
  if (pane.tabs.length === 0) {
    if (leaves.length > 1) {
      layoutRoot.value = removeLeaf(layoutRoot.value, pane.id);
      activePaneId.value = collectLeaves(layoutRoot.value)[0].id;
    } else {
      pane.activeTabId = null;
    }
  } else if (pane.activeTabId === tabId) {
    pane.activeTabId = pane.tabs[Math.max(0, idx - 1)].id;
  }
}

function onDropTab(targetPaneId: string, zone: 'left' | 'right' | 'top' | 'bottom' | 'center') {
  if (!dragTab.value) return;
  const { fromPaneId, tabId } = dragTab.value;
  dragTab.value = null;
  const fromPane = findLeaf(layoutRoot.value, fromPaneId);
  const targetPane = findLeaf(layoutRoot.value, targetPaneId);
  if (!fromPane || !targetPane) return;
  if (fromPaneId === targetPaneId && fromPane.tabs.length === 1) return;
  const idx = fromPane.tabs.findIndex((t) => t.id === tabId);
  if (idx === -1) return;
  const [tab] = fromPane.tabs.splice(idx, 1);
  if (fromPane.activeTabId === tab.id) {
    fromPane.activeTabId = fromPane.tabs[Math.max(0, idx - 1)]?.id || null;
  }
  if (zone === 'center') {
    targetPane.tabs.push(tab);
    targetPane.activeTabId = tab.id;
    activePaneId.value = targetPane.id;
  } else {
    const newLeaf: LayoutNode = { type: 'leaf', id: nextNodeId('p'), activeTabId: tab.id, tabs: [tab] };
    const dir = zone === 'left' || zone === 'right' ? 'row' : 'col';
    const first = zone === 'left' || zone === 'top' ? newLeaf : targetPane;
    const second = zone === 'left' || zone === 'top' ? targetPane : newLeaf;
    layoutRoot.value = replaceNode(layoutRoot.value, targetPaneId, {
      type: 'split', id: nextNodeId('sp'), dir, ratio: 0.5, a: first, b: second,
    });
    activePaneId.value = newLeaf.id;
  }
  if (fromPane.tabs.length === 0 && collectLeaves(layoutRoot.value).length > 1) {
    layoutRoot.value = removeLeaf(layoutRoot.value, fromPaneId);
  }
}

function onResizeSplit(splitId: string, ratio: number) {
  const sp = findSplit(layoutRoot.value, splitId);
  if (sp) sp.ratio = ratio;
}

/* ---------- Data Actions ---------- */
async function refreshModels(force = false) {
  modelsLoading.value = true;
  try {
    const res = await api.listModels(force);
    availableModels.value = res.models.map((model) => ({
      ...model,
      thinking_modes: Array.isArray(model.thinking_modes) ? model.thinking_modes : [],
    }));
    modelErrors.value = res.errors || {};
    if (res.models.length > 0 && !res.models.some((m) => `${m.provider}::${m.id}` === selectedModelKey.value)) {
      selectedModelKey.value = `${res.models[0].provider}::${res.models[0].id}`;
    } else if (res.models.length === 0) {
      selectedModelKey.value = '';
    }
  } finally {
    modelsLoading.value = false;
  }
}

async function loadBootstrap() {
  // Optional terminal profile: fetched together with bootstrap, but its failure
  // never breaks the app and it must resolve before tabs are restored.
  const terminalConfigPromise = loadTerminalConfig();
  const [sRes, rRes, pRes, skRes, mcpRes, crRes, jRes, apRes, cCfg, prRes] = await Promise.all([
    api.listSessions(),
    api.listRoles(),
    api.providers(),
    api.listSkills(),
    api.listMCP(),
    api.listCrons(),
    api.listSubagents(),
    api.listApprovals(),
    api.compactionConfig(),
    api.listProjects(),
  ]);
  applyCompactionConfig(cCfg);
  sessions.value = sRes.sessions.map(normalizeSession);
  roles.value = rRes.roles;
  providers.value = pRes.providers;
  const roleProvider = pRes.providers.find((p) => p.id === newRoleProvider.value);
  if (!roleProvider || !roleProvider.configured) {
    newRoleProvider.value = (pRes.providers.find((p) => p.configured) || pRes.providers[0])?.id || '';
  }
  const ocProv = pRes.providers.find((p) => p.id === 'opencode-go');
  if (ocProv?.base_url) opencodeBaseUrl.value = ocProv.base_url;
  skills.value = skRes.skills;
  mcpServers.value = mcpRes.servers;
  crons.value = crRes.crons;
  subagentTasks.value = jRes.tasks || [];
  pendingApprovals.value = apRes.approvals;
  projects.value = prRes.projects;

  await terminalConfigPromise;
  const restored = await restoreProject();
  if (!activeProject.value) {
    await refreshWorkspaceData();
  }
  if (sessions.value.length === 0) {
    const created = await api.createSession('Новая сессия');
    sessions.value = [created];
  }
  if (!restored) {
    await openChatTab(sessions.value[0]);
  }
  try {
    const dm = await api.defaultModel();
    defaultModelKey.value = dm.model ? `${dm.provider}::${dm.model}` : '';
    if (defaultModelKey.value) selectedModelKey.value = defaultModelKey.value;
  } catch {
    // Default model is optional; the composer stays without a model.
  }
  refreshModels(false).catch(() => {});
}

// ---------------------------------------------------------------------------
// Projects: URL/sessionStorage selection, picker, per-project layout
// ---------------------------------------------------------------------------

function projectIdFromUrl(): string {
  const queryId = new URLSearchParams(location.search).get('project');
  if (queryId) return queryId;
  const match = location.pathname.match(/^\/p\/([^/]+)\/?$/);
  return match ? decodeURIComponent(match[1]) : '';
}

function setProjectInUrl(id: string) {
  const url = new URL(location.href);
  url.pathname = '/';
  if (id) {
    url.searchParams.set('project', id);
    sessionStorage.setItem(PROJECT_STORAGE_KEY, id);
  } else {
    url.searchParams.delete('project');
    sessionStorage.removeItem(PROJECT_STORAGE_KEY);
  }
  history.replaceState(null, '', url.toString());
}

function errorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  const brace = raw.indexOf('{');
  if (brace >= 0) {
    try {
      const parsed = JSON.parse(raw.slice(brace)) as { error?: unknown };
      if (typeof parsed.error === 'string') return parsed.error;
    } catch {
      // not a JSON error envelope; show the raw message
    }
  }
  return raw;
}

function resetWorkspaceCaches() {
  treeChildren.value = {};
  treeLoading.value = {};
  treeError.value = {};
  expandedDirs.value = new Set();
  treeStatus.value = '';
  gitStatus.value = null;
  isGitRepo.value = true;
  gitError.value = '';
  gitCommitMessage.value = '';
  gitHead.value = '';
  fileViews.value = {};
  fileLoading.value = {};
  fileErrors.value = {};
  diffFiles.value = {};
  diffLoading.value = {};
  diffErrors.value = {};
  diffTruncated.value = {};
  fullDiffFiles.value = [];
  fullDiffError.value = '';
  fullDiffTruncated.value = false;
  diffComments.value = [];
}

async function refreshWorkspaceData() {
  const project = activeProject.value;
  if (!project) {
    gitStatus.value = null;
    isGitRepo.value = true;
  } else {
    try {
      const res = await api.projectGitStatus(project.id);
      if (activeProject.value?.id !== project.id) return;
      gitStatus.value = res;
      gitHead.value = res.head;
      isGitRepo.value = res.is_git;
      gitError.value = '';
    } catch (err) {
      gitStatus.value = null;
      isGitRepo.value = false;
      showNotice('Ошибка Git: ' + errorMessage(err));
    }
  }
  if (leftTab.value === 'files') {
    ensureTreeIcons();
    loadTreeDir();
  }
}

async function loadSessionsForLayout() {
  const sessionIds = new Set<string>();
  for (const leaf of collectLeaves(layoutRoot.value)) {
    for (const tab of leaf.tabs) {
      if (tab.kind === 'chat' && tab.sessionId) sessionIds.add(tab.sessionId);
    }
  }
  await Promise.all(
    [...sessionIds].map(async (sessionId) => {
      try {
        const res = await api.listMessages(sessionId);
        messagesBySession.value[sessionId] = res.messages;
        refreshSessionContext(sessionId).catch(() => {});
      } catch {
        // a tab may reference a deleted session; leave it empty
      }
    }),
  );
}

// Restored code/diff/full-diff tabs carry no cached payload after a reload,
// so fetch each of them again once the project is activated.
async function loadWorkspaceTabsForLayout() {
  const project = activeProject.value;
  if (!project) return;
  const seen = new Set<string>();
  for (const leaf of collectLeaves(layoutRoot.value)) {
    for (const tab of leaf.tabs) {
      if (tab.kind === 'code' && tab.filePath) {
        const key = 'code:' + tab.filePath;
        if (seen.has(key)) continue;
        seen.add(key);
        fileLoading.value[tab.filePath] = true;
        fileErrors.value[tab.filePath] = '';
        api
          .projectFile(project.id, tab.filePath)
          .then((res) => {
            if (activeProject.value?.id === project.id) fileViews.value[tab.filePath!] = res;
          })
          .catch((err) => {
            fileErrors.value[tab.filePath!] = errorMessage(err);
          })
          .finally(() => {
            fileLoading.value[tab.filePath!] = false;
          });
      } else if (tab.kind === 'diff' && tab.filePath) {
        const key = 'diff:' + (tab.scope || 'unstaged') + ':' + tab.filePath;
        if (seen.has(key)) continue;
        seen.add(key);
        void loadDiff(project.id, tab.scope || 'unstaged', tab.filePath);
      } else if (tab.kind === 'full-diff' && !seen.has('full-diff')) {
        seen.add('full-diff');
        void loadFullDiff();
      }
    }
  }
}

async function activateProject(project: Project, opts: { updateUrl?: boolean } = {}) {
  if (layoutReady && activeProject.value?.id === project.id) {
    closeProjectPicker();
    return true;
  }
  window.clearTimeout(layoutTimer);
  if (layoutReady) void persistLayout();
  const activation = ++projectActivation;
  terminalFocus.value = undefined;
  layoutReady = false;
  activeProject.value = project;
  lastSavedLayout = project.layout_json;
  if (opts.updateUrl !== false) setProjectInUrl(project.id);
  const parsed = parseWorkspaceLayout(project.layout_json);
  if (parsed) {
    layoutRoot.value = parsed.layout;
    seq = nextLayoutSeq(parsed.layout);
    activePaneId.value = parsed.activePaneId;
    leftOpen.value = parsed.leftOpen;
    leftWidth.value = parsed.leftWidth;
    leftTab.value = parsed.leftTab;
  } else {
    layoutRoot.value = { type: 'leaf', id: 'p1', activeTabId: null, tabs: [] };
    activePaneId.value = 'p1';
    lastSavedLayout = '';
  }
  resetWorkspaceCaches();
  pickerOpen.value = false;
  pickerError.value = '';
  await nextTick();
  if (activation !== projectActivation) return false;
  layoutReady = true;
  void restoreRunningTerminals(project.id, activation).catch(() => {});
  await refreshWorkspaceData();
  await loadSessionsForLayout();
  void loadWorkspaceTabsForLayout();
  return Boolean(parsed);
}

async function restoreProject(): Promise<boolean> {
  const urlId = projectIdFromUrl();
  const storedId = sessionStorage.getItem(PROJECT_STORAGE_KEY) || '';
  const candidate =
    projects.value.find((p) => p.id === urlId) || projects.value.find((p) => p.id === storedId) || null;
  if (!candidate) {
    openProjectPicker();
    return false;
  }
  if (!candidate.exists) {
    activeProject.value = candidate;
    pickerError.value = 'Папка проекта недоступна: ' + candidate.root_path;
    openProjectPicker();
    return false;
  }
  return activateProject(candidate);
}

function scheduleLayoutSave() {
  if (!layoutReady || !activeProject.value) return;
  window.clearTimeout(layoutTimer);
  layoutTimer = window.setTimeout(() => {
    void persistLayout();
  }, 500);
}

async function persistLayout() {
  const project = activeProject.value;
  if (!project) return;
  const raw = serializeWorkspaceLayout({
    layout: layoutRoot.value,
    activePaneId: activePaneId.value,
    leftOpen: leftOpen.value,
    leftWidth: leftWidth.value,
    leftTab: leftTab.value,
  });
  if (raw === lastSavedLayout) return;
  try {
    await api.saveProjectLayout(project.id, raw);
    if (activeProject.value?.id === project.id) lastSavedLayout = raw;
    project.layout_json = raw;
  } catch {
    // saving layout is best-effort; the next change retries
  }
}

const filteredProjects = computed(() => {
  const query = pickerFilter.value.trim().toLowerCase();
  if (!query) return projects.value;
  return projects.value.filter(
    (p) => p.name.toLowerCase().includes(query) || p.root_path.toLowerCase().includes(query),
  );
});

async function refreshProjects() {
  try {
    const res = await api.listProjects();
    projects.value = res.projects;
  } catch {
    // keep the last known list; the picker still works offline
  }
}

function openProjectPicker() {
  pickerOpen.value = true;
  pickerFilter.value = '';
  pickerIndex.value = 0;
  pickerPath.value = '';
  void refreshProjects();
  if (!fsPath.value) browseDirs('').catch(() => {});
}

function closeProjectPicker() {
  pickerOpen.value = false;
  pickerError.value = '';
}

async function chooseProject(project: Project) {
  if (!project.exists) {
    pickerError.value = 'Папка недоступна: ' + project.root_path;
    return;
  }
  try {
    await activateProject(project);
  } catch (err) {
    pickerError.value = errorMessage(err);
  }
}

async function openProjectPath(raw: string) {
  const path = raw.trim();
  if (!path) return;
  pickerBusy.value = true;
  pickerError.value = '';
  try {
    const project = await api.openProject(path);
    const list = await api.listProjects();
    projects.value = list.projects;
    await activateProject(project);
  } catch (err) {
    pickerError.value = errorMessage(err);
  } finally {
    pickerBusy.value = false;
  }
}

async function forgetProject(project: Project) {
  try {
    await api.deleteProject(project.id);
    projects.value = projects.value.filter((p) => p.id !== project.id);
    if (activeProject.value?.id === project.id) {
      activeProject.value = null;
      setProjectInUrl('');
      resetWorkspaceCaches();
    }
  } catch (err) {
    pickerError.value = errorMessage(err);
  }
}

async function browseDirs(path: string) {
  fsLoading.value = true;
  fsError.value = '';
  try {
    const res = await api.fsDirs(path);
    fsPath.value = res.path;
    fsParent.value = res.parent;
    fsDirs.value = res.dirs;
  } catch (err) {
    fsError.value = errorMessage(err);
  } finally {
    fsLoading.value = false;
  }
}

function onPickerKey(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault();
    closeProjectPicker();
    return;
  }
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    pickerIndex.value = Math.min(pickerIndex.value + 1, Math.max(filteredProjects.value.length - 1, 0));
    return;
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault();
    pickerIndex.value = Math.max(pickerIndex.value - 1, 0);
    return;
  }
  if (event.key === 'Enter') {
    event.preventDefault();
    const project = filteredProjects.value[pickerIndex.value] || filteredProjects.value[0];
    if (project) void chooseProject(project);
  }
}

watch(
  [layoutRoot, activePaneId, leftOpen, leftWidth, leftTab],
  () => scheduleLayoutSave(),
  { deep: true },
);

async function openChatTab(s: Session) {
  openTab({ id: 'chat:' + s.id, kind: 'chat', title: s.title, sessionId: s.id });
  activeBranchSessionId.value = s.id;
  void refreshSubagentTasks(s.id);
  const [mRes] = await Promise.all([api.listMessages(s.id), refreshSessionContext(s.id)]);
  messagesBySession.value[s.id] = mRes.messages;
}

async function openBranchesModal() {
  const sid = activeBranchSessionId.value || sessions.value[0]?.id;
  if (sid) {
    const res = await api.sessionBranches(sid);
    activeBranchSessionId.value = sid;
    activeBranchHead.value = res.active_head_id;
    branchNodes.value = res.nodes;
  }
  branchesOpen.value = true;
}

async function pickBranch(headId: string) {
  if (!activeBranchSessionId.value) return;
  const sessionId = activeBranchSessionId.value;
  await api.switchBranch(sessionId, headId);
  activeBranchHead.value = headId;
  const [mRes] = await Promise.all([api.listMessages(sessionId), refreshSessionContext(sessionId)]);
  messagesBySession.value[sessionId] = mRes.messages;
}

function updateChatTabTitle(sessionId: string, title: string) {
  for (const leaf of collectLeaves(layoutRoot.value)) {
    const tab = leaf.tabs.find((t) => t.id === 'chat:' + sessionId);
    if (tab) tab.title = title;
  }
}

function startRename(s: Session) {
  renamingId.value = s.id;
  renameDraft.value = s.title;
  nextTick(() => {
    const el = Array.isArray(renameInput.value) ? renameInput.value[0] : renameInput.value;
    el?.focus();
    el?.select();
  });
}

function cancelRename() {
  renamingId.value = '';
  renameDraft.value = '';
}

async function commitRename(s: Session) {
  const title = renameDraft.value.trim();
  if (!title) {
    cancelRename();
    return;
  }
  try {
    const updated = await api.renameSession(s.id, title);
    const idx = sessions.value.findIndex((x) => x.id === s.id);
    if (idx >= 0) sessions.value[idx] = updated;
    updateChatTabTitle(s.id, updated.title);
  } finally {
    cancelRename();
  }
}

function closeTabsForSession(sessionId: string) {
  const tabIds = new Set(['chat:' + sessionId, 'ctx:' + sessionId]);
  for (const leaf of collectLeaves(layoutRoot.value)) {
    for (const t of [...leaf.tabs]) {
      if (tabIds.has(t.id)) closeTab(leaf.id, t.id);
    }
  }
}

async function removeSession(s: Session) {
  if (!window.confirm(`Удалить сессию «${s.title}»? Это действие необратимо.`)) return;
  await api.deleteSession(s.id);
  sessions.value = sessions.value.filter((x) => x.id !== s.id);
  delete messagesBySession.value[s.id];
  delete contextBySession.value[s.id];
  contextRequests.delete(s.id);
  delete streamingBySession.value[s.id];
  subagentTasks.value = subagentTasks.value.filter((task) => task.session_id !== s.id);
  closeTabsForSession(s.id);
  if (sessions.value.length === 0) {
    const created = await api.createSession('Новая сессия');
    sessions.value = [created];
  }
  const hasChat = collectLeaves(layoutRoot.value).some((leaf) => leaf.tabs.some((t) => t.kind === 'chat'));
  if (!hasChat) await openChatTab(sessions.value[0]);
}

async function forkMessage(sessionId: string, messageId: string) {
  const res = await api.forkSession(sessionId, messageId);
  sessions.value.unshift(res.session);
  await openChatTab(res.session);
  activeBranchHead.value = res.session.active_head_id;
}

async function openContextTab(sessionId: string) {
  openTab({ id: 'ctx:' + sessionId, kind: 'context', title: 'Контекст', sessionId });
  await refreshSessionContext(sessionId);
}

async function compactSession(sessionId: string) {
  const { provider, model } = sessionModelOf(sessionId);
  try {
    await api.compactSession(sessionId, provider, model);
    showNotice('Сжатие запущено — контекст обновится по завершении');
  } catch (err) {
    showNotice('Сжатие не запустилось: ' + errorMessage(err));
  }
}

async function resolveApproval(id: string, allow: boolean) {
  await api.resolveApproval(id, allow);
  pendingApprovals.value = pendingApprovals.value.filter((a) => a.id !== id);
}

async function saveOpenCode() {
  if (opencodeBaseUrl.value.trim()) {
    await api.saveSetting('opencode_go_base_url', opencodeBaseUrl.value.trim());
  }
  if (opencodeKey.value.trim()) {
    await api.saveSetting('opencode_go_api_key', opencodeKey.value.trim());
    opencodeKey.value = '';
  }
  providers.value = (await api.providers()).providers;
  await refreshModels(true);
  providerStatusMsg.value = `OpenCode Go сохранён (AES-256) · моделей: ${availableModels.value.length}`;
}

async function saveCodex() {
  if (codexToken.value.trim()) {
    await api.saveSetting('codex_access_token', codexToken.value.trim());
    codexToken.value = '';
  }
  providers.value = (await api.providers()).providers;
  await refreshModels(true);
  providerStatusMsg.value = `OpenAI Codex сохранён (AES-256) · моделей: ${availableModels.value.length}`;
}

async function disconnectProvider(id: string) {
  await api.clearProviderSecret(id);
  providers.value = (await api.providers()).providers;
  await refreshModels(true);
  providerStatusMsg.value = `Секрет ${id} удалён из хранилища`;
}

async function startCodexOAuth() {
  const res = await api.codexOAuthStart();
  window.open(res.auth_url, '_blank', 'noopener,noreferrer');
  providerStatusMsg.value = 'Открыто окно OAuth (PKCE) — после входа вставь access token ниже';
}

async function copySyncBundle() {
  try {
    await navigator.clipboard.writeText(syncBundle.value);
    syncStatus.value = 'Скопировано в буфер';
  } catch {
    syncStatus.value = 'Выдели и скопируй вручную';
  }
}

async function addCron() {
  if (!newCronName.value.trim() || !newCronSched.value.trim() || !newCronPrompt.value.trim()) return;
  const c = await api.createCron({ name: newCronName.value.trim(), schedule: newCronSched.value.trim(), prompt: newCronPrompt.value.trim() });
  crons.value.unshift(c);
  newCronName.value = '';
  newCronPrompt.value = '';
}

async function removeCron(id: string) {
  await api.deleteCron(id);
  crons.value = crons.value.filter((c) => c.id !== id);
}

async function refreshSubagentTasks(sessionId = '') {
  try {
    const res = await api.listSubagents(sessionId);
    subagentTasks.value = sessionId
      ? [...res.tasks, ...subagentTasks.value.filter((task) => task.session_id !== sessionId)]
      : res.tasks;
  } catch {
    // task list is best-effort; WS events keep it fresh
  }
}

function applySubagentTask(task: SubagentTask) {
  const index = subagentTasks.value.findIndex((item) => item.id === task.id);
  if (index === -1) subagentTasks.value = [task, ...subagentTasks.value];
  else subagentTasks.value[index] = task;
}

async function cancelSubagentTask(id: string) {
  try {
    await api.cancelSubagent(id);
    showNotice('Остановка сабагента запрошена');
  } catch (err) {
    showNotice('Не удалось остановить сабагента: ' + errorMessage(err));
  }
}

async function createNewChat() {
  const s = await api.createSession('Сессия #' + (sessions.value.length + 1));
  sessions.value.unshift(s);
  await openChatTab(s);
}

const turnSeqBySession: Record<string, number> = {};

async function cancelTurn(sessionId: string) {
  try {
    await api.cancelSession(sessionId);
  } catch {
    // ignore if already finished
  }
}

async function sendMessage(sessionId: string, text: string): Promise<boolean> {
  const session = sessions.value.find((item) => item.id === sessionId);
  const provider = session?.provider || '';
  const model = session?.model || '';
  if (!model) {
    showNotice('Сначала выберите модель для этого чата.');
    return false;
  }
  const seq = (turnSeqBySession[sessionId] || 0) + 1;
  turnSeqBySession[sessionId] = seq;

  const tmpId = 'tmp_' + Date.now() + '_' + seq;
  const optimisticUser: MessageNode = {
    id: tmpId,
    session_id: sessionId,
    parent_id: '',
    author: 'user',
    model: '',
    content: text,
    created_at: new Date().toISOString(),
  };
  messagesBySession.value[sessionId] = [...(messagesBySession.value[sessionId] || []), optimisticUser];
  streamingBySession.value[sessionId] = { active: true, model, thinking: '', content: '', tools: [] };

  try {
    await api.sendMessage(sessionId, text, model, provider);
    if (turnSeqBySession[sessionId] === seq) {
      streamingBySession.value[sessionId] = { active: false, model: '', thinking: '', content: '', tools: [] };
    }
    const [mRes] = await Promise.all([api.listMessages(sessionId), refreshSessionContext(sessionId)]);
    messagesBySession.value[sessionId] = mRes.messages;
    return true;
  } catch (err) {
    if (turnSeqBySession[sessionId] === seq) {
      streamingBySession.value[sessionId] = { active: false, model: '', thinking: '', content: '', tools: [] };
    }
    // Sending was refused before the backend persisted anything (for example a
    // context overflow or an unavailable model): drop the optimistic bubble and
    // keep the draft so the user can fix the cause and retry.
    messagesBySession.value[sessionId] = (messagesBySession.value[sessionId] || []).filter(
      (message) => message.id !== tmpId,
    );
    showNotice('Не отправлено: ' + errorMessage(err));
    refreshSessionContext(sessionId).catch(() => {});
    return false;
  }
}

/* ---------- Workspace File Tree (lazy, per spec FILE-TREE-SPEC) ---------- */
function ensureTreeIcons() {
  if (iconsRequested) return;
  iconsRequested = true;
  loadTreeIcons().then((manifest) => {
    if (!manifest) return;
    iconManifest.value = manifest;
    iconCache.clear();
  });
}

function treeIcon(node: TreeNode): string {
  const expanded = node.kind === 'dir' && expandedDirs.value.has(node.path);
  const key = node.kind + '|' + node.name + '|' + (expanded ? '1' : '0');
  let url = iconCache.get(key);
  if (url === undefined) {
    url = treeIconUrl(node, expanded, iconManifest.value);
    iconCache.set(key, url);
  }
  return url;
}

async function loadTreeDir(dirPath = '', force = false) {
  const key = dirPath || '';
  if (!force && (treeChildren.value[key] || treeLoading.value[key])) return;
  treeLoading.value[key] = true;
  delete treeError.value[key];
  try {
    const res = await api.workspaceTree(key, activeProject.value?.id || '');
    treeChildren.value[key] = res.nodes;
  } catch (err) {
    treeError.value[key] = err instanceof Error ? err.message : String(err);
  } finally {
    delete treeLoading.value[key];
  }
}

function toggleDir(node: TreeNode) {
  if (expandedDirs.value.has(node.path)) {
    expandedDirs.value.delete(node.path);
  } else {
    expandedDirs.value.add(node.path);
    loadTreeDir(node.path);
  }
}

type TreeViewRow =
  | { type: 'node'; node: TreeNode; depth: number }
  | { type: 'loading' | 'empty' | 'error'; depth: number; dirPath: string; message?: string };

const treeView = computed<TreeViewRow[]>(() => {
  const rows: TreeViewRow[] = [];
  const walk = (dirKey: string, depth: number) => {
    const cached = treeChildren.value[dirKey];
    if (!Array.isArray(cached)) {
      if (treeLoading.value[dirKey]) rows.push({ type: 'loading', depth, dirPath: dirKey });
      else if (treeError.value[dirKey]) rows.push({ type: 'error', depth, dirPath: dirKey, message: treeError.value[dirKey] });
      return;
    }
    if (cached.length === 0) {
      rows.push({ type: 'empty', depth, dirPath: dirKey });
      return;
    }
    for (const n of cached) {
      rows.push({ type: 'node', node: n, depth });
      if (n.kind === 'dir' && expandedDirs.value.has(n.path)) walk(n.path, depth + 1);
    }
  };
  walk('', 0);
  return rows;
});

function descendantExpandedDirs(rootPath: string): string[] {
  const out: string[] = [];
  const stack = [rootPath];
  while (stack.length) {
    const dir = stack.pop() as string;
    for (const n of treeChildren.value[dir] || []) {
      if (n.kind !== 'dir') continue;
      if (expandedDirs.value.has(n.path)) out.push(n.path);
      stack.push(n.path);
    }
  }
  return out;
}

function collapseAll(rootPath = '') {
  if (!rootPath) {
    expandedDirs.value = new Set();
  } else {
    for (const p of [rootPath, ...descendantExpandedDirs(rootPath)]) expandedDirs.value.delete(p);
  }
  treeStatus.value = '';
}

async function expandAll(rootPath = '') {
  treeStatus.value = '';
  if (rootPath) expandedDirs.value.add(rootPath);
  if (!Array.isArray(treeChildren.value[rootPath])) {
    await loadTreeDir(rootPath);
    if (treeError.value[rootPath]) {
      treeStatus.value = 'Ошибка доступа: ' + treeError.value[rootPath];
      return;
    }
  }
  let loaded = (treeChildren.value[rootPath] || []).length;
  const queue: string[] = [rootPath];
  while (queue.length) {
    const dir = queue.shift() as string;
    for (const n of treeChildren.value[dir] || []) {
      if (n.kind !== 'dir' || expandedDirs.value.has(n.path)) continue;
      if (n.ignored) continue; // .git / gitignored are only expanded manually
      if (loaded >= EXPAND_ALL_LIMIT) {
        treeStatus.value = `Раскрытие остановлено предохранителем: загружено ${loaded} узлов (лимит ${EXPAND_ALL_LIMIT})`;
        return;
      }
      expandedDirs.value.add(n.path);
      await loadTreeDir(n.path);
      if (treeError.value[n.path]) continue; // access error stays local, tree keeps going
      const childCount = (treeChildren.value[n.path] || []).length;
      loaded += childCount;
      queue.push(n.path);
    }
  }
}

function openTreeMenu(e: MouseEvent, target: { kind: 'panel' | 'dir' | 'file'; path: string } | null) {
  e.preventDefault();
  e.stopPropagation();
  const x = Math.min(e.clientX, window.innerWidth - 170);
  const y = Math.min(e.clientY, window.innerHeight - 90);
  ctxMenu.value = { x, y, target };
}

function closeTreeMenu() {
  ctxMenu.value = null;
}

async function copyTreePath(path: string) {
  try {
    await navigator.clipboard.writeText(path);
    treeStatus.value = 'Скопировано: ' + path;
  } catch {
    treeStatus.value = path;
  }
}

watch(leftTab, (t) => {
  if (t === 'files') {
    ensureTreeIcons();
    loadTreeDir();
  }
});

async function openCodeTab(path: string) {
  const project = activeProject.value;
  if (!project) {
    showNotice('Открой проект, чтобы смотреть файлы.');
    openProjectPicker();
    return;
  }
  openTab({ id: 'code:' + path, kind: 'code', title: path.split('/').pop() || path, filePath: path });
  fileLoading.value[path] = true;
  fileErrors.value[path] = '';
  try {
    const res = await api.projectFile(project.id, path);
    if (activeProject.value?.id !== project.id) return;
    fileViews.value[path] = res;
  } catch (err) {
    fileErrors.value[path] = errorMessage(err);
  } finally {
    fileLoading.value[path] = false;
  }
}

async function loadDiff(projectId: string, scope: string, path: string) {
  const key = scope + ':' + path;
  diffLoading.value[key] = true;
  diffErrors.value[key] = '';
  try {
    const res = await api.projectGitDiff(projectId, scope, path);
    if (activeProject.value?.id !== projectId) return;
    diffFiles.value[key] = res.files;
    diffTruncated.value[key] = res.truncated;
  } catch (err) {
    diffErrors.value[key] = errorMessage(err);
  } finally {
    diffLoading.value[key] = false;
  }
}

async function openDiffTab(path: string, scope = 'unstaged') {
  const project = activeProject.value;
  if (!project) {
    showNotice('Открой проект, чтобы смотреть diff.');
    openProjectPicker();
    return;
  }
  const label = scope === 'staged' ? 'Staged' : 'Diff';
  openTab({
    id: 'diff:' + scope + ':' + path,
    kind: 'diff',
    title: label + ' · ' + (path.split('/').pop() || path),
    filePath: path,
    scope,
  });
  await loadDiff(project.id, scope, path);
}

async function loadFullDiff() {
  const project = activeProject.value;
  if (!project) return;
  fullDiffLoading.value = true;
  fullDiffError.value = '';
  try {
    const res = await api.projectGitDiff(project.id, 'all');
    if (activeProject.value?.id !== project.id) return;
    fullDiffFiles.value = res.files;
    fullDiffTruncated.value = res.truncated;
  } catch (err) {
    fullDiffError.value = errorMessage(err);
  } finally {
    fullDiffLoading.value = false;
  }
}

async function openFullDiffTab() {
  if (!activeProject.value) {
    showNotice('Открой проект, чтобы смотреть diff.');
    openProjectPicker();
    return;
  }
  openTab({ id: 'full-diff', kind: 'full-diff', title: 'Full Diff' });
  await loadFullDiff();
}

function applyGitAction(head: string, staged: GitStatus['staged'], unstaged: GitStatus['unstaged']) {
  gitStatus.value = {
    root: gitStatus.value?.root || activeProject.value?.root_path || '',
    is_git: true,
    head,
    staged,
    unstaged,
  };
  gitHead.value = head;
}

async function stageFile(path: string) {
  const project = activeProject.value;
  if (!project || gitBusy.value) return;
  gitBusy.value = true;
  gitError.value = '';
  try {
    const res = await api.projectStage(project.id, path);
    applyGitAction(res.head, res.staged, res.unstaged);
  } catch (err) {
    gitError.value = errorMessage(err);
  } finally {
    gitBusy.value = false;
  }
}

async function unstageFile(path: string) {
  const project = activeProject.value;
  if (!project || gitBusy.value) return;
  gitBusy.value = true;
  gitError.value = '';
  try {
    const res = await api.projectUnstage(project.id, path);
    applyGitAction(res.head, res.staged, res.unstaged);
  } catch (err) {
    gitError.value = errorMessage(err);
  } finally {
    gitBusy.value = false;
  }
}

async function commitStaged() {
  const project = activeProject.value;
  if (!project || !canCommit.value) return;
  gitBusy.value = true;
  gitError.value = '';
  const message = gitCommitMessage.value;
  try {
    await api.projectCommit(project.id, message);
    gitCommitMessage.value = '';
    await refreshWorkspaceData();
    showNotice('Коммит создан');
  } catch (err) {
    // Keep the message so a failed hook never costs the typed text.
    gitCommitMessage.value = message;
    gitError.value = errorMessage(err);
  } finally {
    gitBusy.value = false;
  }
}

function saveDiffComment(comment: DiffComment) {
  diffComments.value = [...diffComments.value.filter((item) => item.id !== comment.id), comment];
}

function updateDiffComment(id: string, text: string) {
  diffComments.value = diffComments.value.map((item) => (item.id === id ? { ...item, text } : item));
}

function deleteDiffComment(id: string) {
  diffComments.value = diffComments.value.filter((item) => item.id !== id);
}

async function sendDiffComments(payload: { sessionId: string; text: string; commentIds: string[] }) {
  const sent = await sendMessage(payload.sessionId, payload.text);
  if (!sent) return;
  diffComments.value = diffComments.value.filter((comment) => !payload.commentIds.includes(comment.id));
  showNotice('Комментарии к diff отправлены в чат');
}

function terminalTab(terminalId: string): TabItem {
  return { id: 'term:' + terminalId, kind: 'terminal', title: 'Terminal #' + termSeq++, terminalId };
}

async function restoreRunningTerminals(projectId: string, activation: number) {
  const { terminals } = await api.listTerminals(projectId);
  if (activation !== projectActivation) return;
  const leaves = collectLeaves(layoutRoot.value);
  const pane = findLeaf(layoutRoot.value, activePaneId.value) ?? leaves[0];
  const existing = new Set(leaves.flatMap((leaf) => leaf.tabs.map((tab) => tab.terminalId)));
  for (const terminal of terminals) {
    if (existing.has(terminal.terminal_id)) continue;
    const tab = terminalTab(terminal.terminal_id);
    pane.tabs.push(tab);
    pane.activeTabId ??= tab.id;
  }
}

async function openTermTab() {
  const project = activeProject.value;
  if (!project) {
    showNotice('Терминал запускается в корне проекта — выбери проект.');
    openProjectPicker();
    return;
  }
  const origin = document.activeElement;
  try {
    const term = await api.createTerminal(project.id);
    if (activeProject.value?.id === project.id) {
      terminalFocus.value = { terminalId: term.terminal_id, origin };
      openTab(terminalTab(term.terminal_id));
    }
  } catch (err) {
    showNotice('Не удалось запустить терминал: ' + errorMessage(err));
  }
}

async function refreshExport() {
  const res = await api.exportConfig(includeSecrets.value);
  syncBundle.value = res.bundle;
}

async function applyImport() {
  try {
    const res = await api.importConfig(syncBundle.value);
    syncStatus.value = `Импортировано ролей: ${res.imported_roles}`;
    roles.value = (await api.listRoles()).roles;
  } catch (err) {
    syncStatus.value = String(err);
  }
}

async function saveDefaultModel() {
  defaultSaving.value = true;
  defaultStatus.value = '';
  try {
    const { provider, model } = parseModelKey(defaultModelKey.value);
    await api.saveDefaultModel(provider, model);
    selectedModelKey.value = model ? defaultModelKey.value : '';
    defaultStatus.value = model
      ? 'Сохранено — применяется к новым чатам; открытые чаты не меняются'
      : 'Модель по умолчанию сброшена — новый чат ждёт выбора модели';
  } catch (err) {
    defaultStatus.value = 'Ошибка сохранения: ' + (err instanceof Error ? err.message : String(err));
  } finally {
    defaultSaving.value = false;
  }
}

async function addRole() {
  if (!newRoleName.value.trim() || !newRoleProvider.value || !newRoleModel.value.trim()) return;
  const created = await api.createRole({
    name: newRoleName.value.trim(),
    provider: newRoleProvider.value,
    model: newRoleModel.value.trim(),
    thinking: newRoleThinking.value.trim() || undefined,
    policy_overrides: [],
  });
  roles.value.push(created);
  newRoleName.value = '';
  newRoleModel.value = '';
  newRoleThinking.value = '';
}

async function removeRole(id: string) {
  await api.deleteRole(id);
  roles.value = roles.value.filter((r) => r.id !== id);
}

let finishLeftResize: (() => void) | undefined;

function startLeftResize(e: PointerEvent) {
  if (e.button !== 0 || finishLeftResize) return;
  e.preventDefault();
  const startX = e.clientX;
  const startW = leftWidth.value;
  const drag = new AbortController();
  const options = { signal: drag.signal };
  sidebarResizing.value = true;
  document.body.classList.add('resizing-x');
  const onMove = (ev: PointerEvent) => {
    if (ev.pointerId !== e.pointerId) return;
    leftWidth.value = Math.max(150, Math.min(520, startW + (ev.clientX - startX)));
  };
  finishLeftResize = () => {
    drag.abort();
    finishLeftResize = undefined;
    sidebarResizing.value = false;
    document.body.classList.remove('resizing-x');
  };
  const onEnd = (ev: PointerEvent) => {
    if (ev.pointerId === e.pointerId) finishLeftResize?.();
  };
  window.addEventListener('pointermove', onMove, options);
  window.addEventListener('pointerup', onEnd, options);
  window.addEventListener('pointercancel', onEnd, options);
  window.addEventListener('blur', finishLeftResize, options);
}

let stopWS: (() => void) | null = null;
const onKeydown = (e: KeyboardEvent) => {
  if (pickerOpen.value) {
    onPickerKey(e);
    return;
  }
  if (e.key === 'Escape' && ctxMenu.value) {
    ctxMenu.value = null;
  }
  if (e.key === 'Escape' && settingsOpen.value) {
    e.preventDefault();
    settingsOpen.value = false;
    return;
  }
  if (e.altKey && e.key.toLowerCase() === 'b') {
    e.preventDefault();
    branchesOpen.value = !branchesOpen.value;
  }
};

onMounted(() => {
  applyTheme(theme.value);
  window.addEventListener('keydown', onKeydown);
  window.addEventListener('click', closeTreeMenu);
  loadBootstrap().catch((err) => showNotice('Ошибка загрузки: ' + String(err)));
  stopWS = connectWS((ev) => {
    if (ev.type === 'thinking_delta' && ev.session_id && ev.delta) {
      const cur = streamingBySession.value[ev.session_id] || { active: true, model: ev.model || '', thinking: '', content: '' };
      streamingBySession.value[ev.session_id] = {
        ...cur,
        active: true,
        model: ev.model || cur.model,
        thinking: cur.thinking + ev.delta,
      };
    } else if (ev.type === 'token_delta' && ev.session_id && ev.delta) {
      const cur = streamingBySession.value[ev.session_id] || { active: true, model: ev.model || '', thinking: '', content: '', tools: [] };
      streamingBySession.value[ev.session_id] = {
        ...cur,
        active: true,
        model: ev.model || cur.model,
        content: cur.content + ev.delta,
      };
    } else if (ev.type === 'tool_started' && ev.session_id && ev.tool) {
      const cur = streamingBySession.value[ev.session_id] || { active: true, model: '', thinking: '', content: '', tools: [] };
      const tools = [...(cur.tools || []), {
        call_id: ev.call_id,
        tool: ev.tool,
        detail: ev.detail || '',
        status: 'running',
      }];
      streamingBySession.value[ev.session_id] = { ...cur, active: true, tools };
    } else if (ev.type === 'tool_finished' && ev.session_id && ev.tool) {
      const cur = streamingBySession.value[ev.session_id] || { active: true, model: '', thinking: '', content: '', tools: [] };
      const tools = [...(cur.tools || [])];
      const matchIdx = tools.findIndex((t) =>
        (ev.call_id && t.call_id === ev.call_id) || (!ev.call_id && t.tool === ev.tool && t.status === 'running'),
      );
      const finished = {
        call_id: ev.call_id,
        tool: ev.tool,
        detail: ev.detail || (matchIdx >= 0 ? tools[matchIdx].detail : ''),
        status: ev.status || 'ok',
        output: ev.output || '',
      };
      if (matchIdx >= 0) tools[matchIdx] = finished;
      else tools.push(finished);
      streamingBySession.value[ev.session_id] = { ...cur, active: true, tools };
    } else if (ev.type === 'approval_requested' && ev.approval) {
      pendingApprovals.value = [...pendingApprovals.value, ev.approval];
    } else if (ev.type === 'approval_resolved' && ev.id) {
      pendingApprovals.value = pendingApprovals.value.filter((a) => a.id !== ev.id);
    } else if (ev.type === 'job_updated' && ev.job) {
      const idx = jobs.value.findIndex((j) => j.id === ev.job!.id);
      if (idx === -1) jobs.value.unshift(ev.job);
      else jobs.value[idx] = ev.job;
    } else if (
      (ev.type === 'subagent_started' || ev.type === 'subagent_updated' || ev.type === 'subagent_finished') &&
      ev.task
    ) {
      applySubagentTask(ev.task);
    } else if (ev.type === 'context_compact_failed' && ev.session_id) {
      showNotice('Сжатие не удалось: ' + (ev.error || 'неизвестная ошибка'));
    } else if (ev.type === 'context_compacted' && ev.session_id) {
      const sessionId = ev.session_id;
      api.listMessages(sessionId)
        .then((res) => { messagesBySession.value[sessionId] = res.messages; })
        .catch(() => {});
      refreshSessionContext(sessionId).catch(() => {});
    }
  });
});

onUnmounted(() => {
  finishLeftResize?.();
  window.removeEventListener('keydown', onKeydown);
  window.removeEventListener('click', closeTreeMenu);
  window.clearTimeout(noticeTimer);
  window.clearTimeout(layoutTimer);
  stopWS?.();
});

const gridCols = computed(() =>
  leftOpen.value ? `44px ${leftWidth.value}px 1px minmax(320px, 1fr)` : '44px minmax(320px, 1fr)',
);
</script>

<template>
  <div class="app ds-scope" :data-theme="theme" :data-ds-theme="theme">
    <div v-if="pickerOpen" class="picker-backdrop" @mousedown.self="closeProjectPicker">
      <section class="project-picker" role="dialog" aria-label="Выбор проекта">
        <header class="picker-head">
          <strong>Проект</strong>
          <CatButton variant="ghost" size="xs" icon-only aria-label="Закрыть" title="Закрыть" @click="closeProjectPicker">
            <CatIcon name="close" :size="14" />
          </CatButton>
        </header>
        <input
          v-model="pickerFilter"
          class="model-select picker-filter"
          placeholder="Фильтр по имени или пути"
          autofocus
          @input="pickerIndex = 0"
        />
        <div class="picker-list">
          <p v-if="!filteredProjects.length" class="picker-empty">Нет недавних проектов</p>
          <div
            v-for="(p, i) in filteredProjects"
            :key="p.id"
            class="picker-row"
            :class="{ active: i === pickerIndex, unavailable: !p.exists }"
            :title="p.root_path"
            @click="chooseProject(p)"
            @mousemove="pickerIndex = i"
          >
            <span class="item-left">
              <span class="picker-name">{{ p.name }}</span>
              <span class="picker-path mono">{{ p.root_path }}</span>
            </span>
            <span class="picker-side">
              <CatBadge v-if="p.is_git" tone="neutral" mono>git</CatBadge>
              <CatBadge v-if="!p.exists" tone="err">недоступен</CatBadge>
              <CatButton v-if="!p.exists" variant="danger" size="xs" @click.stop="forgetProject(p)">Удалить из недавних</CatButton>
            </span>
          </div>
        </div>
        <div class="picker-open">
          <input
            v-model="pickerPath"
            class="model-select mono picker-filter"
            placeholder="Путь к папке (например /home/me/work)"
            @keydown.enter.stop.prevent="openProjectPath(pickerPath)"
          />
          <CatButton variant="primary" size="sm" :disabled="pickerBusy || !pickerPath.trim()" @click="openProjectPath(pickerPath)">Открыть</CatButton>
        </div>
        <div class="picker-browse">
          <div class="picker-browse-head">
            <CatButton variant="secondary" size="sm" :disabled="!fsParent" title="Наверх" @click="browseDirs(fsParent)">..</CatButton>
            <span class="picker-path mono grow">{{ fsPath }}</span>
            <CatButton variant="primary" size="sm" :disabled="!fsPath" @click="openProjectPath(fsPath)">Выбрать эту папку</CatButton>
          </div>
          <div v-if="fsLoading" class="picker-empty">Загрузка…</div>
          <div v-else-if="fsError" class="picker-empty picker-error-text">{{ fsError }}</div>
          <div v-else class="picker-dirs">
            <button
              v-for="d in fsDirs"
              :key="d.path"
              type="button"
              class="picker-dir mono"
              :title="d.path"
              @click="browseDirs(d.path)"
            >
              <span>{{ d.name }}</span>
              <CatBadge v-if="d.is_git" tone="neutral" mono>git</CatBadge>
            </button>
            <p v-if="!fsDirs.length" class="picker-empty">Нет подпапок</p>
          </div>
        </div>
        <p v-if="pickerError" class="picker-error">{{ pickerError }}</p>
      </section>
    </div>
    <header class="topbar">
      <div class="tb-left">
        <CatButton variant="ghost" size="sm" icon-only :active="leftOpen" title="Левая панель" aria-label="Левая панель" @click="leftOpen = !leftOpen">
          <CatIcon name="split" :size="15" />
        </CatButton>
        <span class="branch-pill mono"><strong>cathedral</strong></span>
        <button
          type="button"
          class="branch-pill project-pill mono"
          :title="activeProject ? activeProject.root_path : 'Выбрать проект'"
          @click="openProjectPicker"
        >
          {{ activeProject ? activeProject.name : 'Выбрать проект' }}
        </button>
      </div>
      <div class="tb-center">
        <span v-if="uiNotice" class="tb-notice">{{ uiNotice }}</span>
      </div>
      <div class="tb-right">
        <CatButton variant="secondary" size="xs" @click="openBranchesModal">
          <CatIcon name="branch" :size="13" />
          Ветки
        </CatButton>
        <CatButton variant="secondary" size="xs" @click="openTermTab">
          <CatIcon name="terminal" :size="13" />
          Терминал
        </CatButton>
      </div>
    </header>

    <div class="workspace" :style="{ gridTemplateColumns: gridCols }">
      <!-- Activity Bar -->
      <nav class="activity-bar" aria-label="Навигация">
        <div class="act-group">
          <button type="button" class="act-btn" :class="{ active: leftOpen && leftTab === 'chats' }" title="Чаты" @click="leftOpen && leftTab === 'chats' ? (leftOpen = false) : ((leftTab = 'chats'), (leftOpen = true))">
            <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>
          </button>
          <button type="button" class="act-btn" :class="{ active: leftOpen && leftTab === 'files' }" title="Файлы" @click="leftOpen && leftTab === 'files' ? (leftOpen = false) : ((leftTab = 'files'), (leftOpen = true))">
            <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>
          </button>
          <button type="button" class="act-btn" :class="{ active: leftOpen && leftTab === 'git' }" title="Git" @click="leftOpen && leftTab === 'git' ? (leftOpen = false) : ((leftTab = 'git'), (leftOpen = true))">
            <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>
            <span v-if="gitChangeCount" class="act-badge mono">{{ gitChangeCount }}</span>
          </button>
          <button type="button" class="act-btn" :class="{ active: leftOpen && leftTab === 'jobs' }" title="Задачи" @click="leftOpen && leftTab === 'jobs' ? (leftOpen = false) : ((leftTab = 'jobs'), (leftOpen = true))">
            <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><circle cx="12" cy="12" r="9"/><polyline points="12 7 12 12 15 14"/></svg>
          </button>
        </div>
        <div class="act-group">
          <button type="button" class="act-btn" title="Настройки" @click="settingsOpen = true; refreshExport()">
            <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.604.852.997 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>
          </button>
        </div>
      </nav>

      <!-- Left Sidebar -->
      <template v-if="leftOpen">
        <aside class="pane b-r">
          <div class="pane-head">
            <strong style="color:var(--text)">{{ leftTab === 'chats' ? 'Чаты' : leftTab === 'files' ? 'Файлы' : leftTab === 'git' ? 'Git' : 'Задачи' }}</strong>
            <CatButton v-if="leftTab === 'chats'" variant="secondary" size="xs" @click="createNewChat">
              <CatIcon name="plus" :size="12" />
              Новый
            </CatButton>
          </div>
          <div class="pane-scroll">
            <template v-if="leftTab === 'chats'">
              <div
                v-for="s in sessions"
                :key="s.id"
                class="list-item chat-item"
                :class="{ active: s.id === activeBranchSessionId }"
              >
                <template v-if="renamingId === s.id">
                  <input
                    ref="renameInput"
                    v-model="renameDraft"
                    class="rename-input"
                    @click.stop
                    @keydown.enter.prevent="commitRename(s)"
                    @keydown.esc.prevent="cancelRename"
                    @blur="cancelRename"
                  />
                </template>
                <template v-else>
                  <span class="item-left" role="button" tabindex="0" @click="openChatTab(s)" @keydown.enter="openChatTab(s)">
                    <span class="dot accent" /><span class="item-label">{{ s.title }}</span>
                  </span>
                  <span class="item-actions">
                    <button type="button" class="item-action" title="Переименовать" @click.stop="startRename(s)">✎</button>
                    <button type="button" class="item-action danger" title="Удалить сессию" @click.stop="removeSession(s)">×</button>
                  </span>
                </template>
              </div>
            </template>
            <template v-else-if="leftTab === 'files'">
              <div class="tree" @contextmenu="openTreeMenu($event, null)">
                <div v-if="treeStatus" class="tree-status mono">{{ treeStatus }}</div>
                <template v-if="treeView.length === 0 && !treeLoading['']">
                  <div v-if="treeError['']" class="tree-row tree-state tree-err" @click="loadTreeDir('', true)">
                    Ошибка: {{ treeError[''] }} — повторить
                  </div>
                  <div v-else class="tree-row tree-state">Пусто</div>
                </template>
                <template v-for="(row, i) in treeView" :key="row.type + ':' + (row.type === 'node' ? row.node.path : row.dirPath) + ':' + i">
                  <button
                    v-if="row.type === 'node'"
                    type="button"
                    class="list-item tree-row"
                    :class="{ 'tree-ignored': row.node.ignored }"
                    :style="{ paddingLeft: 8 + row.depth * 14 + 'px' }"
                    @click="row.node.kind === 'dir' ? toggleDir(row.node) : openCodeTab(row.node.path)"
                    @contextmenu="openTreeMenu($event, { kind: row.node.kind === 'dir' ? 'dir' : 'file', path: row.node.path })"
                  >
                    <span class="item-left">
                      <span class="tree-caret mono">{{ row.node.kind === 'dir' ? (expandedDirs.has(row.node.path) ? '▾' : '▸') : row.node.kind === 'symlink' ? '↝' : '' }}</span>
                      <img
                        class="tree-icon"
                        :src="treeIcon(row.node)"
                        width="16"
                        height="16"
                        alt=""
                        loading="lazy"
                        decoding="async"
                        draggable="false"
                      />
                      <span class="item-label mono" :class="{ 'tree-dir': row.node.kind === 'dir' }">{{ row.node.name }}</span>
                    </span>
                  </button>
                  <div v-else-if="row.type === 'loading'" class="tree-row tree-state" :style="{ paddingLeft: 8 + row.depth * 14 + 'px' }">Загрузка…</div>
                  <div
                    v-else-if="row.type === 'error'"
                    class="tree-row tree-state tree-err"
                    :style="{ paddingLeft: 8 + row.depth * 14 + 'px' }"
                    @click="loadTreeDir(row.dirPath, true)"
                  >
                    Ошибка: {{ row.message }} — повторить
                  </div>
                  <div v-else class="tree-row tree-state" :style="{ paddingLeft: 8 + row.depth * 14 + 'px' }">Пусто</div>
                </template>
              </div>
              <div v-if="ctxMenu" class="ctx-menu" :style="{ left: ctxMenu.x + 'px', top: ctxMenu.y + 'px' }">
                <template v-if="!ctxMenu.target || ctxMenu.target.kind === 'panel'">
                  <button type="button" class="ctx-item" @click="collapseAll(); closeTreeMenu()">Свернуть всё</button>
                  <button type="button" class="ctx-item" @click="expandAll(); closeTreeMenu()">Развернуть всё</button>
                </template>
                <template v-else-if="ctxMenu.target.kind === 'dir'">
                  <button type="button" class="ctx-item" @click="collapseAll(ctxMenu.target.path); closeTreeMenu()">Свернуть всё</button>
                  <button type="button" class="ctx-item" @click="expandAll(ctxMenu.target.path); closeTreeMenu()">Развернуть всё</button>
                </template>
                <template v-else>
                  <button type="button" class="ctx-item" @click="openCodeTab(ctxMenu.target.path); closeTreeMenu()">Открыть</button>
                  <button type="button" class="ctx-item" @click="copyTreePath(ctxMenu.target.path); closeTreeMenu()">Скопировать путь</button>
                </template>
              </div>
            </template>
            <template v-else-if="leftTab === 'git'">
              <div v-if="!activeProject" class="git-empty">
                <strong>Git — в проекте</strong>
                <span class="mono">Открой папку проекта, чтобы видеть index и рабочую копию.</span>
              </div>
              <div v-else-if="!isGitRepo" class="git-empty">
                <strong>Репозиторий не найден</strong>
                <span class="mono">{{ activeProject.root_path }}</span>
              </div>
              <template v-else>
                <div style="padding:2px 2px 10px">
                  <CatButton variant="primary" size="sm" block @click="openFullDiffTab">View Full Diff ({{ gitChangeCount }})</CatButton>
                </div>

                <div class="git-group">
                  <div class="git-group-head"><span>Staged</span><span class="mono">{{ stagedFiles.length }}</span></div>
                  <div v-if="!stagedFiles.length" class="git-empty-note">Пусто — stage добавляет файл в индекс.</div>
                  <div v-for="c in stagedFiles" :key="'staged:' + c.path + ':' + (c.old_path || '')" class="git-file-row">
                    <button type="button" class="git-file-main" :title="c.old_path ? c.old_path + ' → ' + c.path : c.path" @click="openDiffTab(c.path, 'staged')">
                      <span class="mono git-a">{{ c.status }}</span>
                      <span class="git-file-path mono">{{ c.path }}</span>
                      <span v-if="c.old_path" class="git-file-old mono">← {{ c.old_path }}</span>
                    </button>
                    <button type="button" class="git-action" title="Убрать из индекса" @click="unstageFile(c.path)">−</button>
                  </div>
                </div>

                <div class="git-group">
                  <div class="git-group-head"><span>Unstaged</span><span class="mono">{{ unstagedFiles.length }}</span></div>
                  <div v-if="!unstagedFiles.length" class="git-empty-note">Нет изменений в рабочей копии.</div>
                  <div v-for="c in unstagedFiles" :key="'unstaged:' + c.path + ':' + (c.old_path || '')" class="git-file-row">
                    <button type="button" class="git-file-main" :title="c.old_path ? c.old_path + ' → ' + c.path : c.path" @click="openDiffTab(c.path, 'unstaged')">
                      <span class="mono git-m">{{ c.status }}</span>
                      <span class="git-file-path mono">{{ c.path }}</span>
                      <span v-if="c.old_path" class="git-file-old mono">← {{ c.old_path }}</span>
                    </button>
                    <button type="button" class="git-action" title="Stage целиком" @click="stageFile(c.path)">+</button>
                  </div>
                </div>

                <div class="commit-box">
                  <textarea v-model="gitCommitMessage" class="mono" placeholder="Сообщение коммита" @keydown.ctrl.enter.prevent="commitStaged" />
                  <CatButton variant="primary" size="sm" block :disabled="!canCommit" @click="commitStaged">
                    Commit staged ({{ stagedFiles.length }})
                  </CatButton>
                  <div v-if="gitError" class="git-error mono">{{ gitError }}</div>
                  <div v-if="gitHead" class="git-empty-note mono">HEAD {{ gitHead }}</div>
                </div>
              </template>
            </template>
            <template v-else>
              <div class="sec-row"><span>Сабагенты</span><span class="mono">{{ subagentTasks.length }}</span></div>
              <div v-if="!subagentTasks.length" class="git-empty-note">Запускаются основным агентом через role-based tool.</div>
              <div v-for="task in subagentTasks" :key="task.id" class="list-item">
                <span class="item-left">
                  <span class="dot" :class="{ warn: task.status === 'running', err: task.status === 'failed' }" />
                  <span class="item-label mono">{{ task.role_snapshot?.name || 'role' }} · {{ task.status }}</span>
                </span>
                <button v-if="task.status === 'running'" type="button" class="git-action" title="Остановить сабагента" @click="cancelSubagentTask(task.id)">Стоп</button>
              </div>
              <div class="sec-row" style="margin-top:8px"><span>Кроны</span><span class="mono">{{ crons.length }}</span></div>
              <div style="display:flex;flex-direction:column;gap:4px;padding:0 4px 8px">
                <input v-model="newCronName" placeholder="Имя крона" class="model-select" />
                <input v-model="newCronSched" placeholder="0 3 * * *" class="model-select mono" />
                <div style="display:flex;gap:4px">
                  <input v-model="newCronPrompt" placeholder="Промпт..." class="model-select" style="flex:1;min-width:0" />
                  <CatButton variant="secondary" size="xs" icon-only aria-label="Добавить крон" title="Добавить крон" @click="addCron">
                    <CatIcon name="plus" :size="13" />
                  </CatButton>
                </div>
              </div>
              <div v-for="c in crons" :key="c.id" class="list-item">
                <span class="item-left"><span class="item-label mono">{{ c.name }} ({{ c.schedule }})</span></span>
                <button type="button" class="tab-close" @click="removeCron(c.id)">×</button>
              </div>
            </template>
          </div>
        </aside>
        <div class="resizer-x" @pointerdown="startLeftResize" />
      </template>

      <!-- Recursive Split-Tree Main Workspace -->
      <div class="main-col">
        <SplitPane
          :node="layoutRoot"
          :sessions="sessions"
          :messages-by-session="messagesBySession"
          :streaming-by-session="streamingBySession"
          :context-by-session="contextBySession"
          :pending-approvals="pendingApprovals"
          :file-views="fileViews"
          :file-loading="fileLoading"
          :file-errors="fileErrors"
          :diff-files="diffFiles"
          :diff-loading="diffLoading"
          :diff-errors="diffErrors"
          :diff-truncated="diffTruncated"
          :full-diff-files="fullDiffFiles"
          :full-diff-loading="fullDiffLoading"
          :full-diff-error="fullDiffError"
          :full-diff-truncated="fullDiffTruncated"
          :diff-comments="diffComments"
          :subagent-tasks="subagentTasks"
          :project-id="activeProject?.id || ''"
          :default-chat-session-id="defaultChatSessionId"
          :drafts="draftsBySession"
          :models="availableModels"
          :providers="providers"
          :drag-tab="dragTab"
          @select-tab="selectTab"
          @close-tab="closeTab"
          @drag-start="(p, t) => (dragTab = { fromPaneId: p, tabId: t })"
          @drag-end="dragTab = null"
          @drop-tab="onDropTab"
          @resize-split="onResizeSplit"
          @send-message="sendChatMessage"
          @update-draft="updateDraft"
          @update-session-model="updateSessionModel"
          @update-session-thinking="updateSessionThinking"
          @cancel-turn="cancelTurn"
          @open-context="openContextTab"
          @compact-session="compactSession"
          @resolve-approval="resolveApproval"
          @open-code="openCodeTab"
          @open-diff="openDiffTab"
          @save-diff-comment="saveDiffComment"
          @update-diff-comment="updateDiffComment"
          @delete-diff-comment="deleteDiffComment"
          @send-diff-comments="sendDiffComments"
          @cancel-subagent="cancelSubagentTask"
          @open-branches="openBranchesModal"
          @fork-message="forkMessage"
        />
        <div class="terminal-parking" aria-hidden="true">
          <template v-for="tab in openTerminalTabs" :key="tab.id">
            <Teleport :to="terminalSlotMap.get(tab.id) || 'body'" :disabled="!terminalSlotMap.get(tab.id)">
              <TerminalPane :terminal-id="tab.terminalId || ''" :visible="Boolean(terminalSlotMap.get(tab.id))" />
            </Teleport>
          </template>
        </div>
      </div>
    </div>

    <!-- Redesigned 2-Column Settings Overlay -->
    <div v-if="settingsOpen" class="modal-backdrop" @click.self="settingsOpen = false">
      <div class="settings-modal">
        <div class="modal-head">
          <strong style="font-size:13.5px">Настройки</strong>
          <CatButton variant="ghost" size="xs" icon-only aria-label="Закрыть" @click="settingsOpen = false">
            <CatIcon name="close" :size="14" />
          </CatButton>
        </div>

        <div class="settings-shell">
          <nav class="settings-nav" aria-label="Разделы настроек">
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'providers' }" @click="settingsTab = 'providers'">Провайдеры</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'chat' }" @click="settingsTab = 'chat'">Чат</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'roles' }" @click="settingsTab = 'roles'">Роли сабагентов</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'context' }" @click="settingsTab = 'context'">Контекст</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'sync' }" @click="settingsTab = 'sync'; refreshExport()">Export / Import</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'skills' }" @click="settingsTab = 'skills'">Skills &amp; MCP</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'theme' }" @click="settingsTab = 'theme'">Палитра</button>
            <button type="button" class="snav-btn" :class="{ active: settingsTab === 'terminal' }" @click="settingsTab = 'terminal'">Терминал</button>
          </nav>

          <div class="settings-content">
            <!-- PROVIDERS TAB -->
            <template v-if="settingsTab === 'providers'">
              <div class="settings-section-head">
                <div>
                  <h3>Провайдеры моделей</h3>
                  <p class="settings-sub">Ключи шифруются локально (AES-256-GCM, 0600) и никогда не отдаются обратно в браузер.</p>
                </div>
                <CatButton variant="secondary" size="sm" :loading="modelsLoading" @click="refreshModels(true)">
                  <CatIcon v-if="!modelsLoading" name="refresh" :size="13" />
                  {{ modelsLoading ? 'Обновление…' : 'Обновить модели' }}
                </CatButton>
              </div>

              <CatBadge v-if="providerStatusMsg" tone="ok" size="md" style="align-self:flex-start">{{ providerStatusMsg }}</CatBadge>
              <div v-if="Object.keys(modelErrors).length" class="provider-card" style="border-color:var(--err)">
                <div v-for="(err, prov) in modelErrors" :key="prov" class="mono" style="font-size:11.5px;color:var(--err)">{{ prov }}: {{ err }}</div>
              </div>

              <div v-for="p in providers" :key="p.id" class="provider-card">
                <div class="provider-card-head">
                  <div>
                    <div class="provider-title">{{ p.name }}</div>
                    <div class="provider-sub">{{ p.subtitle }}</div>
                  </div>
                  <CatBadge :tone="p.configured ? 'ok' : 'neutral'" mono :dot="p.configured">
                    {{ p.configured ? (p.source + (p.masked_hint ? ' · ' + p.masked_hint : '')) : 'не настроен' }}
                  </CatBadge>
                </div>

                <!-- OpenCode Go -->
                <div v-if="p.id === 'opencode-go'" class="field-grid">
                  <CatInput
                    v-model="opencodeBaseUrl"
                    label="Base URL"
                    size="sm"
                    mono
                    placeholder="https://opencode.ai/zen/go/v1"
                  />
                  <CatInput
                    v-model="opencodeKey"
                    type="password"
                    label="API Key"
                    size="sm"
                    :placeholder="p.configured ? 'Ключ сохранён (' + p.masked_hint + ') — введи новый для замены' : 'Вставь OpenCode Go API key'"
                  />
                  <div class="card-actions">
                    <CatButton variant="primary" size="sm" @click="saveOpenCode">Сохранить</CatButton>
                    <CatButton v-if="p.source === 'vault'" variant="danger" size="sm" @click="disconnectProvider('opencode-go')">Отключить</CatButton>
                  </div>
                </div>

                <!-- OpenAI Codex -->
                <div v-else-if="p.id === 'openai-codex'" class="field-grid">
                  <CatInput
                    v-model="codexToken"
                    type="password"
                    label="OAuth Access Token"
                    size="sm"
                    :placeholder="p.configured ? 'Токен сохранён (' + p.masked_hint + ') — введи новый для замены' : 'Вставь OAuth access token'"
                  />
                  <div class="card-actions">
                    <CatButton variant="secondary" size="sm" @click="startCodexOAuth">Войти через OAuth (PKCE)</CatButton>
                    <CatButton variant="primary" size="sm" @click="saveCodex">Сохранить токен</CatButton>
                    <CatButton v-if="p.source === 'vault'" variant="danger" size="sm" @click="disconnectProvider('openai-codex')">Отключить</CatButton>
                  </div>
                </div>

                <!-- Antigravity CLI -->
                <div v-else-if="p.id === 'agy-acp'" class="provider-sub mono">
                  {{ p.configured ? `Подключён локально · найдено моделей: ${availableModels.filter((m) => m.provider === 'agy-acp').length}` : 'Установи agy CLI в PATH' }}
                </div>
              </div>
            </template>

            <!-- CHAT TAB (default model for new chats) -->
            <template v-else-if="settingsTab === 'chat'">
              <div class="settings-section-head">
                <div>
                  <h3>Чат</h3>
                  <p class="settings-sub">Модель по умолчанию для новых чатов. Существующие чаты не затрагиваются.</p>
                </div>
              </div>

              <label class="field-label">
                <span>Модель по умолчанию для новых чатов</span>
                <SelectMenu
                  v-model="defaultModelKey"
                  :options="defaultModelOptions"
                  placeholder="Не задана — новый чат ждёт выбора модели"
                  search-placeholder="Поиск по модели или провайдеру…"
                  title="Модель по умолчанию для новых чатов"
                />
              </label>

              <div class="card-actions">
                <CatButton variant="primary" size="sm" :loading="defaultSaving" @click="saveDefaultModel">Сохранить</CatButton>
                <span v-if="defaultStatus" style="margin-left:auto;font-size:12px;color:var(--ok)">{{ defaultStatus }}</span>
              </div>

              <p class="settings-sub">
                Список моделей берётся из подключённых провайдеров ({{ availableModels.length }}).
                Если модель не задана, композер нового чата остаётся пустым до первого выбора.
              </p>
            </template>

            <!-- EXPORT / IMPORT TAB -->
            <template v-else-if="settingsTab === 'sync'">
              <div class="settings-section-head">
                <div>
                  <h3>Export / Import конфигурации</h3>
                  <p class="settings-sub">Компактная строка для мгновенного переноса настроек и ролей на другую машину.</p>
                </div>
              </div>

              <CatSwitch
                :model-value="includeSecrets"
                label="Включить API-ключи и OAuth-токены"
                description="Осторожно: строка будет содержать расшифрованные секреты"
                @update:model-value="(value) => { includeSecrets = value; refreshExport(); }"
              />

              <CatTextarea v-model="syncBundle" :rows="5" mono />

              <div class="card-actions">
                <CatButton variant="secondary" size="sm" @click="copySyncBundle">
                  <CatIcon name="copy" :size="13" />
                  Скопировать строку
                </CatButton>
                <CatButton variant="primary" size="sm" @click="applyImport">Импортировать</CatButton>
                <span v-if="syncStatus" style="margin-left:auto;font-size:12px;color:var(--ok)">{{ syncStatus }}</span>
              </div>
            </template>

            <!-- ROLES TAB -->
            <template v-else-if="settingsTab === 'roles'">
              <div class="settings-section-head">
                <div>
                  <h3>Роли сабагентов</h3>
                  <p class="settings-sub">Провайдер и модель для делегирования задач. Пусто по умолчанию.</p>
                </div>
              </div>
              <div class="role-add-row">
                <CatInput v-model="newRoleName" size="sm" placeholder="Имя роли (напр. smol)" class="role-name" />
                <SelectMenu
                  class="role-provider"
                  :model-value="newRoleProvider"
                  :options="roleProviderOptions"
                  placeholder="Провайдер"
                  :title="newRoleProvider ? providerName(newRoleProvider) : 'Провайдер роли'"
                  @update:model-value="(value) => (newRoleProvider = value)"
                />
                <SelectMenu
                  class="role-model"
                  :model-value="newRoleModel"
                  :options="roleModelOptions"
                  :disabled="!roleModelOptions.length"
                  placeholder="Модель"
                  :title="newRoleModel ? modelName(newRoleProvider, newRoleModel) : 'Модель роли'"
                  search-placeholder="Поиск по модели…"
                  @update:model-value="(value) => (newRoleModel = value)"
                />
                <SelectMenu
                  class="role-thinking"
                  :model-value="newRoleThinking"
                  :options="roleThinkingOptions"
                  placeholder="thinking"
                  title="Режим thinking роли"
                  @update:model-value="(value) => (newRoleThinking = value)"
                />
                <CatButton
                  variant="primary"
                  size="sm"
                  icon-only
                  :disabled="!newRoleName.trim() || !newRoleProvider || !newRoleModel"
                  title="Создать роль"
                  aria-label="Создать роль"
                  @click="addRole"
                >
                  <CatIcon name="plus" :size="14" />
                </CatButton>
              </div>
              <CatEmptyState
                v-if="!roles.length"
                icon="sparkles"
                title="Ролей пока нет"
                description="Добавьте роль выше, чтобы делегировать задачи сабагентам с нужным провайдером и моделью."
              />
              <div v-for="r in roles" :key="r.id" class="provider-card" style="flex-direction:row;align-items:center;justify-content:space-between">
                <div class="mono" style="font-size:12px"><strong>{{ r.name }}</strong> · {{ providerName(r.provider) }} / {{ modelName(r.provider, r.model) }}<template v-if="r.thinking"> · thinking={{ r.thinking }}</template></div>
                <CatButton variant="danger" size="xs" @click="removeRole(r.id)">Удалить</CatButton>
              </div>
            </template>

            <!-- SKILLS & MCP TAB -->
            <template v-else-if="settingsTab === 'skills'">
              <div class="settings-section-head">
                <div>
                  <h3>Skills &amp; MCP</h3>
                  <p class="settings-sub">Скиллы читаются из <code>.cathedral/skills/*/SKILL.md</code> и <code>~/.agents/skills/</code>.</p>
                </div>
              </div>
              <div class="sec-row"><span>Найденные SKILL.md</span><span class="mono">{{ skills.length }}</span></div>
              <CatEmptyState
                v-if="!skills.length"
                icon="layers"
                title="Скиллы не найдены"
                description="Поместите инструкции в .cathedral/skills/*/SKILL.md или ~/.agents/skills/, чтобы они появились здесь."
              />
              <div v-else class="provider-card">
                <table class="kv mono">
                  <tr v-for="sk in skills" :key="sk.name"><td>{{ sk.name }}</td><td>{{ sk.description.slice(0, 46) }}</td></tr>
                </table>
              </div>
              <div class="sec-row"><span>MCP-серверы</span><span class="mono">{{ mcpServers.length }}</span></div>
              <CatEmptyState
                v-if="!mcpServers.length"
                icon="sliders"
                title="MCP-серверы пока не добавлены"
                description="Подключите локальные или удалённые MCP-серверы для расширения инструментов агента."
              />
              <div v-else class="provider-card">
                <table class="kv mono">
                  <tr v-for="m in mcpServers" :key="m.id"><td>{{ m.name }}</td><td>{{ m.command || m.url }}</td></tr>
                </table>
              </div>
            </template>

            <!-- CONTEXT / COMPACTION TAB -->
            <template v-else-if="settingsTab === 'context'">
              <div class="settings-section-head">
                <div>
                  <h3>Контекст и компактинг</h3>
                  <p class="settings-sub">Лимит токенов и порог авто-сжатия хранятся в SQLite и переживают перезапуск демона.</p>
                </div>
              </div>

              <CatBadge v-if="compactionConfig.env_override" tone="warn" size="md" style="align-self:flex-start;white-space:normal;height:auto;padding:4px 9px">
                Активны env-override: CATHEDRAL_CONTEXT_LIMIT / CATHEDRAL_AUTOCOMPACT_RATIO / CATHEDRAL_AUTOCOMPACT_ENABLED / CATHEDRAL_COMPACT_KEEP_MESSAGES / CATHEDRAL_COMPACTION_RESERVE
              </CatBadge>
              <CatBadge v-if="selectedModelLimit > 0" tone="neutral" size="md" style="align-self:flex-start">
                Окно контекста выбранной модели: {{ fmtTokenCount(selectedModelLimit) }} токенов — показывается в счётчике чата
              </CatBadge>
              <CatBadge v-else-if="selectedModelKey" tone="neutral" size="md" style="align-self:flex-start">
                Провайдер не сообщил окно модели — счётчик покажет только расход
              </CatBadge>

              <CatSwitch
                v-model="compactEnabled"
                label="Авто-компактинг"
                description="Сжимать активную ветку при достижении порога, если в ней ≥ 4 сообщений"
              />

              <div class="field-grid">
                <CatInput
                  :model-value="compactLimit"
                  type="number"
                  size="sm"
                  mono
                  label="Запасной лимит контекста (токенов)"
                  :min="1000"
                  :max="2000000"
                  :step="1000"
                  @update:model-value="(v) => (compactLimit = Number(v))"
                />
                <CatInput
                  :model-value="compactPercent"
                  type="number"
                  size="sm"
                  mono
                  label="Порог авто-компактинга (%)"
                  :min="1"
                  :max="100"
                  :step="5"
                  @update:model-value="(v) => (compactPercent = Number(v))"
                />
                <CatInput
                  :model-value="compactKeep"
                  type="number"
                  size="sm"
                  mono
                  label="Свежих сообщений дословно"
                  :min="2"
                  :max="40"
                  :step="1"
                  @update:model-value="(v) => (compactKeep = Number(v))"
                />
                <CatInput
                  :model-value="compactReserve"
                  type="number"
                  size="sm"
                  mono
                  label="Резерв на ответ (токенов)"
                  :min="0"
                  :max="1000000"
                  :step="256"
                  @update:model-value="(v) => (compactReserve = Number(v))"
                />
              </div>

              <div class="card-actions">
                <CatButton variant="primary" size="sm" @click="saveCompaction">Сохранить</CatButton>
                <span v-if="compactStatus" style="margin-left:auto;font-size:12px;color:var(--ok)">{{ compactStatus }}</span>
              </div>

              <p class="settings-sub">
                Бюджет компактинга: {{ selectedModelLimit > 0 ? fmtTokenCount(selectedModelLimit) + ' (окно модели)' : Math.round(compactionConfig.limit_tokens / 1000) + 'k (настройка)' }} токенов ·
                порог {{ Math.round(compactionConfig.autocompact_ratio * 100) }}% ·
                хвост {{ compactionConfig.keep_recent_messages }} сообщ. ·
                резерв {{ compactionConfig.reserve_tokens }} ток. ·
                {{ compactionConfig.autocompact_enabled ? 'включён' : 'выключен' }}
              </p>
            </template>

            <!-- TERMINAL TAB -->
            <template v-else-if="settingsTab === 'terminal'">
              <TerminalConfigSettings
                :saved="terminalConfigRaw"
                :loading="terminalConfigLoading"
                :load-error="terminalConfigError"
                @applied="onTerminalConfigApplied"
                @retry="loadTerminalConfig"
              />
            </template>

            <!-- THEME TAB -->
            <template v-else-if="settingsTab === 'theme'">
              <div class="settings-section-head">
                <div>
                  <h3>Палитра интерфейса</h3>
                  <p class="settings-sub">Две фирменные темы Cathedral, оптимизированные под матовый экран ThinkPad T440.</p>
                </div>
                <CatButton variant="secondary" size="sm" @click="openDesignSystem">
                  <CatIcon name="layers" :size="13" />
                  Открыть Design System
                </CatButton>
              </div>
              <div class="theme-grid">
                <button v-for="t in themes" :key="t.id" type="button" class="theme-opt" :class="{ active: theme === t.id }" @click="applyTheme(t.id)">
                  <span>{{ t.name }}</span>
                  <span class="sw-dots"><span v-for="c in t.swatches" :key="c" class="sw-dot" :style="{ background: c }" /></span>
                </button>
              </div>
            </template>
          </div>
        </div>
      </div>
    </div>

    <!-- Branches Overlay (Alt+B) -->
    <div v-if="branchesOpen" class="modal-backdrop" @click.self="branchesOpen = false">
      <div class="modal" style="display:block">
        <div class="modal-head">
          <strong>Ветки диалога (Alt+B)</strong>
          <CatButton variant="ghost" size="xs" icon-only aria-label="Закрыть" @click="branchesOpen = false">
            <CatIcon name="close" :size="14" />
          </CatButton>
        </div>
        <div class="modal-body">
          <CatEmptyState
            v-if="!branchNodes.length"
            icon="branch"
            title="Узлов пока нет"
            description="Отправьте первое сообщение в чате, чтобы появилось дерево веток."
          />
          <div v-else style="max-height:320px;overflow-y:auto">
            <button
              v-for="n in branchNodes"
              :key="n.id"
              type="button"
              class="branch-card"
              :class="{ active: n.id === activeBranchHead, 'branch-child': Boolean(n.parent_id) }"
              @click="pickBranch(n.id)"
            >
              <span>{{ n.author }}: {{ n.content.slice(0, 56) }}</span>
              <span class="item-meta mono">{{ n.model || 'user' }}</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.modal-backdrop {
  position: fixed;
  inset: 0;
  background: var(--ds-backdrop);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  z-index: 50;
}
</style>
