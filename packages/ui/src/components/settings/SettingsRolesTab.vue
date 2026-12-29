<script setup lang="ts">
import { t } from '../../i18n/index.ts';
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
const createFormOpen = ref(false);

async function submitNewRole() {
  if (!newRoleName.value.trim() || !newRoleProvider.value || !newRoleModel.value) return;
  await addRole();
  createFormOpen.value = false;
}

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
      <h3>{{ t('subagentRoles') }}</h3>
      <p class="settings-sub">{{ t('providerAndModelForDelegatedTasks') }}</p>
    </div>
    <CatButton
      :variant="createFormOpen ? 'ghost' : 'secondary'"
      size="sm"
      @click="createFormOpen = !createFormOpen"
    >
      <CatIcon :name="createFormOpen ? 'close' : 'plus'" :size="13" />
      {{ createFormOpen ? t('hideForm') : t('createRole') }}
    </CatButton>
  </div>

  <div v-if="createFormOpen" class="role-form-card">
    <div class="role-form-head">
      <strong>{{ t('createRole') }}</strong>
    </div>
    <div class="field-grid--2">
      <CatInput
        v-model="newRoleName"
        size="sm"
        :label="t('roleName')"
        :placeholder="t('roleNameEGSmol')"
      />
      <div class="field-label">
        <span>{{ t('provider') }}</span>
        <SelectMenu
          :model-value="newRoleProvider"
          :options="roleProviderOptions"
          :placeholder="t('provider')"
          :title="newRoleProvider ? providerName(newRoleProvider) : t('roleProvider')"
          @update:model-value="(value) => (newRoleProvider = value)"
        />
      </div>
      <div class="field-label">
        <span>{{ t('model') }}</span>
        <SelectMenu
          :model-value="newRoleModel"
          :options="roleModelOptions"
          :disabled="!roleModelOptions.length"
          :placeholder="t('model')"
          :title="newRoleModel ? modelName(newRoleProvider, newRoleModel) : t('roleModel')"
          :search-placeholder="t('searchModels')"
          @update:model-value="(value) => (newRoleModel = value)"
        />
      </div>
      <div class="field-label">
        <span>{{ t('roleThinkingMode') }}</span>
        <SelectMenu
          :model-value="newRoleThinking"
          :options="roleThinkingOptions"
          placeholder="thinking"
          :title="t('roleThinkingMode')"
          @update:model-value="(value) => (newRoleThinking = value)"
        />
      </div>
    </div>
    <CatTextarea
      v-model="newRolePrompt"
      size="sm"
      :rows="3"
      :label="t('rolePrompt')"
      :placeholder="t('optionalRolePromptSpecifyingTheSubagent')"
      :aria-label="t('rolePrompt')"
    />
    <div class="role-form-footer">
      <CatButton variant="ghost" size="sm" @click="createFormOpen = false">
        {{ t('cancel') }}
      </CatButton>
      <CatButton
        variant="primary"
        size="sm"
        :disabled="!newRoleName.trim() || !newRoleProvider || !newRoleModel"
        @click="submitNewRole"
      >
        <CatIcon name="plus" :size="14" />
        {{ t('createRole') }}
      </CatButton>
    </div>
  </div>

  <CatEmptyState
    v-if="!roles.length"
    icon="users"
    :title="t('noRolesYet')"
    :description="t('addARoleAboveToDelegate')"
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
              <template v-if="role.prompt"> · {{ t('rolePromptSet').replace(/^\s*·\s*/, '') }}</template>
              <template v-if="roleOverrideCount(role)">
                · {{ t('policyPrefix').replace(/^\s*·\s*/, '') }} {{ roleOverrideCount(role) }}
              </template>
              <template v-else> · {{ t('policyInherited').replace(/^\s*·\s*/, '') }}</template>
            </span>
          </span>
        </button>
        <CatButton
          variant="ghost"
          size="xs"
          icon-only
          class="role-del-btn"
          :title="t('deleteRole')"
          :aria-label="t('deleteRole')"
          @click="removeRole(role.id)"
        >
          <CatIcon name="trash" :size="13" />
        </CatButton>
      </div>
      <div v-if="isExpanded(role.id) && drafts[role.id]" class="role-details">
        <div class="field-grid--2">
          <CatInput
            v-model="drafts[role.id]!.name"
            size="sm"
            :label="t('roleName')"
            :placeholder="t('roleName')"
            :aria-label="t('roleName')"
          />
          <div class="field-label">
            <span>{{ t('provider') }}</span>
            <SelectMenu
              :model-value="drafts[role.id]!.provider"
              :options="roleProviderOptions"
              :placeholder="t('provider')"
              :title="drafts[role.id]!.provider ? providerName(drafts[role.id]!.provider) : t('roleProvider')"
              @update:model-value="(value) => setDraftProvider(role.id, value)"
            />
          </div>
          <div class="field-label">
            <span>{{ t('model') }}</span>
            <SelectMenu
              :model-value="drafts[role.id]!.model"
              :options="roleModelsFor(drafts[role.id]!.provider)"
              :disabled="!roleModelsFor(drafts[role.id]!.provider).length"
              :placeholder="t('model')"
              :title="
                drafts[role.id]!.model
                  ? modelName(drafts[role.id]!.provider, drafts[role.id]!.model)
                  : t('roleModel')
              "
              :search-placeholder="t('searchModels')"
              @update:model-value="(value) => setDraftModel(role.id, value)"
            />
          </div>
          <div class="field-label">
            <span>{{ t('roleThinkingMode') }}</span>
            <SelectMenu
              :model-value="drafts[role.id]!.thinking"
              :options="roleThinkingFor(drafts[role.id]!.provider, drafts[role.id]!.model)"
              placeholder="thinking"
              :title="t('roleThinkingMode')"
              @update:model-value="(value) => (drafts[role.id]!.thinking = value)"
            />
          </div>
        </div>
        <CatTextarea
          v-model="drafts[role.id]!.prompt"
          size="sm"
          class="role-edit-prompt"
          :rows="3"
          :label="t('rolePrompt')"
          :placeholder="t('optionalRolePromptSpecifyingTheSubagent')"
          :aria-label="t('rolePrompt')"
        />
        <div class="role-policy">
          <div class="role-policy-head">
            <span class="role-policy-title">{{ t('rolePolicy') }}</span>
            <span class="role-policy-hint">
              {{ t('separateRulesForSubagentEffectsAnd') }}
            </span>
          </div>
          <PolicyRuleList
            :levels="drafts[role.id]!.policy_overrides"
            allow-inherit
            :aria-label-prefix="`${t('rolePolicy')} ${role.name}`"
            @update:level="(effect, level) => setRoleEffectLevel(role.id, effect, level)"
          />
          <div class="role-policy-tools">
            <span class="role-policy-tools-label">{{ t('roleTools') }}</span>
            <span v-if="roleAllowedTools(role.id).length" class="mono role-policy-tools-list">
              {{ roleAllowedTools(role.id).join(', ') }}
            </span>
            <span v-else class="role-policy-tools-empty">{{ t('noTools') }}</span>
          </div>
        </div>
        <div class="role-edit-actions">
          <span v-if="errorById[role.id]" class="role-edit-error">{{ errorById[role.id] }}</span>
          <span v-else-if="savedId === role.id && !isDirty(role)" class="role-edit-saved">
            {{ t('saved') }}
          </span>
          <div class="role-edit-buttons">
            <CatButton
              v-if="isDirty(role)"
              variant="ghost"
              size="sm"
              :disabled="savingId === role.id"
              @click="resetDraft(role)"
            >
              {{ t('reset') }}
            </CatButton>
            <CatButton
              variant="primary"
              size="sm"
              :disabled="!canSave(role)"
              @click="saveRole(role)"
            >
              {{ savingId === role.id ? t('saving') : t('save') }}
            </CatButton>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.role-form-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px 16px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
}

.role-form-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--ds-text-sm);
}

.role-form-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--ds-border-subtle);
}

.role-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border-subtle);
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
  padding: 10px 12px;
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.role-row-head:hover {
  background: var(--ds-bg-elev);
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
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.role-row-name {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.role-row-meta {
  font-size: var(--ds-text-xs);
  line-height: 1.4;
  color: var(--ds-text-dim);
}

.role-del-btn:hover {
  color: var(--ds-err);
}

.role-details {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px 14px 14px 32px;
  border-top: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-elev);
}

.role-policy {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--ds-border-subtle);
}

.role-policy-head {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.role-policy-title {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.role-policy-hint {
  font-size: var(--ds-text-xs);
  line-height: 1.4;
  color: var(--ds-text-dim);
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
