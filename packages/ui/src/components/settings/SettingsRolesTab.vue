<script setup lang="ts">
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import { CatButton, CatEmptyState, CatIcon, CatInput } from '../../ui';

const workspace = useWorkspace();
const {
  roles,
  newRoleName,
  newRoleProvider,
  newRoleModel,
  newRoleThinking,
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
  <CatEmptyState
    v-if="!roles.length"
    icon="sparkles"
    title="Ролей пока нет"
    description="Добавьте роль выше, чтобы делегировать задачи сабагентам с нужным провайдером и моделью."
  />
  <div
    v-for="role in roles"
    :key="role.id"
    class="provider-card"
    style="flex-direction: row; align-items: center; justify-content: space-between"
  >
    <div class="mono" style="font-size: 12px">
      <strong>{{ role.name }}</strong> · {{ providerName(role.provider) }} / {{ modelName(role.provider, role.model)
      }}<template v-if="role.thinking"> · thinking={{ role.thinking }}</template>
    </div>
    <CatButton variant="danger" size="xs" @click="removeRole(role.id)">Удалить</CatButton>
  </div>
</template>
