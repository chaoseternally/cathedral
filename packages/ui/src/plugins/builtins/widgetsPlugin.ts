// The `cathedral-widgets` built-in UI plugin: the interactive `ui` /
// `widget` message renderers (`MarkdownStream.vue` via `UiBlock` /
// `WidgetBlock`), the composer form replacement (`ChatPane.vue`) and the
// automatic widget repair (`WidgetBlock` → `api.ts`
// `/api/plugins/cathedral-widgets/api/...`). It is a regular PluginModule
// (activate/deactivate) registered in `builtinUiModules`, so the loader
// activates it only while the backend reports `cathedral-widgets`
// enabled; while enabled (the default) rendering is unchanged, and on
// deactivation the `widgetsPluginEnabled` flag clears so `ui` and
// `widget` fenced blocks fall back to ordinary Markdown code blocks and
// no widget repair is triggered.

import { ref, type Ref } from 'vue';
import type { CathedralUiApi, PluginModule } from '../types';

/** Reactive enabled flag: interactive renderers gate themselves on it. */
export const widgetsPluginEnabled: Ref<boolean> = ref(false);

export function activate(_ui: CathedralUiApi): void {
  widgetsPluginEnabled.value = true;
}

export function deactivate(): void {
  widgetsPluginEnabled.value = false;
}

export default { activate, deactivate } satisfies PluginModule;
