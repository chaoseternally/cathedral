<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useWorkspace } from '../context';
import type { TreeNode } from '../types';
import { CatIcon, CatInput } from '../ui';

const workspace = useWorkspace();
const {
  treeView,
  treeLoading,
  treeError,
  treeStatus,
  ctxMenu,
  defaultChatSessionId,
  drafts,
  updateDraft,
  showNotice,
  ensureTreeIcons,
  loadTreeDir,
  toggleDir,
  collapseAll,
  expandAll,
  openTreeMenu,
  closeTreeMenu,
  copyTreePath,
  openCodeTab,
} = workspace;

function mentionInChat(path: string) {
  const sid = defaultChatSessionId.value;
  if (!sid) {
    showNotice('Откройте чат, чтобы добавить файл в контекст.');
    return;
  }
  const current = drafts.value[sid] || '';
  const sep = current && !/\s$/.test(current) ? ' ' : '';
  updateDraft(sid, `${current}${sep}@${path} `);
  document.querySelector<HTMLTextAreaElement>('.composer-input')?.focus();
}

const filter = ref('');

const visibleRows = computed(() => {
  const q = filter.value.trim().toLowerCase();
  if (!q) return treeView.value;
  return treeView.value.filter(
    (row) => row.type === 'node' && (row.node.name.toLowerCase().includes(q) || row.node.path.toLowerCase().includes(q)),
  );
});

onMounted(() => {
  ensureTreeIcons();
  void loadTreeDir();
});

/** File-tree rows are composer attachments; the composer validates the path. */
function onDragStart(event: DragEvent, node: TreeNode) {
  const data = event.dataTransfer;
  if (!data) return;
  data.setData('application/x-cathedral-path', node.path);
  data.setData('application/x-cathedral-kind', node.kind === 'dir' ? 'dir' : 'file');
  data.setData('text/plain', node.path);
  data.effectAllowed = 'copy';
}
</script>

<template>
  <div class="tree" @contextmenu="openTreeMenu($event, null)">
    <div class="tree-filter">
      <CatInput
        v-model="filter"
        type="search"
        size="sm"
        clearable
        placeholder="Фильтр файлов…"
        aria-label="Фильтр файлов в дереве"
      />
    </div>
    <div v-if="treeStatus" class="tree-status mono">{{ treeStatus }}</div>
    <template v-if="visibleRows.length === 0 && !treeLoading['']">
      <div v-if="treeError['']" class="tree-row tree-state tree-err" @click="loadTreeDir('', true)">
        Ошибка: {{ treeError[''] }} — повторить
      </div>
      <div v-else class="tree-row tree-state">{{ filter.trim() ? 'Совпадений нет' : 'Пусто' }}</div>
    </template>
    <template v-for="row in visibleRows" :key="row.key">
      <div
        v-if="row.type === 'node'"
        class="list-item tree-row"
        :class="{ 'tree-ignored': row.node.ignored }"
        :style="{ paddingLeft: 8 + (filter.trim() ? 0 : row.depth * 14) + 'px' }"
        draggable="true"
        @dragstart="onDragStart($event, row.node)"
        @contextmenu="openTreeMenu($event, { kind: row.node.kind === 'dir' ? 'dir' : 'file', path: row.node.path })"
      >
        <button
          type="button"
          class="item-left"
          :title="row.node.path"
          @click="row.node.kind === 'dir' ? toggleDir(row.node) : openCodeTab(row.node.path)"
        >
          <span class="tree-caret" aria-hidden="true">
            <CatIcon
              v-if="row.node.kind === 'dir'"
              :name="row.expanded ? 'chevron-down' : 'chevron-right'"
              :size="11"
            />
          </span>
          <img
            class="tree-icon"
            :src="row.icon"
            width="16"
            height="16"
            alt=""
            loading="lazy"
            decoding="async"
            draggable="false"
          />
          <span class="item-label mono" :class="{ 'tree-dir': row.node.kind === 'dir' }">{{ row.node.name }}</span>
        </button>
        <button
          type="button"
          class="tree-mention-btn"
          :title="'Упомянуть @' + row.node.path + ' в чате'"
          :aria-label="'Упомянуть @' + row.node.path + ' в чате'"
          @click.stop="mentionInChat(row.node.path)"
        >
          <CatIcon name="at" :size="11" />
        </button>
      </div>
      <div
        v-else-if="row.type === 'loading'"
        class="tree-row tree-state"
        :style="{ paddingLeft: 8 + row.depth * 14 + 'px' }"
      >
        Загрузка…
      </div>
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
      <button type="button" class="ctx-item" @click="copyTreePath(ctxMenu.target.path); closeTreeMenu()">
        Скопировать путь
      </button>
    </template>
  </div>
</template>

<style scoped>
.tree-filter {
  padding: 0 2px 6px;
}

.tree-caret {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 12px;
  height: 12px;
  flex: none;
  color: var(--ds-text-dim);
}

.tree-row .item-left {
  cursor: pointer;
}

.tree-mention-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  flex: none;
  padding: 0;
  border: 0;
  border-radius: var(--ds-radius-xs);
  background: transparent;
  color: var(--ds-text-dim);
  opacity: 0;
  cursor: pointer;
}

.tree-row:hover .tree-mention-btn,
.tree-row:focus-within .tree-mention-btn {
  opacity: 1;
}

.tree-mention-btn:hover {
  background: var(--ds-bg-active);
  color: var(--ds-accent);
}
</style>
