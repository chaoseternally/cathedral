import { t } from '../i18n/index.ts';
// Pure helpers behind SettingsPluginsTab.vue: source badges, ordering,
// and the dependency-graph toggle decisions. Kept free of Vue/DOM so the
// cascade rules are unit-testable under plain `node --test`.

import type { ExtendedPluginInfo } from '../types';

export type PluginBadgeTone = 'neutral' | 'accent' | 'info';

export function requiresOf(info: ExtendedPluginInfo): string[] {
  return Array.isArray(info.requires)
    ? info.requires.filter((id) => typeof id === 'string' && id !== '')
    : [];
}

export function dependentsOf(info: ExtendedPluginInfo): string[] {
  return Array.isArray(info.dependents)
    ? info.dependents.filter((id) => typeof id === 'string' && id !== '')
    : [];
}

/** Human-readable source badge: built-ins must be easy to spot. */
export function sourceLabel(source: string): string {
  switch (source) {
    case 'builtin':
      return 'Built-in';
    case 'global':
      return 'Global';
    case 'project':
      return 'Project';
    default:
      return source || 'Unknown';
  }
}

export function sourceTone(source: string): PluginBadgeTone {
  switch (source) {
    case 'builtin':
      return 'accent';
    case 'project':
      return 'info';
    default:
      return 'neutral';
  }
}

/** Built-ins first, then global, then project; name breaks ties. */
export function sourceRank(source: string): number {
  switch (source) {
    case 'builtin':
      return 0;
    case 'global':
      return 1;
    case 'project':
      return 2;
    default:
      return 3;
  }
}

export function sortPluginsForSettings<T extends ExtendedPluginInfo>(plugins: T[]): T[] {
  return [...plugins].sort(
    (a, b) => sourceRank(a.source) - sourceRank(b.source) || a.name.localeCompare(b.name),
  );
}

/**
 * Enabled plugins that would break if `info` is disabled. Unions the
 * daemon-computed `dependents` with the reverse of every plugin's
 * `requires` (so old daemons without `dependents` still warn), keeping
 * discovery order and dropping duplicates / disabled entries.
 */
export function activeDependents(
  info: ExtendedPluginInfo,
  plugins: ExtendedPluginInfo[],
): ExtendedPluginInfo[] {
  const declared = new Set(dependentsOf(info));
  return plugins.filter(
    (plugin) =>
      plugin.enabled &&
      plugin.id !== info.id &&
      (declared.has(plugin.id) || requiresOf(plugin).includes(info.id)),
  );
}

/** `requires` entries that are unknown or currently disabled. */
export function missingDependencies(
  info: ExtendedPluginInfo,
  plugins: ExtendedPluginInfo[],
): string[] {
  const byId = new Map(plugins.map((plugin) => [plugin.id, plugin]));
  return requiresOf(info).filter((id) => {
    const dependency = byId.get(id);
    return !dependency || !dependency.enabled;
  });
}

export type PluginTogglePlan =
  | { action: 'proceed' }
  | { action: 'confirm-cascade'; dependents: ExtendedPluginInfo[] }
  | { action: 'confirm-enable-dependencies'; missing: string[] };

/** Decide what a toggle must ask the user before it hits the API. */
export function planPluginToggle(
  info: ExtendedPluginInfo,
  enabled: boolean,
  plugins: ExtendedPluginInfo[],
): PluginTogglePlan {
  if (!enabled) {
    const dependents = activeDependents(info, plugins);
    return dependents.length ? { action: 'confirm-cascade', dependents } : { action: 'proceed' };
  }
  const missing = missingDependencies(info, plugins);
  return missing.length ? { action: 'confirm-enable-dependencies', missing } : { action: 'proceed' };
}

export function cascadeDisableMessage(info: ExtendedPluginInfo, dependents: ExtendedPluginInfo[]): string {
  const names = dependents.map((plugin) => plugin.name || plugin.id).join(', ');
  return `${t('plugin')} «${info.name}» ${t('requiredByPlugins')}: ${names}. ${t('disableAll')}`;
}

export function enableDependenciesMessage(info: ExtendedPluginInfo, missing: string[]): string {
  return `${t('plugin')} «${info.name}» ${t('depends')}: ${missing.join(', ')}. ${t('enableMissing')}`;
}

// --- Capability consent ----------------------------------------------------
// Human-readable labels and risk levels behind the enable-consent modal.
// The registry mirrors the known capabilities validated in
// `Cathedral.Core.Plugins` (`known_capabilities`); unknown strings still
// render (labelled as unknown) so a future daemon capability is never
// silently hidden from the user.

export type CapabilityRisk = 'low' | 'medium' | 'high';

export interface CapabilityDetail {
  capability: string;
  label: string;
  description: string;
  risk: CapabilityRisk;
  riskLabel: string;
}

const RISK_LABELS: Record<CapabilityRisk, string> = {
  get low() { return t('lowRisk'); },
  get medium() { return t('mediumRisk'); },
  get high() { return t('highRisk'); },
};

const CAPABILITY_DETAILS: Record<string, { label: string; description: string; risk: CapabilityRisk }> = {
  fs_read: {
    get label() { return t('readFiles'); },
    get description() { return t('thePluginCanReadWorkspaceFiles'); },
    risk: 'low',
  },
  fs_write: {
    get label() { return t('writeFiles'); },
    get description() { return t('pluginWriteFiles'); },
    risk: 'medium',
  },
  shell: {
    get label() { return t('executeCommands'); },
    get description() { return t('thePluginCanRunShellCommands'); },
    risk: 'high',
  },
  net: {
    get label() { return t('networkAccess'); },
    get description() { return t('thePluginCanAccessTheNetwork'); },
    risk: 'high',
  },
  mcp: {
    get label() { return t('mcpServers'); },
    get description() { return t('thePluginCanConnectToExternal'); },
    risk: 'high',
  },
  subagent: {
    get label() { return t('runSubagents'); },
    get description() { return t('thePluginCanStartChildAgent'); },
    risk: 'medium',
  },
  core_override: {
    get label() { return t('overrideCore'); },
    get description() { return t('thePluginCanInterceptAndReplace'); },
    risk: 'high',
  },
  ui_slot: {
    get label() { return t('uiSlots'); },
    get description() { return t('thePluginCanAddUIElements'); },
    risk: 'low',
  },
  agent_observe: {
    get label() { return t('agentObserve'); },
    get description() { return t('agentObserveConsent'); },
    risk: 'medium',
  },
  agent_control: {
    get label() { return t('agentControl'); },
    get description() { return t('agentControlConsent'); },
    risk: 'high',
  },
  agent_run: {
    get label() { return t('pluginAgentRuns'); },
    get description() { return t('pluginAgentRunsConsent'); },
    risk: 'high',
  },
  llm: {
    get label() { return t('llmCalls'); },
    get description() { return t('thePluginCanCallLanguageModels'); },
    risk: 'medium',
  },
  sessions_read: {
    get label() { return t('readSessions'); },
    get description() { return t('thePluginCanReadSessionsAnd'); },
    risk: 'medium',
  },
  sessions_write: {
    get label() { return t('modifySessions'); },
    get description() { return t('thePluginCanCreateAndEdit'); },
    risk: 'high',
  },
  cron: {
    get label() { return t('scheduledBackgroundTasks'); },
    get description() { return t('thePluginCanRegisterTasksThat'); },
    risk: 'high',
  },
  ui_ask: {
    get label() { return t('userRequests'); },
    get description() { return t('thePluginCanDisplayRequestsAnd'); },
    risk: 'low',
  },
  scopes: {
    get label() { return t('pluginScopes'); },
    get description() { return t('pluginScopesConsent'); },
    risk: 'medium',
  },
};

/** Declared capabilities of a plugin, trimmed and deduped in declaration order. */
export function capabilitiesOf(info: ExtendedPluginInfo): string[] {
  if (!Array.isArray(info.capabilities)) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of info.capabilities) {
    if (typeof raw !== 'string') continue;
    const capability = raw.trim();
    if (capability === '' || seen.has(capability)) continue;
    seen.add(capability);
    out.push(capability);
  }
  return out;
}

/** Label, description and risk for one declared capability. */
export function capabilityDetail(capability: string): CapabilityDetail {
  const known = CAPABILITY_DETAILS[capability];
  if (!known) {
    return {
      capability,
      label: capability,
      get description() { return t('thisPermissionIsAbsentFromThe'); },
      risk: 'high',
      riskLabel: t('unknownPermission'),
    };
  }
  return { capability, ...known, riskLabel: RISK_LABELS[known.risk] };
}

/** All declared capabilities with their consent details. */
export function capabilityConsentDetails(info: ExtendedPluginInfo): CapabilityDetail[] {
  return capabilitiesOf(info).map(capabilityDetail);
}

/** Capabilities that always need an explicit consent, even for built-ins. */
const SENSITIVE_CAPABILITIES = [
  'fs_write',
  'shell',
  'net',
  'mcp',
  'subagent',
  'core_override',
  'agent_observe',
  'agent_control',
  'llm',
  'sessions_write',
  'cron',
];

/**
 * Whether enabling `info` must show the capability consent modal first:
 * always for a non-built-in plugin that declares any capability, and for
 * any plugin (built-ins included) declaring a sensitive capability.
 */
export function requiresCapabilityConsent(info: ExtendedPluginInfo, enabled: boolean): boolean {
  if (!enabled) return false;
  const capabilities = capabilitiesOf(info);
  if (capabilities.length === 0) return false;
  if (info.source !== 'builtin') return true;
  return capabilities.some((capability) => SENSITIVE_CAPABILITIES.includes(capability));
}

/** What the consent modal shows: every declared capability plus dependency info. */
export interface CapabilityConsentRequest {
  info: ExtendedPluginInfo;
  capabilities: CapabilityDetail[];
  requires: string[];
  missingDependencies: string[];
}

export function capabilityConsentRequest(
  info: ExtendedPluginInfo,
  plugins: ExtendedPluginInfo[],
): CapabilityConsentRequest {
  return {
    info,
    capabilities: capabilityConsentDetails(info),
    requires: requiresOf(info),
    missingDependencies: missingDependencies(info, plugins),
  };
}

// --- Toggle orchestration --------------------------------------------------

export interface PluginToggleHost {
  /** Show the capability consent modal; resolves to the user's choice. */
  confirmConsent: (request: CapabilityConsentRequest) => Promise<boolean>;
  /** Show a plain confirmation (cascade disable / enable dependencies). */
  confirmMessage: (message: string, confirmLabel: string) => Promise<boolean>;
  /** Perform the enabled-state change (the only path to the API). */
  apply: (info: ExtendedPluginInfo, enabled: boolean, enableDependencies: boolean) => Promise<void>;
}

export type PluginToggleOutcome = 'completed' | 'cancelled';

/**
 * Runs one switch toggle through its confirmations. The API (`apply`) is
 * reached only after every required confirmation resolves true: the
 * capability consent first (its request already lists any missing
 * dependencies, so no second prompt follows for them), then a cascade /
 * enable-dependencies message when there is no consent modal covering it.
 */
export async function runPluginToggle(
  info: ExtendedPluginInfo,
  enabled: boolean,
  plugins: ExtendedPluginInfo[],
  host: PluginToggleHost,
): Promise<PluginToggleOutcome> {
  const plan = planPluginToggle(info, enabled, plugins);
  let enableDependencies = false;

  if (requiresCapabilityConsent(info, enabled)) {
    const request = capabilityConsentRequest(info, plugins);
    if (!(await host.confirmConsent(request))) return 'cancelled';
    // The consent modal listed the missing dependencies and their
    // enablement, so confirming it also approves enabling them.
    enableDependencies = request.missingDependencies.length > 0;
  }

  if (plan.action === 'confirm-cascade') {
    if (!(await host.confirmMessage(cascadeDisableMessage(info, plan.dependents), t('disable')))) {
      return 'cancelled';
    }
  } else if (plan.action === 'confirm-enable-dependencies' && !enableDependencies) {
    if (!(await host.confirmMessage(enableDependenciesMessage(info, plan.missing), t('enable')))) {
      return 'cancelled';
    }
    enableDependencies = true;
  }

  await host.apply(info, enabled, enableDependencies);
  return 'completed';
}

// --- Declarative plugin settings (`contributes.settings`) -------------------

export type PluginSettingKind = 'string' | 'secret' | 'number' | 'boolean' | 'select';

/** One normalized declarative setting field, as rendered by the settings form. */
export interface PluginSettingFieldLike {
  key: string;
  label: string;
  type: PluginSettingKind;
  description: string;
  /** Raw JSON text of the default (`'null'`/absent when there is none). */
  default_json: string;
  options: string[];
  required: boolean;
}

const SETTING_KINDS: PluginSettingKind[] = ['string', 'secret', 'number', 'boolean', 'select'];

function settingKind(raw: unknown): PluginSettingKind {
  return typeof raw === 'string' && (SETTING_KINDS as string[]).includes(raw)
    ? (raw as PluginSettingKind)
    : 'string';
}

/** Decodes a raw default: JSON strings unquote, numbers/booleans keep their type. */
export function decodeSettingDefault(raw: string | null | undefined): string | number | boolean {
  if (raw === null || raw === undefined) return '';
  const text = String(raw).trim();
  if (text === '' || text === 'null') return '';
  try {
    const parsed: unknown = JSON.parse(text);
    if (typeof parsed === 'string' || typeof parsed === 'number' || typeof parsed === 'boolean') {
      return parsed;
    }
    return text;
  } catch {
    return text;
  }
}

/**
 * The declared settings of a plugin, normalized defensively: older daemons
 * omit `settings`, and both the contract spelling (`setting_type` /
 * `default_json`) and the manifest spelling (`type` / `default_value` /
 * `default`) are accepted.
 */
export function pluginSettingsOf(info: ExtendedPluginInfo): PluginSettingFieldLike[] {
  const rawList: unknown = (info as { settings?: unknown }).settings;
  if (!Array.isArray(rawList)) return [];
  const out: PluginSettingFieldLike[] = [];
  for (const raw of rawList) {
    if (!raw || typeof raw !== 'object') continue;
    const field = raw as Record<string, unknown>;
    const key = typeof field.key === 'string' ? field.key.trim() : '';
    if (!key) continue;
    const options = Array.isArray(field.options)
      ? field.options.filter((option): option is string => typeof option === 'string')
      : [];
    const defaultRaw =
      typeof field.default_json === 'string'
        ? field.default_json
        : typeof field.default_value === 'string' ||
            typeof field.default_value === 'number' ||
            typeof field.default_value === 'boolean'
          ? JSON.stringify(field.default_value)
          : typeof field.default === 'string' ||
              typeof field.default === 'number' ||
              typeof field.default === 'boolean'
            ? JSON.stringify(field.default)
            : typeof field.default_json === 'number' || typeof field.default_json === 'boolean'
              ? JSON.stringify(field.default_json)
              : 'null';
    out.push({
      key,
      label: typeof field.label === 'string' && field.label.trim() ? field.label : key,
      type: settingKind(field.type ?? field.setting_type),
      description: typeof field.description === 'string' ? field.description : '',
      default_json: defaultRaw,
      options,
      required: field.required === true,
    });
  }
  return out;
}

/** The form-ready default of one field (secret defaults are never shown). */
export function pluginSettingDefault(field: PluginSettingFieldLike): string | boolean {
  if (field.type === 'secret') return '';
  const decoded = decodeSettingDefault(field.default_json);
  if (field.type === 'boolean') return decoded === true || decoded === 'true';
  return String(decoded);
}

/** Coerces one form value into the JSON value a PUT body carries. */
export function coercePluginSettingValue(
  field: PluginSettingFieldLike,
  value: string | boolean,
): string | number | boolean {
  if (field.type === 'boolean') return value === true || value === 'true';
  if (field.type === 'number') {
    const num = Number(value);
    return Number.isFinite(num) ? num : value;
  }
  return String(value);
}
