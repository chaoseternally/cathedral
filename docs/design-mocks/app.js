(() => {
  'use strict';

  const MODELS = [
    { id: 'codex-5.3', label: 'codex-5.3' },
    { id: 'ds4.1-flash', label: 'ds4.1-flash' },
    { id: 'gemini-3-pro', label: 'gemini-3-pro' },
  ];

  const THEMES = [
    { id: 'blooming-dark', name: 'Blooming Dark (Default)', swatches: ['#0a0b0b', '#1d2023', '#95bcb6', '#9fc08b', '#d68c8c'] },
    { id: 'fuji-morning', name: 'Fuji Morning (Light)', swatches: ['#F4EAE2', '#ECC8B8', '#C0B7BE', '#7989A7', '#3E5079'] },
    { id: 'fuji-dusk', name: 'Fuji Dusk (Dark)', swatches: ['#171E2E', '#20293E', '#3E5079', '#7989A7', '#ECC8B8'] },
    { id: 'obsidian', name: 'Obsidian', swatches: ['#0d1015', '#141923', '#58a6ff'] },
  ];

  const FILES = [
    {
      path: 'packages/core/src/Engine.fl', git: 'M', stats: '+3 -2',
      diff: [
        { ln: 41, t: 'ctx', s: ' ', code: 'run_turn : SessionId -> Prompt ->{Provider, Storage} TurnResult' },
        { ln: 42, t: 'ctx', s: ' ', code: 'let run_turn session_id prompt =' },
        { ln: 43, t: 'del', s: '-', code: '  let ctx = Storage.load_linear session_id' },
        { ln: 44, t: 'del', s: '-', code: '  Provider.complete ctx prompt' },
        { ln: 45, t: 'add', s: '+', code: '  let branch = Storage.load_active_branch session_id' },
        { ln: 46, t: 'add', s: '+', code: '  let stream = Provider.stream branch prompt' },
        { ln: 47, t: 'add', s: '+', code: '  Storage.append_node session_id branch.head_id stream' },
      ],
      code: [
        'module Cathedral.Engine exposing (run_turn)',
        '',
        'import Cathedral.Contract exposing (SessionId, Prompt, TurnResult)',
        'import Cathedral.Storage as Storage',
        'import Cathedral.Provider as Provider',
        '',
        'run_turn : SessionId -> Prompt ->{Provider, Storage} TurnResult',
        'let run_turn session_id prompt =',
        '  let branch = Storage.load_active_branch session_id',
        '  let stream = Provider.stream branch prompt',
        '  Storage.append_node session_id branch.head_id stream',
      ],
    },
    {
      path: 'packages/contract/src/Events.fl', git: 'A', stats: '+12 -0',
      diff: [
        { ln: 1, t: 'add', s: '+', code: 'module Cathedral.Contract.Events exposing (WsEvent)' },
        { ln: 2, t: 'add', s: '+', code: '' },
        { ln: 3, t: 'add', s: '+', code: 'type WsEvent =' },
        { ln: 4, t: 'add', s: '+', code: '  | TokenDelta { session_id : String; text : String }' },
        { ln: 5, t: 'add', s: '+', code: '  | ToolFinished { call_id : String; ok : Bool }' },
        { ln: 6, t: 'add', s: '+', code: '  | ApprovalRequested { call_id : String; cmd : String }' },
      ],
      code: [
        'module Cathedral.Contract.Events exposing (WsEvent)',
        '',
        'type WsEvent =',
        '  | TokenDelta { session_id : String; text : String }',
        '  | ToolFinished { call_id : String; ok : Bool }',
        '  | ApprovalRequested { call_id : String; cmd : String }',
      ],
    },
    {
      path: 'packages/core/src/Providers/AgyAcp.fl', git: 'A', stats: '+18 -0',
      diff: [
        { ln: 1, t: 'add', s: '+', code: 'module Cathedral.Providers.AgyAcp exposing (connect)' },
        { ln: 2, t: 'add', s: '+', code: '' },
        { ln: 3, t: 'add', s: '+', code: 'connect : Unit ->{Host.Process} AcpClient' },
        { ln: 4, t: 'add', s: '+', code: 'let connect () = Host.Process.spawn "agy" ["acp"]' },
      ],
      code: [
        'module Cathedral.Providers.AgyAcp exposing (connect)',
        '',
        'connect : Unit ->{Host.Process} AcpClient',
        'let connect () = Host.Process.spawn "agy" ["acp"]',
      ],
    },
    {
      path: 'flake.nix', git: 'M', stats: '+1 -0',
      diff: [
        { ln: 42, t: 'ctx', s: ' ', code: '  just' },
        { ln: 43, t: 'ctx', s: ' ', code: '  jq' },
        { ln: 44, t: 'ctx', s: ' ', code: '  curl' },
        { ln: 45, t: 'add', s: '+', code: '  hurl' },
      ],
      code: [
        '{',
        '  description = "Cathedral — lightweight AI agent harness";',
        '  inputs.flick.url = "git+file:///home/chaos/gits/flick-lang";',
        '  inputs.nixpkgs.follows = "flick/nixpkgs";',
        '}',
      ],
    },
    {
      path: 'docs/ARCHITECTURE.md', git: '', stats: '',
      diff: [],
      code: ['# Cathedral — Архитектура', '', 'Ядро на Flick (flick/go), SQLite, HTTP + WebSocket, Vue 3 ADE.'],
    },
    {
      path: 'packages/ui/src/App.vue', git: '', stats: '',
      diff: [],
      code: ['<script setup lang="ts">', 'import Workspace from "./Workspace.vue";', '</script>', '<template><Workspace /></template>'],
    },
  ];

  let nextNodeSeq = 2;
  let nextTermSeq = 1;

  const state = {
    theme: 'blooming-dark',
    workspace: 'cathedral',
    leftOpen: true,
    leftWidth: 245,
    leftTab: 'chats',     // 'chats' | 'files' | 'git' | 'jobs'
    settingsTab: 'sync',
    includeSecrets: false,
    selectedModel: 'codex-5.3',
    activePaneId: 'p1',
    activeBranchId: 'b2',
    approvalState: 'pending',
    collapsedDiffs: {},   // filePath -> bool (for View Full Diff)
    dragTab: null,        // { tabId, fromPaneId }
    sessions: [
      {
        id: 's1',
        title: 'Стриминг веток и SQLite WAL',
        tokens: '14.2k',
        messages: [
          { who: 'user', author: 'Ты', time: '04:58', text: 'Переведи <code>Engine.fl</code> с линейной истории на загрузку активной ветки и прогони <code>just check</code>.' },
          {
            who: 'assistant', author: 'Cathedral', model: 'codex-5.3', time: '04:58',
            text: 'Обновил <code>packages/core/src/Engine.fl</code> (+3 / -2): теперь ход загружает активную ветку из SQLite и дописывает новый узел с <code>parent_id = branch.head_id</code>.',
            tool: { name: 'edit · packages/core/src/Engine.fl', meta: '18ms', out: 'Updated run_turn (+3 / -2 lines)' },
            hasApproval: true,
          },
        ],
      },
      {
        id: 's2',
        title: 'Адаптер agy acp (stdio JSON-RPC)',
        tokens: '6.8k',
        messages: [
          { who: 'user', author: 'Ты', time: '03:40', text: 'Проверь handshake с <code>agy acp</code> и обработку streaming delta.' },
          { who: 'assistant', author: 'Cathedral', model: 'gemini-3-pro', time: '03:41', text: 'Инициализация проходит за 120ms, события <code>session/update</code> маппятся напрямую в WS-контракт.' },
        ],
      },
    ],
    branches: [
      { id: 'b1', parent: null, title: '#1 · Базовый Engine.fl', tok: '2.4k' },
      { id: 'b2', parent: 'b1', title: '#2 · Ветвление + SQLite WAL', tok: '14.2k' },
      { id: 'b3', parent: 'b1', title: '#3 · Альтернатива с in-memory кэшем', tok: '5.1k' },
    ],
    jobs: [
      { id: 'j1', title: 'subagent: go-ffi-sqlite', status: 'ok', meta: 'running · 14s' },
      { id: 'j2', title: 'cron: nightly-smoke', status: 'warn', meta: '03:00' },
    ],
    termLines: [
      '$ just check',
      'flick fmt --check ... ok (42ms)',
      'flick check --warnings-as-errors ... ok (118ms)',
      'flick test ... 14 passed',
    ],
    layoutRoot: {
      type: 'leaf',
      id: 'p1',
      activeTabId: 'chat:s1',
      tabs: [
        { id: 'chat:s1', kind: 'chat', title: 'Стриминг веток и SQLite WAL', sessionId: 's1' },
      ],
    },
  };

  const ICONS = {
    sidebarL: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><rect x="3" y="3" width="18" height="18" rx="2"/><line x1="9" y1="3" x2="9" y2="21"/></svg>',
    term: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg>',
    gear: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.604.852.997 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>',
    branch: '<svg class="ico-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>',
    git: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>',
    chat: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>',
    files: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>',
    jobs: '<svg class="ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><circle cx="12" cy="12" r="9"/><polyline points="12 7 12 12 15 14"/></svg>',
    file: '<svg class="ico-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>',
    send: '<svg class="ico-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75"><line x1="22" y1="2" x2="11" y2="13"/><polygon points="22 2 15 22 11 13 2 9 22 2"/></svg>',
  };

  const appEl = document.getElementById('app');
  const settingsModal = document.getElementById('settingsModal');
  const settingsTabs = document.getElementById('settingsTabs');
  const settingsBody = document.getElementById('settingsBody');
  const btnCloseSettings = document.getElementById('btnCloseSettings');
  const branchesModal = document.getElementById('branchesModal');
  const branchesBody = document.getElementById('branchesBody');
  const btnCloseBranches = document.getElementById('btnCloseBranches');

  const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  const getFile = (path) => FILES.find((f) => f.path === path) || FILES[0];
  const getSession = (id) => state.sessions.find((s) => s.id === id) || state.sessions[0];

  /* ---------- Recursive Split-Tree Algebra ---------- */
  function collectLeaves(node, out = []) {
    if (node.type === 'leaf') out.push(node);
    else { collectLeaves(node.a, out); collectLeaves(node.b, out); }
    return out;
  }

  function findLeaf(node, id) {
    if (node.type === 'leaf') return node.id === id ? node : null;
    return findLeaf(node.a, id) || findLeaf(node.b, id);
  }

  function findSplit(node, id) {
    if (node.type === 'leaf') return null;
    if (node.id === id) return node;
    return findSplit(node.a, id) || findSplit(node.b, id);
  }

  function replaceNode(root, targetId, replacement) {
    if (root.id === targetId) return replacement;
    if (root.type === 'leaf') return root;
    return {
      ...root,
      a: replaceNode(root.a, targetId, replacement),
      b: replaceNode(root.b, targetId, replacement),
    };
  }

  function removeLeaf(root, leafId) {
    if (root.type === 'leaf') return root;
    if (root.a.type === 'leaf' && root.a.id === leafId) return root.b;
    if (root.b.type === 'leaf' && root.b.id === leafId) return root.a;
    return {
      ...root,
      a: removeLeaf(root.a, leafId),
      b: removeLeaf(root.b, leafId),
    };
  }

  function openTab(tabSpec, targetPaneId) {
    const leaves = collectLeaves(state.layoutRoot);
    for (const p of leaves) {
      const existing = p.tabs.find((t) => t.id === tabSpec.id);
      if (existing) {
        p.activeTabId = existing.id;
        state.activePaneId = p.id;
        renderApp();
        return;
      }
    }
    const pane = findLeaf(state.layoutRoot, targetPaneId || state.activePaneId) || leaves[0];
    pane.tabs.push(tabSpec);
    pane.activeTabId = tabSpec.id;
    state.activePaneId = pane.id;
    renderApp();
  }

  function closeTab(paneId, tabId) {
    const pane = findLeaf(state.layoutRoot, paneId);
    if (!pane) return;
    const tIdx = pane.tabs.findIndex((t) => t.id === tabId);
    if (tIdx === -1) return;
    pane.tabs.splice(tIdx, 1);

    const leaves = collectLeaves(state.layoutRoot);
    if (pane.tabs.length === 0) {
      if (leaves.length > 1) {
        state.layoutRoot = removeLeaf(state.layoutRoot, paneId);
        const rem = collectLeaves(state.layoutRoot);
        state.activePaneId = rem[0].id;
      } else {
        pane.activeTabId = null;
      }
    } else if (pane.activeTabId === tabId) {
      pane.activeTabId = pane.tabs[Math.max(0, tIdx - 1)].id;
    }
    renderApp();
  }

  function moveOrSplitTab(fromPaneId, tabId, targetPaneId, zone) {
    const fromPane = findLeaf(state.layoutRoot, fromPaneId);
    const targetPane = findLeaf(state.layoutRoot, targetPaneId);
    if (!fromPane || !targetPane) return;
    const tIdx = fromPane.tabs.findIndex((t) => t.id === tabId);
    if (tIdx === -1) return;

    if (fromPaneId === targetPaneId && fromPane.tabs.length === 1) return;

    const [tab] = fromPane.tabs.splice(tIdx, 1);
    if (fromPane.activeTabId === tab.id) {
      fromPane.activeTabId = fromPane.tabs[Math.max(0, tIdx - 1)]?.id || null;
    }

    if (zone === 'center') {
      targetPane.tabs.push(tab);
      targetPane.activeTabId = tab.id;
      state.activePaneId = targetPane.id;
    } else {
      const newLeaf = {
        type: 'leaf',
        id: 'p' + nextNodeSeq++,
        activeTabId: tab.id,
        tabs: [tab],
      };
      const dir = (zone === 'left' || zone === 'right') ? 'row' : 'col';
      const first = (zone === 'left' || zone === 'top') ? newLeaf : targetPane;
      const second = (zone === 'left' || zone === 'top') ? targetPane : newLeaf;
      const splitNode = {
        type: 'split',
        id: 'sp' + nextNodeSeq++,
        dir,
        ratio: 0.5,
        a: first,
        b: second,
      };
      state.layoutRoot = replaceNode(state.layoutRoot, targetPaneId, splitNode);
      state.activePaneId = newLeaf.id;
    }

    if (fromPane.tabs.length === 0 && collectLeaves(state.layoutRoot).length > 1) {
      state.layoutRoot = removeLeaf(state.layoutRoot, fromPaneId);
    }

    renderApp();
  }

  /* ---------- Renderers ---------- */
  function renderActivityBar() {
    const gitCount = FILES.filter((f) => f.git).length;
    const isAct = (id) => state.leftOpen && state.leftTab === id;
    return `
      <nav class="activity-bar" aria-label="Навигация">
        <div class="act-group">
          <button type="button" class="act-btn ${isAct('chats') ? 'active' : ''}" data-act="chats" title="Чаты">${ICONS.chat}</button>
          <button type="button" class="act-btn ${isAct('files') ? 'active' : ''}" data-act="files" title="Файлы">${ICONS.files}</button>
          <button type="button" class="act-btn ${isAct('git') ? 'active' : ''}" data-act="git" title="Git">
            ${ICONS.git}
            ${gitCount ? `<span class="act-badge mono">${gitCount}</span>` : ''}
          </button>
          <button type="button" class="act-btn ${isAct('jobs') ? 'active' : ''}" data-act="jobs" title="Задачи и кроны">${ICONS.jobs}</button>
        </div>
        <div class="act-group">
          <button type="button" class="act-btn" id="btnSettings" title="Настройки">${ICONS.gear}</button>
        </div>
      </nav>
    `;
  }

  function renderLeftPane() {
    const titles = { chats: 'Чаты', files: 'Файлы', git: 'Git', jobs: 'Задачи' };
    let content = '';

    if (state.leftTab === 'chats') {
      content = `
        ${state.sessions.map((s) => `
          <button type="button" class="list-item" data-open-chat="${s.id}">
            <span class="item-left"><span class="dot accent"></span><span class="item-label">${esc(s.title)}</span></span>
            <span class="item-meta mono">${s.tokens}</span>
          </button>
        `).join('')}
      `;
    } else if (state.leftTab === 'files') {
      content = `
        ${FILES.map((f) => `
          <button type="button" class="list-item" data-open-code="${f.path}">
            <span class="item-left">${ICONS.file}<span class="item-label mono">${f.path}</span></span>
            ${f.git ? `<span class="item-meta mono ${f.git === 'M' ? 'git-m' : 'git-a'}">${f.git}</span>` : ''}
          </button>
        `).join('')}
      `;
    } else if (state.leftTab === 'git') {
      const changed = FILES.filter((f) => f.git);
      content = `
        <div style="padding:2px 2px 10px;">
          <button type="button" class="btn btn-primary" id="btnFullDiff" style="width:100%;justify-content:center;">View Full Diff (${changed.length})</button>
        </div>
        <div class="sec-row"><span>Изменённые файлы</span><span class="mono">${changed.length}</span></div>
        ${changed.map((f) => `
          <button type="button" class="list-item" data-open-diff="${f.path}">
            <span class="item-left">
              <span class="mono ${f.git === 'M' ? 'git-m' : 'git-a'}">${f.git}</span>
              <span class="item-label mono">${f.path.split('/').pop()}</span>
            </span>
            <span class="item-meta mono">${f.stats}</span>
          </button>
        `).join('')}
        <div class="sec-row" style="margin-top:8px;"><span>Коммиты</span></div>
        <div class="list-item"><span class="item-label">feat: flake.nix + architecture</span><span class="item-meta mono">2m</span></div>
        <div class="list-item"><span class="item-label">chore: init cathedral repo</span><span class="item-meta mono">1h</span></div>
      `;
    } else {
      content = `
        <div class="sec-row"><span>Сабагенты и кроны</span><span class="mono">${state.jobs.length}</span></div>
        ${state.jobs.map((j) => `
          <div class="list-item">
            <span class="item-left"><span class="dot ${j.status}"></span><span class="item-label mono">${j.title}</span></span>
            <span class="item-meta mono">${j.meta}</span>
          </div>
        `).join('')}
      `;
    }

    return `
      <aside class="pane b-r">
        <div class="pane-head">
          <strong style="color:var(--text);font-weight:600;">${titles[state.leftTab]}</strong>
          ${state.leftTab === 'chats' ? '<button type="button" class="btn" id="btnNewChat" style="height:22px;padding:0 7px;font-size:11px;">+ Новый</button>' : ''}
        </div>
        <div class="pane-scroll">${content}</div>
      </aside>
    `;
  }

  function renderApproval() {
    const cmd = 'bwrap --ro-bind / / --dev /dev --tmpfs /tmp just check';
    if (state.approvalState === 'ok') {
      return `<div class="approval ok"><div class="tb-left" style="justify-content:space-between"><strong>Выполнено в песочнице</strong><span class="mono" style="color:var(--ok)">exit 0</span></div><div class="approval-cmd mono">${cmd}</div></div>`;
    }
    if (state.approvalState === 'err') {
      return `<div class="approval err"><div class="tb-left" style="justify-content:space-between"><strong>Запуск отклонён</strong><span class="mono" style="color:var(--err)">denied</span></div><div class="approval-cmd mono">${cmd}</div></div>`;
    }
    return `
      <div class="approval">
        <div class="tb-left" style="justify-content:space-between"><strong>Подтверди запуск команды</strong><span class="mono" style="color:var(--warn)">bwrap</span></div>
        <div class="approval-cmd mono">${cmd}</div>
        <div class="tb-left">
          <button type="button" class="btn btn-ok" data-approve="ok">Разрешить</button>
          <button type="button" class="btn btn-err" data-approve="err">Отклонить</button>
        </div>
      </div>
    `;
  }

  function renderTabBody(tab, paneId) {
    if (!tab) {
      return `<div style="flex:1;display:flex;align-items:center;justify-content:center;color:var(--text-dim);">Открой чат, файл или diff из левой панели</div>`;
    }

    if (tab.kind === 'chat') {
      const session = getSession(tab.sessionId);
      return `
        <div class="chat-scroll" data-chat-scroll="${paneId}">
          ${session.messages.length === 0 ? `
            <div class="msg" style="margin-top:48px;color:var(--text-muted);text-align:center;">Новая сессия в <strong>${state.workspace}</strong>. Напиши задачу ниже.</div>
          ` : session.messages.map((m) => `
            <article class="msg ${m.who === 'user' ? 'msg-user' : ''}">
              <div class="msg-meta">
                <strong>${m.author}${m.model ? ' · <span class="mono">' + m.model + '</span>' : ''}</strong>
                <span class="mono">${m.time}</span>
              </div>
              <div class="msg-body">${m.text}</div>
              ${m.tool ? `
                <div class="tool-card">
                  <div class="tool-head mono"><span>${m.tool.name}</span><span>${m.tool.meta}</span></div>
                  <pre class="tool-out mono">${esc(m.tool.out)}</pre>
                </div>
              ` : ''}
              ${m.hasApproval ? renderApproval() : ''}
            </article>
          `).join('')}
        </div>
        <div class="composer-wrap">
          <div class="composer-box">
            <div class="composer-top">
              <textarea class="composer-input" data-composer-input="${session.id}" rows="2" placeholder="Напиши задачу агенту (Enter — отправить, Shift+Enter — перенос)..."></textarea>
              <button type="button" class="btn btn-primary" data-send-session="${session.id}">${ICONS.send} <span>Отправить</span></button>
            </div>
            <div class="composer-bottom">
              <select class="model-select mono" data-model-select aria-label="Выбор модели">
                ${MODELS.map((m) => `<option value="${m.id}" ${m.id === state.selectedModel ? 'selected' : ''}>${m.label}</option>`).join('')}
              </select>
              <button type="button" class="ctx-btn mono" data-open-context="${session.id}" title="Открыть инспектор контекста">${session.tokens} / 128k tok</button>
            </div>
          </div>
        </div>
      `;
    }

    if (tab.kind === 'context') {
      const session = getSession(tab.sessionId);
      return `
        <div class="pane-scroll" style="max-width:68ch;margin:0 auto;width:100%;padding:20px;">
          <div class="sec-row"><strong style="color:var(--text);font-size:14px;">Контекст: ${esc(session.title)}</strong><span class="mono">${session.tokens} / 128k (11%)</span></div>
          <div class="ctx-bar">
            <div style="width:16%;background:var(--accent)"></div>
            <div style="width:22%;background:var(--warn)"></div>
            <div style="width:30%;background:var(--ok)"></div>
          </div>
          <table class="kv mono">
            <tr><td>System + SKILL.md</td><td>2,410 tok</td></tr>
            <tr><td>Tools + MCP schemas</td><td>3,180 tok</td></tr>
            <tr><td>История активной ветки</td><td>8,610 tok</td></tr>
          </table>
          <div style="margin-top:14px;display:flex;gap:8px;">
            <button type="button" class="btn" data-compact-session="${session.id}">Сжать контекст</button>
            <button type="button" class="btn" id="btnOpenBranchesFromCtx">${ICONS.branch} Ветки (Alt+B)</button>
          </div>
        </div>
      `;
    }

    if (tab.kind === 'diff') {
      const f = getFile(tab.filePath);
      return `
        <div class="file-banner mono">
          <span>${f.path} <span style="color:var(--text-dim)">${f.stats}</span></span>
          <button type="button" class="btn" data-open-code="${f.path}" style="height:24px;font-size:11.5px;">Открыть оригинал</button>
        </div>
        <div class="code-view mono">
          ${f.diff.map((d) => `<div class="diff-row ${d.t}"><span class="diff-ln">${d.ln}</span><span>${d.s}</span><span>${esc(d.code)}</span></div>`).join('')}
        </div>
      `;
    }

    if (tab.kind === 'full-diff') {
      const changed = FILES.filter((f) => f.git);
      return `
        <div class="file-banner">
          <span><strong>Full Diff</strong> · ${changed.length} файлов (клик по заголовку сворачивает файл)</span>
          <div class="tb-left">
            <button type="button" class="btn" id="btnCollapseAllDiffs" style="height:24px;font-size:11.5px;">Свернуть все</button>
            <button type="button" class="btn" id="btnExpandAllDiffs" style="height:24px;font-size:11.5px;">Развернуть все</button>
          </div>
        </div>
        <div class="full-diff-scroll">
          ${changed.map((f) => {
            const collapsed = Boolean(state.collapsedDiffs[f.path]);
            return `
              <div class="diff-acc">
                <div class="diff-acc-head" data-toggle-acc="${f.path}">
                  <span class="tb-left mono">
                    <span>${collapsed ? '▸' : '▾'}</span>
                    <span class="${f.git === 'M' ? 'git-m' : 'git-a'}">${f.git}</span>
                    <span>${f.path}</span>
                    <span style="color:var(--text-dim)">${f.stats}</span>
                  </span>
                  <button type="button" class="btn" data-open-code="${f.path}" style="height:22px;padding:0 8px;font-size:11px;">Оригинал</button>
                </div>
                ${collapsed ? '' : `
                  <div class="diff-acc-body mono">
                    ${f.diff.map((d) => `<div class="diff-row ${d.t}"><span class="diff-ln">${d.ln}</span><span>${d.s}</span><span>${esc(d.code)}</span></div>`).join('')}
                  </div>
                `}
              </div>
            `;
          }).join('')}
        </div>
      `;
    }

    if (tab.kind === 'terminal') {
      return `
        <div class="term-body mono" style="flex:1;">
          ${state.termLines.map((l) => `<div class="${l.startsWith('$') ? 't-cmd' : (l.includes('ok') || l.includes('passed')) ? 't-ok' : ''}">${esc(l)}</div>`).join('')}
        </div>
        <div class="term-input-row mono">
          <span class="t-cmd">$</span>
          <input type="text" data-term-input placeholder="введи команду (например, just check)..." />
        </div>
      `;
    }

    // code
    const f = getFile(tab.filePath);
    return `
      <div class="file-banner mono">
        <span>${f.path}</span>
        ${f.git ? `<button type="button" class="btn" data-open-diff="${f.path}" style="height:24px;font-size:11.5px;">Открыть Diff (${f.stats})</button>` : '<span style="color:var(--text-dim)">clean</span>'}
      </div>
      <div class="code-view mono">
        ${f.code.map((line, i) => `<div class="diff-row"><span class="diff-ln">${i + 1}</span><span> </span><span>${esc(line)}</span></div>`).join('')}
      </div>
    `;
  }

  function renderSplitTree(node) {
    if (node.type === 'leaf') {
      const activeTab = node.tabs.find((t) => t.id === node.activeTabId) || node.tabs[0] || null;
      const singleLeaf = collectLeaves(state.layoutRoot).length === 1;
      return `
        <section class="editor-pane" data-pane-id="${node.id}">
          <div class="tab-strip" data-tab-strip="${node.id}">
            ${node.tabs.map((t) => `
              <div class="ed-tab ${activeTab && t.id === activeTab.id ? 'active' : ''}" draggable="true" data-tab-id="${t.id}" data-pane-id="${node.id}">
                <span>${esc(t.title)}</span>
                <button type="button" class="tab-close" data-close-tab="${t.id}" data-pane-id="${node.id}" title="Закрыть">×</button>
              </div>
            `).join('')}
            ${singleLeaf && node.tabs.length > 1 ? '<span class="tab-strip-hint">Тяни таб к краю (← → ↑ ↓) для сплита</span>' : ''}
          </div>
          ${renderTabBody(activeTab, node.id)}
          <div class="drop-overlay" data-drop-overlay="${node.id}">
            <div class="drop-preview" data-drop-preview="${node.id}"></div>
          </div>
        </section>
      `;
    }

    const aPct = (node.ratio * 100).toFixed(2);
    const bPct = ((1 - node.ratio) * 100).toFixed(2);
    const divClass = node.dir === 'row' ? 'pane-divider-x' : 'pane-divider-y';
    return `
      <div class="split-node dir-${node.dir}" data-split-id="${node.id}">
        <div class="split-child" data-split-a="${node.id}" style="flex:${aPct} 1 0">${renderSplitTree(node.a)}</div>
        <div class="${divClass}" data-split-div="${node.id}" data-split-dir="${node.dir}"></div>
        <div class="split-child" data-split-b="${node.id}" style="flex:${bPct} 1 0">${renderSplitTree(node.b)}</div>
      </div>
    `;
  }

  function renderPanesArea() {
    return `<div class="main-col">${renderSplitTree(state.layoutRoot)}</div>`;
  }

  function getGridCols() {
    const parts = ['44px'];
    if (state.leftOpen) parts.push(`${state.leftWidth}px`, '1px');
    parts.push('minmax(320px, 1fr)');
    return parts.join(' ');
  }

  function renderApp() {
    document.documentElement.dataset.theme = state.theme;
    appEl.dataset.theme = state.theme;

    appEl.innerHTML = `
      <header class="topbar">
        <div class="tb-left">
          <button type="button" class="icon-btn ${state.leftOpen ? 'active' : ''}" id="btnToggleLeft" title="Левая панель">${ICONS.sidebarL}</button>
          <select class="ws-select" id="wsSelect" aria-label="Воркспейс">
            <option value="cathedral" ${state.workspace === 'cathedral' ? 'selected' : ''}>cathedral</option>
            <option value="flick-lang" ${state.workspace === 'flick-lang' ? 'selected' : ''}>flick-lang</option>
          </select>
          <span class="branch-pill mono">${ICONS.branch} <span>main</span></span>
        </div>

        <div class="tb-center"></div>

        <div class="tb-right">
          <button type="button" class="btn" id="btnOpenBranches" title="Ветки диалога (Alt+B)" style="height:26px;font-size:11.5px;">${ICONS.branch} <span>Ветки</span></button>
          <button type="button" class="btn" id="btnOpenTermTab" title="Открыть новый таб терминала" style="height:26px;font-size:11.5px;">${ICONS.term} <span>Терминал</span></button>
        </div>
      </header>

      <div class="workspace" id="workspaceGrid" style="grid-template-columns:${getGridCols()}">
        ${renderActivityBar()}
        ${state.leftOpen ? renderLeftPane() + '<div class="resizer-x" id="resizerLeft" title="Потяни, чтобы изменить ширину"></div>' : ''}
        ${renderPanesArea()}
      </div>
    `;

    bindEvents();
  }

  function renderBranchesModal() {
    branchesBody.innerHTML = `
      <p style="margin:0;color:#9aa7b8;font-size:12px;">Переключение или ответвление узлов текущей сессии (открывается по <span class="mono">Alt+B</span>):</p>
      <div>
        ${state.branches.map((b) => `
          <button type="button" class="branch-card ${b.parent ? 'branch-child' : ''} ${b.id === state.activeBranchId ? 'active' : ''}" data-pick-branch="${b.id}">
            <span>${b.title}</span>
            <span class="item-meta mono">${b.tok}</span>
          </button>
        `).join('')}
      </div>
    `;
    branchesBody.querySelectorAll('[data-pick-branch]').forEach((b) => {
      b.addEventListener('click', () => {
        state.activeBranchId = b.dataset.pickBranch;
        branchesModal.close();
        renderApp();
      });
    });
  }

  function renderSettings() {
    settingsTabs.querySelectorAll('[data-stab]').forEach((b) => b.classList.toggle('active', b.dataset.stab === state.settingsTab));

    if (state.settingsTab === 'sync') {
      const payload = { v: 1, app: 'cathedral', model: state.selectedModel, secrets: state.includeSecrets ? { opencode_go: 'ocg_***' } : null };
      const str = 'cath1_' + btoa(unescape(encodeURIComponent(JSON.stringify(payload)))).replace(/=+$/, '');
      settingsBody.innerHTML = `
        <p style="margin:0;color:#9aa7b8;font-size:12px;">Перенос настроек, провайдеров и скиллов между машинами одной строкой.</p>
        <label style="display:flex;align-items:center;gap:8px;font-size:12px;">
          <input type="checkbox" id="chkSecrets" ${state.includeSecrets ? 'checked' : ''} />
          <span>Включить API-ключи и OAuth-токены</span>
        </label>
        <textarea id="syncText" rows="4" spellcheck="false">${str}</textarea>
        <div style="display:flex;align-items:center;gap:8px;">
          <button type="button" class="btn" id="btnCopySync">Скопировать</button>
          <button type="button" class="btn btn-primary" id="btnImportSync">Импортировать</button>
          <span id="syncStatus" style="margin-left:auto;font-size:12px;color:#3fb950;"></span>
        </div>
      `;
      document.getElementById('chkSecrets').addEventListener('change', (e) => { state.includeSecrets = e.target.checked; renderSettings(); });
      document.getElementById('btnCopySync').addEventListener('click', async () => {
        const txt = document.getElementById('syncText');
        try { await navigator.clipboard.writeText(txt.value); document.getElementById('syncStatus').textContent = 'Скопировано'; }
        catch { txt.select(); document.getElementById('syncStatus').textContent = 'Нажми Ctrl+C'; }
      });
      document.getElementById('btnImportSync').addEventListener('click', () => {
        document.getElementById('syncStatus').textContent = document.getElementById('syncText').value.trim().startsWith('cath1_') ? 'Конфиг применён' : 'Ожидается cath1_...';
      });
    } else if (state.settingsTab === 'providers') {
      settingsBody.innerHTML = `
        <table class="kv mono">
          <tr><td>OpenCode Go (API Key)</td><td style="color:#3fb950">connected</td></tr>
          <tr><td>OpenAI Codex (OAuth)</td><td style="color:#3fb950">connected</td></tr>
          <tr><td>Antigravity CLI (agy acp)</td><td style="color:#3fb950">ready</td></tr>
        </table>
      `;
    } else {
      settingsBody.innerHTML = `
        <div class="theme-grid">
          ${THEMES.map((t) => `
            <button type="button" class="theme-opt ${state.theme === t.id ? 'active' : ''}" data-theme-pick="${t.id}">
              <span>${t.name}</span>
              <span class="sw-dots">${t.swatches.map((c) => `<span class="sw-dot" style="background:${c}"></span>`).join('')}</span>
            </button>
          `).join('')}
        </div>
      `;
      settingsBody.querySelectorAll('[data-theme-pick]').forEach((b) => {
        b.addEventListener('click', () => { state.theme = b.dataset.themePick; renderApp(); renderSettings(); });
      });
    }
  }

  function bindEvents() {
    document.getElementById('btnToggleLeft').addEventListener('click', () => { state.leftOpen = !state.leftOpen; renderApp(); });
    document.getElementById('btnOpenTermTab').addEventListener('click', () => {
      const n = nextTermSeq++;
      openTab({ id: 'term:' + n, kind: 'terminal', title: 'Terminal #' + n });
    });
    document.getElementById('btnSettings').addEventListener('click', () => { renderSettings(); settingsModal.showModal(); });
    document.getElementById('btnOpenBranches').addEventListener('click', () => { renderBranchesModal(); branchesModal.showModal(); });
    document.getElementById('wsSelect').addEventListener('change', (e) => { state.workspace = e.target.value; renderApp(); });

    appEl.querySelectorAll('[data-term-input]').forEach((inp) => {
      inp.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && inp.value.trim()) {
          const cmd = inp.value.trim();
          state.termLines.push('$ ' + cmd);
          state.termLines.push('ok (0ms)');
          renderApp();
        }
      });
    });

    const btnBranchesCtx = document.getElementById('btnOpenBranchesFromCtx');
    if (btnBranchesCtx) btnBranchesCtx.addEventListener('click', () => { renderBranchesModal(); branchesModal.showModal(); });

    // Activity Bar
    appEl.querySelectorAll('[data-act]').forEach((b) => b.addEventListener('click', () => {
      const target = b.dataset.act;
      if (state.leftOpen && state.leftTab === target) state.leftOpen = false;
      else { state.leftTab = target; state.leftOpen = true; }
      renderApp();
    }));

    // Left Sidebar Entry Points -> Open Tabs
    appEl.querySelectorAll('[data-open-chat]').forEach((b) => b.addEventListener('click', () => {
      const s = getSession(b.dataset.openChat);
      openTab({ id: 'chat:' + s.id, kind: 'chat', title: s.title, sessionId: s.id });
    }));

    const btnNewChat = document.getElementById('btnNewChat');
    if (btnNewChat) btnNewChat.addEventListener('click', () => {
      const id = 's' + (state.sessions.length + 1);
      const title = 'Новая сессия #' + (state.sessions.length + 1);
      state.sessions.unshift({ id, title, tokens: '0 tok', messages: [] });
      openTab({ id: 'chat:' + id, kind: 'chat', title, sessionId: id });
    });

    appEl.querySelectorAll('[data-open-code]').forEach((b) => b.addEventListener('click', (e) => {
      e.stopPropagation();
      const path = b.dataset.openCode;
      openTab({ id: 'code:' + path, kind: 'code', title: path.split('/').pop(), filePath: path });
    }));

    appEl.querySelectorAll('[data-open-diff]').forEach((b) => b.addEventListener('click', (e) => {
      e.stopPropagation();
      const path = b.dataset.openDiff;
      openTab({ id: 'diff:' + path, kind: 'diff', title: 'Diff · ' + path.split('/').pop(), filePath: path });
    }));

    const btnFullDiff = document.getElementById('btnFullDiff');
    if (btnFullDiff) btnFullDiff.addEventListener('click', () => {
      openTab({ id: 'full-diff', kind: 'full-diff', title: 'Full Diff' });
    });

    appEl.querySelectorAll('[data-open-context]').forEach((b) => b.addEventListener('click', () => {
      const s = getSession(b.dataset.openContext);
      openTab({ id: 'ctx:' + s.id, kind: 'context', title: 'Контекст', sessionId: s.id });
    }));

    // Full Diff Accordions
    appEl.querySelectorAll('[data-toggle-acc]').forEach((h) => h.addEventListener('click', () => {
      const p = h.dataset.toggleAcc;
      state.collapsedDiffs[p] = !state.collapsedDiffs[p];
      renderApp();
    }));

    const btnColAll = document.getElementById('btnCollapseAllDiffs');
    if (btnColAll) btnColAll.addEventListener('click', () => {
      FILES.filter((f) => f.git).forEach((f) => { state.collapsedDiffs[f.path] = true; });
      renderApp();
    });
    const btnExpAll = document.getElementById('btnExpandAllDiffs');
    if (btnExpAll) btnExpAll.addEventListener('click', () => {
      state.collapsedDiffs = {};
      renderApp();
    });

    // Tab Clicks & Close
    appEl.querySelectorAll('.ed-tab').forEach((el) => {
      el.addEventListener('click', () => {
        const pane = findLeaf(state.layoutRoot, el.dataset.paneId);
        if (!pane) return;
        pane.activeTabId = el.dataset.tabId;
        state.activePaneId = pane.id;
        renderApp();
      });

      el.addEventListener('dragstart', (e) => {
        state.dragTab = { tabId: el.dataset.tabId, fromPaneId: el.dataset.paneId };
        el.classList.add('dragging');
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData('text/plain', el.dataset.tabId);
      });

      el.addEventListener('dragend', () => {
        state.dragTab = null;
        el.classList.remove('dragging');
        appEl.querySelectorAll('.drop-overlay').forEach((o) => o.classList.remove('show'));
      });
    });

    appEl.querySelectorAll('[data-close-tab]').forEach((b) => b.addEventListener('click', (e) => {
      e.stopPropagation();
      closeTab(b.dataset.paneId, b.dataset.closeTab);
    }));

    // Drop Zones on Panes (Left / Right / Top / Bottom = spawn split, Center = move tab)
    appEl.querySelectorAll('.editor-pane').forEach((paneEl) => {
      const paneId = paneEl.dataset.paneId;
      const overlay = paneEl.querySelector(`[data-drop-overlay="${paneId}"]`);
      const preview = paneEl.querySelector(`[data-drop-preview="${paneId}"]`);

      const calcZone = (e) => {
        const rect = paneEl.getBoundingClientRect();
        const rx = (e.clientX - rect.left) / rect.width;
        const ry = (e.clientY - rect.top) / rect.height;
        const dists = [
          { z: 'left', d: rx },
          { z: 'right', d: 1 - rx },
          { z: 'top', d: ry },
          { z: 'bottom', d: 1 - ry },
        ].sort((a, b) => a.d - b.d);
        return dists[0].d < 0.25 ? dists[0].z : 'center';
      };

      const labels = {
        left: 'Сплит слева',
        right: 'Сплит справа',
        top: 'Сплит сверху',
        bottom: 'Сплит снизу',
        center: 'Переместить сюда',
      };

      paneEl.addEventListener('dragover', (e) => {
        if (!state.dragTab) return;
        e.preventDefault();
        const zone = calcZone(e);
        overlay.classList.add('show');
        preview.className = 'drop-preview zone-' + zone;
        preview.textContent = labels[zone];
      });

      paneEl.addEventListener('dragleave', (e) => {
        if (!paneEl.contains(e.relatedTarget)) overlay.classList.remove('show');
      });

      paneEl.addEventListener('drop', (e) => {
        e.preventDefault();
        overlay.classList.remove('show');
        if (!state.dragTab) return;
        const zone = calcZone(e);
        const { fromPaneId, tabId } = state.dragTab;
        state.dragTab = null;
        moveOrSplitTab(fromPaneId, tabId, paneId, zone);
      });
    });

    // Approval & Context Compact
    appEl.querySelectorAll('[data-approve]').forEach((b) => b.addEventListener('click', () => {
      state.approvalState = b.dataset.approve;
      state.termLines.push(state.approvalState === 'ok' ? '$ bwrap ... just check -> 14 passed (0.31s)' : 'Запуск команды отклонён');
      renderApp();
    }));

    appEl.querySelectorAll('[data-compact-session]').forEach((b) => b.addEventListener('click', () => {
      getSession(b.dataset.compactSession).tokens = '4.8k';
      state.termLines.push('Context compacted: 14.2k -> 4.8k tok');
      renderApp();
    }));

    // Model Select & Send Message
    appEl.querySelectorAll('[data-model-select]').forEach((sel) => sel.addEventListener('change', (e) => {
      state.selectedModel = e.target.value;
    }));

    appEl.querySelectorAll('[data-send-session]').forEach((btn) => {
      const sid = btn.dataset.sendSession;
      const input = appEl.querySelector(`[data-composer-input="${sid}"]`);
      const send = () => {
        if (!input || !input.value.trim()) return;
        const now = new Date().toTimeString().slice(0, 5);
        const s = getSession(sid);
        s.messages.push({ who: 'user', author: 'Ты', time: now, text: esc(input.value.trim()) });
        s.messages.push({ who: 'assistant', author: 'Cathedral', model: state.selectedModel, time: now, text: `Принято. Выполняю через <code>${state.selectedModel}</code>.` });
        renderApp();
      };
      btn.addEventListener('click', send);
      if (input) input.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); send(); } });
    });

    bindResizers();
  }

  function bindResizers() {
    const grid = document.getElementById('workspaceGrid');
    const resLeft = document.getElementById('resizerLeft');

    if (resLeft && grid) {
      resLeft.addEventListener('pointerdown', (e) => {
        e.preventDefault();
        const startX = e.clientX;
        const startW = state.leftWidth;
        resLeft.classList.add('dragging');
        document.body.classList.add('resizing-x');
        const onMove = (ev) => {
          state.leftWidth = Math.max(150, Math.min(520, startW + (ev.clientX - startX)));
          grid.style.gridTemplateColumns = getGridCols();
        };
        const onUp = () => {
          resLeft.classList.remove('dragging');
          document.body.classList.remove('resizing-x');
          window.removeEventListener('pointermove', onMove);
          window.removeEventListener('pointerup', onUp);
        };
        window.addEventListener('pointermove', onMove);
        window.addEventListener('pointerup', onUp);
      });
    }

    // Recursive Split-Tree Dividers (both horizontal 'row' and vertical 'col')
    appEl.querySelectorAll('[data-split-div]').forEach((div) => {
      div.addEventListener('pointerdown', (e) => {
        e.preventDefault();
        const splitId = div.dataset.splitDiv;
        const dir = div.dataset.splitDir;
        const node = findSplit(state.layoutRoot, splitId);
        const container = appEl.querySelector(`[data-split-id="${splitId}"]`);
        const elA = appEl.querySelector(`[data-split-a="${splitId}"]`);
        const elB = appEl.querySelector(`[data-split-b="${splitId}"]`);
        if (!node || !container || !elA || !elB) return;

        const rect = container.getBoundingClientRect();
        div.classList.add('dragging');
        document.body.classList.add(dir === 'row' ? 'resizing-x' : 'resizing-y');

        const onMove = (ev) => {
          const raw = dir === 'row'
            ? (ev.clientX - rect.left) / rect.width
            : (ev.clientY - rect.top) / rect.height;
          node.ratio = Math.max(0.15, Math.min(0.85, raw));
          elA.style.flex = `${(node.ratio * 100).toFixed(2)} 1 0`;
          elB.style.flex = `${((1 - node.ratio) * 100).toFixed(2)} 1 0`;
        };
        const onUp = () => {
          div.classList.remove('dragging');
          document.body.classList.remove('resizing-x', 'resizing-y');
          window.removeEventListener('pointermove', onMove);
          window.removeEventListener('pointerup', onUp);
        };
        window.addEventListener('pointermove', onMove);
        window.addEventListener('pointerup', onUp);
      });
    });
  }

  settingsTabs.querySelectorAll('[data-stab]').forEach((b) => b.addEventListener('click', () => { state.settingsTab = b.dataset.stab; renderSettings(); }));
  btnCloseSettings.addEventListener('click', () => settingsModal.close());
  btnCloseBranches.addEventListener('click', () => branchesModal.close());

  document.addEventListener('keydown', (e) => {
    if (e.altKey && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      if (branchesModal.open) branchesModal.close();
      else { renderBranchesModal(); branchesModal.showModal(); }
    }
  });

  renderApp();
})();
