<script setup lang="ts">
import { computed, ref } from 'vue';
import { useWorkspace } from '../../context';
import type { MessagePart, ToolCallLog } from '../../types';
import { CatIcon } from '../../ui';
import { summarizeFileChanges, type FileChangeSummary } from './toolMeta';

const props = defineProps<{
  parts: readonly MessagePart[];
}>();

const workspace = useWorkspace();
const expanded = ref(false);

const changes = computed<FileChangeSummary[]>(() => {
  const allCalls: ToolCallLog[] = [];
  for (const part of props.parts) {
    if (part.part_type === 'tools' && part.tool_calls?.length) {
      allCalls.push(...part.tool_calls);
    }
  }
  return summarizeFileChanges(allCalls);
});

const totalAdded = computed(() => changes.value.reduce((acc, item) => acc + item.added, 0));
const totalRemoved = computed(() => changes.value.reduce((acc, item) => acc + item.removed, 0));

function fileLabel(count: number): string {
  const mod10 = count % 10;
  const mod100 = count % 100;
  if (mod10 === 1 && mod100 !== 11) return `${count} файл`;
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) return `${count} файла`;
  return `${count} файлов`;
}

function openFile(path: string) {
  void workspace.openCodeTab(path);
}
</script>

<template>
  <div v-if="changes.length > 0" class="turn-changes">
    <button
      type="button"
      class="turn-changes__bar"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      <CatIcon name="file-code" :size="13" />
      <span class="turn-changes__title">Изменено {{ fileLabel(changes.length) }}</span>
      <span v-if="totalAdded > 0 || totalRemoved > 0" class="turn-changes__stats mono">
        <span v-if="totalAdded > 0" class="is-add">+{{ totalAdded }}</span>
        <span v-if="totalRemoved > 0" class="is-del">-{{ totalRemoved }}</span>
      </span>
      <CatIcon class="turn-changes__chev" :name="expanded ? 'chevron-down' : 'chevron-right'" :size="12" />
    </button>

    <ul v-if="expanded" class="turn-changes__list">
      <li v-for="file in changes" :key="file.path" class="turn-changes__item">
        <button type="button" class="turn-changes__file mono" :title="file.path" @click="openFile(file.path)">
          <span class="turn-changes__path">{{ file.path }}</span>
          <span v-if="file.added > 0 || file.removed > 0" class="turn-changes__stats">
            <span v-if="file.added > 0" class="is-add">+{{ file.added }}</span>
            <span v-if="file.removed > 0" class="is-del">-{{ file.removed }}</span>
          </span>
          <span
            v-else
            class="turn-changes__op-badge"
            :class="`turn-changes__op-badge--${file.operation}`"
          >{{ file.operationLabel }}</span>
        </button>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.turn-changes {
  margin-top: 8px;
  border: 1px solid var(--border-subtle);
  border-radius: 7px;
  background: var(--bg-elev);
  overflow: hidden;
  font-size: 11.5px;
}

.turn-changes__bar {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 5px 10px;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  text-align: left;
  font-size: 11.5px;
}

.turn-changes__bar:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.turn-changes__title {
  font-weight: 500;
  color: var(--text);
}

.turn-changes__stats {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 11px;
}

.turn-changes__stats .is-add {
  color: var(--ok, #4ade80);
}

.turn-changes__stats .is-del {
  color: var(--err, #f87171);
}

.turn-changes__chev {
  margin-left: auto;
}

.turn-changes__list {
  list-style: none;
  margin: 0;
  padding: 4px 6px 6px;
  border-top: 1px solid var(--border-subtle);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.turn-changes__file {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 6px;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--text-muted);
  font-size: 11.5px;
  cursor: pointer;
  text-align: left;
}

.turn-changes__file:hover {
  background: var(--bg-hover);
  color: var(--accent);
}

.turn-changes__path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.turn-changes__op-badge {
  flex: none;
  padding: 0 5px;
  border: 1px solid var(--border-subtle);
  border-radius: 4px;
  font-size: 10px;
  line-height: 1.6;
  color: var(--text-muted);
}

.turn-changes__op-badge--written {
  color: var(--ok, #4ade80);
}

.turn-changes__op-badge--deleted {
  color: var(--err, #f87171);
}

.turn-changes__op-badge--moved {
  color: var(--accent);
}
</style>
