import { t } from '../../i18n/index.ts';
// The `cathedral-hooks` built-in UI plugin: the Hooks settings section.
// It is a regular PluginModule (activate/deactivate) registered in
// `builtinUiModules`, so the loader activates it only while the backend
// reports `cathedral-hooks` enabled and deactivates it — removing the
// registered settings section — when toggled off. The section component
// itself stays the core `SettingsHooksTab` (which owns the hook form and
// journal over the workspace settings state); it is imported lazily here
// so this module has no static `.vue` dependency. Backend calls go through
// `api.ts` (`/api/plugins/cathedral-hooks/api/hooks...`).

import type { Component } from 'vue';
import type { CathedralUiApi, Disposer, PluginModule } from '../types';

export const HOOKS_SETTINGS_SECTION_ID = 'hooks';

let activeDispose: Disposer | undefined;

export function activate(ui: CathedralUiApi): void {
  activeDispose?.();
  const component: Component = ui.vue.defineComponent({
    name: 'CathedralHooksSettings',
    setup() {
      const loaded = ui.vue.ref<Component | null>(null);
      ui.vue.onMounted(async () => {
        try {
          await ui.workspace.loadHooks?.();
        } catch {
          // The tab surfaces load errors itself; a missing backend route
          // (disabled plugin) must not break the settings shell.
        }
        const module = await import('../../components/settings/SettingsHooksTab.vue');
        loaded.value = module.default as Component;
      });
      return () =>
        loaded.value
          ? ui.vue.h(loaded.value)
          : ui.vue.h('div', { class: 'hooks-loading' }, t('loadingHooks'));
    },
  });
  activeDispose = ui.registerSettingsSection({
    id: HOOKS_SETTINGS_SECTION_ID,
    get title() { return t('hooks'); },
    component,
  });
}

export function deactivate(): void {
  activeDispose?.();
  activeDispose = undefined;
}

export default { activate, deactivate } satisfies PluginModule;
