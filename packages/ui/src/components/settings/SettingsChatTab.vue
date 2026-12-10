<script setup lang="ts">
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import { CatButton } from '../../ui';

const workspace = useWorkspace();
const { defaultModelKey, defaultModelOptions, defaultSaving, defaultStatus, availableModels, saveDefaultModel } =
  workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Чат</h3>
      <p class="settings-sub">Модель по умолчанию для новых чатов. Существующие чаты не затрагиваются.</p>
    </div>
  </div>

  <label class="field-label">
    <span>Модель по умолчанию для новых чатов</span>
    <SelectMenu
      v-model="defaultModelKey"
      :options="defaultModelOptions"
      placeholder="Не задана — новый чат ждёт выбора модели"
      search-placeholder="Поиск по модели или провайдеру…"
      title="Модель по умолчанию для новых чатов"
    />
  </label>

  <div class="card-actions">
    <CatButton variant="primary" size="sm" :loading="defaultSaving" @click="saveDefaultModel">Сохранить</CatButton>
    <span v-if="defaultStatus" class="settings-status-ok">{{ defaultStatus }}</span>
  </div>

  <p class="settings-sub">
    Список моделей берётся из подключённых провайдеров ({{ availableModels.length }}). Если модель не задана,
    композер нового чата остаётся пустым до первого выбора.
  </p>
</template>

<style scoped>
.settings-status-ok {
  margin-left: auto;
  font-size: var(--ds-text-sm);
  color: var(--ds-ok);
}
</style>
