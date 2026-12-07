<script setup lang="ts">
import { onMounted } from 'vue';
import { useWorkspace } from '../context';
import { isSubagentActive } from '../subagents';
import { executionStatus } from '../panes/execution/toolMeta';
import { CatButton, CatIcon } from '../ui';

const workspace = useWorkspace();
const {
  subagentTasks,
  crons,
  loadCrons,
  refreshSubagentTasks,
  cancelSubagentTask,
  newCronName,
  newCronSched,
  newCronPrompt,
  addCron,
  removeCron,
} = workspace;

onMounted(() => {
  void loadCrons();
  void refreshSubagentTasks();
});
</script>

<template>
  <div class="sec-row"><span>Сабагенты</span><span class="mono">{{ subagentTasks.length }}</span></div>
  <div v-if="!subagentTasks.length" class="git-empty-note">Запускаются основным агентом через role-based tool.</div>
  <div v-for="task in subagentTasks" :key="task.id" class="list-item">
    <span class="item-left">
      <span class="dot" :class="executionStatus(task.status).tone" />
      <span class="item-label mono">{{ task.role_snapshot?.name || 'role' }} · {{ executionStatus(task.status).label }}</span>
    </span>
    <button
      v-if="isSubagentActive(task.status)"
      type="button"
      class="git-action"
      title="Остановить сабагента"
      @click="cancelSubagentTask(task.id)"
    >
      Стоп
    </button>
  </div>
  <div class="sec-row" style="margin-top: 8px"><span>Кроны</span><span class="mono">{{ crons.length }}</span></div>
  <div style="display: flex; flex-direction: column; gap: 4px; padding: 0 4px 8px">
    <input v-model="newCronName" placeholder="Имя крона" class="model-select" />
    <input v-model="newCronSched" placeholder="0 3 * * *" class="model-select mono" />
    <div style="display: flex; gap: 4px">
      <input v-model="newCronPrompt" placeholder="Промпт..." class="model-select" style="flex: 1; min-width: 0" />
      <CatButton variant="secondary" size="xs" icon-only aria-label="Добавить крон" title="Добавить крон" @click="addCron">
        <CatIcon name="plus" :size="13" />
      </CatButton>
    </div>
  </div>
  <div v-for="cron in crons" :key="cron.id" class="list-item">
    <span class="item-left"><span class="item-label mono">{{ cron.name }} ({{ cron.schedule }})</span></span>
    <button type="button" class="tab-close" @click="removeCron(cron.id)">×</button>
  </div>
</template>
