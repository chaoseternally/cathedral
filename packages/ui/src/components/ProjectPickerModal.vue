<script setup lang="ts">
import { useWorkspace } from '../context';
import { CatBadge, CatButton, CatIcon } from '../ui';

const workspace = useWorkspace();
const {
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
} = workspace;
</script>

<template>
  <div class="picker-backdrop" @mousedown.self="closeProjectPicker">
    <section class="project-picker" role="dialog" aria-label="Выбор проекта">
      <header class="picker-head">
        <strong>Проект</strong>
        <CatButton variant="ghost" size="xs" icon-only aria-label="Закрыть" title="Закрыть" @click="closeProjectPicker">
          <CatIcon name="close" :size="14" />
        </CatButton>
      </header>
      <input
        v-model="pickerFilter"
        class="model-select picker-filter"
        placeholder="Фильтр по имени или пути"
        autofocus
        @input="pickerIndex = 0"
      />
      <div class="picker-list">
        <p v-if="!filteredProjects.length" class="picker-empty">Нет недавних проектов</p>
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
            <CatBadge v-if="!project.exists" tone="err">недоступен</CatBadge>
            <CatButton v-if="!project.exists" variant="danger" size="xs" @click.stop="forgetProject(project)">
              Удалить из недавних
            </CatButton>
          </span>
        </div>
      </div>
      <div class="picker-open">
        <input
          v-model="pickerPath"
          class="model-select mono picker-filter"
          placeholder="Путь к папке (например /home/me/work)"
          @keydown.enter.stop.prevent="openProjectPath(pickerPath)"
        />
        <CatButton variant="primary" size="sm" :disabled="pickerBusy || !pickerPath.trim()" @click="openProjectPath(pickerPath)">
          Открыть
        </CatButton>
      </div>
      <div class="picker-browse">
        <div class="picker-browse-head">
          <CatButton variant="secondary" size="sm" :disabled="!fsParent" title="Наверх" @click="browseDirs(fsParent)">..</CatButton>
          <span class="picker-path mono grow">{{ fsPath }}</span>
          <CatButton variant="primary" size="sm" :disabled="!fsPath" @click="openProjectPath(fsPath)">
            Выбрать эту папку
          </CatButton>
        </div>
        <div v-if="fsLoading" class="picker-empty">Загрузка…</div>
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
          <p v-if="!fsDirs.length" class="picker-empty">Нет подпапок</p>
        </div>
      </div>
      <p v-if="pickerError" class="picker-error">{{ pickerError }}</p>
    </section>
  </div>
</template>
