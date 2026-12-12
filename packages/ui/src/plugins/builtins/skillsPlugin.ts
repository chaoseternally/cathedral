// Built-in UI plugin for `cathedral-skills`: keeps the composer's skills
// cache in sync with the plugin backend. Activation fetches the discovered
// skills through `ui.callBackend` (the same `/api/plugins/cathedral-skills/
// api/skills` route the composer's own loader uses) and primes the cache, so
// the `/` palette lists skills; deactivation clears the cache, so a disabled
// plugin leaves the palette with no skill entries. The composer still owns
// rendering and chip attachment — this module only wires plugin lifecycle to
// the skills data, through the exact same PluginHost lifecycle as an
// external ESM plugin.

import { invalidateSkills, primeSkills } from '../../composerResources';
import type { SkillMeta } from '../../types';
import type { CathedralUiApi, Disposer } from '../types';

let stopWatch: Disposer | undefined;
let generation = 0;

async function refresh(ui: CathedralUiApi, gen: number): Promise<void> {
  const projectId = ui.workspace.activeProject.value?.id || ui.projectId || '';
  try {
    const response = await ui.callBackend('skills');
    if (gen !== generation) return;
    if (!response.ok) {
      // Disabled (or missing) plugin: cache the empty listing so the
      // palette degrades to prompt commands only.
      primeSkills(projectId, []);
      return;
    }
    const data = (await response.json()) as { skills?: SkillMeta[] };
    if (gen !== generation) return;
    primeSkills(projectId, Array.isArray(data.skills) ? data.skills : []);
  } catch {
    if (gen === generation) primeSkills(projectId, []);
  }
}

export function activate(ui: CathedralUiApi): void {
  generation += 1;
  const gen = generation;
  stopWatch?.();
  stopWatch = ui.vue.watch(
    () => `${ui.workspace.activeProject.value?.id || ''}:${ui.pluginsVersion.value}`,
    () => void refresh(ui, gen),
    { immediate: true },
  );
}

export function deactivate(): void {
  generation += 1;
  stopWatch?.();
  stopWatch = undefined;
  invalidateSkills();
}
