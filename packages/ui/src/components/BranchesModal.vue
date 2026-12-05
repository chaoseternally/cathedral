<script setup lang="ts">
import { useWorkspace } from '../context';
import { CatButton, CatEmptyState, CatIcon } from '../ui';

const workspace = useWorkspace();
const { branchesOpen, branchNodes, activeBranchHead, pickBranch } = workspace;
</script>

<template>
  <div v-if="branchesOpen" class="modal-backdrop" @click.self="branchesOpen = false">
    <div class="modal" style="display: block">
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
        <div v-else style="max-height: 320px; overflow-y: auto">
          <button
            v-for="node in branchNodes"
            :key="node.id"
            type="button"
            class="branch-card"
            :class="{ active: node.id === activeBranchHead, 'branch-child': Boolean(node.parent_id) }"
            @click="pickBranch(node.id)"
          >
            <span>{{ node.author }}: {{ node.content.slice(0, 56) }}</span>
            <span class="item-meta mono">{{ node.model || 'user' }}</span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
