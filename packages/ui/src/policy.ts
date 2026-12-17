import { t } from './i18n/index.ts';
import type { EffectKind, PermissionLevel, PolicyProfile, RoleOverride } from './types';

export type EffectKey = EffectKind;

export interface PolicyEffectInfo {
  key: EffectKey;
  label: string;
  description: string;
  /** Built-in tool names governed by this effect (dynamic MCP tools stay generic). */
  tools: string[];
}

/** Single tool -> effect table shared by Settings → Policy and role policy. */
export const POLICY_EFFECTS: PolicyEffectInfo[] = [
  {
    key: 'fs_read',
    get label() { return t('readFiles'); },
    description: 'read, glob, grep, use_skill',
    tools: ['read', 'glob', 'grep', 'use_skill'],
  },
  {
    key: 'fs_write',
    get label() { return t('writeAndEdit'); },
    description: 'write, edit',
    tools: ['write', 'edit'],
  },
  {
    key: 'shell',
    get label() { return t('shellCommands'); },
    get description() { return t('shellBashCommandsInWorkingDirectory'); },
    tools: ['shell'],
  },
  {
    key: 'net',
    get label() { return t('network'); },
    get description() { return t('webFetchAndNetworkRequests'); },
    tools: ['web_fetch'],
  },
  {
    key: 'mcp',
    get label() { return t('mcpTools'); },
    get description() { return t('externalMCPServerCalls'); },
    tools: [],
  },
  {
    key: 'subagent',
    get label() { return t('subagentsGroup'); },
    description: 'subagent_spawn, subagent_wait, subagent_status, subagent_cancel',
    tools: ['subagent_spawn', 'subagent_wait', 'subagent_status', 'subagent_cancel'],
  },
];

export const PERMISSION_LEVELS: Array<{ value: PermissionLevel; label: string }> = [
  { value: 'allow', get label() { return t('allow'); } },
  { value: 'ask', get label() { return t('ask'); } },
  { value: 'deny', get label() { return t('denyPolicy'); } },
];

/** Safe default matching `Contract.default_policy`, used before the profile loads. */
export const DEFAULT_POLICY_LEVELS: Record<EffectKey, PermissionLevel> = {
  fs_read: 'allow',
  fs_write: 'ask',
  shell: 'ask',
  net: 'deny',
  mcp: 'ask',
  subagent: 'allow',
};

export type PolicyLevels = Partial<Record<EffectKey, PermissionLevel>>;

function isEffectKey(value: string): value is EffectKey {
  return POLICY_EFFECTS.some((effect) => effect.key === value);
}

function isPermissionLevel(value: string): value is PermissionLevel {
  return value === 'allow' || value === 'ask' || value === 'deny';
}

/** Maps persisted role overrides into an editable effect -> level map (last wins). */
export function roleOverridesToLevels(overrides: RoleOverride[] | undefined): PolicyLevels {
  const levels: PolicyLevels = {};
  for (const override of overrides ?? []) {
    if (isEffectKey(override.effect) && isPermissionLevel(override.level)) {
      levels[override.effect] = override.level;
    }
  }
  return levels;
}

/** Canonical persisted override list: only explicit levels, stable effect order. */
export function levelsToRoleOverrides(levels: PolicyLevels): RoleOverride[] {
  const overrides: RoleOverride[] = [];
  for (const effect of POLICY_EFFECTS) {
    const level = levels[effect.key];
    if (level) overrides.push({ effect: effect.key, level });
  }
  return overrides;
}

export function samePolicyLevels(left: PolicyLevels, right: PolicyLevels): boolean {
  return POLICY_EFFECTS.every((effect) => (left[effect.key] ?? '') === (right[effect.key] ?? ''));
}

/**
 * Effective level inside a subagent: a role override wins over the global
 * profile, `ask` becomes `deny` (no interactive approver), and nested
 * subagents are always denied.
 */
export function effectiveSubagentLevel(
  effect: EffectKey,
  overrides: PolicyLevels,
  base: Partial<Record<EffectKey, PermissionLevel>> = DEFAULT_POLICY_LEVELS,
): PermissionLevel {
  if (effect === 'subagent') return 'deny';
  const level = overrides[effect] ?? base[effect] ?? DEFAULT_POLICY_LEVELS[effect];
  return level === 'ask' ? 'deny' : level;
}

/** Human-readable tools a role may actually invoke inside a subagent. */
export function allowedToolsForRole(
  overrides: PolicyLevels,
  base: Partial<Record<EffectKey, PermissionLevel>> = DEFAULT_POLICY_LEVELS,
): string[] {
  const names: string[] = [];
  for (const effect of POLICY_EFFECTS) {
    if (effectiveSubagentLevel(effect.key, overrides, base) !== 'allow') continue;
    if (effect.key === 'mcp') names.push(t('externalMCPTools'));
    else names.push(...effect.tools);
  }
  return names;
}

/** Levels for an existing workspace policy profile. */
export function profileLevels(profile: PolicyProfile | undefined): PolicyLevels {
  if (!profile) return { ...DEFAULT_POLICY_LEVELS };
  return {
    fs_read: profile.fs_read,
    fs_write: profile.fs_write,
    shell: profile.shell,
    net: profile.net,
    mcp: profile.mcp,
    subagent: profile.subagent,
  };
}
