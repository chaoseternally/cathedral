<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed } from 'vue';
import {
  acpChildDisplayEvents,
  acpChildDisplayTitle,
  acpChildEventTime,
  acpChildStatsLine,
  acpChildStatusMeta,
} from '../acpChildDisplay';
import { collectAcpChildren } from '../acpChildren';
import { useWorkspace } from '../context';
import MarkdownStream from '../panes/execution/MarkdownStream.vue';
import { CatIcon } from '../ui';

const props = defineProps<{ sessionId?: string; childId?: string }>();
const workspace = useWorkspace();

/**
 * Full read-only view of one provider-native ACP child, opened from the
 * inline widget's "Show all" (tab kind `acp-child`, scope = child id).
 * There is intentionally no composer / "message agent" affordance: our
 * children are spawned by the parent provider session and the daemon has
 * no channel to prompt them, so messaging must never be invented here.
 * Child thinking is likewise not rendered (hidden chain-of-thought); the
 * snapshot field exists only for wire compatibility.
 */
const child = computed(() => {
  const sessionId = props.sessionId || '';
  if (!sessionId || !props.childId) return undefined;
  const live = workspace.acpChildrenBySession.value[sessionId] ?? [];
  const streamTools = workspace.streamingBySession.value[sessionId]?.tools ?? [];
  const overlay = [...live];
  for (const call of streamTools) {
    if (call.child && call.child.id && !overlay.some((item) => item.id === call.child!.id)) {
      overlay.push(call.child);
    }
  }
  const children = collectAcpChildren(
    workspace.messagesBySession.value[sessionId] ?? [],
    overlay,
  );
  return children.find((item) => item.id === props.childId);
});

const events = computed(() => (child.value ? acpChildDisplayEvents(child.value) : []));

const parentToolOutput = computed(() => {
  const target = child.value;
  const sessionId = props.sessionId || '';
  if (!target || !sessionId || !target.call_id) return '';
  const streamTools = workspace.streamingBySession.value[sessionId]?.tools ?? [];
  const liveMatch = streamTools.find((call) => call.call_id === target.call_id);
  if (liveMatch?.output?.trim()) return liveMatch.output.trim();
  const messages = workspace.messagesBySession.value[sessionId] ?? [];
  for (let i = messages.length - 1; i >= 0; i--) {
    const msg = messages[i];
    const direct = msg.tool_calls?.find((call) => call.call_id === target.call_id);
    if (direct?.output?.trim()) return direct.output.trim();
    for (const part of msg.parts ?? []) {
      const match = part.tool_calls?.find((call) => call.call_id === target.call_id);
      if (match?.output?.trim()) return match.output.trim();
    }
  }
  return '';
});

const displayText = computed(() => {
  if (child.value?.text?.trim()) return child.value.text;
  return parentToolOutput.value;
});

const hasActivity = computed(
  () =>
    Boolean(displayText.value) ||
    Boolean(child.value?.tools && child.value.tools.length > 0) ||
    events.value.length > 0,
);
</script>

<template>
  <div class="acp-child-pane">
    <template v-if="child">
      <header class="acp-child-head">
        <span class="acp-child-avatar"><CatIcon name="bot" :size="16" /></span>
        <span class="acp-child-heading">
          <span class="acp-child-title">{{ acpChildDisplayTitle(child) }}</span>
          <span v-if="acpChildStatsLine(child)" class="acp-child-stats mono">
            {{ acpChildStatsLine(child) }}
          </span>
        </span>
        <span
          class="acp-child-status"
          :class="`acp-child-status--${acpChildStatusMeta(child.status).tone}`"
        >
          <span
            class="acp-child-dot"
            :class="{ 'acp-child-dot--pulse': acpChildStatusMeta(child.status).pulse }"
            aria-hidden="true"
          />
          {{ acpChildStatusMeta(child.status).label }}
        </span>
      </header>

      <section v-if="child.prompt" class="acp-child-section">
        <h3>{{ t('task') }}</h3>
        <p class="acp-child-prompt">{{ child.prompt }}</p>
      </section>

      <section v-if="events.length" class="acp-child-section">
        <h3>{{ t('events') }}</h3>
        <ul class="acp-child-events">
          <li v-for="(event, index) in events" :key="index" class="acp-child-event">
            <span
              class="acp-child-dot"
              :class="`acp-child-dot--${acpChildStatusMeta(event.status).tone}`"
              aria-hidden="true"
            />
            <span class="acp-child-event-title">{{ event.title || event.kind }}</span>
            <span
              v-if="event.status"
              class="acp-child-event-status"
              :class="`acp-child-status--${acpChildStatusMeta(event.status).tone}`"
            >
              {{ acpChildStatusMeta(event.status).label }}
            </span>
            <span v-if="acpChildEventTime(event)" class="acp-child-event-time mono">
              {{ acpChildEventTime(event) }}
            </span>
          </li>
        </ul>
      </section>

      <section v-if="child.tools && child.tools.length" class="acp-child-section">
        <h3>{{ t('tools') }}</h3>
        <ul class="acp-child-tools">
          <li v-for="tool in child.tools" :key="tool.call_id" class="acp-child-tool">
            <span
              class="acp-child-dot"
              :class="`acp-child-dot--${acpChildStatusMeta(tool.status).tone}`"
              aria-hidden="true"
            />
            <span class="acp-child-tool-title">{{ tool.title || tool.call_id }}</span>
            <span
              class="acp-child-tool-status"
              :class="`acp-child-status--${acpChildStatusMeta(tool.status).tone}`"
            >
              {{ acpChildStatusMeta(tool.status).label }}
            </span>
          </li>
        </ul>
      </section>

      <section v-if="displayText" class="acp-child-section">
        <h3>{{ t('response') }}</h3>
        <MarkdownStream :text="displayText" :live="child.status === 'running'" />
      </section>

      <p v-if="!hasActivity" class="acp-child-hint">
        {{ t('theACPProviderOmittedIntermediateSteps') }}
      </p>
    </template>

    <div v-else class="acp-child-empty">
      <CatIcon name="bot" :size="22" />
      <p>{{ t('subagentSessionMissingFromParent') }}</p>
    </div>
  </div>
</template>

<style scoped>
.acp-child-pane {
  height: 100%;
  overflow-y: auto;
  padding: 14px 16px;
  color: var(--text);
  font-size: 12.5px;
}

.acp-child-head {
  display: flex;
  align-items: center;
  gap: 9px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--border-subtle);
}

.acp-child-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 7px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-elev);
  color: var(--text-dim);
  flex: none;
}

.acp-child-heading {
  display: flex;
  flex-direction: column;
  min-width: 0;
  flex: 1;
}

.acp-child-title {
  overflow: hidden;
  font-size: 13px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acp-child-stats {
  color: var(--text-dim);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}

.acp-child-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  font-size: 10.5px;
  white-space: nowrap;
}

.acp-child-status--run { color: var(--accent); }
.acp-child-status--ok { color: var(--ok); }
.acp-child-status--err { color: var(--err); }
.acp-child-status--idle { color: var(--text-dim); }

.acp-child-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex: none;
}

.acp-child-dot--run { color: var(--accent); }
.acp-child-dot--ok { color: var(--ok); }
.acp-child-dot--err { color: var(--err); }
.acp-child-dot--idle { color: var(--text-dim); }

.acp-child-dot--pulse {
  animation: acp-child-pulse 1.4s ease-in-out infinite;
}

.acp-child-section {
  margin-top: 14px;
}

.acp-child-section h3 {
  margin: 0 0 6px;
  color: var(--text-dim);
  font-size: 10.5px;
  font-weight: 600;
  letter-spacing: 0.04em;
  text-transform: uppercase;
}

.acp-child-prompt {
  margin: 0;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
}

.acp-child-events,
.acp-child-tools {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.acp-child-event,
.acp-child-tool {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
  font-size: 11.5px;
  color: var(--text-muted);
}

.acp-child-event-title,
.acp-child-tool-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acp-child-event-status,
.acp-child-tool-status {
  margin-left: auto;
  flex: none;
  font-size: 10.5px;
  white-space: nowrap;
}

.acp-child-event-time {
  flex: none;
  color: var(--text-dim);
  font-size: 10.5px;
}

.acp-child-text {
  padding: 9px 10px;
  border: 1px solid var(--border-subtle);
  border-radius: 6px;
  background: var(--bg-elev);
  color: var(--text);
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.acp-child-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 40px 16px;
  color: var(--text-dim);
  text-align: center;
}

.acp-child-empty p {
  margin: 0;
  font-size: 12px;
}

.acp-child-hint {
  margin: 14px 0 0;
  color: var(--text-dim);
  font-size: 11.5px;
}

@keyframes acp-child-pulse {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

@media (prefers-reduced-motion: reduce) {
  .acp-child-dot--pulse { animation: none; }
}
</style>
