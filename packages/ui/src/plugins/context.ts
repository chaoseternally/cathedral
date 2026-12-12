import { computed, inject, provide, type ComputedRef, type InjectionKey } from 'vue';
import type { PluginHost } from './pluginHost';
import type { PluginLoader } from './loader';
import type { ExtendedPluginInfo } from '../types';

export const pluginHostKey: InjectionKey<PluginHost> = Symbol('pluginHost');
export const pluginLoaderKey: InjectionKey<PluginLoader> = Symbol('pluginLoader');

export function providePluginHost(host: PluginHost) {
  provide(pluginHostKey, host);
}

export function usePluginHost(): PluginHost {
  const host = inject(pluginHostKey);
  if (!host) throw new Error('plugin host is missing');
  return host;
}

export function providePluginLoader(loader: PluginLoader) {
  provide(pluginLoaderKey, loader);
}

export function usePluginLoader(): PluginLoader {
  const loader = inject(pluginLoaderKey);
  if (!loader) throw new Error('plugin loader is missing');
  return loader;
}

/**
 * Whether a plugin is effectively enabled in an already-synced plugin
 * list. An empty list (loader still syncing) and a missing entry (older
 * daemon without the built-in) both keep the legacy visible default, so
 * core surfaces never flash away before the first sync lands.
 */
export function isPluginEnabledInList(plugins: ExtendedPluginInfo[], pluginId: string): boolean {
  if (plugins.length === 0) return true;
  const info = plugins.find((plugin) => plugin.id === pluginId);
  if (!info) return true;
  return info.enabled && !info.error_text;
}

/** Reactive {@link isPluginEnabledInList} for a component mounting under the loader. */
export function useBuiltinEnabled(pluginId: string): ComputedRef<boolean> {
  const loader = inject(pluginLoaderKey, undefined);
  return computed(() => !loader || isPluginEnabledInList(loader.plugins.value, pluginId));
}
