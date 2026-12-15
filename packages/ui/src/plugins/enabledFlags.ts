// Reactive "this built-in UI plugin is active" flags.
//
// They live in their own module (not in the plugin modules) so core UI
// components can gate themselves on a plugin without statically importing
// its module — the loader imports plugin modules dynamically, and a static
// import from a component would pull the plugin (and its settings tab
// components) back into the main chunk and trigger Vite's
// "dynamically imported ... but also statically imported" warning.

import { ref, type Ref } from 'vue';

/** Reactive enabled flag: layout terminal triggers render only while true. */
export const terminalPluginEnabled: Ref<boolean> = ref(false);

/** Reactive enabled flag: subagent UI panels render only while true. */
export const subagentsPluginEnabled: Ref<boolean> = ref(false);

/** Reactive enabled flag: the MCP settings block renders only while true. */
export const mcpPluginEnabled: Ref<boolean> = ref(false);

/** Reactive enabled flag: interactive `ui`/`widget` renderers gate on it. */
export const widgetsPluginEnabled: Ref<boolean> = ref(false);
