import { locale, t } from '../i18n/index.ts';
import { computed, ref, shallowRef, watch } from 'vue';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import { parseModelKey } from '../lib/modelKey';
import { buildModelOptions, formatContextTokens } from '../modelCatalog';
import { mcpPluginEnabled } from '../plugins/enabledFlags';
import type { SelectOption } from '../SelectMenu.vue';
import type {
  AcpAuthInfo,
  AcpLaunchData,
  CompactionConfig,
  HookExecutionLog,
  HookRule,
  McpServer,
  ModelInfo,
  PolicyProfile,
  ProviderStatus,
  Role,
  SkillMeta,
} from '../types';

export type SettingsTab =
  | 'providers'
  | 'chat'
  | 'policy'
  | 'roles'
  | 'context'
  | 'sync'
  | 'skills'
  | 'hooks'
  | 'theme'
  | 'terminal'
  | 'plugins'
  | (string & {});

/** A command line with quotes, or a JSON array, as the hook argv. */
function splitCommand(input: string): string[] {
  const trimmed = input.trim();
  if (!trimmed) return [];
  if (trimmed.startsWith('[')) {
    try {
      const parsed: unknown = JSON.parse(trimmed);
      if (Array.isArray(parsed)) return parsed.map(String);
    } catch {
      // fall through to the shell-like split
    }
  }
  const out: string[] = [];
  let current = '';
  let quote: '"' | "'" | null = null;
  let escaped = false;
  for (const ch of trimmed) {
    if (escaped) {
      current += ch;
      escaped = false;
    } else if (ch === '\\' && quote !== "'") {
      escaped = true;
    } else if (quote) {
      if (ch === quote) quote = null;
      else current += ch;
    } else if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (/\s/.test(ch)) {
      if (current) {
        out.push(current);
        current = '';
      }
    } else {
      current += ch;
    }
  }
  if (current) out.push(current);
  return out;
}

export interface SettingsDeps {
  showNotice(text: string): void;
  refreshContextsForLoaded(): Promise<void>;
  loadTerminalConfig(): Promise<void>;
  activeProjectId(): string;
}

/** Settings state with lazily loaded tabs; nothing tab-only is fetched at boot. */
export function useSettings(deps: SettingsDeps) {
  const providers = shallowRef<ProviderStatus[]>([]);
  /** Agent-reported context usage per session (`acp_context`). */
  const agentContextBySession = shallowRef<
    Record<string, { used_tokens: number; context_size: number; cost_amount: number; cost_currency: string }>
  >({});
  /** Pending provider retry per session (`acp_retry`); cleared when progress resumes. */
  const retryBySession = shallowRef<
    Record<string, { attempt: number; delay_ms: number; message: string }>
  >({});
  const availableModels = shallowRef<ModelInfo[]>([]);
  const modelErrors = ref<Record<string, string>>({});
  const modelsLoading = ref(false);
  const selectedModelKey = ref('');

  const roles = shallowRef<Role[]>([]);
  const skills = shallowRef<SkillMeta[]>([]);
  const mcpServers = shallowRef<McpServer[]>([]);
  const hooks = shallowRef<HookRule[]>([]);
  const hookLogs = shallowRef<HookExecutionLog[]>([]);

  const settingsOpen = ref(false);
  const settingsTab = ref<SettingsTab>('providers');
  const defaultModelKey = ref('');
  const defaultThinking = ref('');
  const defaultSaving = ref(false);
  const defaultStatus = ref('');
  const includeSecrets = ref(false);
  const syncBundle = ref('');
  const syncStatus = ref('');
  const newRoleName = ref('');
  const newRoleProvider = ref('opencode-go');
  const newRoleModel = ref('');
  const newRoleThinking = ref('');
  const newRolePrompt = ref('');
  const opencodeBaseUrl = ref('');
  const opencodeKey = ref('');
  const codexToken = ref('');
  const providerStatusMsg = ref('');
  const newHookName = ref('');
  const newHookEvent = ref('tool_call');
  const newHookMatch = ref('write, edit');
  const newHookCommand = ref('sh -c "exit 0"');
  const newHookTimeout = ref<number | string>(5000);
  const newHookPolicy = ref('');
  const newHookPriority = ref<number | string>(0);
  const hookStatus = ref('');
  const editingHookId = ref('');

  const compactionConfig = ref<CompactionConfig>({
    limit_tokens: 128000,
    autocompact_ratio: 0.8,
    autocompact_enabled: true,
    keep_recent_messages: 6,
    reserve_tokens: 1024,
    project_instructions: true,
    system_prompt: '',
    compaction_provider: '',
    compaction_model: '',
    compaction_thinking: '',
    env_override: false,
  });
  const compactLimit = ref<number | string>(128000);
  const compactPercent = ref<number | string>(80);
  const compactEnabled = ref(true);
  const compactKeep = ref<number | string>(6);
  const compactReserve = ref<number | string>(1024);
  const compactModelKey = ref('');
  const compactThinking = ref('');
  const projectInstructions = ref(true);
  const globalSystemPrompt = ref('');
  const compactStatus = ref('');

  const policyProfile = ref<PolicyProfile>({
    fs_read: 'allow',
    fs_write: 'ask',
    shell: 'ask',
    net: 'deny',
    mcp: 'ask',
    subagent: 'allow',
    use_bwrap: true,
    bwrap_net: false,
  });
  const policySaving = ref(false);
  const policyStatus = ref('');

  let rolesLoaded = false;
  let skillsLoaded = false;
  let compactionLoaded = false;
  let policyLoaded = false;
  let hooksLoaded = false;
  let roleDefaultsApplied = false;

  function applyProviders(list: ProviderStatus[]) {
    providers.value = list;
    const current = list.find((provider) => provider.id === newRoleProvider.value);
    if (!current || !current.configured) {
      newRoleProvider.value = (list.find((provider) => provider.configured) || list[0])?.id || '';
    }
    const opencode = list.find((provider) => provider.id === 'opencode-go');
    if (opencode?.base_url) opencodeBaseUrl.value = opencode.base_url;
  }

  async function refreshModels(force = false) {
    modelsLoading.value = true;
    try {
      const res = await api.listModels(force);
      availableModels.value = res.models.map((model) => ({
        ...model,
        thinking_modes: Array.isArray(model.thinking_modes) ? model.thinking_modes : [],
      }));
      modelErrors.value = res.errors || {};
      if (res.models.length > 0 && !res.models.some((m) => `${m.provider}::${m.id}` === selectedModelKey.value)) {
        selectedModelKey.value = `${res.models[0].provider}::${res.models[0].id}`;
      } else if (res.models.length === 0) {
        selectedModelKey.value = '';
      }
    } finally {
      modelsLoading.value = false;
    }
  }

  async function loadRoles(force = false) {
    if (rolesLoaded && !force) return;
    try {
      roles.value = (await api.listRoles()).roles;
      rolesLoaded = true;
    } catch (err) {
      // A disabled `cathedral-subagents` plugin 404s the roles route: that
      // is an empty list, not an error — startup and the settings shell
      // must carry on without it.
      if (errorMessage(err).startsWith('404')) {
        roles.value = [];
        rolesLoaded = true;
      } else {
        deps.showNotice(t('couldNotLoadRoles') + ' ' + errorMessage(err));
      }
    }
  }

  async function loadSkills(force = false) {
    if (skillsLoaded && !force) return;
    try {
      const skillsRes = await api.listSkills();
      skills.value = skillsRes.skills;
      skillsLoaded = true;
    } catch (err) {
      deps.showNotice(t('couldNotLoadSkillsMCP') + ' ' + errorMessage(err));
      return;
    }
    // MCP servers belong to the `cathedral-mcp` built-in: while it is
    // disabled (flag off, or the plugin route 404s) the list degrades to
    // empty without breaking the skills load above.
    if (!mcpPluginEnabled.value) {
      mcpServers.value = [];
      return;
    }
    try {
      mcpServers.value = (await api.listMCP()).servers;
    } catch {
      mcpServers.value = [];
    }
  }

  async function loadCompaction(force = false) {
    if (compactionLoaded && !force) return;
    try {
      applyCompactionConfig(await api.compactionConfig());
      compactionLoaded = true;
    } catch (err) {
      deps.showNotice(t('couldNotLoadContextSettings') + ' ' + errorMessage(err));
    }
  }

  let hooksProject = '';

  async function loadHooks(force = false) {
    const project = deps.activeProjectId();
    if (hooksLoaded && !force && hooksProject === project) return;
    try {
      const [hooksRes, logsRes] = await Promise.all([
        api.listHooks(project),
        api.listHookLogs(),
      ]);
      hooks.value = hooksRes.hooks;
      hookLogs.value = logsRes.logs;
      hooksProject = project;
      hooksLoaded = true;
      if (editingHookId.value && !hooks.value.some((hook) => hook.id === editingHookId.value)) {
        resetHookForm();
      }
    } catch (err) {
      deps.showNotice(t('couldNotLoadHooks') + ' ' + errorMessage(err));
    }
  }

  async function refreshHookLogs() {
    try {
      hookLogs.value = (await api.listHookLogs()).logs;
    } catch (err) {
      hookStatus.value = t('logError') + ' ' + errorMessage(err);
    }
  }

  function resetHookForm() {
    editingHookId.value = '';
    newHookName.value = '';
    newHookEvent.value = 'tool_call';
    newHookMatch.value = 'write, edit';
    newHookCommand.value = 'sh -c "exit 0"';
    newHookTimeout.value = 5000;
    newHookPolicy.value = '';
    newHookPriority.value = 0;
  }

  function editHook(hook: HookRule) {
    if (hook.source !== 'global') return;
    editingHookId.value = hook.id;
    newHookName.value = hook.name;
    newHookEvent.value = hook.event;
    newHookMatch.value = hook.match_tool.join(', ');
    newHookCommand.value = JSON.stringify(hook.command);
    newHookTimeout.value = hook.timeout_ms;
    newHookPolicy.value = hook.fail_policy;
    newHookPriority.value = hook.priority;
    hookStatus.value = '';
  }

  function cancelHookEdit() {
    resetHookForm();
    hookStatus.value = '';
  }

  async function addHook() {
    const name = newHookName.value.trim();
    const command = splitCommand(newHookCommand.value);
    const timeout = Number(newHookTimeout.value);
    const priority = Number(newHookPriority.value);
    if (!name || !command.length) return;
    const editing = editingHookId.value;
    const current = editing ? hooks.value.find((hook) => hook.id === editing) : undefined;
    hookStatus.value = '';
    try {
      const saved = await api.saveHook({
        ...(editing ? { id: editing } : {}),
        ...(current ? { enabled: current.enabled } : {}),
        name,
        event: newHookEvent.value,
        match_tool: newHookMatch.value
          .split(',')
          .map((item) => item.trim())
          .filter(Boolean),
        command,
        timeout_ms: Number.isFinite(timeout) && timeout > 0 ? Math.round(timeout) : 5000,
        fail_policy: newHookPolicy.value,
        priority: Number.isFinite(priority) ? Math.round(priority) : 0,
      });
      hooks.value = editing
        ? hooks.value.map((hook) => (hook.id === saved.id ? saved : hook))
        : [saved, ...hooks.value.filter((hook) => hook.id !== saved.id)];
      resetHookForm();
      hookStatus.value = editing ? t('hookSaved') : t('hookCreated');
    } catch (err) {
      hookStatus.value = t('saveFailed') + ' ' + errorMessage(err);
    }
  }

  async function toggleHook(hook: HookRule) {
    if (hook.source !== 'global') return;
    try {
      const saved = await api.saveHook({ ...hook, enabled: !hook.enabled });
      hooks.value = hooks.value.map((item) => (item.id === saved.id ? saved : item));
    } catch (err) {
      hookStatus.value = t('toggleFailed') + ' ' + errorMessage(err);
    }
  }

  async function removeHook(id: string) {
    try {
      await api.deleteHook(id);
      hooks.value = hooks.value.filter((hook) => hook.id !== id);
      if (editingHookId.value === id) {
        resetHookForm();
        hookStatus.value = '';
      }
    } catch (err) {
      hookStatus.value = t('deleteFailed') + ' ' + errorMessage(err);
    }
  }

  function ensureSettingsTab(tab: SettingsTab) {
    settingsTab.value = tab;
    if (tab === 'roles') void loadRoles();
    else if (tab === 'policy') void loadPolicyProfile();
    else if (tab === 'hooks') void loadHooks();
    else if (tab === 'skills') void loadSkills();
    else if (tab === 'context') {
      void loadCompaction();
      if (!availableModels.value.length && !modelsLoading.value) void refreshModels(false);
    }
    else if (tab === 'sync') void refreshExport();
    else if (tab === 'terminal') void deps.loadTerminalConfig();
    else if (tab === 'chat' && !availableModels.value.length && !modelsLoading.value) void refreshModels(false);
    else if (tab === 'providers' && !availableModels.value.length && !modelsLoading.value) void refreshModels(false);
  }

  function openSettings(tab?: SettingsTab) {
    settingsOpen.value = true;
    ensureSettingsTab(tab || settingsTab.value);
  }

  function closeSettings() {
    settingsOpen.value = false;
  }

  async function loadPolicyProfile(force = false) {
    if (policyLoaded && !force) return;
    try {
      policyProfile.value = await api.policyProfile();
      policyLoaded = true;
    } catch {
      // keep current defaults if daemon unavailable
    }
  }

  async function savePolicyProfile(next?: PolicyProfile) {
    const payload = next ? { ...next } : { ...policyProfile.value };
    policyProfile.value = payload;
    policySaving.value = true;
    policyStatus.value = '';
    try {
      policyProfile.value = await api.savePolicyProfile(payload);
      policyLoaded = true;
      policyStatus.value = t('savedEffectiveImmediatelyForNewActions');
    } catch (err) {
      policyStatus.value = t('errorPrefix') + ' ' + errorMessage(err);
    } finally {
      policySaving.value = false;
    }
  }

  function applyCompactionConfig(cfg: CompactionConfig) {
    compactionConfig.value = cfg;
    compactLimit.value = cfg.limit_tokens;
    compactPercent.value = Math.round(cfg.autocompact_ratio * 100);
    compactEnabled.value = cfg.autocompact_enabled;
    compactKeep.value = cfg.keep_recent_messages;
    compactReserve.value = cfg.reserve_tokens;
    compactModelKey.value =
      cfg.compaction_provider && cfg.compaction_model
        ? `${cfg.compaction_provider}::${cfg.compaction_model}`
        : '';
    compactThinking.value = cfg.compaction_thinking ?? '';
    projectInstructions.value = cfg.project_instructions ?? true;
    globalSystemPrompt.value = cfg.system_prompt ?? '';
  }

  async function saveCompaction() {
    const rawLimit = Number(compactLimit.value);
    const rawPercent = Number(compactPercent.value);
    const rawKeep = Number(compactKeep.value);
    const rawReserve = Number(compactReserve.value);
    const limit = Math.max(1000, Math.min(2000000, Math.round(Number.isFinite(rawLimit) && rawLimit > 0 ? rawLimit : 128000)));
    const percent = Math.max(1, Math.min(100, Math.round(Number.isFinite(rawPercent) && rawPercent > 0 ? rawPercent : 80)));
    const keep = Math.max(2, Math.min(40, Math.round(Number.isFinite(rawKeep) && rawKeep > 0 ? rawKeep : 6)));
    const reserve = Math.max(0, Math.min(1000000, Math.round(Number.isFinite(rawReserve) && rawReserve >= 0 ? rawReserve : 1024)));
    const parsedCompactModel = parseModelKey(compactModelKey.value);
    compactStatus.value = '';
    try {
      const cfg = await api.saveCompactionConfig({
        limit_tokens: limit,
        autocompact_ratio: percent / 100,
        autocompact_enabled: compactEnabled.value,
        keep_recent_messages: keep,
        reserve_tokens: reserve,
        project_instructions: projectInstructions.value,
        system_prompt: globalSystemPrompt.value,
        compaction_provider: parsedCompactModel?.provider ?? '',
        compaction_model: parsedCompactModel?.model ?? '',
        compaction_thinking: parsedCompactModel?.model ? compactThinking.value : '',
      });
      applyCompactionConfig(cfg);
      compactStatus.value = t('savedAppliesToNewTurns');
      await deps.refreshContextsForLoaded();
    } catch (err) {
      compactStatus.value = t('saveFailed') + ' ' + errorMessage(err);
    }
  }

  const defaultModelOptions = computed<SelectOption[]>(() => [
    { value: '', label: t('unsetChooseAModelInEach') },
    ...buildModelOptions(availableModels.value, providers.value),
  ]);

  const compactionModelOptions = computed<SelectOption[]>(() => [
    { value: '', label: t('compactionModelUseSession') },
    ...buildModelOptions(
      availableModels.value.filter((model) => !model.provider.endsWith('-acp') && model.provider !== 'fake'),
      providers.value,
    ),
  ]);

  function thinkingOptionsForModelKey(key: string): SelectOption[] {
    if (!key) return [];
    const { provider, model } = parseModelKey(key);
    if (!provider || !model) return [];
    const entry = availableModels.value.find((item) => item.provider === provider && item.id === model);
    const modes = entry?.thinking_modes ?? [];
    if (modes.length === 0) return [];
    return [
      { value: '', label: t('defaultThinkingAuto') },
      ...modes.map((mode) => ({ value: mode, label: mode })),
    ];
  }

  const defaultThinkingOptions = computed<SelectOption[]>(() =>
    thinkingOptionsForModelKey(defaultModelKey.value),
  );

  const compactionThinkingOptions = computed<SelectOption[]>(() =>
    thinkingOptionsForModelKey(compactModelKey.value),
  );

  watch(
    () => [defaultModelKey.value, availableModels.value] as const,
    () => {
      if (!defaultThinking.value) return;
      const modes = defaultThinkingOptions.value.map((opt) => opt.value);
      if (modes.length > 0 && !modes.includes(defaultThinking.value)) {
        defaultThinking.value = '';
      }
    },
  );

  watch(
    () => [compactModelKey.value, availableModels.value] as const,
    () => {
      if (!compactThinking.value) return;
      if (!compactModelKey.value) {
        compactThinking.value = '';
        return;
      }
      const modes = compactionThinkingOptions.value.map((opt) => opt.value);
      if (modes.length > 0 && !modes.includes(compactThinking.value)) {
        compactThinking.value = '';
      }
    },
  );

  const roleProviderOptions = computed<SelectOption[]>(() =>
    providers.value.map((provider) => ({
      value: provider.id,
      label: provider.name,
      hint: provider.configured ? undefined : t('unconfigured'),
    })),
  );

  function roleModelsFor(provider: string): SelectOption[] {
    return availableModels.value
      .filter((model) => model.provider === provider && model.context_limit > 0)
      .map((model) => ({
        value: model.id,
        label: model.name || model.id,
        hint: formatContextTokens(model.context_limit),
      }));
  }

  function roleThinkingFor(provider: string, modelId: string): SelectOption[] {
    const model = availableModels.value.find(
      (item) => item.provider === provider && item.id === modelId,
    );
    return [
      { value: '', label: t('noThinking') },
      ...(model?.thinking_modes ?? []).map((mode) => ({ value: mode, label: mode })),
    ];
  }

  const roleModelOptions = computed<SelectOption[]>(() => roleModelsFor(newRoleProvider.value));

  const roleThinkingOptions = computed<SelectOption[]>(() =>
    roleThinkingFor(newRoleProvider.value, newRoleModel.value),
  );

  const selectedModelLimit = computed(() => {
    const { provider, model } = parseModelKey(selectedModelKey.value);
    return availableModels.value.find((m) => m.provider === provider && m.id === model)?.context_limit || 0;
  });

  function providerName(id: string): string {
    return providers.value.find((provider) => provider.id === id)?.name || id;
  }

  function modelName(provider: string, id: string): string {
    return availableModels.value.find((model) => model.provider === provider && model.id === id)?.name || id;
  }

  function fmtTokenCount(n: number | undefined): string {
    return Math.round(n || 0).toLocaleString(locale.value);
  }

  watch(newRoleProvider, () => {
    if (!roleModelOptions.value.some((option) => option.value === newRoleModel.value)) newRoleModel.value = '';
  });

  watch(newRoleModel, () => {
    if (!roleThinkingOptions.value.some((option) => option.value === newRoleThinking.value)) newRoleThinking.value = '';
  });

  // The first configured provider may expose no models; start role creation on
  // a provider that actually has one.
  watch([providers, availableModels], () => {
    if (roleDefaultsApplied || !providers.value.length || !availableModels.value.length) return;
    roleDefaultsApplied = true;
    if (roleModelOptions.value.length > 0 || newRoleModel.value) return;
    const provider = providers.value.find((candidate) =>
      availableModels.value.some((model) => model.provider === candidate.id && model.context_limit > 0),
    );
    if (provider) newRoleProvider.value = provider.id;
  });

  async function saveOpenCode() {
    if (opencodeBaseUrl.value.trim()) {
      await api.saveSetting('opencode_go_base_url', opencodeBaseUrl.value.trim());
    }
    if (opencodeKey.value.trim()) {
      await api.saveSetting('opencode_go_api_key', opencodeKey.value.trim());
      opencodeKey.value = '';
    }
    applyProviders((await api.providers()).providers);
    await refreshModels(true);
    providerStatusMsg.value = `OpenCode Go ${t('savedModels')}: ${availableModels.value.length}`;
  }

  async function saveCodex() {
    if (codexToken.value.trim()) {
      await api.saveSetting('codex_access_token', codexToken.value.trim());
      codexToken.value = '';
    }
    applyProviders((await api.providers()).providers);
    await refreshModels(true);
    providerStatusMsg.value = `OpenAI Codex ${t('savedModels')}: ${availableModels.value.length}`;
  }

  async function disconnectProvider(id: string) {
    await api.clearProviderSecret(id);
    applyProviders((await api.providers()).providers);
    await refreshModels(true);
    providerStatusMsg.value = `${t('secret')} ${id} ${t('removedSecret')}`;
  }

  const codexLoginUrl = ref('');
  const codexLoginBusy = ref(false);
  const codexLoginError = ref('');
  let codexFlow = '';

  async function cancelCodexOAuth() {
    if (!codexFlow) return;
    try {
      await api.codexOAuth('cancel', codexFlow);
    } catch (err) {
      codexLoginError.value = errorMessage(err);
    }
  }

  async function startCodexOAuth() {
    if (codexLoginBusy.value) return;
    codexLoginBusy.value = true;
    codexLoginError.value = '';
    providerStatusMsg.value = '';
    // Open synchronously under the user gesture. Keep a link if popups are blocked.
    const popup = window.open('about:blank', '_blank');
    let navigated = false;
    if (popup) popup.opener = null;
    try {
      const start = await api.codexOAuth('start');
      if (!start.auth_url || !start.flow_id) throw new Error(start.message || t('codexLoginFailed'));
      codexFlow = start.flow_id;
      codexLoginUrl.value = start.auth_url;
      if (popup && !popup.closed) {
        popup.location.replace(start.auth_url);
        navigated = true;
      }
      for (;;) {
        await new Promise(resolve => setTimeout(resolve, 1200));
        const result = await api.codexOAuth('status', codexFlow);
        if (result.status === 'pending' || result.status === 'verifying') continue;
        codexLoginUrl.value = '';
        codexFlow = '';
        if (result.status === 'cancelled') return;
        if (result.status !== 'connected') throw new Error(result.message || t('codexLoginFailed'));
        applyProviders((await api.providers()).providers);
        await refreshModels(true);
        providerStatusMsg.value = t('codexConnected');
        return;
      }
    } catch (err) {
      if (codexFlow) await cancelCodexOAuth();
      codexLoginError.value = errorMessage(err);
    } finally {
      if (!navigated && popup && !popup.closed) popup.close();
      codexFlow = '';
      codexLoginUrl.value = '';
      codexLoginBusy.value = false;
    }
  }

  async function checkAcpAuth(providerId: string, force = false): Promise<AcpAuthInfo> {
    try {
      const info = await api.acpAuthCheck(providerId, force);
      providers.value = providers.value.map((provider) =>
        provider.id === info.provider || provider.id === providerId
          ? { ...provider, auth_state: info.auth_state, auth_hint: info.auth_hint }
          : provider,
      );
      return info;
    } catch (err) {
      providerStatusMsg.value = t('signInCheckFailed') + ' ' + errorMessage(err);
      return { provider: providerId, auth_state: 'unknown', auth_hint: '', checked_at: 0 };
    }
  }

  async function saveAcpLaunch(
    providerId: string,
    fields: { command: string; args_text: string; env_text: string },
  ): Promise<AcpLaunchData | undefined> {
    try {
      const saved = await api.saveAcpLaunch({ provider: providerId, ...fields });
      providers.value = providers.value.map((provider) =>
        provider.id === saved.provider
          ? {
              ...provider,
              launch_command: saved.command,
              launch_args_text: saved.args_text,
              launch_env_text: saved.env_text,
            }
          : provider,
      );
      await refreshModels(true);
      providerStatusMsg.value = `${t('acpSaved')}: ${saved.provider}`;
      return saved;
    } catch (err) {
      providerStatusMsg.value = t('couldNotSaveACPLaunchSettings') + ' ' + errorMessage(err);
      return undefined;
    }
  }

  function applyAcpContext(
    sessionId: string,
    ev: {
      used_tokens?: number;
      context_size?: number;
      cost_amount?: number;
      cost_currency?: string;
    },
  ) {
    if (!sessionId) return;
    const prev = agentContextBySession.value[sessionId];
    agentContextBySession.value = {
      ...agentContextBySession.value,
      [sessionId]: {
        used_tokens: ev.used_tokens ?? prev?.used_tokens ?? 0,
        context_size: ev.context_size ?? prev?.context_size ?? 0,
        cost_amount: ev.cost_amount ?? prev?.cost_amount ?? 0,
        cost_currency: ev.cost_currency ?? prev?.cost_currency ?? '',
      },
    };
  }

  function applyAcpRetry(
    sessionId: string,
    ev: { attempt?: number; delay_ms?: number; message?: string; cleared?: boolean },
  ) {
    if (!sessionId) return;
    if (ev.cleared) {
      if (!(sessionId in retryBySession.value)) return;
      const next = { ...retryBySession.value };
      delete next[sessionId];
      retryBySession.value = next;
      return;
    }
    const prev = retryBySession.value[sessionId];
    retryBySession.value = {
      ...retryBySession.value,
      [sessionId]: {
        attempt: ev.attempt ?? prev?.attempt ?? 0,
        delay_ms: ev.delay_ms ?? prev?.delay_ms ?? 0,
        message: ev.message ?? prev?.message ?? '',
      },
    };
  }

  async function saveDefaultModel() {
    defaultSaving.value = true;
    defaultStatus.value = '';
    try {
      const { provider, model } = parseModelKey(defaultModelKey.value);
      const thinking = model ? defaultThinking.value : '';
      const saved = await api.saveDefaultModel(provider, model, thinking);
      defaultThinking.value = saved.thinking || '';
      selectedModelKey.value = model ? defaultModelKey.value : '';
      defaultStatus.value = model
        ? t('savedAppliesOnlyToNewChats')
        : t('defaultModelClearedChooseAModel');
    } catch (err) {
      defaultStatus.value = t('saveFailed') + ' ' + errorMessage(err);
    } finally {
      defaultSaving.value = false;
    }
  }

  async function addRole() {
    if (!newRoleName.value.trim() || !newRoleProvider.value || !newRoleModel.value.trim()) return;
    const created = await api.createRole({
      name: newRoleName.value.trim(),
      provider: newRoleProvider.value,
      model: newRoleModel.value.trim(),
      thinking: newRoleThinking.value.trim() || undefined,
      policy_overrides: [],
      prompt: newRolePrompt.value.trim() || undefined,
    });
    roles.value = [...roles.value, created];
    newRoleName.value = '';
    newRoleModel.value = '';
    newRoleThinking.value = '';
    newRolePrompt.value = '';
  }

  async function updateRole(id: string, patch: Omit<Role, 'id'>) {
    const updated = await api.updateRole(id, {
      name: patch.name.trim(),
      provider: patch.provider,
      model: patch.model.trim(),
      thinking: patch.thinking?.trim() || undefined,
      policy_overrides: patch.policy_overrides,
      prompt: patch.prompt?.trim() || undefined,
    });
    roles.value = roles.value.map((role) => (role.id === id ? updated : role));
    return updated;
  }

  async function removeRole(id: string) {
    await api.deleteRole(id);
    roles.value = roles.value.filter((role) => role.id !== id);
  }

  async function refreshExport() {
    try {
      syncBundle.value = (await api.exportConfig(includeSecrets.value)).bundle;
    } catch (err) {
      syncStatus.value = errorMessage(err);
    }
  }

  async function applyImport() {
    try {
      const res = await api.importConfig(syncBundle.value);
      syncStatus.value = `${t('rolesImported')}: ${res.imported_roles}`;
      await loadRoles(true);
    } catch (err) {
      syncStatus.value = errorMessage(err);
    }
  }

  async function copySyncBundle() {
    try {
      await navigator.clipboard.writeText(syncBundle.value);
      syncStatus.value = t('copiedToClipboard');
    } catch {
      syncStatus.value = t('selectAndCopyManually');
    }
  }

  return {
    providers,
    agentContextBySession,
    retryBySession,
    availableModels,
    modelErrors,
    modelsLoading,
    selectedModelKey,
    roles,
    skills,
    mcpServers,
    hooks,
    hookLogs,
    newHookName,
    newHookEvent,
    newHookMatch,
    newHookCommand,
    newHookTimeout,
    newHookPolicy,
    newHookPriority,
    hookStatus,
    editingHookId,
    settingsOpen,
    settingsTab,
    defaultModelKey,
    defaultThinking,
    defaultSaving,
    defaultStatus,
    includeSecrets,
    syncBundle,
    syncStatus,
    newRoleName,
    newRoleProvider,
    newRoleModel,
    newRoleThinking,
    newRolePrompt,
    opencodeBaseUrl,
    opencodeKey,
    codexToken,
    providerStatusMsg,
    compactionConfig,
    compactLimit,
    compactPercent,
    compactEnabled,
    compactKeep,
    compactReserve,
    compactModelKey,
    compactThinking,
    compactionModelOptions,
    compactionThinkingOptions,
    projectInstructions,
    globalSystemPrompt,
    compactStatus,
    policyProfile,
    policySaving,
    policyStatus,
    defaultModelOptions,
    defaultThinkingOptions,
    roleProviderOptions,
    roleModelOptions,
    roleThinkingOptions,
    roleModelsFor,
    roleThinkingFor,
    selectedModelLimit,
    applyProviders,
    refreshModels,
    loadRoles,
    loadSkills,
    loadCompaction,
    loadPolicyProfile,
    savePolicyProfile,
    loadHooks,
    refreshHookLogs,
    addHook,
    editHook,
    cancelHookEdit,
    toggleHook,
    removeHook,
    ensureSettingsTab,
    openSettings,
    closeSettings,
    applyCompactionConfig,
    saveCompaction,
    providerName,
    modelName,
    fmtTokenCount,
    saveOpenCode,
    saveCodex,
    disconnectProvider,
    startCodexOAuth,
    cancelCodexOAuth,
    codexLoginUrl,
    codexLoginBusy,
    codexLoginError,
    checkAcpAuth,
    saveAcpLaunch,
    applyAcpContext,
    applyAcpRetry,
    saveDefaultModel,
    addRole,
    updateRole,
    removeRole,
    refreshExport,
    applyImport,
    copySyncBundle,
  };
}
