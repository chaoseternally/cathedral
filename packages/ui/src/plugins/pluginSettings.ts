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
  return `Плагин «${info.name}» нужен следующим плагинам: ${names}. Они тоже будут выключены. Выключить?`;
}

export function enableDependenciesMessage(info: ExtendedPluginInfo, missing: string[]): string {
  return `Плагин «${info.name}» требует: ${missing.join(', ')}. Включить также недостающие зависимости?`;
}
