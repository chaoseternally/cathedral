<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { api, connectWS } from './api';
import SplitPane, { type LayoutNode, type TabItem } from './SplitPane.vue';
import type {
  BackgroundJob,
  ContextInfo,
  CronJob,
  GitChange,
  McpServer,
  MessageNode,
  ModelInfo,
  PendingApproval,
  ProviderStatus,
  Role,
  Session,
  SkillMeta,
  StreamState,
} from './types';

let seq = 2;
let termSeq = 1;

const theme = ref<'blooming-dark' | 'fuji-morning' | 'fuji-dusk' | 'obsidian' | 'zen'>('blooming-dark');
const leftOpen = ref(true);
const leftWidth = ref(245);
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
const files = ref<string[]>([]);
const gitChanges = ref<GitChange[]>([]);
const messagesBySession = ref<Record<string, MessageNode[]>>({});
const streamingBySession = ref<Record<string, StreamState>>({});
const contextBySession = ref<Record<string, ContextInfo>>({});
const pendingApprovals = ref<PendingApproval[]>([]);
const skills = ref<SkillMeta[]>([]);
const mcpServers = ref<McpServer[]>([]);
const crons = ref<CronJob[]>([]);
const jobs = ref<BackgroundJob[]>([]);
const branchNodes = ref<MessageNode[]>([]);
const activeBranchHead = ref('');
const activeBranchSessionId = ref('');
const fileContents = ref<Record<string, string>>({});
const fileDiffs = ref<Record<string, string>>({});
const fullDiffText = ref('');
const termLines = ref<string[]>(['$ cathedral-daemon connected']);

function parseModelKey(key: string): { provider: string; model: string } {
  const idx = key.indexOf('::');
  if (idx === -1) return { provider: '', model: key };
  return { provider: key.slice(0, idx), model: key.slice(idx + 2) };
}

const layoutRoot = ref<LayoutNode>({
  type: 'leaf',
  id: 'p1',
  activeTabId: null,
  tabs: [],
});

// Settings & Branches modals
const settingsOpen = ref(false);
const settingsTab = ref<'sync' | 'providers' | 'roles' | 'skills' | 'theme'>('sync');
const branchesOpen = ref(false);
const includeSecrets = ref(false);
const syncBundle = ref('');
const syncStatus = ref('');
const newRoleName = ref('');
const newRoleProvider = ref('opencode-go');
const newRoleModel = ref('');
const opencodeKey = ref('');
const codexToken = ref('');
const providerStatusMsg = ref('');
const newCronName = ref('');
const newCronSched = ref('0 3 * * *');
const newCronPrompt = ref('');
const newSubagentPrompt = ref('');

const themes = [
  { id: 'blooming-dark' as const, name: 'Blooming Dark (Default)', swatches: ['#0a0b0b', '#1d2023', '#95bcb6', '#9fc08b', '#e8e6e3'] },
  { id: 'fuji-morning' as const, name: 'Fuji Morning (Light)', swatches: ['#F4EAE2', '#ECC8B8', '#C0B7BE', '#7989A7', '#3E5079'] },
  { id: 'fuji-dusk' as const, name: 'Fuji Dusk (Dark)', swatches: ['#171E2E', '#20293E', '#3E5079', '#7989A7', '#ECC8B8'] },
  { id: 'obsidian' as const, name: 'Obsidian', swatches: ['#0d1015', '#141923', '#58a6ff'] },
  { id: 'zen' as const, name: 'Zen Matte', swatches: ['#0a0a0b', '#131316', '#4ade80'] },
];

function applyTheme(t: typeof theme.value) {
  theme.value = t;
  document.documentElement.dataset.theme = t;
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

function closeTab(paneId: string, tabId: string) {
  const pane = findLeaf(layoutRoot.value, paneId);
  if (!pane) return;
  const idx = pane.tabs.findIndex((t) => t.id === tabId);
  if (idx === -1) return;
  pane.tabs.splice(idx, 1);
  const leaves = collectLeaves(layoutRoot.value);
  if (pane.tabs.length === 0) {
    if (leaves.length > 1) {
      layoutRoot.value = removeLeaf(layoutRoot.value, paneId);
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
    const newLeaf: LayoutNode = { type: 'leaf', id: 'p' + seq++, activeTabId: tab.id, tabs: [tab] };
    const dir = zone === 'left' || zone === 'right' ? 'row' : 'col';
    const first = zone === 'left' || zone === 'top' ? newLeaf : targetPane;
    const second = zone === 'left' || zone === 'top' ? targetPane : newLeaf;
    layoutRoot.value = replaceNode(layoutRoot.value, targetPaneId, {
      type: 'split', id: 'sp' + seq++, dir, ratio: 0.5, a: first, b: second,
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
    availableModels.value = res.models;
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
  const [sRes, rRes, pRes, fRes, gRes, skRes, mcpRes, crRes, jRes, apRes] = await Promise.all([
    api.listSessions(),
    api.listRoles(),
    api.providers(),
    api.workspaceFiles(),
    api.workspaceGit(),
    api.listSkills(),
    api.listMCP(),
    api.listCrons(),
    api.listSubagents(),
    api.listApprovals(),
  ]);
  sessions.value = sRes.sessions;
  roles.value = rRes.roles;
  providers.value = pRes.providers;
  files.value = fRes.files;
  gitChanges.value = gRes.changes;
  skills.value = skRes.skills;
  mcpServers.value = mcpRes.servers;
  crons.value = crRes.crons;
  jobs.value = jRes.jobs;
  pendingApprovals.value = apRes.approvals;

  if (sessions.value.length === 0) {
    const created = await api.createSession('Новая сессия');
    sessions.value = [created];
  }
  await openChatTab(sessions.value[0]);
  refreshModels(false).catch(() => {});
}

async function openChatTab(s: Session) {
  openTab({ id: 'chat:' + s.id, kind: 'chat', title: s.title, sessionId: s.id });
  activeBranchSessionId.value = s.id;
  const [mRes, cRes] = await Promise.all([api.listMessages(s.id), api.sessionContext(s.id)]);
  messagesBySession.value[s.id] = mRes.messages;
  contextBySession.value[s.id] = cRes;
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
  await api.switchBranch(activeBranchSessionId.value, headId);
  activeBranchHead.value = headId;
  contextBySession.value[activeBranchSessionId.value] = await api.sessionContext(activeBranchSessionId.value);
  branchesOpen.value = false;
}

async function openContextTab(sessionId: string) {
  openTab({ id: 'ctx:' + sessionId, kind: 'context', title: 'Контекст', sessionId });
  contextBySession.value[sessionId] = await api.sessionContext(sessionId);
}

async function compactSession(sessionId: string) {
  await api.compactSession(sessionId);
  const [mRes, cRes] = await Promise.all([api.listMessages(sessionId), api.sessionContext(sessionId)]);
  messagesBySession.value[sessionId] = mRes.messages;
  contextBySession.value[sessionId] = cRes;
}

async function resolveApproval(id: string, allow: boolean) {
  await api.resolveApproval(id, allow);
  pendingApprovals.value = pendingApprovals.value.filter((a) => a.id !== id);
}

async function saveProviderKeys() {
  if (opencodeKey.value.trim()) {
    await api.saveSetting('opencode_go_api_key', opencodeKey.value.trim());
    opencodeKey.value = '';
  }
  if (codexToken.value.trim()) {
    await api.saveSetting('codex_access_token', codexToken.value.trim());
    codexToken.value = '';
  }
  providers.value = (await api.providers()).providers;
  await refreshModels(true);
  providerStatusMsg.value = `Сохранено · найдено моделей: ${availableModels.value.length}`;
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

async function spawnSubagent() {
  if (!newSubagentPrompt.value.trim()) return;
  const j = await api.spawnSubagent('subagent', newSubagentPrompt.value.trim());
  jobs.value.unshift(j);
  newSubagentPrompt.value = '';
}

async function createNewChat() {
  const s = await api.createSession('Сессия #' + (sessions.value.length + 1));
  sessions.value.unshift(s);
  await openChatTab(s);
}

async function sendMessage(sessionId: string, text: string) {
  const { provider, model } = parseModelKey(selectedModelKey.value);
  const tmpId = 'tmp_' + Date.now();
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
  streamingBySession.value[sessionId] = { active: true, model, thinking: '', content: '' };

  try {
    const res = await api.sendMessage(sessionId, text, model, provider);
    streamingBySession.value[sessionId] = { active: false, model: '', thinking: '', content: '' };
    const list = (messagesBySession.value[sessionId] || []).filter((m) => m.id !== tmpId);
    messagesBySession.value[sessionId] = [...list, res.user_message, res.assistant_message];
    contextBySession.value[sessionId] = await api.sessionContext(sessionId);
  } catch (err) {
    streamingBySession.value[sessionId] = { active: false, model: '', thinking: '', content: '' };
    const list = messagesBySession.value[sessionId] || [];
    messagesBySession.value[sessionId] = [
      ...list,
      {
        id: 'err_' + Date.now(),
        session_id: sessionId,
        parent_id: tmpId,
        author: 'assistant',
        model,
        content: 'Ошибка отправки: ' + String(err),
        created_at: new Date().toISOString(),
      },
    ];
  }
}

async function openCodeTab(path: string) {
  openTab({ id: 'code:' + path, kind: 'code', title: path.split('/').pop() || path, filePath: path });
  const res = await api.workspaceFile(path);
  fileContents.value[path] = res.content;
}

async function openDiffTab(path: string) {
  openTab({ id: 'diff:' + path, kind: 'diff', title: 'Diff · ' + (path.split('/').pop() || path), filePath: path });
  const res = await api.workspaceDiff(path);
  fileDiffs.value[path] = res.diff;
}

async function openFullDiffTab() {
  openTab({ id: 'full-diff', kind: 'full-diff', title: 'Full Diff' });
  const res = await api.workspaceDiff();
  fullDiffText.value = res.diff;
}

function openTermTab() {
  const n = termSeq++;
  openTab({ id: 'term:' + n, kind: 'terminal', title: 'Terminal #' + n });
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

async function addRole() {
  if (!newRoleName.value.trim() || !newRoleModel.value.trim()) return;
  const created = await api.createRole({
    name: newRoleName.value.trim(),
    provider: newRoleProvider.value,
    model: newRoleModel.value.trim(),
    system_prompt: '',
  });
  roles.value.push(created);
  newRoleName.value = '';
  newRoleModel.value = '';
}

async function removeRole(id: string) {
  await api.deleteRole(id);
  roles.value = roles.value.filter((r) => r.id !== id);
}

function startLeftResize(e: PointerEvent) {
  e.preventDefault();
  const startX = e.clientX;
  const startW = leftWidth.value;
  document.body.classList.add('resizing-x');
  const onMove = (ev: PointerEvent) => {
    leftWidth.value = Math.max(150, Math.min(520, startW + (ev.clientX - startX)));
  };
  const onUp = () => {
    document.body.classList.remove('resizing-x');
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
  };
  window.addEventListener('pointermove', onMove);
  window.addEventListener('pointerup', onUp);
}

let stopWS: (() => void) | null = null;
const onKeydown = (e: KeyboardEvent) => {
  if (e.altKey && e.key.toLowerCase() === 'b') {
    e.preventDefault();
    branchesOpen.value = !branchesOpen.value;
  }
};

onMounted(() => {
  applyTheme(theme.value);
  window.addEventListener('keydown', onKeydown);
  loadBootstrap().catch((err) => termLines.value.push('bootstrap error: ' + String(err)));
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
      const cur = streamingBySession.value[ev.session_id] || { active: true, model: ev.model || '', thinking: '', content: '' };
      streamingBySession.value[ev.session_id] = {
        ...cur,
        active: true,
        model: ev.model || cur.model,
        content: cur.content + ev.delta,
      };
    } else if (ev.type === 'approval_requested' && ev.approval) {
      pendingApprovals.value = [...pendingApprovals.value, ev.approval];
    } else if (ev.type === 'approval_resolved' && ev.id) {
      pendingApprovals.value = pendingApprovals.value.filter((a) => a.id !== ev.id);
    } else if (ev.type === 'job_updated' && ev.job) {
      const idx = jobs.value.findIndex((j) => j.id === ev.job!.id);
      if (idx === -1) jobs.value.unshift(ev.job);
      else jobs.value[idx] = ev.job;
    }
  });
});

onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown);
  stopWS?.();
});

const gridCols = computed(() =>
  leftOpen.value ? `44px ${leftWidth.value}px 1px minmax(320px, 1fr)` : '44px minmax(320px, 1fr)',
);
</script>

<template>
  <div class="app" :data-theme="theme">
    <header class="topbar">
      <div class="tb-left">
        <button type="button" class="icon-btn" :class="{ active: leftOpen }" title="Левая панель" @click="leftOpen = !leftOpen">
          <svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><rect x="3" y="3" width="18" height="18" rx="2"/><line x1="9" y1="3" x2="9" y2="21"/></svg>
        </button>
        <span class="branch-pill mono"><strong>cathedral</strong></span>
      </div>
      <div class="tb-center" />
      <div class="tb-right">
        <button type="button" class="btn" style="height:26px;font-size:11.5px" @click="openBranchesModal">Ветки</button>
        <button type="button" class="btn" style="height:26px;font-size:11.5px" @click="openTermTab">Терминал</button>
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
            <span v-if="gitChanges.length" class="act-badge mono">{{ gitChanges.length }}</span>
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
            <button v-if="leftTab === 'chats'" type="button" class="btn" style="height:22px;padding:0 7px;font-size:11px" @click="createNewChat">+ Новый</button>
          </div>
          <div class="pane-scroll">
            <template v-if="leftTab === 'chats'">
              <button v-for="s in sessions" :key="s.id" type="button" class="list-item" @click="openChatTab(s)">
                <span class="item-left"><span class="dot accent" /><span class="item-label">{{ s.title }}</span></span>
              </button>
            </template>
            <template v-else-if="leftTab === 'files'">
              <button v-for="f in files" :key="f" type="button" class="list-item" @click="openCodeTab(f)">
                <span class="item-left"><span class="item-label mono">{{ f }}</span></span>
              </button>
            </template>
            <template v-else-if="leftTab === 'git'">
              <div style="padding:2px 2px 10px">
                <button type="button" class="btn btn-primary" style="width:100%;justify-content:center" @click="openFullDiffTab">View Full Diff ({{ gitChanges.length }})</button>
              </div>
              <button v-for="c in gitChanges" :key="c.path" type="button" class="list-item" @click="openDiffTab(c.path)">
                <span class="item-left"><span class="mono git-m">{{ c.status }}</span><span class="item-label mono">{{ c.path }}</span></span>
              </button>
            </template>
            <template v-else>
              <div class="sec-row"><span>Сабагенты</span><span class="mono">{{ jobs.length }}</span></div>
              <div style="display:flex;gap:4px;padding:0 4px 8px">
                <input v-model="newSubagentPrompt" placeholder="Задача сабагенту..." class="model-select" style="flex:1;min-width:0" @keydown.enter="spawnSubagent" />
                <button type="button" class="btn btn-primary" style="height:24px;padding:0 7px" @click="spawnSubagent">+</button>
              </div>
              <div v-for="j in jobs" :key="j.id" class="list-item">
                <span class="item-left"><span class="dot" :class="{ warn: j.status === 'running' }" /><span class="item-label mono">{{ j.title }}</span></span>
                <span class="item-meta mono">{{ j.status }}</span>
              </div>
              <div class="sec-row" style="margin-top:8px"><span>Кроны</span><span class="mono">{{ crons.length }}</span></div>
              <div style="display:flex;flex-direction:column;gap:4px;padding:0 4px 8px">
                <input v-model="newCronName" placeholder="Имя крона" class="model-select" />
                <input v-model="newCronSched" placeholder="0 3 * * *" class="model-select mono" />
                <div style="display:flex;gap:4px">
                  <input v-model="newCronPrompt" placeholder="Промпт..." class="model-select" style="flex:1;min-width:0" />
                  <button type="button" class="btn" style="height:24px;padding:0 7px" @click="addCron">+</button>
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
          :file-contents="fileContents"
          :file-diffs="fileDiffs"
          :full-diff-text="fullDiffText"
          :selected-model-key="selectedModelKey"
          :models="availableModels"
          :term-lines="termLines"
          :drag-tab="dragTab"
          @select-tab="(p, t) => { const leaf = findLeaf(layoutRoot, p); if (leaf) { leaf.activeTabId = t; activePaneId = p; } }"
          @close-tab="closeTab"
          @drag-start="(p, t) => (dragTab = { fromPaneId: p, tabId: t })"
          @drag-end="dragTab = null"
          @drop-tab="onDropTab"
          @resize-split="onResizeSplit"
          @send-message="sendMessage"
          @update-model="(k) => (selectedModelKey = k)"
          @open-context="openContextTab"
          @compact-session="compactSession"
          @resolve-approval="resolveApproval"
          @open-code="openCodeTab"
          @open-diff="openDiffTab"
          @open-branches="openBranchesModal"
          @term-cmd="(c) => termLines.push('$ ' + c)"
        />
      </div>
    </div>

    <!-- Settings Overlay -->
    <div v-if="settingsOpen" class="modal-backdrop" @click.self="settingsOpen = false">
      <div class="modal" style="display:block">
        <div class="modal-head">
          <div class="tab-row">
            <button type="button" class="tab-btn" :class="{ active: settingsTab === 'sync' }" @click="settingsTab = 'sync'; refreshExport()">Export / Import</button>
            <button type="button" class="tab-btn" :class="{ active: settingsTab === 'providers' }" @click="settingsTab = 'providers'">Провайдеры</button>
            <button type="button" class="tab-btn" :class="{ active: settingsTab === 'roles' }" @click="settingsTab = 'roles'">Роли</button>
            <button type="button" class="tab-btn" :class="{ active: settingsTab === 'skills' }" @click="settingsTab = 'skills'">Skills &amp; MCP</button>
            <button type="button" class="tab-btn" :class="{ active: settingsTab === 'theme' }" @click="settingsTab = 'theme'">Палитра</button>
          </div>
          <button type="button" class="icon-btn" @click="settingsOpen = false">✕</button>
        </div>
        <div class="modal-body">
          <template v-if="settingsTab === 'sync'">
            <label style="display:flex;align-items:center;gap:8px;font-size:12px">
              <input v-model="includeSecrets" type="checkbox" @change="refreshExport" />
              <span>Включить API-ключи и OAuth-токены</span>
            </label>
            <textarea v-model="syncBundle" rows="4" spellcheck="false" />
            <div style="display:flex;align-items:center;gap:8px">
              <button type="button" class="btn btn-primary" @click="applyImport">Импортировать</button>
              <span style="font-size:12px;color:var(--ok)">{{ syncStatus }}</span>
            </div>
          </template>
          <template v-else-if="settingsTab === 'providers'">
            <table class="kv mono">
              <tr v-for="p in providers" :key="p.id">
                <td>{{ p.name }}</td>
                <td :style="{ color: p.configured ? 'var(--ok)' : 'var(--text-dim)' }">{{ p.configured ? 'ready' : 'not configured' }}</td>
              </tr>
            </table>
            <div style="display:flex;flex-direction:column;gap:6px;margin-top:6px">
              <input v-model="opencodeKey" type="password" placeholder="OpenCode Go API Key" class="model-select" />
              <input v-model="codexToken" type="password" placeholder="OpenAI Codex OAuth Access Token" class="model-select" />
              <div style="display:flex;align-items:center;gap:8px">
                <button type="button" class="btn btn-primary" @click="saveProviderKeys">Сохранить ключи</button>
                <button type="button" class="btn" :disabled="modelsLoading" @click="refreshModels(true)">
                  {{ modelsLoading ? 'Загрузка…' : '↻ Обновить модели' }}
                </button>
                <span style="font-size:12px;color:var(--ok)">{{ providerStatusMsg }}</span>
              </div>
              <div v-if="Object.keys(modelErrors).length" class="mono" style="font-size:11px;color:var(--err)">
                <div v-for="(err, prov) in modelErrors" :key="prov">{{ prov }}: {{ err }}</div>
              </div>
            </div>
          </template>
          <template v-else-if="settingsTab === 'skills'">
            <div class="sec-row"><span>Найденные SKILL.md</span><span class="mono">{{ skills.length }}</span></div>
            <div v-if="!skills.length" style="font-size:12px;color:var(--text-muted)">Положи скиллы в <code>.cathedral/skills/*/SKILL.md</code> или <code>~/.agents/skills/</code>.</div>
            <table v-else class="kv mono">
              <tr v-for="sk in skills" :key="sk.name"><td>{{ sk.name }}</td><td>{{ sk.description.slice(0, 42) }}</td></tr>
            </table>
            <div class="sec-row" style="margin-top:8px"><span>MCP-серверы</span><span class="mono">{{ mcpServers.length }}</span></div>
            <div v-if="!mcpServers.length" style="font-size:12px;color:var(--text-muted)">MCP-серверы пока не добавлены.</div>
            <table v-else class="kv mono">
              <tr v-for="m in mcpServers" :key="m.id"><td>{{ m.name }}</td><td>{{ m.command || m.url }}</td></tr>
            </table>
          </template>
          <template v-else-if="settingsTab === 'roles'">
            <div style="display:flex;gap:6px">
              <input v-model="newRoleName" placeholder="Имя роли (напр. smol)" class="model-select" style="flex:1" />
              <select v-model="newRoleProvider" class="model-select">
                <option value="opencode-go">opencode-go</option>
                <option value="openai-codex">openai-codex</option>
                <option value="agy-acp">agy-acp</option>
                <option value="fake">fake</option>
              </select>
              <input v-model="newRoleModel" placeholder="Модель" class="model-select" style="flex:1" />
              <button type="button" class="btn btn-primary" @click="addRole">+</button>
            </div>
            <div v-if="!roles.length" style="color:var(--text-muted);font-size:12px">Ролей пока нет (пусто по умолчанию).</div>
            <table v-else class="kv mono">
              <tr v-for="r in roles" :key="r.id">
                <td>{{ r.name }} ({{ r.provider }} · {{ r.model }})</td>
                <td><button type="button" class="btn" style="height:22px" @click="removeRole(r.id)">Удалить</button></td>
              </tr>
            </table>
          </template>
          <template v-else>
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

    <!-- Branches Overlay (Alt+B) -->
    <div v-if="branchesOpen" class="modal-backdrop" @click.self="branchesOpen = false">
      <div class="modal" style="display:block">
        <div class="modal-head">
          <strong>Ветки диалога (Alt+B)</strong>
          <button type="button" class="icon-btn" @click="branchesOpen = false">✕</button>
        </div>
        <div class="modal-body">
          <div v-if="!branchNodes.length" style="font-size:12px;color:var(--text-muted)">В этой сессии пока нет узлов.</div>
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
  background: rgba(15, 20, 32, 0.55);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 50;
}
</style>
