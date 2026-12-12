// The `cathedral-mcp` built-in UI plugin: the reactive enabled flag the
// Skills & MCP settings tab gates its MCP block on. It is a regular
// PluginModule (activate/deactivate) registered in `builtinUiModules`,
// so the loader activates it only while the backend reports
// `cathedral-mcp` enabled — priming the workspace MCP server list
// through the same loader the tab itself uses — and deactivates it,
// clearing the flag so the MCP block disappears, when toggled off. The
// servers list itself stays the core `SettingsSkillsTab`/`useSettings`
// surface (which owns the fetch over
// `/api/plugins/cathedral-mcp/api/servers`, see `api.ts`); a disabled
// plugin simply leaves the block unrendered.

import { ref, type Ref } from 'vue';
import type { CathedralUiApi, PluginModule } from '../types';

/** Reactive enabled flag: the MCP settings block renders only while true. */
export const mcpPluginEnabled: Ref<boolean> = ref(false);

export function activate(ui: CathedralUiApi): void {
  mcpPluginEnabled.value = true;
  try {
    void ui.workspace.loadSkills?.()?.catch(() => {
      // The settings surface reports load errors itself; a missing
      // backend route (disabled plugin) must not break activation.
    });
  } catch {
    // A workspace without the settings loader must not break activation.
  }
}

export function deactivate(): void {
  mcpPluginEnabled.value = false;
}

export default { activate, deactivate } satisfies PluginModule;
