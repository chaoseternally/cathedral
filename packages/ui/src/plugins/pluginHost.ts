import { createPluginI18n } from '../i18n/index.ts';
// Single UI extension registry. Built-in components are default registrations
// (`priority = 0`); a plugin override wins by priority, then registration
// order. Components are markRaw'ed so Vue never deep-proxies them.

import {
  computed,
  defineComponent,
  h,
  markRaw,
  nextTick,
  onMounted,
  onUnmounted,
  ref,
  shallowRef,
  watch,
  type Component,
  type ComputedRef,
  type Ref,
  type ShallowRef,
} from 'vue';
import type { WorkspaceContext } from '../context';
import type { LayoutNode, LeafNode } from '../layout';
import type { WsEvent } from '../types';
import type {
  ActivityItemContribution,
  BuiltinComponentId,
  CathedralUiApi,
  ComponentRegistration,
  ComposerActionContribution,
  Disposer,
  KeybindingContribution,
  MessageRendererContribution,
  OverrideConflict,
  PluginEvent,
  PluginUiComponents,
  PluginVue,
  SettingsSectionContribution,
  SidebarPanelContribution,
  SlashCommandContribution,
  SlotEntry,
  SubSlotContribution,
  TabTypeContribution,
  ToolRendererContribution,
  TopbarWidgetContribution,
} from './types';

interface KeybindingEntry extends KeybindingContribution {
  pluginId: string;
  seq: number;
}

interface EventListener {
  projectId: string;
  event: string;
  handler: (payload: PluginEvent) => void;
}

type KeyEvent = Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey'>;

/** Exact modifier matching: a binding that omits a modifier requires it up. */
export function matchesKeybinding(event: KeyEvent, binding: KeybindingContribution): boolean {
  return (
    event.key.toLowerCase() === binding.key.toLowerCase() &&
    event.ctrlKey === Boolean(binding.ctrl) &&
    event.metaKey === Boolean(binding.meta) &&
    event.altKey === Boolean(binding.alt) &&
    event.shiftKey === Boolean(binding.shift)
  );
}

/** Ascending `order`, descending `priority`, ascending registration sequence. */
export function compareSubSlotEntries(
  a: SlotEntry<SubSlotContribution>,
  b: SlotEntry<SubSlotContribution>,
): number {
  if (a.order !== b.order) return a.order - b.order;
  const byPriority = (b.value.priority ?? 0) - (a.value.priority ?? 0);
  if (byPriority !== 0) return byPriority;
  return a.seq - b.seq;
}

export function isEditableTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  if (!element || typeof element.tagName !== 'string') return false;
  const tag = element.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || element.isContentEditable;
}

/** Transport for `CathedralUiApi.callBackend`, bound to one activation identity. */
export type PluginBackend = (
  pluginId: string,
  projectId: string,
  path: string,
  init?: RequestInit,
) => Promise<Response>;

export interface PluginHost {
  pluginsVersion: Ref<number>;
  activityItems: ShallowRef<SlotEntry<ActivityItemContribution>[]>;
  sidebarPanels: ShallowRef<SlotEntry<SidebarPanelContribution>[]>;
  composerActions: ShallowRef<SlotEntry<ComposerActionContribution>[]>;
  slashCommands: ShallowRef<SlotEntry<SlashCommandContribution>[]>;
  topbarWidgets: ShallowRef<SlotEntry<TopbarWidgetContribution>[]>;
  settingsSections: ShallowRef<SlotEntry<SettingsSectionContribution>[]>;
  overrideConflicts: ComputedRef<OverrideConflict[]>;
  pluginIds: ComputedRef<string[]>;
  /** Routes a `plugin:<id>:<event>` WS frame to matching plugin listeners. */
  dispatchPluginEvent(event: WsEvent): void;
  registerBuiltinComponent(id: BuiltinComponentId, component: Component): Disposer;
  resolveComponent(id: string): Component | undefined;
  resolveTabType(kind: string): Component | undefined;
  resolveToolRenderer(tool: string): Component | undefined;
  resolveMessageRenderer(kind: string): Component | undefined;
  createApi(pluginId: string, projectId?: string): CathedralUiApi;
  /**
   * Live, sorted view of the items registered for one named sub-slot
   * (ascending `order`, descending `priority`, ascending registration
   * sequence). Items disappear when their plugin is deactivated.
   */
  slotItems(slotId: string): ComputedRef<SlotEntry<SubSlotContribution>[]>;
  /** Alias for {@link slotItems}. */
  resolveSlotItems(slotId: string): ComputedRef<SlotEntry<SubSlotContribution>[]>;
  deactivatePlugin(pluginId: string): void;
  bumpPlugins(): void;
  dispose(): void;
}

const vue: PluginVue = {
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
};

export function createPluginHost(
  workspace: WorkspaceContext,
  backend?: PluginBackend,
  uiComponents: Partial<PluginUiComponents> = {},
): PluginHost {
  let seq = 0;
  const exposedComponents: Partial<PluginUiComponents> = {};
  for (const [key, comp] of Object.entries(uiComponents)) {
    if (comp) {
      exposedComponents[key as keyof PluginUiComponents] = markRaw(comp);
    }
  }
  const pluginComponents = Object.freeze(exposedComponents);
  const components = shallowRef<ComponentRegistration[]>([]);
  const activityItems = shallowRef<SlotEntry<ActivityItemContribution>[]>([]);
  const sidebarPanels = shallowRef<SlotEntry<SidebarPanelContribution>[]>([]);
  const composerActions = shallowRef<SlotEntry<ComposerActionContribution>[]>([]);
  const slashCommands = shallowRef<SlotEntry<SlashCommandContribution>[]>([]);
  const topbarWidgets = shallowRef<SlotEntry<TopbarWidgetContribution>[]>([]);
  const settingsSections = shallowRef<SlotEntry<SettingsSectionContribution>[]>([]);
  const tabTypes = shallowRef<{ pluginId: string; value: TabTypeContribution; seq: number }[]>([]);
  const toolRenderers = shallowRef<
    { pluginId: string; value: ToolRendererContribution; seq: number }[]
  >([]);
  const messageRenderers = shallowRef<
    { pluginId: string; value: MessageRendererContribution; seq: number }[]
  >([]);
  const bindings = shallowRef<KeybindingEntry[]>([]);
  const namedSlots = shallowRef(new Map<string, SlotEntry<SubSlotContribution>[]>());
  const namedSlotViews = new Map<string, ComputedRef<SlotEntry<SubSlotContribution>[]>>();
  const pluginsVersion = ref(0);
  const disposers = new Map<string, Set<Disposer>>();
  const listeners = new Map<string, Set<EventListener>>();

  function track(pluginId: string, remove: () => void): Disposer {
    let done = false;
    const dispose = () => {
      if (done) return;
      done = true;
      remove();
      disposers.get(pluginId)?.delete(dispose);
    };
    const set = disposers.get(pluginId) ?? new Set<Disposer>();
    set.add(dispose);
    disposers.set(pluginId, set);
    return dispose;
  }

  function addSlot<T>(
    target: ShallowRef<SlotEntry<T>[]>,
    pluginId: string,
    value: T,
    order = 0,
  ): Disposer {
    const entry: SlotEntry<T> = { pluginId, value, order, seq: ++seq };
    target.value = [...target.value, entry];
    return track(pluginId, () => {
      target.value = target.value.filter((item) => item !== entry);
    });
  }

  function setNamedSlotItems(slotId: string, items: SlotEntry<SubSlotContribution>[]) {
    const next = new Map(namedSlots.value);
    if (items.length) next.set(slotId, items);
    else next.delete(slotId);
    namedSlots.value = next;
  }

  function registerSlotItem(
    slotId: string,
    pluginId: string,
    item: SubSlotContribution,
  ): Disposer {
    const entry: SlotEntry<SubSlotContribution> = {
      pluginId,
      value: { ...item, component: markRaw(item.component) },
      order: item.order ?? 0,
      seq: ++seq,
    };
    setNamedSlotItems(slotId, [...(namedSlots.value.get(slotId) ?? []), entry]);
    return track(pluginId, () => {
      setNamedSlotItems(
        slotId,
        (namedSlots.value.get(slotId) ?? []).filter((candidate) => candidate !== entry),
      );
    });
  }

  function slotItems(slotId: string): ComputedRef<SlotEntry<SubSlotContribution>[]> {
    let view = namedSlotViews.get(slotId);
    if (!view) {
      view = computed(() =>
        [...(namedSlots.value.get(slotId) ?? [])].sort(compareSubSlotEntries),
      );
      namedSlotViews.set(slotId, view);
    }
    return view;
  }

  function onKeydown(event: KeyboardEvent) {
    if (event.defaultPrevented) return;
    const editable = isEditableTarget(event.target);
    for (const binding of bindings.value) {
      if (editable && !binding.allowInEditable) continue;
      if (!matchesKeybinding(event, binding)) continue;
      event.preventDefault();
      binding.run(event);
      return;
    }
  }
  if (typeof window !== 'undefined') window.addEventListener('keydown', onKeydown);

  function registerComponent(
    id: string,
    pluginId: string,
    component: Component,
    priority: number,
  ): Disposer {
    const entry: ComponentRegistration = {
      id,
      pluginId,
      component: markRaw(component),
      priority,
      seq: ++seq,
    };
    components.value = [...components.value, entry];
    return track(pluginId, () => {
      components.value = components.value.filter((item) => item !== entry);
    });
  }

  function resolveComponent(id: string): Component | undefined {
    let best: ComponentRegistration | undefined;
    for (const entry of components.value) {
      if (entry.id !== id) continue;
      if (!best || entry.priority > best.priority || (entry.priority === best.priority && entry.seq > best.seq)) {
        best = entry;
      }
    }
    return best?.component;
  }

  function lastBy<T>(
    source: ShallowRef<{ pluginId: string; value: T; seq: number }[]>,
    matches: (value: T) => boolean,
  ): T | undefined {
    let best: { value: T; seq: number } | undefined;
    for (const entry of source.value) {
      if (!matches(entry.value)) continue;
      if (!best || entry.seq > best.seq) best = entry;
    }
    return best?.value;
  }

  const overrideConflicts = computed<OverrideConflict[]>(() => {
    const byId = new Map<string, Set<string>>();
    for (const entry of components.value) {
      if (entry.pluginId === 'builtin') continue;
      const set = byId.get(entry.id) ?? new Set<string>();
      set.add(entry.pluginId);
      byId.set(entry.id, set);
    }
    return [...byId.entries()]
      .filter(([, ids]) => ids.size >= 2)
      .map(([id, ids]) => ({ id: id as BuiltinComponentId, plugin_ids: [...ids].sort() }));
  });

  const pluginIds = computed(() => [...new Set([...disposers.keys()])].sort());

  function dispatchPluginEvent(event: WsEvent): void {
    const type = event.type;
    if (!type.startsWith('plugin:')) return;
    const rest = type.slice('plugin:'.length);
    const split = rest.indexOf(':');
    if (split <= 0 || split === rest.length - 1) return;
    const pluginId = rest.slice(0, split);
    const name = rest.slice(split + 1);
    if (typeof event.plugin_id === 'string' && event.plugin_id && event.plugin_id !== pluginId) return;
    const projectId = typeof event.project_id === 'string' ? event.project_id : '';
    const set = listeners.get(pluginId);
    if (!set) return;
    const payload: PluginEvent = {
      type,
      plugin_id: pluginId,
      project_id: projectId,
      data: event.data,
    };
    for (const listener of set) {
      if (listener.event !== name || listener.projectId !== projectId) continue;
      try {
        listener.handler(payload);
      } catch {
        // One failing handler must not break the shared event feed.
      }
    }
  }

  function onPluginEvent<T>(
    pluginId: string,
    projectId: string,
    event: string,
    handler: (payload: PluginEvent<T>) => void,
  ): Disposer {
    const listener: EventListener = {
      projectId,
      event,
      handler: handler as (payload: PluginEvent) => void,
    };
    const set = listeners.get(pluginId) ?? new Set<EventListener>();
    set.add(listener);
    listeners.set(pluginId, set);
    return track(pluginId, () => {
      const current = listeners.get(pluginId);
      if (!current) return;
      current.delete(listener);
      if (current.size === 0) listeners.delete(pluginId);
    });
  }

  function activeSessionId(): string {
    const fromLayout = workspace.defaultChatSessionId?.value ?? '';
    if (fromLayout) return fromLayout;
    return workspace.sessions?.value?.[0]?.id ?? '';
  }

  function resolveSessionId(sessionId?: string): string {
    return sessionId && sessionId.trim() ? sessionId : activeSessionId();
  }

  function workspaceSessions() {
    return workspace.sessions?.value ?? [];
  }

  function collectLeaves(node: LayoutNode): LeafNode[] {
    if (node.type === 'leaf') return [node];
    return [...collectLeaves(node.a), ...collectLeaves(node.b)];
  }

  async function renameCreatedSession(sessionId: string, title: string): Promise<void> {
    try {
      // Best-effort rename through the sessions API (the workspace rename
      // flow is tied to its inline rename draft state, not callable here).
      const res = await fetch(`/api/sessions/${encodeURIComponent(sessionId)}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ title }),
      });
      if (!res.ok) throw new Error(`rename failed: ${res.status}`);
      const updated = (await res.json()) as Parameters<
        NonNullable<WorkspaceContext['patchSession']>
      >[1];
      if (typeof workspace.patchSession === 'function') workspace.patchSession(sessionId, updated);
    } catch {
      // The chat already exists under a generated title; keep it usable
      // locally instead of failing the create over a rename error.
      const created = workspaceSessions().find((session) => session.id === sessionId);
      if (created && typeof workspace.patchSession === 'function') {
        workspace.patchSession(sessionId, { ...created, title });
      }
    }
  }

  function tabIdFor(kind: string, id?: string): string {
    if (!id) return `${kind}:main`;
    if (id === kind || id.startsWith(`${kind}:`)) return id;
    return `${kind}:${id}`;
  }

  const apiFor = (pluginId: string, projectId = ''): CathedralUiApi => ({
    i18n: createPluginI18n(),
    pluginId,
    projectId,
    workspace,
    vue,
    components: pluginComponents,
    pluginsVersion,
    callBackend: (path, init) =>
      backend
        ? backend(pluginId, projectId, path, init)
        : Promise.reject(new Error('plugin backend transport is not configured')),
    onEvent: (event, handler) => onPluginEvent(pluginId, projectId, event, handler),
    composer: {
      getDraft: (sessionId) => {
        const id = resolveSessionId(sessionId);
        return id ? (workspace.drafts?.value?.[id] ?? '') : '';
      },
      setDraft: (text, sessionId) => {
        const id = resolveSessionId(sessionId);
        if (!id || typeof workspace.updateDraft !== 'function') return;
        workspace.updateDraft(id, text);
      },
      send: async (text, sessionId) => {
        const id = resolveSessionId(sessionId);
        if (!id) throw new Error('composer.send: no active session');
        const content = text ?? (workspace.drafts?.value?.[id] ?? '');
        if (typeof workspace.sendChatMessage === 'function') {
          const sent = await workspace.sendChatMessage(id, content);
          if (!sent) throw new Error('composer.send: message was not sent');
          return;
        }
        if (typeof workspace.sendMessage === 'function') {
          const sent = await workspace.sendMessage(id, content);
          if (!sent) throw new Error('composer.send: message was not sent');
          return;
        }
        throw new Error('composer.send is not available in this workspace');
      },
    },
    sessions: {
      list: () =>
        workspaceSessions().map((session) => ({
          id: session.id,
          title: session.title,
          ...(session.provider ? { provider: session.provider } : {}),
          ...(session.model ? { model: session.model } : {}),
        })),
      activeId: () => activeSessionId(),
      open: (sessionId) => {
        const session = workspaceSessions().find((item) => item.id === sessionId);
        if (!session) throw new Error(`sessions.open: unknown session ${sessionId}`);
        if (typeof workspace.openChatTab !== 'function') {
          throw new Error('sessions.open is not available in this workspace');
        }
        try {
          void Promise.resolve(workspace.openChatTab(session)).catch(() => {});
        } catch {
          // openChatTab failures surface through the workspace notices.
        }
      },
      create: async (opts) => {
        if (typeof workspace.createNewChat !== 'function') {
          throw new Error('sessions.create is not available in this workspace');
        }
        const before = new Set(workspaceSessions().map((session) => session.id));
        await workspace.createNewChat();
        const created = workspaceSessions().find((session) => !before.has(session.id));
        const id = created?.id ?? activeSessionId();
        if (!id) throw new Error('sessions.create: no session was created');
        if (opts?.title && created && created.title !== opts.title) {
          await renameCreatedSession(id, opts.title);
        }
        return id;
      },
    },
    tabs: {
      open: (kind, opts) => {
        if (!kind || !kind.trim()) throw new Error('tabs.open: kind is required');
        if (typeof workspace.openTab !== 'function') {
          throw new Error('tabs.open is not available in this workspace');
        }
        const tabId = tabIdFor(kind, opts?.id);
        const title = opts?.title && opts.title.trim() ? opts.title : kind;
        const props = opts?.props ? { ...opts.props } : undefined;
        // `openTab` retargets an existing tab but only refreshes the builtin
        // fields; plugin title/props must be updated in place first.
        if (workspace.layoutRoot?.value) {
          for (const leaf of collectLeaves(workspace.layoutRoot.value)) {
            const existing = leaf.tabs.find((tab) => tab.id === tabId);
            if (existing) {
              existing.kind = kind;
              existing.title = title;
              if (props) existing.props = props;
            }
          }
        }
        workspace.openTab({ id: tabId, kind, title, ...(props ? { props } : {}) });
      },
      close: (tabId) => {
        if (!tabId || !workspace.layoutRoot?.value || typeof workspace.closeTab !== 'function') return;
        for (const leaf of collectLeaves(workspace.layoutRoot.value)) {
          const tab = leaf.tabs.find((item) => item.id === tabId || item.id.endsWith(`:${tabId}`));
          if (tab) {
            try {
              void Promise.resolve(workspace.closeTab(leaf.id, tab.id)).catch(() => {});
            } catch {
              // closeTab failures surface through the workspace notices.
            }
            return;
          }
        }
      },
    },
    notify: (opts) => {
      const title = opts?.title ?? '';
      const body = opts?.body ?? '';
      if (!title && !body) return;
      const text = body ? `${title}: ${body}` : title;
      if (typeof workspace.showNotice === 'function') workspace.showNotice(text);
    },
    registerActivityItem: (item) =>
      addSlot(activityItems, pluginId, { ...item, icon: item.icon ? markRaw(item.icon) : undefined }, item.order),
    registerSidebarPanel: (panel) =>
      addSlot(sidebarPanels, pluginId, { ...panel, component: markRaw(panel.component) }, panel.order),
    registerTabType: (tab) => {
      const entry = { pluginId, value: { kind: tab.kind, component: markRaw(tab.component) }, seq: ++seq };
      tabTypes.value = [...tabTypes.value, entry];
      return track(pluginId, () => {
        tabTypes.value = tabTypes.value.filter((item) => item !== entry);
      });
    },
    registerToolRenderer: (tool, component) => {
      const entry = { pluginId, value: { tool, component: markRaw(component) }, seq: ++seq };
      toolRenderers.value = [...toolRenderers.value, entry];
      return track(pluginId, () => {
        toolRenderers.value = toolRenderers.value.filter((item) => item !== entry);
      });
    },
    registerMessageRenderer: (kind, component) => {
      const entry = { pluginId, value: { kind, component: markRaw(component) }, seq: ++seq };
      messageRenderers.value = [...messageRenderers.value, entry];
      return track(pluginId, () => {
        messageRenderers.value = messageRenderers.value.filter((item) => item !== entry);
      });
    },
    registerComposerAction: (action) => addSlot(composerActions, pluginId, action),
    registerSlashCommand: (command) =>
      addSlot(slashCommands, pluginId, {
        name: command.name,
        description: command.description || '',
        source: command.source || pluginId,
        execute: command.execute,
      }),
    registerTopbarWidget: (widget) =>
      addSlot(topbarWidgets, pluginId, { ...widget, component: markRaw(widget.component) }, widget.order),
    registerSettingsSection: (section) =>
      addSlot(settingsSections, pluginId, { ...section, get title() { return section.title; }, component: markRaw(section.component) }, section.order),
    registerSlotItem: (slotId, item) => registerSlotItem(slotId, pluginId, item),
    registerKeybinding: (binding) => {
      const entry: KeybindingEntry = { ...binding, pluginId, seq: ++seq };
      bindings.value = [...bindings.value, entry];
      return track(pluginId, () => {
        bindings.value = bindings.value.filter((item) => item !== entry);
      });
    },
    overrideComponent: (id, component, options) =>
      registerComponent(id, pluginId, component, options?.priority ?? 10),
  });

  function deactivatePlugin(pluginId: string) {
    const set = disposers.get(pluginId);
    disposers.delete(pluginId);
    if (set) for (const dispose of [...set]) dispose();
    if (typeof document !== 'undefined') {
      for (const link of document.querySelectorAll(`link[data-cathedral-plugin="${pluginId}"]`)) {
        link.remove();
      }
    }
  }

  return {
    pluginsVersion,
    activityItems,
    sidebarPanels,
    composerActions,
    slashCommands,
    topbarWidgets,
    settingsSections,
    overrideConflicts,
    pluginIds,
    dispatchPluginEvent,
    registerBuiltinComponent: (id, component) => registerComponent(id, 'builtin', component, 0),
    resolveComponent,
    resolveTabType: (kind) => lastBy(tabTypes, (tab) => tab.kind === kind)?.component,
    resolveToolRenderer: (tool) => lastBy(toolRenderers, (item) => item.tool === tool)?.component,
    resolveMessageRenderer: (kind) => lastBy(messageRenderers, (item) => item.kind === kind)?.component,
    createApi: apiFor,
    slotItems,
    resolveSlotItems: slotItems,
    deactivatePlugin,
    bumpPlugins: () => {
      pluginsVersion.value += 1;
    },
    dispose: () => {
      if (typeof window !== 'undefined') window.removeEventListener('keydown', onKeydown);
      for (const pluginId of [...disposers.keys()]) deactivatePlugin(pluginId);
    },
  };
}
