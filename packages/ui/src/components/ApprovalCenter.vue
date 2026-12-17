<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, ref, useTemplateRef } from 'vue';
import {
  approvalAgentFor,
  approvalStatus,
  approvalTitle,
  isCommandApproval,
  type ApprovalEntry,
} from '../approvals';
import { useWorkspace } from '../context';
import { CatBadge, CatIcon } from '../ui';

const workspace = useWorkspace();
const { pendingApprovals, sessions, subagentTasks, openChatTab, showNotice } = workspace;

const open = ref(false);
const panelEl = useTemplateRef<HTMLElement>('panelEl');
const triggerEl = useTemplateRef<HTMLButtonElement>('triggerEl');

const waiting = computed(() =>
  [...pendingApprovals.value].sort((a, b) => a.created_at.localeCompare(b.created_at)),
);

function agentFor(entry: ApprovalEntry) {
  return approvalAgentFor(entry, sessions.value, subagentTasks.value);
}

function close(restoreFocus = false) {
  open.value = false;
  removeOutside();
  if (restoreFocus) triggerEl.value?.focus();
}

function onPointerDown(event: PointerEvent) {
  const target = event.target as Node;
  if (panelEl.value?.contains(target) || triggerEl.value?.contains(target)) return;
  close();
}

function onKeydown(event: KeyboardEvent) {
  if (event.key !== 'Escape') return;
  event.preventDefault();
  close(true);
}

function addOutside() {
  document.addEventListener('pointerdown', onPointerDown, true);
  document.addEventListener('keydown', onKeydown, true);
}

function removeOutside() {
  document.removeEventListener('pointerdown', onPointerDown, true);
  document.removeEventListener('keydown', onKeydown, true);
}

function toggle() {
  if (open.value) {
    close();
    return;
  }
  open.value = true;
  addOutside();
  void nextTick(() => panelEl.value?.focus());
}

async function openRequest(entry: ApprovalEntry) {
  const agent = agentFor(entry);
  const session = sessions.value.find((item) => item.id === agent.sessionId);
  if (!session) {
    showNotice(t('requestChatMissing'));
    return;
  }
  close();
  try {
    await openChatTab(session);
  } catch {
    showNotice(t('couldNotOpenRequestChat'));
  }
}

onBeforeUnmount(removeOutside);
</script>

<template>
  <span class="ac-root">
    <button
      v-if="waiting.length"
      ref="triggerEl"
      type="button"
      class="ac-trigger"
      :aria-expanded="open"
      aria-haspopup="dialog"
      :title="`${t('awaitingDecisions')}: ${waiting.length}`"
      @click="toggle"
    >
      <CatIcon name="shield" :size="14" />
      <span class="ac-trigger-label">{{ t('permissions') }}</span>
      <span class="ac-trigger-count mono">{{ waiting.length }}</span>
    </button>

    <Teleport to="body">
      <div
        v-if="open"
        ref="panelEl"
        class="ac-panel"
        role="dialog"
        :aria-label="t('pendingPermissionRequests')"
        tabindex="-1"
      >
        <header class="ac-head">
          <span class="ac-head-title">
            <CatIcon name="shield" :size="14" />
            <strong>{{ t('awaitingDecisions') }}</strong>
            <span class="ac-head-count mono">{{ waiting.length }}</span>
          </span>
          <button type="button" class="ac-close" :aria-label="t('close')" @click="close(true)">
            <CatIcon name="close" :size="13" />
          </button>
        </header>

        <div class="ac-list">
          <button
            v-for="entry in waiting"
            :key="entry.id"
            type="button"
            class="ac-row"
            @click="openRequest(entry)"
          >
            <span class="ac-row-main">
              <span class="ac-row-line">
                <strong class="ac-row-title">{{ approvalTitle(entry) }}</strong>
                <CatBadge :tone="approvalStatus(entry).tone" size="sm">
                  {{ approvalStatus(entry).label }}
                </CatBadge>
              </span>
              <span class="ac-row-agent">{{ agentFor(entry).name }} · {{ agentFor(entry).sessionTitle || t('noSession') }}</span>
              <span
                class="ac-row-detail"
                :class="{ 'ac-row-detail--cmd mono': isCommandApproval(entry) }"
              >
                {{ entry.detail || entry.tool }}
              </span>
            </span>
            <CatIcon name="arrow-right" :size="12" class="ac-row-arrow" />
          </button>
        </div>

        <footer class="ac-foot">{{ t('openTheChatToAllowOr') }}</footer>
      </div>
    </Teleport>
  </span>
</template>

<style scoped>
.ac-root {
  display: inline-flex;
}

.ac-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 9px;
  border: 1px solid var(--ds-warn-border);
  border-radius: var(--radius);
  background: var(--ds-warn-soft);
  color: var(--ds-warn);
  font-size: 11.5px;
  white-space: nowrap;
  cursor: pointer;
}

.ac-trigger:hover {
  filter: brightness(1.08);
}

.ac-trigger-count {
  min-width: 15px;
  height: 15px;
  padding: 0 5px;
  border-radius: 99px;
  background: var(--ds-warn);
  color: var(--ds-warn-fg);
  font-size: 9.5px;
  font-weight: 700;
  line-height: 15px;
  text-align: center;
}

.ac-panel {
  position: fixed;
  z-index: 85;
  top: 46px;
  right: 12px;
  display: flex;
  flex-direction: column;
  width: min(372px, calc(100vw - 16px));
  max-height: min(62vh, 480px);
  overflow: hidden;
  border: 1px solid var(--border-strong);
  border-radius: var(--ds-radius-lg);
  background: var(--bg-elev);
  box-shadow: var(--ds-shadow-popover);
  color: var(--text);
  font-size: 12px;
}

.ac-panel:focus {
  outline: none;
}

.ac-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex: none;
  padding: 7px 10px;
  border-bottom: 1px solid var(--border);
  background: var(--bg-panel);
}

.ac-head-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ac-head-title strong {
  font-size: 11.5px;
  font-weight: 600;
}

.ac-head-count {
  color: var(--text-dim);
  font-size: 10px;
}

.ac-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: var(--radius);
  background: transparent;
  color: var(--text-dim);
  cursor: pointer;
}

.ac-close:hover {
  background: var(--bg-hover);
  color: var(--text);
}

.ac-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
}

.ac-row {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  width: 100%;
  padding: 7px 10px;
  border: 0;
  border-bottom: 1px solid var(--border-subtle);
  background: transparent;
  color: var(--text);
  text-align: left;
  cursor: pointer;
}

.ac-row:last-child {
  border-bottom: 0;
}

.ac-row:hover,
.ac-row:focus-visible {
  background: var(--bg-hover);
}

.ac-row-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.ac-row-line {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ac-row-title {
  overflow: hidden;
  font-size: 11.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ac-row-agent {
  overflow: hidden;
  color: var(--text-dim);
  font-size: 9.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ac-row-detail {
  display: -webkit-box;
  overflow: hidden;
  color: var(--text-muted);
  font-size: 10.5px;
  line-height: 1.4;
  word-break: break-word;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}

.ac-row-detail--cmd {
  color: var(--text);
}

.ac-row-arrow {
  margin-top: 4px;
  color: var(--text-dim);
  flex: none;
}

.ac-foot {
  flex: none;
  padding: 6px 10px;
  border-top: 1px solid var(--border);
  background: var(--bg-panel);
  color: var(--text-dim);
  font-size: 9.5px;
}

@media (max-width: 820px) {
  .ac-trigger-label {
    display: none;
  }
}
</style>
