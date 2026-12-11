<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { buildBranchTree, type BranchTreeRow, type RailSegment } from '../branchTree';
import { CatBadge, CatEmptyState, CatIcon, CatModal } from '../ui';

const MAX_RAIL_DEPTH = 5;

const workspace = useWorkspace();
const { branchesOpen, branchNodes, activeBranchHead, pickBranch } = workspace;

const collapseLinear = ref(true);
const expandedRunIds = ref<Set<string>>(new Set());

watch(branchesOpen, (open) => {
  if (open) expandedRunIds.value = new Set();
});

const tree = computed(() =>
  buildBranchTree(branchNodes.value, activeBranchHead.value, {
    collapseLinear: collapseLinear.value,
    expandedRunIds: expandedRunIds.value,
  }),
);

const treeRows = computed<BranchTreeRow[]>(() => tree.value.rows);
const summary = computed(() => tree.value.summary);

function expandRun(runId: string) {
  const next = new Set(expandedRunIds.value);
  next.add(runId);
  expandedRunIds.value = next;
}

function visibleAncestors(rails: readonly RailSegment[]): RailSegment[] {
  return rails.slice(0, MAX_RAIL_DEPTH - 1);
}

function pluralRu(n: number, one: string, few: string, many: string): string {
  const mod100 = Math.abs(n) % 100;
  const mod10 = mod100 % 10;
  if (mod100 >= 11 && mod100 <= 19) return `${n} ${many}`;
  if (mod10 === 1) return `${n} ${one}`;
  if (mod10 >= 2 && mod10 <= 4) return `${n} ${few}`;
  return `${n} ${many}`;
}

function branchSummaryLabel(): string {
  const branches = pluralRu(summary.value.branchCount, 'ветка', 'ветки', 'веток');
  const messages = pluralRu(summary.value.totalMessages, 'сообщение', 'сообщения', 'сообщений');
  return `${branches} · ${messages}`;
}

function authorLabel(author: string): string {
  if (author === 'user') return 'Ты';
  if (author === 'error') return 'Ошибка';
  return 'Cathedral';
}

function previewText(content: string): string {
  const clean = content.replace(/\s+/g, ' ').trim();
  if (!clean) return '(без текста)';
  return clean.length > 96 ? clean.slice(0, 93) + '…' : clean;
}
</script>

<template>
  <CatModal
    :open="branchesOpen"
    size="lg"
    title="Ветки диалога"
    subtitle="Alt+B — переключение активной ветки"
    @close="branchesOpen = false"
  >
    <CatEmptyState
      v-if="!treeRows.length"
      icon="branch"
      title="Узлов пока нет"
      description="Отправьте первое сообщение в чате, чтобы появилось дерево веток."
    />
    <template v-else>
      <div class="branch-toolbar">
        <span class="branch-summary mono">{{ branchSummaryLabel() }}</span>
        <div class="branch-mode-toggle" role="group" aria-label="Режим отображения дерева">
          <button
            type="button"
            class="branch-mode-btn"
            :class="{ active: collapseLinear }"
            @click="collapseLinear = true"
          >
            Свёрнуто
          </button>
          <button
            type="button"
            class="branch-mode-btn"
            :class="{ active: !collapseLinear }"
            @click="collapseLinear = false"
          >
            Все сообщения
          </button>
        </div>
      </div>

      <div class="branch-tree">
        <div
          v-for="row in treeRows"
          :key="row.key"
          class="branch-row"
          :class="{
            'branch-row--header': row.kind === 'branch-header',
            'branch-row--collapsed': row.kind === 'collapsed',
            'branch-row--active-path': row.onActivePath,
          }"
        >
          <!-- Ancestor vertical rails -->
          <span
            v-for="(rail, colIndex) in visibleAncestors(row.ancestorRails)"
            :key="colIndex"
            class="branch-rail"
            :class="{ 'branch-rail--continues': rail.continues }"
            aria-hidden="true"
          />

          <!-- Current branch column connector (for depth > 0) -->
          <span
            v-if="row.depth > 0"
            class="branch-rail branch-rail--self"
            :class="
              row.kind === 'branch-header'
                ? {
                    'branch-rail--tee': !row.isLastSibling,
                    'branch-rail--elbow': row.isLastSibling,
                    'branch-rail--active': row.onActivePath,
                  }
                : {
                    'branch-rail--continues': row.siblingContinues,
                  }
            "
            aria-hidden="true"
          />

          <!-- Branch header at fork point -->
          <button
            v-if="row.kind === 'branch-header'"
            type="button"
            class="branch-header"
            :class="{ active: row.onActivePath }"
            :title="`Перейти к ветке ${row.branchIndex} из ${row.branchTotal}`"
            @click="pickBranch(row.targetHeadId)"
          >
            <span class="branch-header-icon" aria-hidden="true">
              <CatIcon name="branch" :size="11" />
            </span>
            <span class="branch-header-title">Ветка {{ row.branchIndex }} / {{ row.branchTotal }}</span>
            <span class="branch-header-meta mono">{{ pluralRu(row.messageCount, 'сообщ.', 'сообщ.', 'сообщ.') }}</span>
            <CatBadge v-if="row.onActivePath" tone="accent" size="sm">активная ветка</CatBadge>
          </button>

          <!-- Collapsed linear segment -->
          <button
            v-else-if="row.kind === 'collapsed'"
            type="button"
            class="branch-collapsed"
            :class="{ 'on-active-path': row.onActivePath }"
            @click="expandRun(row.runId)"
          >
            <span class="branch-collapsed-dots" aria-hidden="true">⋮</span>
            <span>Показать ещё {{ pluralRu(row.hiddenCount, 'сообщение', 'сообщения', 'сообщений') }}</span>
          </button>

          <!-- Individual message node -->
          <button
            v-else
            type="button"
            class="branch-node"
            :class="{
              active: row.isActiveHead,
              'on-active-path': row.onActivePath && !row.isActiveHead,
              'off-active-path': !row.onActivePath,
            }"
            @click="pickBranch(row.node.id)"
          >
            <span class="branch-node-main">
              <span class="branch-node-top">
                <span v-if="row.isBranchStart" class="branch-fork-mark" title="Начало ветки" aria-hidden="true">
                  <CatIcon name="branch" :size="10" />
                </span>
                <strong class="branch-author">{{ authorLabel(row.node.author) }}</strong>
                <span v-if="row.node.model" class="branch-model mono">{{ row.node.model }}</span>
                <CatBadge v-if="row.isActiveHead" tone="accent" size="sm">текущая</CatBadge>
                <span v-else-if="row.isForkParent" class="branch-fork-pill mono">
                  развилка · {{ row.forkChildCount }}
                </span>
              </span>
              <span class="branch-preview">{{ previewText(row.node.content) }}</span>
            </span>
            <span v-if="row.node.created_at" class="branch-time mono">{{ row.node.created_at.slice(11, 16) }}</span>
          </button>
        </div>
      </div>
    </template>
  </CatModal>
</template>

<style scoped>
.branch-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-bottom: 10px;
  margin-bottom: 6px;
  border-bottom: 1px solid var(--ds-border-subtle, var(--ds-border));
}

.branch-summary {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.branch-mode-toggle {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  gap: 2px;
}

.branch-mode-btn {
  border: 0;
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
  padding: 3px 8px;
  border-radius: calc(var(--ds-radius-sm) - 2px);
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.branch-mode-btn:hover {
  color: var(--ds-text);
}

.branch-mode-btn.active {
  background: var(--ds-bg-elev);
  color: var(--ds-text);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14);
}

.branch-tree {
  display: flex;
  flex-direction: column;
  max-height: 60vh;
  overflow-y: auto;
  padding-right: 4px;
}

.branch-row {
  display: flex;
  align-items: stretch;
  padding: 2.5px 0;
}

.branch-row--header {
  padding-top: 8px;
  padding-bottom: 3px;
}

.branch-row--collapsed {
  padding: 2px 0;
}

/* Vertical rail columns: top: 0..bottom: 0 inside each row connects seamlessly across rows. */
.branch-rail {
  position: relative;
  flex: none;
  width: 20px;
  margin-top: -2.5px;
  margin-bottom: -2.5px;
}

.branch-row--header .branch-rail {
  margin-top: -8px;
  margin-bottom: -3px;
}

.branch-row--collapsed .branch-rail {
  margin-top: -2px;
  margin-bottom: -2px;
}

.branch-rail--continues::before,
.branch-rail--tee::before,
.branch-rail--elbow::before {
  content: '';
  position: absolute;
  left: 9px;
  width: 1.5px;
  background: var(--ds-border-strong);
}

.branch-rail--continues::before {
  top: 0;
  bottom: 0;
}

.branch-rail--tee::before {
  top: 0;
  bottom: 0;
}

.branch-rail--elbow::before {
  top: 0;
  height: calc(50% + 2.5px);
}

.branch-rail--tee::after,
.branch-rail--elbow::after {
  content: '';
  position: absolute;
  left: 9px;
  top: calc(50% + 2px);
  width: 11px;
  height: 1.5px;
  background: var(--ds-border-strong);
}

.branch-rail--active.branch-rail--tee::before,
.branch-rail--active.branch-rail--elbow::before,
.branch-rail--active.branch-rail--tee::after,
.branch-rail--active.branch-rail--elbow::after {
  background: var(--ds-accent);
}

/* Branch header pill at each fork child */
.branch-header {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 9px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.branch-header:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.branch-header.active {
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
  color: var(--ds-text);
}

.branch-header-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ds-branch);
}

.branch-header.active .branch-header-icon {
  color: var(--ds-accent);
}

.branch-header-title {
  font-weight: 600;
}

.branch-header-meta {
  color: var(--ds-text-dim);
}

/* Collapsed linear run expander */
.branch-collapsed {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 10px;
  border-radius: var(--ds-radius-md);
  border: 1px dashed var(--ds-border);
  background: transparent;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.branch-collapsed:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.branch-collapsed.on-active-path {
  border-left: 2px solid var(--ds-accent-border);
}

.branch-collapsed-dots {
  font-weight: 700;
  line-height: 1;
}

/* Message node card */
.branch-node {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 7px 10px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease), opacity var(--ds-dur-fast) var(--ds-ease);
}

.branch-node:hover {
  background: var(--ds-bg-hover);
  border-color: var(--ds-border-strong);
  opacity: 1;
}

.branch-node.on-active-path {
  border-left: 2.5px solid var(--ds-accent);
}

.branch-node.off-active-path {
  opacity: 0.72;
}

.branch-node.active {
  border-color: var(--ds-accent-border);
  border-left: 2.5px solid var(--ds-accent);
  background: var(--ds-accent-soft);
}

.branch-fork-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex: none;
  border-radius: var(--ds-radius-xs);
  background: var(--ds-branch-soft);
  color: var(--ds-branch);
}

.branch-fork-pill {
  font-size: 10.5px;
  padding: 0 6px;
  border-radius: 99px;
  border: 1px solid var(--ds-border-strong);
  color: var(--ds-branch);
  background: var(--ds-branch-soft);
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
