<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { useWorkspace } from '../context';
import { isSubagentActive } from '../subagents';
import { subagentsPluginEnabled } from '../plugins/builtins/subagentsPlugin';
import { executionStatus } from '../panes/execution/toolMeta';
import { CatButton, CatIcon, CatInput } from '../ui';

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

const cronFormOpen = ref(false);

onMounted(() => {
  void loadCrons();
  void refreshSubagentTasks();
});

async function submitCron() {
  await addCron();
  if (!newCronName.value.trim()) cronFormOpen.value = false;
}
</script>

<template>
  <template v-if="subagentsPluginEnabled">
    <div class="sec-row">
      <span>Сабагенты</span>
      <span class="mono">{{ subagentTasks.length }}</span>
    </div>
    <div v-if="!subagentTasks.length" class="git-empty-note">Запускаются основным агентом через роли.</div>
    <div v-for="task in subagentTasks" :key="task.id" class="list-item">
      <span class="item-left">
        <span class="dot" :class="executionStatus(task.status).tone" />
        <span class="item-label mono">{{ task.role_snapshot?.name || 'role' }} · {{ executionStatus(task.status).label }}</span>
      </span>
      <CatButton
        v-if="isSubagentActive(task.status)"
        variant="ghost"
        size="xs"
        title="Остановить сабагента"
        @click="cancelSubagentTask(task.id)"
      >
        Стоп
      </CatButton>
    </div>
  </template>

  <div class="sec-row jobs-cron-head">
    <span>Кроны ({{ crons.length }})</span>
    <CatButton
      variant="ghost"
      size="xs"
      @click="cronFormOpen = !cronFormOpen"
    >
      <CatIcon :name="cronFormOpen ? 'close' : 'plus'" :size="12" />
      {{ cronFormOpen ? 'Скрыть' : 'Крон' }}
    </CatButton>
  </div>

  <div v-if="cronFormOpen" class="cron-form">
    <CatInput v-model="newCronName" size="sm" placeholder="Имя крона" />
    <CatInput v-model="newCronSched" size="sm" mono placeholder="0 3 * * *" />
    <CatInput v-model="newCronPrompt" size="sm" placeholder="Промпт задачи…" />
    <CatButton
      variant="primary"
      size="sm"
      block
      :disabled="!newCronName.trim() || !newCronSched.trim() || !newCronPrompt.trim()"
      @click="submitCron"
    >
      Добавить крон
    </CatButton>
  </div>

  <div v-if="!crons.length && !cronFormOpen" class="git-empty-note">
    Нет запланированных задач. Нажмите «+ Крон», чтобы добавить.
  </div>
  <div v-for="cron in crons" :key="cron.id" class="list-item cron-row">
    <span class="item-main">
      <span class="item-title">{{ cron.name }}</span>
      <span class="item-sub mono">{{ cron.schedule }}</span>
    </span>
    <button
      type="button"
      class="item-action danger"
      title="Удалить крон"
      aria-label="Удалить крон"
      @click="removeCron(cron.id)"
    >
      <CatIcon name="trash" :size="12" />
    </button>
  </div>
</template>

<style scoped>
.jobs-cron-head {
  margin-top: 10px;
}

.cron-form {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  margin-bottom: 8px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg);
}

.cron-row .item-action {
  opacity: 0;
}

.cron-row:hover .item-action,
.cron-row:focus-within .item-action {
  opacity: 1;
}
</style>
