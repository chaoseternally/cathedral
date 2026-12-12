// The `cathedral-worktree` built-in UI plugin: the per-session worktree
// controls (`WorktreeBar` / `WorktreeEnable`). It is a regular
// PluginModule (activate/deactivate) registered in `builtinUiModules`,
// so the loader activates it only while the backend reports
// `cathedral-worktree` effectively enabled — which, because the plugin
// requires `cathedral-git`, also turns off when git is cascade-disabled.
// Activation reloads the session list so each session's worktree flags
// (`worktree_path` / `worktree_branch`) are current; the controls
// themselves gate on the loader's plugin state and call the backend at
// `/api/plugins/cathedral-worktree/api/sessions/<id>/worktree*` (see
// `api.ts`). Deactivation stops the reload watch.

import type { CathedralUiApi, Disposer, PluginModule } from '../types';

let stopWatch: Disposer | undefined;
let generation = 0;

export function activate(ui: CathedralUiApi): void {
  generation += 1;
  const gen = generation;
  stopWatch?.();
  stopWatch = ui.vue.watch(
    () => `${ui.workspace.activeProject.value?.id || ''}:${ui.pluginsVersion.value}`,
    () => {
      if (gen !== generation) return;
      if (!ui.workspace.activeProject.value) return;
      void ui.workspace.loadSessions?.(ui.workspace.activeProject.value.id);
    },
    { immediate: true },
  );
}

export function deactivate(): void {
  generation += 1;
  stopWatch?.();
  stopWatch = undefined;
}

export default { activate, deactivate } satisfies PluginModule;
