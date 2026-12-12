// The `cathedral-prompts` built-in UI plugin: every Markdown prompt
// template becomes a `/name` slash command. It is a regular PluginModule
// (activate/deactivate) registered in `builtinUiModules`, so PluginLoader
// activates it only while the backend reports `cathedral-prompts` enabled
// and deactivates it (removing every slash command) when it is toggled
// off. Backend calls go through `ui.callBackend`, which mounts them at
// `/api/plugins/cathedral-prompts/api/...` (or the project-scoped
// equivalent); expansion stays server-side so CLI and UI share one
// implementation.

import type { PromptTemplate } from '../../types';
import type { CathedralUiApi, Disposer, PluginModule } from '../types';

interface PromptsResponse {
  prompts: PromptTemplate[];
}

interface ExpandResponse {
  name: string;
  text: string;
}

async function callJson<T>(ui: CathedralUiApi, path: string, init?: RequestInit): Promise<T> {
  const response = await ui.callBackend(path, init);
  if (!response.ok) {
    throw new Error(`${response.status} ${await response.text()}`);
  }
  return (await response.json()) as T;
}

let activeDispose: Disposer | undefined;

export function activate(ui: CathedralUiApi): void {
  activeDispose?.();
  let commandDisposers: Disposer[] = [];
  let disposed = false;

  async function refresh() {
    const previous = commandDisposers;
    commandDisposers = [];
    for (const dispose of previous) dispose();
    try {
      const result = await callJson<PromptsResponse>(ui, '/prompts');
      if (disposed) return;
      for (const prompt of result.prompts) {
        commandDisposers.push(
          ui.registerSlashCommand({
            name: prompt.name,
            description: prompt.description,
            source: prompt.source,
            execute: async (args, ctx) => {
              const expanded = await callJson<ExpandResponse>(
                ui,
                `/prompts/${encodeURIComponent(prompt.name)}/expand`,
                { method: 'POST', body: JSON.stringify({ args }) },
              );
              return ui.workspace.sendChatMessage(ctx.sessionId, expanded.text);
            },
          }),
        );
      }
    } catch {
      // A missing prompts directory is normal; the next sync retries.
    }
  }

  const stop = ui.vue.watch(
    () => `${ui.workspace.activeProject.value?.id || ''}:${ui.pluginsVersion.value}`,
    () => void refresh(),
    { immediate: true },
  );

  const disposeSelf = () => {
    disposed = true;
    stop();
    for (const dispose of commandDisposers) dispose();
    commandDisposers = [];
    if (activeDispose === disposeSelf) activeDispose = undefined;
  };
  activeDispose = disposeSelf;
}

export function deactivate(): void {
  activeDispose?.();
  activeDispose = undefined;
}

export default { activate, deactivate } satisfies PluginModule;
