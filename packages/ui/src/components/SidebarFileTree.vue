<script setup lang="ts">
import { onMounted } from 'vue';
import { useWorkspace } from '../context';
import type { TreeNode } from '../types';

const workspace = useWorkspace();
const {
  treeView,
  treeLoading,
  treeError,
  treeStatus,
  ctxMenu,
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
    <div v-if="treeStatus" class="tree-status mono">{{ treeStatus }}</div>
    <template v-if="treeView.length === 0 && !treeLoading['']">
      <div v-if="treeError['']" class="tree-row tree-state tree-err" @click="loadTreeDir('', true)">
        Ошибка: {{ treeError[''] }} — повторить
      </div>
      <div v-else class="tree-row tree-state">Пусто</div>
    </template>
    <template v-for="row in treeView" :key="row.key">
      <button
        v-if="row.type === 'node'"
        type="button"
        class="list-item tree-row"
        :class="{ 'tree-ignored': row.node.ignored }"
        :style="{ paddingLeft: 8 + row.depth * 14 + 'px' }"
        draggable="true"
        @click="row.node.kind === 'dir' ? toggleDir(row.node) : openCodeTab(row.node.path)"
        @dragstart="onDragStart($event, row.node)"
        @contextmenu="openTreeMenu($event, { kind: row.node.kind === 'dir' ? 'dir' : 'file', path: row.node.path })"
      >
        <span class="item-left">
          <span class="tree-caret mono">{{ row.caret }}</span>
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
        </span>
      </button>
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
