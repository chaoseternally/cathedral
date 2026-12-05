<script setup lang="ts">
import { useWorkspace } from '../context';
import { CatButton } from '../ui';

const workspace = useWorkspace();
const {
  activeProject,
  isGitRepo,
  gitChangeCount,
  stagedFiles,
  unstagedFiles,
  gitCommitMessage,
  gitError,
  gitHead,
  canCommit,
  openFullDiffTab,
  openDiffTab,
  stageFile,
  unstageFile,
  commitStaged,
} = workspace;
</script>

<template>
  <div v-if="!activeProject" class="git-empty">
    <strong>Git — в проекте</strong>
    <span class="mono">Открой папку проекта, чтобы видеть index и рабочую копию.</span>
  </div>
  <div v-else-if="!isGitRepo" class="git-empty">
    <strong>Репозиторий не найден</strong>
    <span class="mono">{{ activeProject.root_path }}</span>
  </div>
  <template v-else>
    <div style="padding: 2px 2px 10px">
      <CatButton variant="primary" size="sm" block @click="openFullDiffTab">
        View Full Diff ({{ gitChangeCount }})
      </CatButton>
    </div>

    <div class="git-group">
      <div class="git-group-head"><span>Staged</span><span class="mono">{{ stagedFiles.length }}</span></div>
      <div v-if="!stagedFiles.length" class="git-empty-note">Пусто — stage добавляет файл в индекс.</div>
      <div v-for="change in stagedFiles" :key="'staged:' + change.path + ':' + (change.old_path || '')" class="git-file-row">
        <button
          type="button"
          class="git-file-main"
          :title="change.old_path ? change.old_path + ' → ' + change.path : change.path"
          @click="openDiffTab(change.path, 'staged')"
        >
          <span class="mono git-a">{{ change.status }}</span>
          <span class="git-file-path mono">{{ change.path }}</span>
          <span v-if="change.old_path" class="git-file-old mono">← {{ change.old_path }}</span>
        </button>
        <button type="button" class="git-action" title="Убрать из индекса" @click="unstageFile(change.path)">−</button>
      </div>
    </div>

    <div class="git-group">
      <div class="git-group-head"><span>Unstaged</span><span class="mono">{{ unstagedFiles.length }}</span></div>
      <div v-if="!unstagedFiles.length" class="git-empty-note">Нет изменений в рабочей копии.</div>
      <div
        v-for="change in unstagedFiles"
        :key="'unstaged:' + change.path + ':' + (change.old_path || '')"
        class="git-file-row"
      >
        <button
          type="button"
          class="git-file-main"
          :title="change.old_path ? change.old_path + ' → ' + change.path : change.path"
          @click="openDiffTab(change.path, 'unstaged')"
        >
          <span class="mono git-m">{{ change.status }}</span>
          <span class="git-file-path mono">{{ change.path }}</span>
          <span v-if="change.old_path" class="git-file-old mono">← {{ change.old_path }}</span>
        </button>
        <button type="button" class="git-action" title="Stage целиком" @click="stageFile(change.path)">+</button>
      </div>
    </div>

    <div class="commit-box">
      <textarea
        v-model="gitCommitMessage"
        class="mono"
        placeholder="Сообщение коммита"
        @keydown.ctrl.enter.prevent="commitStaged"
      />
      <CatButton variant="primary" size="sm" block :disabled="!canCommit" @click="commitStaged">
        Commit staged ({{ stagedFiles.length }})
      </CatButton>
      <div v-if="gitError" class="git-error mono">{{ gitError }}</div>
      <div v-if="gitHead" class="git-empty-note mono">HEAD {{ gitHead }}</div>
    </div>
  </template>
</template>
