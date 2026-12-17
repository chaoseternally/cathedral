<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref } from 'vue';
import {
  acpChildDisplayEvents,
  acpChildDisplayTitle,
  acpChildEventTime,
  acpChildLatestTextLines,
  acpChildStatsLine,
  acpChildStatusMeta,
} from '../acpChildDisplay';
import { acpChildIsEnded } from '../acpChildren';
import { useWorkspace } from '../context';
import { CatIcon } from '../ui';
import type { AcpChildSnapshot } from '../types';

const props = defineProps<{ children: AcpChildSnapshot[]; sessionId: string }>();
const workspace = useWorkspace();

/**
 * One delegation group rendered inline where the child-bearing tool call(s)
 * sit in the parent timeline. The persisted snapshot on each prop child
 * (from toolCallLog.Child) is the source of truth across reloads; a live
 * snapshot for the same id wins only when it is fresher (running, longer
 * text/tools/events, or newly terminal), mirroring collectAcpChildren.
 *
 * NOTE: there is deliberately no "message agent" composer here. Our ACP
 * children are provider-native subagents of the parent provider session —
 * the daemon exposes no channel to prompt them, so they are read-only
 * inspection only. Never invent a message capability for them.
 * Child thinking is likewise never rendered here (hidden chain-of-thought);
 * the snapshot field is kept only for wire compatibility.
 */
function liveIsFresher(persisted: AcpChildSnapshot, live: AcpChildSnapshot): boolean {
  if (live.status === 'running' && persisted.status !== 'running') return true;
  if ((live.text?.length ?? 0) > (persisted.text?.length ?? 0)) return true;
  if ((live.tools?.length ?? 0) > (persisted.tools?.length ?? 0)) return true;
  if ((live.events?.length ?? 0) > (persisted.events?.length ?? 0)) return true;
  if (acpChildIsEnded(live) && !acpChildIsEnded(persisted)) return true;
  return false;
}

const mergedChildren = computed<AcpChildSnapshot[]>(() => {
  const liveById = new Map<string, AcpChildSnapshot>();
  for (const live of workspace.acpChildrenBySession.value[props.sessionId] ?? []) {
    if (live?.id) liveById.set(live.id, live);
  }
  const byId = new Map<string, AcpChildSnapshot>();
  const anonymous: AcpChildSnapshot[] = [];
  for (const child of props.children ?? []) {
    if (!child) continue;
    if (!child.id) {
      anonymous.push(child);
      continue;
    }
    const live = liveById.get(child.id);
    // Later occurrence of the same id is the fresher checkpoint.
    byId.set(child.id, live && liveIsFresher(child, live) ? live : child);
  }
  return [...byId.values(), ...anonymous];
});

function childKey(child: AcpChildSnapshot): string {
  return child.id || child.call_id || acpChildDisplayTitle(child);
}

const expandedIds = ref<Set<string>>(new Set());
const collapsedIds = ref<Set<string>>(new Set());

function isExpanded(child: AcpChildSnapshot): boolean {
  const key = childKey(child);
  if (collapsedIds.value.has(key)) return false;
  if (child.status === 'running') return true;
  return expandedIds.value.has(key);
}

function toggleExpanded(child: AcpChildSnapshot): void {
  const key = childKey(child);
  const nextExpanded = new Set(expandedIds.value);
  const nextCollapsed = new Set(collapsedIds.value);
  if (isExpanded(child)) {
    nextExpanded.delete(key);
    nextCollapsed.add(key);
  } else {
    nextCollapsed.delete(key);
    nextExpanded.add(key);
  }
  expandedIds.value = nextExpanded;
  collapsedIds.value = nextCollapsed;
}

const groupExpandedOverride = ref<boolean | null>(null);
const groupExpanded = computed(() => {
  if (groupExpandedOverride.value !== null) return groupExpandedOverride.value;
  return mergedChildren.value.some((child) => child.status === 'running');
});

function showAll(child: AcpChildSnapshot): void {
  if (!child.id) return;
  workspace.openTab({
    id: 'acp-child:' + child.id,
    kind: 'acp-child',
    title: (child.title || '').trim() || 'Subagent',
    sessionId: props.sessionId,
    scope: child.id,
  });
}

function latestEvents(child: AcpChildSnapshot) {
  return acpChildDisplayEvents(child, 5);
}
</script>

<template>
  <section v-if="mergedChildren.length" class="acp-widget" :aria-label="t('subagentsTitle')">
    <button
      v-if="mergedChildren.length > 1"
      type="button"
      class="acp-widget-group-head"
      :aria-expanded="groupExpanded"
      @click="groupExpandedOverride = !groupExpanded"
    >
      <CatIcon name="bot" :size="13" />
      <span class="acp-widget-group-title">{{ t('subagents') }} {{ mergedChildren.length }}</span>
      <CatIcon
        name="chevron-down"
        :size="12"
        class="acp-widget-chevron"
        :class="{ 'acp-widget-chevron--open': groupExpanded }"
        aria-hidden="true"
      />
    </button>

    <div v-if="mergedChildren.length === 1 || groupExpanded" class="acp-widget-list">
      <article
        v-for="child in mergedChildren"
        :key="childKey(child)"
        class="acp-widget-card"
      >
        <button
          type="button"
          class="acp-widget-head"
          :aria-expanded="isExpanded(child)"
          :title="child.id"
          @click="toggleExpanded(child)"
        >
          <span class="acp-widget-avatar"><CatIcon name="bot" :size="13" /></span>
          <span class="acp-widget-heading">
            <span class="acp-widget-title">{{ acpChildDisplayTitle(child) }}</span>
            <span v-if="child.prompt" class="acp-widget-prompt" :title="child.prompt">
              {{ child.prompt }}
            </span>
          </span>
          <span class="acp-widget-status" :class="`acp-widget-status--${acpChildStatusMeta(child.status).tone}`">
            <span
              class="acp-widget-dot"
              :class="{ 'acp-widget-dot--pulse': acpChildStatusMeta(child.status).pulse }"
              aria-hidden="true"
            />
            {{ acpChildStatusMeta(child.status).label }}
          </span>
          <CatIcon
            name="chevron-down"
            :size="12"
            class="acp-widget-chevron"
            :class="{ 'acp-widget-chevron--open': isExpanded(child) }"
            aria-hidden="true"
          />
        </button>

        <div v-if="acpChildStatsLine(child)" class="acp-widget-stats mono">
          {{ acpChildStatsLine(child) }}
        </div>

        <div v-if="isExpanded(child)" class="acp-widget-body">
          <ul v-if="latestEvents(child).length" class="acp-widget-events">
            <li v-for="(event, index) in latestEvents(child)" :key="index" class="acp-widget-event">
              <span
                class="acp-widget-dot"
                :class="`acp-widget-dot--${acpChildStatusMeta(event.status).tone}`"
                aria-hidden="true"
              />
              <span class="acp-widget-event-title">{{ event.title || event.kind }}</span>
              <span
                v-if="event.status"
                class="acp-widget-event-status"
                :class="`acp-widget-status--${acpChildStatusMeta(event.status).tone}`"
              >
                {{ acpChildStatusMeta(event.status).label }}
              </span>
              <span v-if="acpChildEventTime(event)" class="acp-widget-event-time mono">
                {{ acpChildEventTime(event) }}
              </span>
            </li>
          </ul>

          <div v-if="acpChildLatestTextLines(child)" class="acp-widget-text">
            {{ acpChildLatestTextLines(child) }}
          </div>

          <button
            v-if="child.id"
            type="button"
            class="acp-widget-show-all"
            @click="showAll(child)"
          >
            {{ t('showAll') }}
          </button>
        </div>
      </article>
    </div>
  </section>
</template>

<style scoped>
.acp-widget {
  margin-top: 6px;
  font-size: 12px;
  color: var(--text);
}

.acp-widget-group-head {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  min-width: 0;
  padding: 4px 2px;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font: inherit;
  font-size: 11.5px;
  font-weight: 600;
  text-align: left;
  cursor: pointer;
}

.acp-widget-group-head:focus-visible,
.acp-widget-head:focus-visible,
.acp-widget-show-all:focus-visible {
  outline: 1px solid var(--accent);
  outline-offset: 2px;
  border-radius: 4px;
}

.acp-widget-group-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acp-widget-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.acp-widget-card {
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--ds-radius-lg, var(--radius));
  background: var(--bg-panel);
}

.acp-widget-head {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  min-width: 0;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.acp-widget-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 6px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-elev);
  color: var(--text-dim);
  flex: none;
}

.acp-widget-heading {
  display: flex;
  flex-direction: column;
  min-width: 0;
  flex: 1;
}

.acp-widget-title {
  overflow: hidden;
  font-size: 11.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acp-widget-prompt {
  overflow: hidden;
  color: var(--text-muted);
  font-size: 11px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acp-widget-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  flex: none;
  font-size: 10px;
  white-space: nowrap;
}

.acp-widget-status--run { color: var(--accent); }
.acp-widget-status--ok { color: var(--ok); }
.acp-widget-status--err { color: var(--err); }
.acp-widget-status--idle { color: var(--text-dim); }

.acp-widget-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex: none;
}

.acp-widget-dot--run { color: var(--accent); }
.acp-widget-dot--ok { color: var(--ok); }
.acp-widget-dot--err { color: var(--err); }
.acp-widget-dot--idle { color: var(--text-dim); }

.acp-widget-dot--pulse {
  animation: acp-widget-pulse 1.4s ease-in-out infinite;
}

.acp-widget-chevron {
  flex: none;
  color: var(--text-dim);
  transition: transform 0.15s ease;
}

.acp-widget-chevron--open {
  transform: rotate(180deg);
}

.acp-widget-stats {
  margin-top: 3px;
  color: var(--text-dim);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.acp-widget-body {
  margin-top: 6px;
}

.acp-widget-events {
  display: flex;
  flex-direction: column;
  gap: 3px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.acp-widget-event {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: 10.5px;
  color: var(--text-muted);
}

.acp-widget-event-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acp-widget-event-status {
  margin-left: auto;
  flex: none;
  font-size: 10px;
  white-space: nowrap;
}

.acp-widget-event-time {
  flex: none;
  color: var(--text-dim);
  font-size: 10px;
}

.acp-widget-text {
  margin-top: 6px;
  color: var(--text-muted);
  font-size: 11px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.acp-widget-show-all {
  margin-top: 6px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--accent);
  font: inherit;
  font-size: 11px;
  cursor: pointer;
}

@keyframes acp-widget-pulse {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

@media (prefers-reduced-motion: reduce) {
  .acp-widget-chevron { transition: none; }
  .acp-widget-dot--pulse { animation: none; }
}
</style>
