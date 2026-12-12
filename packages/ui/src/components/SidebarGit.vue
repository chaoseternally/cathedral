<script setup lang="ts">
import { useWorkspace } from '../context';
import { useBuiltinEnabled } from '../plugins/context';
import { CatButton, CatIcon, CatTextarea } from '../ui';

const workspace = useWorkspace();
/** The whole Git surface belongs to `cathedral-git`; hiding it follows the plugin toggle. */
const gitEnabled = useBuiltinEnabled('cathedral-git');
const {
  activeProject,
  isGitRepo,
  gitChangeCount,
  stagedFiles,
  unstagedFiles,
  gitCommitMessage,
  gitError,
  gitBusy,
  gitHead,
  canCommit,
  openFullDiffTab,
  openDiffTab,
  stageFile,
  unstageFile,
  commitStaged,
} = workspace;

async function stageAll() {
  for (const item of [...unstagedFiles.value]) {
    await stageFile(item.path);
  }
}

async function unstageAll() {
  for (const item of [...stagedFiles.value]) {
    await unstageFile(item.path);
  }
}
</script>

<template>
  <div v-if="gitEnabled && !activeProject" class="git-empty">
    <strong>Git — в проекте</strong>
    <span class="mono">Открой папку проекта, чтобы видеть индекс и рабочую копию.</span>
  </div>
  <div v-else-if="gitEnabled && activeProject && !isGitRepo" class="git-empty">
    <strong>Репозиторий не найден</strong>
    <span class="mono">{{ activeProject.root_path }}</span>
  </div>
  <template v-else-if="gitEnabled">
    <div class="git-top-action">
      <CatButton variant="secondary" size="sm" block :disabled="gitChangeCount === 0" @click="openFullDiffTab">
        <CatIcon name="git" :size="13" />
        Полный diff ({{ gitChangeCount }})
      </CatButton>
    </div>

    <div class="git-group">
      <div class="git-group-head">
        <span>В индексе (Staged) · <span class="mono">{{ stagedFiles.length }}</span></span>
        <button
          v-if="stagedFiles.length"
          type="button"
          class="git-group-btn"
          :disabled="gitBusy"
          title="Убрать всё из индекса"
          @click="unstageAll"
        >
          Убрать всё
        </button>
      </div>
      <div v-if="!stagedFiles.length" class="git-empty-note">Пусто — добавьте файлы из списка ниже.</div>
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
        <button
          type="button"
          class="git-action"
          :disabled="gitBusy"
          title="Убрать из индекса"
          aria-label="Убрать из индекса"
          @click="unstageFile(change.path)"
        >
          −
        </button>
      </div>
    </div>

    <div class="git-group">
      <div class="git-group-head">
        <span>Изменения · <span class="mono">{{ unstagedFiles.length }}</span></span>
        <button
          v-if="unstagedFiles.length"
          type="button"
          class="git-group-btn"
          :disabled="gitBusy"
          title="Добавить всё в индекс"
          @click="stageAll"
        >
          В индекс всё
        </button>
      </div>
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
        <button
          type="button"
          class="git-action"
          :disabled="gitBusy"
          title="Добавить в индекс"
          aria-label="Добавить в индекс"
          @click="stageFile(change.path)"
        >
          <CatIcon name="plus" :size="11" />
        </button>
      </div>
    </div>

    <div class="commit-box">
      <CatTextarea
        v-model="gitCommitMessage"
        :rows="3"
        placeholder="Сообщение коммита (Ctrl+Enter)"
        @keydown.ctrl.enter.prevent="commitStaged"
      />
      <CatButton variant="primary" size="sm" block :disabled="!canCommit" :loading="gitBusy" @click="commitStaged">
        Коммит ({{ stagedFiles.length }})
      </CatButton>
      <div v-if="gitError" class="git-error mono">{{ gitError }}</div>
      <div v-if="gitHead" class="git-empty-note mono">HEAD · {{ gitHead }}</div>
    </div>
  </template>
</template>

<style scoped>
.git-top-action {
  padding: 2px 2px 10px;
}

.git-group-btn {
  border: 0;
  background: transparent;
  padding: 0 4px;
  font-size: 10.5px;
  color: var(--ds-text-dim);
  cursor: pointer;
}

.git-group-btn:hover:not(:disabled) {
  color: var(--ds-accent);
}

.git-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
}
</style>
