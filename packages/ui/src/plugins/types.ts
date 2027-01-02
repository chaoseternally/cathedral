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
import type { Session } from '../types';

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

/** Cathedral design-system primitives exposed to UI plugins. */
export interface PluginUiComponents {
  CatBadge: Component;
  CatButton: Component;
  CatCallout: Component;
  CatCard: Component;
  CatCheckbox: Component;
  CatEmptyState: Component;
  CatIcon: Component;
  CatInput: Component;
  CatKbd: Component;
  CatModal: Component;
  CatRadio: Component;
  CatSelect: Component;
  CatSkeleton: Component;
  CatSwitch: Component;
  CatTabs: Component;
  CatTextarea: Component;
}

/** A namespaced WS event delivered to a plugin: `plugin:<id>:<event>`. */
export interface PluginEvent<T = unknown> {
  type: string;
  plugin_id: string;
  project_id: string;
  data: T;
}

export type NotifyTone = 'info' | 'success' | 'warn' | 'danger';

export interface NotifyOptions {
  title: string;
  body?: string;
  tone?: NotifyTone;
}

/** The plugin-facing slice of a workspace session. */
export interface SessionSummary {
  id: string;
  title: string;
  provider?: string;
  model?: string;
}

/** Composer draft/send helpers bound to the active (or a given) session. */
export interface ComposerActions {
  getDraft(sessionId?: string): string;
  setDraft(text: string, sessionId?: string): void;
  send(text?: string, sessionId?: string): Promise<void>;
}

/** Session listing/opening helpers over the current workspace sessions. */
export interface SessionsActions {
  list(): SessionSummary[];
  activeId(): string;
  open(sessionId: string): void;
  create(opts?: { title?: string }): Promise<string>;
}

export interface OpenTabOptions {
  id?: string;
  title?: string;
  props?: Record<string, unknown>;
}

/** Tab helpers over the workspace layout (plugin-registered tab kinds). */
export interface TabsActions {
  open(kind: string, opts?: OpenTabOptions): void;
  close(tabId: string): void;
}

/** The object handed to `activate(api)` of every UI plugin. */
export interface CathedralUiApi {
  i18n: ReturnType<typeof import('../i18n').createPluginI18n>;
  pluginId: string;
  projectId: string;
  workspace: WorkspaceContext;
  vue: PluginVue;
  /** Cathedral design-system primitives (`CatButton`, `CatSelect`, `CatBadge`, ...). */
  components: Readonly<Partial<PluginUiComponents>>;
  /** Bumped after every plugin sync; prompt templates watch it. */
  pluginsVersion: Ref<number>;
  /** Calls this plugin's backend route under its fixed plugin/project identity. */
  callBackend(path: string, init?: RequestInit): Promise<Response>;
  /** Subscribes to `plugin:<pluginId>:<event>` for this activation's project. */
  onEvent<T = unknown>(event: string, handler: (payload: PluginEvent<T>) => void): Disposer;
  /** Typed composer helpers; the session defaults to the active chat. */
  composer: ComposerActions;
  /** Typed session helpers over the current workspace sessions. */
  sessions: SessionsActions;
  /** Typed tab helpers over the workspace layout. */
  tabs: TabsActions;
  /** Shows a transient notice in the shell status line. */
  notify(opts: NotifyOptions): void;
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
