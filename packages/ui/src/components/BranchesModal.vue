<script setup lang="ts">
import { useWorkspace } from '../context';
import { CatEmptyState, CatModal } from '../ui';

const workspace = useWorkspace();
const { branchesOpen, branchNodes, activeBranchHead, pickBranch } = workspace;
</script>

<template>
  <CatModal :open="branchesOpen" title="Ветки диалога (Alt+B)" @close="branchesOpen = false">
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
  </CatModal>
</template>
