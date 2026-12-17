<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { useWorkspace } from '../context';
import { CatBadge, CatButton, CatModal } from '../ui';

const workspace = useWorkspace();
const {
  activeProject,
  pickerFilter,
  pickerIndex,
  pickerPath,
  pickerBusy,
  pickerError,
  filteredProjects,
  fsPath,
  fsParent,
  fsDirs,
  fsLoading,
  fsError,
  closeProjectPicker,
  chooseProject,
  forgetProject,
  openProjectPath,
  browseDirs,
  onPickerKey,
} = workspace;
</script>

<template>
  <CatModal
    :open="true"
    :title="t('project')"
    size="lg"
    class="project-picker-dialog"
    body-class="project-picker-modal-body"
    :closable="Boolean(activeProject)"
    @close="closeProjectPicker"
  >
    <div class="project-picker">
      <input
        v-model="pickerFilter"
        class="model-select picker-filter"
        :placeholder="t('filterByNameOrPath')"
        :aria-label="t('filterRecentProjects')"
        autofocus
        @input="pickerIndex = 0"
        @keydown.stop="onPickerKey"
      />
      <div class="picker-list">
        <p v-if="!filteredProjects.length" class="picker-empty">{{ t('noRecentProjects') }}</p>
        <div
          v-for="(project, index) in filteredProjects"
          :key="project.id"
          class="picker-row"
          :class="{ active: index === pickerIndex, unavailable: !project.exists }"
          :title="project.root_path"
          @click="chooseProject(project)"
          @mousemove="pickerIndex = index"
        >
          <span class="item-left">
            <span class="picker-name">{{ project.name }}</span>
            <span class="picker-path mono">{{ project.root_path }}</span>
          </span>
          <span class="picker-side">
            <CatBadge v-if="project.is_git" tone="neutral" mono>git</CatBadge>
            <CatBadge v-if="!project.exists" tone="err">{{ t('unavailable') }}</CatBadge>
            <CatButton v-if="!project.exists" variant="danger" size="xs" @click.stop="forgetProject(project)">
              {{ t('removeFromRecentProjects') }}
            </CatButton>
          </span>
        </div>
      </div>
      <div class="picker-open">
        <input
          v-model="pickerPath"
          class="model-select mono picker-filter"
          :placeholder="t('folderPathEGHomeMe')"
          @keydown.enter.stop.prevent="openProjectPath(pickerPath)"
        />
        <CatButton variant="primary" size="sm" :disabled="pickerBusy || !pickerPath.trim()" @click="openProjectPath(pickerPath)">
          {{ t('open') }}
        </CatButton>
      </div>
      <div class="picker-browse">
        <div class="picker-browse-head">
          <CatButton variant="secondary" size="sm" :disabled="!fsParent" :title="t('up')" @click="browseDirs(fsParent)">..</CatButton>
          <span class="picker-path mono grow">{{ fsPath }}</span>
          <CatButton variant="primary" size="sm" :disabled="!fsPath" @click="openProjectPath(fsPath)">
            {{ t('selectThisFolder') }}
          </CatButton>
        </div>
        <div v-if="fsLoading" class="picker-empty">{{ t('loading') }}</div>
        <div v-else-if="fsError" class="picker-empty picker-error-text">{{ fsError }}</div>
        <div v-else class="picker-dirs">
          <button
            v-for="dir in fsDirs"
            :key="dir.path"
            type="button"
            class="picker-dir mono"
            :title="dir.path"
            @click="browseDirs(dir.path)"
          >
            <span>{{ dir.name }}</span>
            <CatBadge v-if="dir.is_git" tone="neutral" mono>git</CatBadge>
          </button>
          <p v-if="!fsDirs.length" class="picker-empty">{{ t('noSubfolders') }}</p>
        </div>
      </div>
      <p v-if="pickerError" class="picker-error">{{ pickerError }}</p>
    </div>
  </CatModal>
</template>
