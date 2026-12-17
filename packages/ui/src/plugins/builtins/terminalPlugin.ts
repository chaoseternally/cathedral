import { t } from '../../i18n/index.ts';
// The `cathedral-terminal` built-in UI plugin: the Terminal settings
// section plus the enabled flag the layout's terminal triggers read.
// It is a regular PluginModule (activate/deactivate) registered in
// `builtinUiModules`, so the loader activates it only while the backend
// reports `cathedral-terminal` enabled and deactivates it — removing the
// registered settings section and clearing the enabled flag — when
// toggled off. The section component itself stays the core
// `SettingsTerminalTab` (which owns the saved Ghostty profile over the
// workspace settings state); it is imported lazily here so this module
// has no static `.vue` dependency. Backend calls go through `api.ts`
// (`/api/plugins/cathedral-terminal/api/...`).

import type { Component } from 'vue';
import { terminalPluginEnabled } from '../enabledFlags';
import type { CathedralUiApi, Disposer, PluginModule } from '../types';

export const TERMINAL_SETTINGS_SECTION_ID = 'terminal';

export { terminalPluginEnabled } from '../enabledFlags';

let activeDispose: Disposer | undefined;

export function activate(ui: CathedralUiApi): void {
  activeDispose?.();
  terminalPluginEnabled.value = true;
  const component: Component = ui.vue.defineComponent({
    name: 'CathedralTerminalSettings',
    setup() {
      const loaded = ui.vue.ref<Component | null>(null);
      ui.vue.onMounted(async () => {
        try {
          await ui.workspace.loadTerminalConfig?.();
        } catch {
          // The tab surfaces load errors itself; a missing backend route
          // (disabled plugin) must not break the settings shell.
        }
        const module = await import('../../components/settings/SettingsTerminalTab.vue');
        loaded.value = module.default as Component;
      });
      return () =>
        loaded.value
          ? ui.vue.h(loaded.value)
          : ui.vue.h('div', { class: 'terminal-loading' }, t('loadingTerminal'));
    },
  });
  activeDispose = ui.registerSettingsSection({
    id: TERMINAL_SETTINGS_SECTION_ID,
    get title() { return t('terminal'); },
    component,
  });
}

export function deactivate(): void {
  activeDispose?.();
  activeDispose = undefined;
  terminalPluginEnabled.value = false;
}

export default { activate, deactivate } satisfies PluginModule;
