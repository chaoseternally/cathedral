// Native ESM UI plugin loader. It syncs `/api/plugins`, deactivates plugins
// that were disabled or disappeared, injects stylesheet links, imports
// `entry.js` and calls `activate(api)` in a try/catch so one broken plugin
// never takes the app down.

import { ref, shallowRef, watch, type Ref, type ShallowRef } from 'vue';
import { api } from '../api';
import type { WorkspaceContext } from '../context';
import type { PluginInfo, PluginPortConflict } from '../types';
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
  plugins: ShallowRef<PluginInfo[]>;
  /** Enabled core-port override conflicts reported with the plugin list. */
  conflicts: ShallowRef<PluginPortConflict[]>;
  runtimeErrors: ShallowRef<Record<string, string>>;
  loading: Ref<boolean>;
  lastError: Ref<string>;
  sync(): Promise<void>;
  start(): void;
  stop(): Promise<void>;
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

/** Old daemons omit the core fields; fill them so the UI never reads undefined. */
function normalizePluginInfo(info: PluginInfo): PluginInfo {
  return {
    ...info,
    has_core: info.has_core === true,
    core_status: typeof info.core_status === 'string' && info.core_status ? info.core_status : 'stopped',
    core_ports: Array.isArray(info.core_ports) ? info.core_ports : [],
  };
}

export function createPluginLoader(host: PluginHost, workspace: WorkspaceContext): PluginLoader {
  const plugins = shallowRef<PluginInfo[]>([]);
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

  async function activate(info: PluginInfo, projectId: string) {
    const key = activeKey(projectId, info.id);
    const links = injectStyles(info);
    const entry: ActivePlugin = { key, pluginId: info.id, projectId, module: null, links };
    try {
      if (info.entry_url) {
        const url = `${info.entry_url}${info.entry_url.includes('?') ? '&' : '?'}t=${Date.now()}`;
        // The specifier is chosen at runtime from plugin.json, so a static
        // import cannot name it; the plugin registry is the bundler boundary.
        const module = (await import(/* @vite-ignore */ url)) as PluginModule;
        entry.module = module;
        await module.activate?.(host.createApi(info.id, projectId));
      }
      active.set(key, entry);
      clearError(info.id);
    } catch (error) {
      for (const link of links) link.remove();
      host.deactivatePlugin(info.id);
      setError(info.id, errorText(error));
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
      for (const [key, info] of enabled) {
        if (!active.has(key)) await activate(info, projectId);
      }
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
    if (unwatch) return;
    unwatch = watch(
      () => workspace.activeProject.value?.id || '',
      () => void sync(),
      { immediate: true },
    );
  }

  async function stop() {
    unwatch?.();
    unwatch = undefined;
    for (const pluginId of [...active.keys()]) await deactivate(pluginId);
  }

  return { plugins, conflicts, runtimeErrors, loading, lastError, sync, start, stop };
}
