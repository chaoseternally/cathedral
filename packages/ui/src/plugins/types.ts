// The public contract between Cathedral's PluginHost and a native ESM UI
// plugin. Components are Vue components; every register* returns a disposer.

import type {
  Component,
  ComputedRef,
  DefineComponent,
  Ref,
  ShallowRef,
  WatchOptions,
  h,
  defineComponent,
  ref,
  shallowRef,
  computed,
  watch,
  onMounted,
  onUnmounted,
  markRaw,
  nextTick,
} from 'vue';
import type { WorkspaceContext } from '../context';

export type Disposer = () => void;

export type BuiltinComponentId =
  | 'cathedral:shell'
  | 'builtin:topbar'
  | 'builtin:activity-bar'
  | 'builtin:sidebar'
  | 'builtin:split-pane'
  | 'builtin:chat-pane'
  | 'builtin:composer'
  | 'builtin:message-item'
  | 'builtin:diff-view';

export interface OverrideConflict {
  id: BuiltinComponentId;
  plugin_ids: string[];
}

export interface ActivityItemContribution {
  id: string;
  title: string;
  icon?: Component;
  order?: number;
}

export interface SidebarPanelContribution {
  id: string;
  title: string;
  component: Component;
  order?: number;
}

export interface TabTypeContribution {
  kind: string;
  component: Component;
}

export interface ToolRendererContribution {
  tool: string;
  component: Component;
}

export interface MessageRendererContribution {
  kind: string;
  component: Component;
}

export interface ComposerActionContribution {
  id: string;
  title: string;
  icon?: Component;
  run(ctx: SlashCommandContext): void | Promise<void>;
}

export interface SlashCommandContribution {
  name: string;
  description: string;
  source: string;
  /** `false` keeps the composer draft so a failed send can be retried. */
  execute(args: string, ctx: SlashCommandContext): void | boolean | Promise<void | boolean>;
}

export interface TopbarWidgetContribution {
  component: Component;
  order?: number;
}

export interface SettingsSectionContribution {
  id: string;
  title: string;
  component: Component;
  order?: number;
}

/**
 * One item contributed to a named UI sub-slot (e.g.
 * `cathedral-git:diff-toolbar`). Items render in ascending `order`
 * (default 0), then descending `priority` (default 0), then
 * registration sequence. See `PluginSlot.vue`.
 */
export interface SubSlotContribution {
  id: string;
  component: Component;
  order?: number;
  priority?: number;
}

export interface KeybindingContribution {
  key: string;
  /** Exact modifier state: omitted modifiers must be up. */
  ctrl?: boolean;
  meta?: boolean;
  alt?: boolean;
  shift?: boolean;
  /** Global bindings skip editable fields unless this is true. */
  allowInEditable?: boolean;
  description?: string;
  run(event: KeyboardEvent): void;
}

export interface SlashCommandContext {
  sessionId: string;
  projectId: string;
}

/** Vue bindings an external ESM plugin cannot import itself (no import map). */
export interface PluginVue {
  h: typeof h;
  defineComponent: typeof defineComponent;
  ref: typeof ref;
  shallowRef: typeof shallowRef;
  computed: typeof computed;
  watch: typeof watch;
  onMounted: typeof onMounted;
  onUnmounted: typeof onUnmounted;
  markRaw: typeof markRaw;
  nextTick: typeof nextTick;
}

/** A namespaced WS event delivered to a plugin: `plugin:<id>:<event>`. */
export interface PluginEvent<T = unknown> {
  type: string;
  plugin_id: string;
  project_id: string;
  data: T;
}

/** The object handed to `activate(api)` of every UI plugin. */
export interface CathedralUiApi {
  pluginId: string;
  projectId: string;
  workspace: WorkspaceContext;
  vue: PluginVue;
  /** Bumped after every plugin sync; prompt templates watch it. */
  pluginsVersion: Ref<number>;
  /** Calls this plugin's backend route under its fixed plugin/project identity. */
  callBackend(path: string, init?: RequestInit): Promise<Response>;
  /** Subscribes to `plugin:<pluginId>:<event>` for this activation's project. */
  onEvent<T = unknown>(event: string, handler: (payload: PluginEvent<T>) => void): Disposer;
  registerActivityItem(item: ActivityItemContribution): Disposer;
  registerSidebarPanel(panel: SidebarPanelContribution): Disposer;
  registerTabType(tab: TabTypeContribution): Disposer;
  registerToolRenderer(tool: string, component: Component): Disposer;
  registerMessageRenderer(kind: string, component: Component): Disposer;
  registerComposerAction(action: ComposerActionContribution): Disposer;
  registerSlashCommand(command: Omit<SlashCommandContribution, 'source'> & { source?: string }): Disposer;
  registerTopbarWidget(widget: TopbarWidgetContribution): Disposer;
  registerSettingsSection(section: SettingsSectionContribution): Disposer;
  registerKeybinding(binding: KeybindingContribution): Disposer;
  /**
   * Contributes one item to a named sub-slot rendered by `<PluginSlot>`.
   * The item is removed when the returned disposer runs or the plugin is
   * deactivated.
   */
  registerSlotItem(slotId: string, item: SubSlotContribution): Disposer;
  overrideComponent(
    id: BuiltinComponentId,
    component: Component,
    options?: { priority?: number },
  ): Disposer;
}

export interface PluginModule {
  activate?(api: CathedralUiApi): void | Promise<void>;
  deactivate?(): void | Promise<void>;
}

export interface SlotEntry<T> {
  pluginId: string;
  value: T;
  order: number;
  seq: number;
}

export interface ComponentRegistration {
  id: string;
  pluginId: string;
  component: Component;
  priority: number;
  seq: number;
}

export type { Component, ComputedRef, ShallowRef, Ref, WatchOptions };
