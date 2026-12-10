<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import type { MessageNode } from '../types';
import { CatBadge, CatEmptyState, CatIcon, CatModal } from '../ui';

interface BranchRow {
  node: MessageNode;
  depth: number;
  hasForkSibling: boolean;
}

const workspace = useWorkspace();
const { branchesOpen, branchNodes, activeBranchHead, pickBranch } = workspace;

const treeRows = computed<BranchRow[]>(() => {
  const nodes = branchNodes.value;
  if (!nodes.length) return [];

  const byId = new Map<string, MessageNode>();
  const children = new Map<string, MessageNode[]>();
  const roots: MessageNode[] = [];

  for (const node of nodes) byId.set(node.id, node);
  for (const node of nodes) {
    const pid = node.parent_id;
    if (pid && byId.has(pid)) {
      const list = children.get(pid) || [];
      list.push(node);
      children.set(pid, list);
    } else {
      roots.push(node);
    }
  }

  const rows: BranchRow[] = [];
  const walk = (node: MessageNode, depth: number, hasForkSibling: boolean) => {
    rows.push({ node, depth, hasForkSibling });
    const kids = children.get(node.id) || [];
    const branching = kids.length > 1;
    for (const kid of kids) {
      walk(kid, branching ? depth + 1 : depth, branching);
    }
  };
  const multiRoot = roots.length > 1;
  for (const root of roots) walk(root, 0, multiRoot);
  return rows;
});

function authorLabel(author: string): string {
  if (author === 'user') return 'Ты';
  if (author === 'error') return 'Ошибка';
  return 'Cathedral';
}

function previewText(content: string): string {
  const clean = content.replace(/\s+/g, ' ').trim();
  if (!clean) return '(без текста)';
  return clean.length > 84 ? clean.slice(0, 81) + '…' : clean;
}
</script>

<template>
  <CatModal :open="branchesOpen" title="Ветки диалога" subtitle="Alt+B — переключение активной ветки" @close="branchesOpen = false">
    <CatEmptyState
      v-if="!treeRows.length"
      icon="branch"
      title="Узлов пока нет"
      description="Отправьте первое сообщение в чате, чтобы появилось дерево веток."
    />
    <div v-else class="branch-tree">
      <button
        v-for="row in treeRows"
        :key="row.node.id"
        type="button"
        class="branch-node"
        :class="{ active: row.node.id === activeBranchHead }"
        :style="{ marginLeft: Math.min(row.depth, 6) * 18 + 'px' }"
        @click="pickBranch(row.node.id)"
      >
        <span v-if="row.depth > 0" class="branch-fork-mark" aria-hidden="true">
          <CatIcon name="branch" :size="11" />
        </span>
        <span class="branch-node-main">
          <span class="branch-node-top">
            <strong class="branch-author">{{ authorLabel(row.node.author) }}</strong>
            <span v-if="row.node.model" class="branch-model mono">{{ row.node.model }}</span>
            <CatBadge v-if="row.node.id === activeBranchHead" tone="accent" size="sm">активна</CatBadge>
          </span>
          <span class="branch-preview">{{ previewText(row.node.content) }}</span>
        </span>
        <span v-if="row.node.created_at" class="branch-time mono">{{ row.node.created_at.slice(11, 16) }}</span>
      </button>
    </div>
  </CatModal>
</template>

<style scoped>
.branch-tree {
  display: flex;
  flex-direction: column;
  gap: 5px;
  max-height: 55vh;
  overflow-y: auto;
  padding-right: 2px;
}

.branch-node {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.branch-node:hover {
  background: var(--ds-bg-hover);
  border-color: var(--ds-border-strong);
}

.branch-node.active {
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
}

.branch-fork-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  margin-top: 1px;
  flex: none;
  border-radius: var(--ds-radius-xs);
  background: var(--ds-branch-soft);
  color: var(--ds-branch);
}

.branch-node-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1;
  min-width: 0;
}

.branch-node-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.branch-author {
  font-size: var(--ds-text-sm);
  font-weight: 600;
}

.branch-model {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.branch-preview {
  font-size: var(--ds-text-sm);
  color: var(--ds-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.branch-time {
  flex: none;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}
</style>
