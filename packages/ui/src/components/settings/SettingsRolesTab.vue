<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import type { PermissionLevel, Role } from '../../types';
import { CatButton, CatEmptyState, CatIcon, CatInput, CatTextarea } from '../../ui';
import PolicyRuleList from '../PolicyRuleList.vue';
import {
  allowedToolsForRole,
  levelsToRoleOverrides,
  profileLevels,
  roleOverridesToLevels,
  samePolicyLevels,
  type EffectKey,
  type PolicyLevels,
} from '../../policy';

interface RoleDraft {
  name: string;
  provider: string;
  model: string;
  thinking: string;
  prompt: string;
  policy_overrides: PolicyLevels;
}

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
  roleModelsFor,
  roleThinkingFor,
  providerName,
  modelName,
  addRole,
  updateRole,
  removeRole,
  policyProfile,
} = workspace;

const basePolicy = computed<PolicyLevels>(() =>
  profileLevels(policyProfile?.value as Parameters<typeof profileLevels>[0]),
);

onMounted(() => {
  const load = workspace.loadPolicyProfile;
  if (typeof load === 'function') {
    void Promise.resolve(load()).catch(() => undefined);
  }
});

const expandedIds = ref<Record<string, boolean>>({});
const drafts = ref<Record<string, RoleDraft>>({});
const savingId = ref('');
const errorById = ref<Record<string, string>>({});
const savedId = ref('');

function draftFromRole(role: Role): RoleDraft {
  return {
    name: role.name,
    provider: role.provider,
    model: role.model,
    thinking: role.thinking || '',
    prompt: role.prompt || '',
    policy_overrides: roleOverridesToLevels(role.policy_overrides),
  };
}

function isExpanded(id: string): boolean {
  return Boolean(expandedIds.value[id]);
}

function toggleRole(role: Role) {
  const expanding = !expandedIds.value[role.id];
  if (expanding) {
    drafts.value = { ...drafts.value, [role.id]: draftFromRole(role) };
    const nextErrors = { ...errorById.value };
    delete nextErrors[role.id];
    errorById.value = nextErrors;
    if (savedId.value === role.id) savedId.value = '';
  }
  expandedIds.value = { ...expandedIds.value, [role.id]: expanding };
}

function setDraftProvider(roleId: string, provider: string) {
  const draft = drafts.value[roleId];
  if (!draft) return;
  const models = roleModelsFor(provider);
  const modelValid = models.some((option) => option.value === draft.model);
  const nextModel = modelValid ? draft.model : '';
  const thinkingValid =
    nextModel && roleThinkingFor(provider, nextModel).some((option) => option.value === draft.thinking);
  drafts.value = {
    ...drafts.value,
    [roleId]: {
      ...draft,
      provider,
      model: nextModel,
      thinking: thinkingValid ? draft.thinking : '',
    },
  };
  if (savedId.value === roleId) savedId.value = '';
}

function setDraftModel(roleId: string, model: string) {
  const draft = drafts.value[roleId];
  if (!draft) return;
  const thinkingValid = roleThinkingFor(draft.provider, model).some(
    (option) => option.value === draft.thinking,
  );
  drafts.value = {
    ...drafts.value,
    [roleId]: {
      ...draft,
      model,
      thinking: thinkingValid ? draft.thinking : '',
    },
  };
  if (savedId.value === roleId) savedId.value = '';
}

function setRoleEffectLevel(roleId: string, effect: EffectKey, level: PermissionLevel | '') {
  const draft = drafts.value[roleId];
  if (!draft) return;
  const next: PolicyLevels = { ...draft.policy_overrides };
  if (level === '') delete next[effect];
  else next[effect] = level;
  drafts.value = {
    ...drafts.value,
    [roleId]: {
      ...draft,
      policy_overrides: next,
    },
  };
  if (savedId.value === roleId) savedId.value = '';
}

function roleAllowedTools(roleId: string): string[] {
  const draft = drafts.value[roleId];
  if (!draft) return [];
  return allowedToolsForRole(draft.policy_overrides, basePolicy.value);
}

function roleOverrideCount(role: Role): number {
  return levelsToRoleOverrides(roleOverridesToLevels(role.policy_overrides)).length;
}

function isDirty(role: Role): boolean {
  const draft = drafts.value[role.id];
  if (!draft) return false;
  return (
    draft.name.trim() !== role.name.trim() ||
    draft.provider !== role.provider ||
    draft.model.trim() !== role.model.trim() ||
    draft.thinking.trim() !== (role.thinking || '').trim() ||
    draft.prompt.trim() !== (role.prompt || '').trim() ||
    !samePolicyLevels(draft.policy_overrides, roleOverridesToLevels(role.policy_overrides))
  );
}

function canSave(role: Role): boolean {
  const draft = drafts.value[role.id];
  if (!draft) return false;
  return Boolean(
    draft.name.trim() &&
      draft.provider &&
      draft.model.trim() &&
      savingId.value !== role.id &&
      isDirty(role),
  );
}

function resetDraft(role: Role) {
  drafts.value = { ...drafts.value, [role.id]: draftFromRole(role) };
  const nextErrors = { ...errorById.value };
  delete nextErrors[role.id];
  errorById.value = nextErrors;
  if (savedId.value === role.id) savedId.value = '';
}

async function saveRole(role: Role) {
  const draft = drafts.value[role.id];
  if (!draft || !canSave(role)) return;
  savingId.value = role.id;
  savedId.value = '';
  const nextErrors = { ...errorById.value };
  delete nextErrors[role.id];
  errorById.value = nextErrors;
  try {
    const updated = await updateRole(role.id, {
      name: draft.name,
      provider: draft.provider,
      model: draft.model,
      thinking: draft.thinking,
      policy_overrides: levelsToRoleOverrides(draft.policy_overrides),
      prompt: draft.prompt,
    });
    drafts.value = { ...drafts.value, [role.id]: draftFromRole(updated) };
    savedId.value = role.id;
  } catch (err) {
    errorById.value = {
      ...errorById.value,
      [role.id]: err instanceof Error ? err.message : String(err),
    };
  } finally {
    savingId.value = '';
  }
}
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
    <div
      v-for="role in roles"
      :key="role.id"
      class="role-row"
      :class="{ 'is-expanded': isExpanded(role.id) }"
    >
      <div class="role-row-head">
        <button
          type="button"
          class="role-toggle"
          :aria-expanded="isExpanded(role.id)"
          @click="toggleRole(role)"
        >
          <CatIcon
            :name="isExpanded(role.id) ? 'chevron-down' : 'chevron-right'"
            :size="12"
            class="role-chev"
            aria-hidden="true"
          />
          <span class="role-row-main">
            <strong class="role-row-name">{{ role.name }}</strong>
            <span class="role-row-meta mono">
              {{ providerName(role.provider) }} / {{ modelName(role.provider, role.model) }}
              <template v-if="role.thinking"> · thinking: {{ role.thinking }}</template>
              <template v-if="role.prompt"> · промпт роли задан</template>
              <template v-if="roleOverrideCount(role)">
                · политика: {{ roleOverrideCount(role) }}
              </template>
              <template v-else> · политика: как в общей</template>
            </span>
          </span>
        </button>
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
      <div v-if="isExpanded(role.id) && drafts[role.id]" class="role-details">
        <div class="role-edit-row">
          <CatInput
            v-model="drafts[role.id]!.name"
            size="sm"
            placeholder="Имя роли"
            class="role-name"
            aria-label="Имя роли"
          />
          <SelectMenu
            class="role-provider"
            :model-value="drafts[role.id]!.provider"
            :options="roleProviderOptions"
            placeholder="Провайдер"
            :title="drafts[role.id]!.provider ? providerName(drafts[role.id]!.provider) : 'Провайдер роли'"
            @update:model-value="(value) => setDraftProvider(role.id, value)"
          />
          <SelectMenu
            class="role-model"
            :model-value="drafts[role.id]!.model"
            :options="roleModelsFor(drafts[role.id]!.provider)"
            :disabled="!roleModelsFor(drafts[role.id]!.provider).length"
            placeholder="Модель"
            :title="
              drafts[role.id]!.model
                ? modelName(drafts[role.id]!.provider, drafts[role.id]!.model)
                : 'Модель роли'
            "
            search-placeholder="Поиск по модели…"
            @update:model-value="(value) => setDraftModel(role.id, value)"
          />
          <SelectMenu
            class="role-thinking"
            :model-value="drafts[role.id]!.thinking"
            :options="roleThinkingFor(drafts[role.id]!.provider, drafts[role.id]!.model)"
            placeholder="thinking"
            title="Режим thinking роли"
            @update:model-value="(value) => (drafts[role.id]!.thinking = value)"
          />
        </div>
        <CatTextarea
          v-model="drafts[role.id]!.prompt"
          class="role-edit-prompt"
          :rows="3"
          placeholder="Промпт роли (необязательно): специализация сабагента после базового промпта Cathedral"
          aria-label="Промпт роли"
        />
        <div class="role-policy">
          <div class="role-policy-head">
            <span class="role-policy-title">Политика роли</span>
            <span class="role-policy-hint">
              Отдельные правила для эффектов и инструментов сабагента. Внутри сабагента
              «Спрашивать» становится запретом, а вложенные сабагенты запрещены всегда.
            </span>
          </div>
          <PolicyRuleList
            :levels="drafts[role.id]!.policy_overrides"
            allow-inherit
            :aria-label-prefix="`Политика роли ${role.name}`"
            @update:level="(effect, level) => setRoleEffectLevel(role.id, effect, level)"
          />
          <div class="role-policy-tools">
            <span class="role-policy-tools-label">Инструменты роли:</span>
            <span v-if="roleAllowedTools(role.id).length" class="mono role-policy-tools-list">
              {{ roleAllowedTools(role.id).join(', ') }}
            </span>
            <span v-else class="role-policy-tools-empty">ни одного инструмента</span>
          </div>
        </div>
        <div class="role-edit-actions">
          <span v-if="errorById[role.id]" class="role-edit-error">{{ errorById[role.id] }}</span>
          <span v-else-if="savedId === role.id && !isDirty(role)" class="role-edit-saved">
            Сохранено
          </span>
          <div class="role-edit-buttons">
            <CatButton
              v-if="isDirty(role)"
              variant="ghost"
              size="sm"
              :disabled="savingId === role.id"
              @click="resetDraft(role)"
            >
              Сбросить
            </CatButton>
            <CatButton
              variant="primary"
              size="sm"
              :disabled="!canSave(role)"
              @click="saveRole(role)"
            >
              {{ savingId === role.id ? 'Сохранение…' : 'Сохранить' }}
            </CatButton>
          </div>
        </div>
      </div>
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
  flex-direction: column;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.role-row:last-child {
  border-bottom: 0;
}

.role-row-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 9px 12px;
}

.role-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1;
  min-width: 0;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}

.role-chev {
  flex: none;
  color: var(--ds-text-dim);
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

.role-details {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px 12px 32px;
  border-top: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-elev);
}

.role-edit-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.role-policy {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.role-policy-head {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.role-policy-title {
  font-size: var(--ds-text-base);
  font-weight: 600;
  color: var(--ds-text);
}

.role-policy-hint {
  font-size: var(--ds-text-xs);
  line-height: 1.4;
  color: var(--ds-text-muted);
}

.role-policy-tools {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 6px;
  font-size: var(--ds-text-xs);
}

.role-policy-tools-label {
  color: var(--ds-text-muted);
}

.role-policy-tools-list {
  color: var(--ds-text);
}

.role-policy-tools-empty {
  color: var(--ds-text-dim);
}

.role-edit-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.role-edit-buttons {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-left: auto;
}

.role-edit-error {
  font-size: var(--ds-text-xs);
  color: var(--ds-err);
}

.role-edit-saved {
  font-size: var(--ds-text-xs);
  color: var(--ds-ok);
}
</style>
