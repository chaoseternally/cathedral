// The `cathedral-git` built-in UI plugin: the Git sidebar, the diff
// views and the `cathedral-git:diff-toolbar` sub-slot host in
// `DiffReview.vue`. It is a regular PluginModule (activate/deactivate)
// registered in `builtinUiModules`, so the loader activates it only
// while the backend reports `cathedral-git` effectively enabled.
// Activation (re)primes the workspace git status through the workspace
// store — whose HTTP calls mount at
// `/api/projects/<id>/plugins/cathedral-git/api/git/...` and
// `/api/plugins/cathedral-git/api/workspace/...` (see `api.ts`) — so
// re-enabling the plugin immediately repopulates the sidebar; the
// sidebar, activity-bar entry and diff surface gate themselves on the
// loader's plugin state, and deactivation stops the priming watch.

import type { CathedralUiApi, Disposer, PluginModule } from '../types';

export const GIT_DIFF_TOOLBAR_SLOT = 'cathedral-git:diff-toolbar';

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
      void ui.workspace.refreshGitStatus?.({ silent: true });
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
