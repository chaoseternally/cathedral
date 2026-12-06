// The first built-in consumer of PluginHost: every Markdown prompt template
// becomes a `/name` slash command. Expansion stays server-side so the CLI and
// UI share one implementation.

import { api } from '../api';
import type { CathedralUiApi, Disposer } from './types';

export function activateBuiltinPromptsPlugin(ui: CathedralUiApi): Disposer {
  let commandDisposers: Disposer[] = [];
  let disposed = false;

  async function refresh() {
    const previous = commandDisposers;
    commandDisposers = [];
    for (const dispose of previous) dispose();
    try {
      const projectId = ui.workspace.activeProject.value?.id || '';
      const result = await api.listPrompts(projectId);
      if (disposed) return;
      for (const prompt of result.prompts) {
        commandDisposers.push(
          ui.registerSlashCommand({
            name: prompt.name,
            description: prompt.description,
            source: prompt.source,
            execute: async (args, ctx) => {
              const expanded = await api.expandPrompt(prompt.name, args, ctx.projectId);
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

  return () => {
    disposed = true;
    stop();
    for (const dispose of commandDisposers) dispose();
    commandDisposers = [];
  };
}
