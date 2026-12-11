<script setup lang="ts">
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import { CatButton, CatEmptyState, CatIcon, CatInput, CatTextarea } from '../../ui';

const workspace = useWorkspace();
const {
  roles,
  newRoleName,
  newRoleProvider,
  newRoleModel,
  newRoleThinking,
  newRolePrompt,
  roleProviderOptions,
  roleModelOptions,
  roleThinkingOptions,
  providerName,
  modelName,
  addRole,
  removeRole,
} = workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Роли сабагентов</h3>
      <p class="settings-sub">Провайдер и модель для делегирования задач. Пусто по умолчанию.</p>
    </div>
  </div>
  <div class="role-add-row">
    <CatInput v-model="newRoleName" size="sm" placeholder="Имя роли (напр. smol)" class="role-name" />
    <SelectMenu
      class="role-provider"
      :model-value="newRoleProvider"
      :options="roleProviderOptions"
      placeholder="Провайдер"
      :title="newRoleProvider ? providerName(newRoleProvider) : 'Провайдер роли'"
      @update:model-value="(value) => (newRoleProvider = value)"
    />
    <SelectMenu
      class="role-model"
      :model-value="newRoleModel"
      :options="roleModelOptions"
      :disabled="!roleModelOptions.length"
      placeholder="Модель"
      :title="newRoleModel ? modelName(newRoleProvider, newRoleModel) : 'Модель роли'"
      search-placeholder="Поиск по модели…"
      @update:model-value="(value) => (newRoleModel = value)"
    />
    <SelectMenu
      class="role-thinking"
      :model-value="newRoleThinking"
      :options="roleThinkingOptions"
      placeholder="thinking"
      title="Режим thinking роли"
      @update:model-value="(value) => (newRoleThinking = value)"
    />
    <CatButton
      variant="primary"
      size="sm"
      icon-only
      :disabled="!newRoleName.trim() || !newRoleProvider || !newRoleModel"
      title="Создать роль"
      aria-label="Создать роль"
      @click="addRole"
    >
      <CatIcon name="plus" :size="14" />
    </CatButton>
  </div>
  <CatTextarea
    v-model="newRolePrompt"
    class="role-prompt"
    :rows="2"
    placeholder="Промпт роли (необязательно): специализация сабагента после базового промпта Cathedral"
    title="Промпт роли"
    aria-label="Промпт роли"
  />
  <CatEmptyState
    v-if="!roles.length"
    icon="sparkles"
    title="Ролей пока нет"
    description="Добавьте роль выше, чтобы делегировать задачи сабагентам с нужным провайдером и моделью."
  />
  <div v-if="roles.length" class="role-list">
    <div v-for="role in roles" :key="role.id" class="role-row">
      <div class="role-row-main">
        <strong class="role-row-name">{{ role.name }}</strong>
        <span class="role-row-meta mono">
          {{ providerName(role.provider) }} / {{ modelName(role.provider, role.model) }}
          <template v-if="role.thinking"> · thinking: {{ role.thinking }}</template>
          <template v-if="role.prompt"> · промпт роли задан</template>
        </span>
      </div>
      <CatButton
        variant="ghost"
        size="xs"
        icon-only
        class="role-del-btn"
        title="Удалить роль"
        aria-label="Удалить роль"
        @click="removeRole(role.id)"
      >
        <CatIcon name="trash" :size="13" />
      </CatButton>
    </div>
  </div>
</template>

<style scoped>
.role-prompt {
  margin-top: 8px;
}

.role-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.role-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 9px 12px;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.role-row:last-child {
  border-bottom: 0;
}

.role-row-main {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
}

.role-row-name {
  font-size: var(--ds-text-base);
  color: var(--ds-text);
}

.role-row-meta {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
}

.role-del-btn:hover {
  color: var(--ds-err);
}
</style>
