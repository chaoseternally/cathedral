import { inject, provide, type InjectionKey } from 'vue';
import type { PluginHost } from './pluginHost';
import type { PluginLoader } from './loader';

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
