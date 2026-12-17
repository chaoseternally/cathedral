import { t } from '../../i18n/index.ts';
// The `cathedral-btw` built-in UI plugin: the ephemeral `/btw` side chat.
// It is a regular PluginModule (activate/deactivate) registered in
// `builtinUiModules`, so PluginLoader activates it only while the backend
// reports `cathedral-btw` enabled and deactivates it when toggled off.
// Activation contributes the `/btw` slash command: executing it starts a
// side chat through the workspace store, whose HTTP calls mount at
// `/api/plugins/cathedral-btw/api/sessions/<id>/btw` (see `api.startBtw`),
// and the composer only treats a `/btw` draft as a side chat while this
// command is registered. Deactivation removes the command and closes every
// open overlay, so a disabled plugin leaves no side-chat UI behind.

import { BTW_SLASH_COMMAND } from '../../btw';
import type { CathedralUiApi, Disposer, PluginModule } from '../types';

let activeDispose: Disposer | undefined;

export function activate(ui: CathedralUiApi): void {
  activeDispose?.();

  const disposeCommand = ui.registerSlashCommand({
    name: BTW_SLASH_COMMAND.name,
    description: BTW_SLASH_COMMAND.description,
    source: BTW_SLASH_COMMAND.source,
    execute: async (args, ctx) => {
      const question = (args || '').trim();
      if (!question) {
        ui.workspace.showNotice(t('enterAQuestionAfterBtw'));
        return false;
      }
      await ui.workspace.startBtw(ctx.sessionId, question);
    },
  });

  const disposeSelf = () => {
    disposeCommand();
    // Closing every overlay also cancels any still-running side chat (the
    // backend cancel is best-effort once the plugin is disabled).
    const sessions = ui.workspace.btwBySession?.value ?? {};
    for (const sessionId of Object.keys(sessions)) {
      if (typeof ui.workspace.closeBtw === 'function') ui.workspace.closeBtw(sessionId);
    }
    if (activeDispose === disposeSelf) activeDispose = undefined;
  };
  activeDispose = disposeSelf;
}

export function deactivate(): void {
  activeDispose?.();
  activeDispose = undefined;
}

export default { activate, deactivate } satisfies PluginModule;
