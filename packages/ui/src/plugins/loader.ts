// Native ESM UI plugin loader. It syncs `/api/plugins`, deactivates plugins
// that were disabled or disappeared, injects stylesheet links, imports
// `entry.js` and calls `activate(api)` in a try/catch so one broken plugin
// never takes the app down.

import { ref, shallowRef, watch, type Ref, type ShallowRef } from 'vue';
import { api } from '../api';
import type { WorkspaceContext } from '../context';
import type { ExtendedPluginInfo, PluginInfo, PluginPortConflict } from '../types';
import type { PluginHost } from './pluginHost';
import type { Disposer, PluginModule } from './types';

interface ActivePlugin {
  key: string;
  pluginId: string;
  projectId: string;
  module: PluginModule | null;
  links: HTMLLinkElement[];
}

/** A plugin is identified by the project that exposed it, so the same id can
 * load from two projects without sharing a module instance or styles. */
function activeKey(projectId: string, pluginId: string): string {
  return `${projectId}\u0000${pluginId}`;
}

export interface PluginLoader {
  plugins: ShallowRef<ExtendedPluginInfo[]>;
  /** Enabled core-port override conflicts reported with the plugin list. */
  conflicts: ShallowRef<PluginPortConflict[]>;
  runtimeErrors: ShallowRef<Record<string, string>>;
  loading: Ref<boolean>;
  lastError: Ref<string>;
  sync(): Promise<void>;
  start(): Promise<void>;
  stop(): Promise<void>;
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

/**
 * Registry of in-process built-in UI plugin modules, keyed by plugin id.
 * Enabled built-ins with an entry here activate through the exact same
 * `host.createApi` path as external ESM plugins; disabling the plugin
 * deactivates the module and removes its contributions. Tests may instead
 * pass their own registry via `PluginLoaderOptions`.
 */
export const builtinUiModules: Record<string, () => Promise<PluginModule>> = {
  'cathedral-prompts': () => import('./builtins/promptsPlugin'),
  'cathedral-skills': () => import('./builtins/skillsPlugin'),
  'cathedral-btw': () => import('./builtins/btwPlugin'),
  'cathedral-hooks': () => import('./builtins/hooksPlugin'),
  'cathedral-git': () => import('./builtins/gitPlugin'),
  'cathedral-worktree': () => import('./builtins/worktreePlugin'),
  'cathedral-terminal': () => import('./builtins/terminalPlugin'),
  'cathedral-subagents': () => import('./builtins/subagentsPlugin'),
  'cathedral-mcp': () => import('./builtins/mcpPlugin'),
  'cathedral-widgets': () => import('./builtins/widgetsPlugin'),
};

export interface PluginLoaderOptions {
  /** Overrides the module-level {@link builtinUiModules} registry. */
  builtinUiModules?: Record<string, () => Promise<PluginModule>>;
}

function stringList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : [];
}

/**
 * Old daemons omit the core fields; fill them so the UI never reads
 * undefined. Wave-0 graph fields are normalized the same way:
 * `default_enabled` defaults to `source === 'builtin'`, `requires` and
 * `dependents` default to `[]`.
 */
export function normalizePluginInfo(info: PluginInfo): ExtendedPluginInfo {
  const extended = info as ExtendedPluginInfo;
  return {
    ...info,
    has_core: info.has_core === true,
    core_status: typeof info.core_status === 'string' && info.core_status ? info.core_status : 'stopped',
    core_ports: Array.isArray(info.core_ports) ? info.core_ports : [],
    default_enabled:
      typeof extended.default_enabled === 'boolean'
        ? extended.default_enabled
        : info.source === 'builtin',
    requires: stringList(extended.requires),
    dependents: stringList(extended.dependents),
    settings: Array.isArray(info.settings) ? info.settings : [],
  };
}

export function createPluginLoader(
  host: PluginHost,
  workspace: WorkspaceContext,
  options: PluginLoaderOptions = {},
): PluginLoader {
  const builtinModules = options.builtinUiModules ?? builtinUiModules;
  const plugins = shallowRef<ExtendedPluginInfo[]>([]);
  const conflicts = shallowRef<PluginPortConflict[]>([]);
  const runtimeErrors = shallowRef<Record<string, string>>({});
  const loading = ref(false);
  const lastError = ref('');
  const active = new Map<string, ActivePlugin>();
  let unwatch: Disposer | undefined;
  let queue: Promise<void> = Promise.resolve();

  function setError(pluginId: string, message: string) {
    runtimeErrors.value = { ...runtimeErrors.value, [pluginId]: message };
  }

  function clearError(pluginId: string) {
    if (!(pluginId in runtimeErrors.value)) return;
    const next = { ...runtimeErrors.value };
    delete next[pluginId];
    runtimeErrors.value = next;
  }

  function injectStyles(info: PluginInfo): HTMLLinkElement[] {
    const links: HTMLLinkElement[] = [];
    if (typeof document === 'undefined') return links;
    for (const url of [...info.style_urls, ...info.theme_urls]) {
      const link = document.createElement('link');
      link.rel = 'stylesheet';
      link.href = url;
      link.dataset.cathedralPlugin = info.id;
      document.head.appendChild(link);
      links.push(link);
    }
    return links;
  }

  const imports = new Map<string, number>();

  async function loadModule(info: PluginInfo): Promise<PluginModule | null> {
    if (!info.entry_url) return builtinModules[info.id]?.() ?? null;
    // Re-enabling a plugin needs a fresh ESM instance, including after a
    // failed import. Keep the initial URL cacheable across page reloads.
    const url = info.entry_url;
    const generation = imports.get(url) ?? 0;
    imports.set(url, generation + 1);
    const src = generation ? url + (url.includes('?') ? '&' : '?') + 'reload=' + generation : url;
    return import(/* @vite-ignore */ src);
  }

  async function activate(entry: ActivePlugin, result: PromiseSettledResult<PluginModule | null>) {
    const { key, pluginId, projectId, links } = entry;
    try {
      if (result.status === 'rejected') throw result.reason;
      entry.module = result.value;
      await entry.module?.activate?.(host.createApi(pluginId, projectId));
      active.set(key, entry);
      clearError(pluginId);
    } catch (error) {
      for (const link of links) link.remove();
      host.deactivatePlugin(pluginId);
      setError(pluginId, errorText(error));
    }
  }

  async function deactivate(key: string) {
    const entry = active.get(key);
    active.delete(key);
    if (!entry) return;
    try {
      await entry.module?.deactivate?.();
    } catch (error) {
      setError(entry.pluginId, errorText(error));
    } finally {
      for (const link of entry.links) link.remove();
      host.deactivatePlugin(entry.pluginId);
    }
  }

  async function runSync() {
    loading.value = true;
    lastError.value = '';
    const projectId = workspace.activeProject.value?.id || '';
    try {
      const result = await api.listPlugins(projectId);
      if (projectId !== (workspace.activeProject.value?.id || '')) return;
      plugins.value = result.plugins.map(normalizePluginInfo);
      conflicts.value = Array.isArray(result.conflicts) ? result.conflicts : [];
      const enabled = new Map(
        result.plugins
          .filter((plugin) => plugin.enabled && !plugin.error_text)
          .map((plugin) => [activeKey(projectId, plugin.id), plugin]),
      );
      for (const key of [...active.keys()]) {
        if (!enabled.has(key)) await deactivate(key);
      }
      const pending = [...enabled].filter(([key]) => !active.has(key));
      const entries = pending.map(([key, info]) => ({
        key, pluginId: info.id, projectId, module: null, links: injectStyles(info),
      }));
      // Fetch concurrently, then start hooks in registry order so synchronous
      // registrations with equal priority never depend on network timing.
      const modules = await Promise.allSettled(pending.map(([, info]) => loadModule(info)));
      if (projectId !== (workspace.activeProject.value?.id || '')) {
        for (const entry of entries) for (const link of entry.links) link.remove();
        return;
      }
      await Promise.all(entries.map((entry, index) => activate(entry, modules[index])));
      const known = new Set(result.plugins.map((plugin) => plugin.id));
      for (const pluginId of Object.keys(runtimeErrors.value)) {
        if (!known.has(pluginId)) clearError(pluginId);
      }
    } catch (error) {
      lastError.value = errorText(error);
    } finally {
      loading.value = false;
      host.bumpPlugins();
    }
  }

  function sync(): Promise<void> {
    queue = queue.then(runSync);
    return queue;
  }

  function start() {
    if (unwatch) return queue;
    unwatch = watch(
      () => workspace.activeProject.value?.id || '',
      () => void sync(),
    );
    return sync();
  }

  async function stop() {
    unwatch?.();
    unwatch = undefined;
    await queue;
    for (const pluginId of [...active.keys()]) await deactivate(pluginId);
  }

  return { plugins, conflicts, runtimeErrors, loading, lastError, sync, start, stop };
}
