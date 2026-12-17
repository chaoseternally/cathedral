import { t } from '../../i18n/index.ts';
// The `cathedral-subagents` built-in UI plugin: the Roles settings
// section plus the enabled flag the subagent UI surfaces read. It is a
// regular PluginModule (activate/deactivate) registered in
// `builtinUiModules`, so the loader activates it only while the backend
// reports `cathedral-subagents` enabled and deactivates it — removing the
// registered settings section and clearing the enabled flag — when
// toggled off. The section component itself stays the core
// `SettingsRolesTab` (which owns the role form over the workspace
// settings state); it is imported lazily here so this module has no
// static `.vue` dependency. Backend calls go through `api.ts`
// (`/api/plugins/cathedral-subagents/api/roles...` and
// `/api/plugins/cathedral-subagents/api/subagents...`).

import type { Component } from 'vue';
import { subagentsPluginEnabled } from '../enabledFlags';
import type { CathedralUiApi, Disposer, PluginModule } from '../types';

export const SUBAGENTS_SETTINGS_SECTION_ID = 'roles';

export { subagentsPluginEnabled } from '../enabledFlags';

let activeDispose: Disposer | undefined;

export function activate(ui: CathedralUiApi): void {
  activeDispose?.();
  subagentsPluginEnabled.value = true;
  const component: Component = ui.vue.defineComponent({
    name: 'CathedralSubagentsSettings',
    setup() {
      const loaded = ui.vue.ref<Component | null>(null);
      ui.vue.onMounted(async () => {
        try {
          await ui.workspace.loadRoles?.();
        } catch {
          // The tab surfaces load errors itself; a missing backend route
          // (disabled plugin) must not break the settings shell.
        }
        const module = await import('../../components/settings/SettingsRolesTab.vue');
        loaded.value = module.default as Component;
      });
      return () =>
        loaded.value
          ? ui.vue.h(loaded.value)
          : ui.vue.h('div', { class: 'roles-loading' }, t('loadingRoles'));
    },
  });
  activeDispose = ui.registerSettingsSection({
    id: SUBAGENTS_SETTINGS_SECTION_ID,
    get title() { return t('subagentRoles'); },
    component,
  });
}

export function deactivate(): void {
  activeDispose?.();
  activeDispose = undefined;
  subagentsPluginEnabled.value = false;
}

export default { activate, deactivate } satisfies PluginModule;
