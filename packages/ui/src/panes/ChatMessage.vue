<script setup lang="ts">
import { localizeServerMessage, t } from '../i18n/index.ts';
import { computed, inject, nextTick, onMounted, ref, useTemplateRef } from 'vue';
import { attachmentTextUrl, attachmentUrl } from '../api';
import { formatBytes } from '../attachments';
import { TEXT_ATTACHMENT_KIND } from '../textAttachments';
import { CatIcon } from '../ui';
import { usePluginHost } from '../plugins/context';
import { resolveMessageParts } from '../turnParts';
import { formatTps, messageTps } from '../streamMetrics';
import { variantPosition } from '../branches';
import { workspaceKey } from '../context';
import type { CheckpointPreview, MessageNode, ReferenceSnapshot, RewindMode } from '../types';
import { canRewind, checkpointForMessage, checkpointForRegenerate } from '../checkpoints';
import RewindDialog from './RewindDialog.vue';
import {
  referenceAction,
  referenceDisplayName,
  referenceIcon,
  referenceKindLabel,
  referenceStatusLabel,
} from './messageReferences';
import AgentChangesBar from './execution/AgentChangesBar.vue';
import TurnParts from './execution/TurnParts.vue';
import { formatDuration } from './execution/toolMeta';
import { replyFormSource } from '../composerUiForm';
import { widgetsPluginEnabled } from '../plugins/enabledFlags';
import UiBlock from '../widgets/UiBlock.vue';
import {
  buildUiReplySnapshot,
  decodeUiReply,
  encodeUiReply,
  formatUiReplyValues,
} from '../widgets/uiReply';
import ImageViewer from './ImageViewer.vue';
import TextAttachmentModal from '../components/TextAttachmentModal.vue';
import SkillViewerModal from '../components/SkillViewerModal.vue';
import ContextReferenceModal from '../components/ContextReferenceModal.vue';

const props = defineProps<{ message: MessageNode }>();
const emit = defineEmits<{ fork: [messageId: string] }>();
const pluginHost = usePluginHost();
const customRenderer = computed(() => pluginHost.resolveMessageRenderer(props.message.author));

const parts = computed(() => (props.message.author === 'assistant' ? resolveMessageParts(props.message) : []));
const errorParts = computed(() =>
  props.message.author === 'error'
    ? resolveMessageParts({ ...props.message, content: '' })
    : [],
);
const authorLabel = computed(() =>
  props.message.author === 'user' ? t('you') : props.message.author === 'error' ? t('errorTitle') : 'Cathedral',
);
const attachments = computed(() =>
  (props.message.attachments ?? []).filter((item) => item.attachment_kind !== TEXT_ATTACHMENT_KIND),
);
/** Text attachments are chips that open the stored text, never vision parts. */
const textAttachments = computed(() =>
  (props.message.attachments ?? []).filter((item) => item.attachment_kind === TEXT_ATTACHMENT_KIND),
);

/**
 * Skills the turn activated, snapshotted on the message itself: the badge stays
 * reproducible for retries and forks even if the skill file changed since.
 */
const turnSkills = computed(() => props.message.context?.skills ?? []);
const skillViewer = ref<{
  name: string;
  source: string;
  location: string;
  content: string;
} | null>(null);

function openSkill(skill: { name: string; source: string; location: string; content: string }) {
  skillViewer.value = { ...skill };
}

/**
 * Resolved `@` references snapshotted at send time, shown as chips on the
 * sent user message just like the skills above: the badge stays reproducible
 * for retries and forks even if the target changed since.
 */
const workspace = inject(workspaceKey, null);

/**
 * Tree variants (`< k / N >`), Edit & Resend and Regenerate. All three act on
 * the session tree through the workspace and stay disabled while a turn
 * streams: switching the head mid-turn would strand the live draft.
 */
const actionBusy = ref(false);
const branchNodes = computed(() => workspace?.branchNodesBySession.value[props.message.session_id] ?? []);
const variant = computed(() => variantPosition(branchNodes.value, props.message.id));
const controlsDisabled = computed(
  () =>
    Boolean(workspace?.streamingBySession.value[props.message.session_id]?.active) ||
    props.message.status === 'streaming' ||
    actionBusy.value,
);

onMounted(() => {
  if (workspace && branchNodes.value.length === 0) {
    void workspace.refreshBranchNodes(props.message.session_id);
  }
  if (workspace) void workspace.refreshCheckpoints(props.message.session_id);
});

const checkpoints = computed(
  () => workspace?.checkpointsBySession.value[props.message.session_id] ?? [],
);
const streaming = computed(
  () => Boolean(workspace?.streamingBySession.value[props.message.session_id]?.active),
);

/**
 * Inline error for widget/form replies dropped before sending (a turn is
 * streaming, no workspace, or the send was refused). Shown on the assistant
 * message that owns the widget so the lost click is visible, not silent.
 */
const replyError = ref('');


/**
 * A widget's `cathedral.reply(...)` becomes a plain user turn in this
 * session — but only while no turn is streaming (mid-turn sends would be
 * queued/steered by the composer path, which a widget click must not do).
 * Drafts and attachments are intentionally left alone: the low-level send
 * carries only the widget's own text.
 */
function onWidgetReply(text: string) {
  if (!text) return;
  if (!workspace) {
    replyError.value = t('couldNotSendWidgetReplyTry');
    return;
  }
  if (streaming.value || props.message.status === 'streaming') {
    replyError.value = t('waitUntilGenerationFinishesAndSend');
    return;
  }
  replyError.value = '';
  void workspace
    .sendMessage(props.message.session_id, text)
    .then((sent) => {
      if (!sent) replyError.value = t('couldNotSendWidgetReplyTry');
    })
    .catch(() => {
      replyError.value = t('couldNotSendWidgetReplyTry');
    });
}

function onUiReply(values: Record<string, unknown>) {
  onWidgetReply(encodeUiReply(props.message.id, values));
}

const uiReply = computed(() =>
  props.message.author === 'user' ? decodeUiReply(props.message.content ?? '') : null,
);
const uiReplySource = computed(() => {
  // While `cathedral-widgets` is disabled the form is not re-opened
  // interactively in the editor; the encoded reply stays plain text.
  if (!widgetsPluginEnabled.value) return null;
  const reply = uiReply.value;
  if (!reply) return null;
  const messages = workspace?.messagesBySession.value[props.message.session_id] ?? [];
  return replyFormSource(messages, reply.messageId, props.message.parent_id);
});
const uiReplySnapshot = computed(() =>
  uiReply.value && uiReplySource.value
    ? buildUiReplySnapshot(uiReply.value.values, uiReplySource.value.code)
    : null,
);
const uiReplyFormCode = computed(() => (uiReplySnapshot.value ? uiReplySource.value?.code : null));
const uiReplyFallbackText = computed(() =>
  uiReply.value ? formatUiReplyValues(uiReply.value.values) : '',
);
/** This message's own pre_turn checkpoint (user turns); drives Rewind + edit checkbox. */
const ownCheckpoint = computed(() => checkpointForMessage(checkpoints.value, props.message.id));
const showRewind = computed(() => canRewind(ownCheckpoint.value, streaming.value) && props.message.author === 'user');

const editing = ref(false);
const editDraft = ref('');
/** "Also rewind files" opt-in of the inline editor (off by default). */
const editRewindFiles = ref(false);
const editInput = useTemplateRef<HTMLTextAreaElement>('editInput');
const canSubmitEdit = computed(
  () => editDraft.value.trim().length > 0 || (props.message.attachments?.length ?? 0) > 0,
);

function startEdit() {
  if (controlsDisabled.value || props.message.author !== 'user') return;
  editDraft.value = props.message.content || '';
  editRewindFiles.value = false;
  editing.value = true;
  void nextTick(() => editInput.value?.focus());
}

function cancelEdit() {
  if (actionBusy.value) return;
  editing.value = false;
}

function submitFormEdit(values: Record<string, unknown>) {
  if (!uiReply.value) return;
  editDraft.value = encodeUiReply(uiReplySource.value?.messageId ?? uiReply.value.messageId, values);
  void submitEdit();
}

async function submitEdit() {
  if (controlsDisabled.value || !workspace || !canSubmitEdit.value) return;
  actionBusy.value = true;
  try {
    const sent = await workspace.editAndResendMessage(
      props.message.session_id,
      props.message,
      editDraft.value,
      { rewindFiles: editRewindFiles.value && Boolean(ownCheckpoint.value?.git_available) },
    );
    if (sent) editing.value = false;
  } finally {
    actionBusy.value = false;
  }
}

function onEditKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault();
    cancelEdit();
  } else if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
    event.preventDefault();
    void submitEdit();
  }
}

async function switchVariantBy(offset: number) {
  if (controlsDisabled.value || !workspace) return;
  actionBusy.value = true;
  try {
    await workspace.switchVariant(props.message.session_id, props.message.id, offset);
  } finally {
    actionBusy.value = false;
  }
}

const regenCheckpoint = computed(() => checkpointForRegenerate(checkpoints.value, props.message));
const regenConfirmOpen = ref(false);
const regenRewindFiles = ref(false);

async function regenerate() {
  if (controlsDisabled.value || !workspace) return;
  // With a file checkpoint behind this reply, confirm first and offer to
  // roll the files back before the replay; without one, regenerate directly.
  if (props.message.author === 'assistant' && regenCheckpoint.value?.git_available && !regenConfirmOpen.value) {
    regenRewindFiles.value = false;
    regenConfirmOpen.value = true;
    return;
  }
  actionBusy.value = true;
  try {
    await workspace.regenerateMessage(props.message.session_id, props.message.id, {
      rewindFiles: regenRewindFiles.value && Boolean(regenCheckpoint.value?.git_available),
    });
    regenConfirmOpen.value = false;
  } finally {
    actionBusy.value = false;
  }
}

/** Rewind dialog state: preview first, then the chosen mode. */
const rewindOpen = ref(false);
const rewindBusy = ref(false);
const rewindError = ref('');
const rewindPreview = ref<CheckpointPreview | null>(null);

async function openRewind() {
  if (controlsDisabled.value || !workspace || !ownCheckpoint.value) return;
  rewindOpen.value = true;
  rewindBusy.value = true;
  rewindError.value = '';
  rewindPreview.value = null;
  try {
    const preview = await workspace.previewRewind(props.message.session_id, {
      checkpoint_id: ownCheckpoint.value.id,
    });
    if (preview) {
      rewindPreview.value = preview;
    } else {
      rewindError.value = t('couldNotCalculateFileChanges');
    }
  } finally {
    rewindBusy.value = false;
  }
}

async function confirmRewind(payload: { mode: RewindMode; restorePrompt: boolean }) {
  if (!workspace || !ownCheckpoint.value) return;
  rewindBusy.value = true;
  rewindError.value = '';
  try {
    const done = await workspace.rewindMessage(props.message.session_id, {
      checkpoint_id: ownCheckpoint.value.id,
      mode: payload.mode,
      restore_prompt: payload.restorePrompt,
    });
    if (done) rewindOpen.value = false;
    else rewindError.value = t('rewindFailedSeeNotification');
  } finally {
    rewindBusy.value = false;
  }
}
const turnReferences = computed<readonly ReferenceSnapshot[]>(() => props.message.context?.references ?? []);
const referenceViewer = ref<ReferenceSnapshot | null>(null);

function sessionTitleFor(reference: ReferenceSnapshot): string | undefined {
  if (reference.reference_kind !== 'session') return undefined;
  return workspace?.sessions.value.find((session) => session.id === reference.target)?.title;
}

function referenceName(reference: ReferenceSnapshot): string {
  return referenceDisplayName(reference, sessionTitleFor(reference));
}

function openReference(reference: ReferenceSnapshot) {
  const session =
    reference.reference_kind === 'session'
      ? workspace?.sessions.value.find((item) => item.id === reference.target)
      : undefined;
  const action = referenceAction(reference, Boolean(session));
  if (action === 'file') {
    void workspace?.openCodeTab(reference.target);
  } else if (action === 'session' && session) {
    void workspace?.openChatTab(session);
  } else {
    referenceViewer.value = reference;
  }
}

/** Persisted TPS/TTFT of a finished turn; empty on legacy/user/error messages without daemon timings. */
const messageMetrics = computed(() => {
  if (props.message.author !== 'assistant') return '';
  const parts: string[] = [];
  const tps = messageTps(props.message);
  if (tps !== null) parts.push(formatTps(tps));
  if (props.message.ttft_ms && props.message.ttft_ms > 0) {
    parts.push(`TTFT ${formatDuration(props.message.ttft_ms)}`);
  }
  return parts.join(' · ');
});
const viewer = ref<{ src: string; alt: string; name: string } | null>(null);
const textViewer = ref<{ name: string; src: string; bytes: number; lines: number } | null>(null);

const copied = ref(false);
let copyTimer: number | undefined;

async function copyMessage() {
  const text = props.message.content || '';
  if (!text) return;
  try {
    await navigator.clipboard.writeText(text);
    copied.value = true;
    window.clearTimeout(copyTimer);
    copyTimer = window.setTimeout(() => {
      copied.value = false;
    }, 1400);
  } catch {
    // ignore clipboard failures
  }
}

function openAttachment(id: string, name: string) {
  viewer.value = { src: attachmentUrl(props.message.session_id, id), alt: name, name };
}

function openTextAttachment(id: string, name: string, bytes: number, lines: number) {
  textViewer.value = { name, src: attachmentTextUrl(props.message.session_id, id), bytes, lines };
}
</script>

<template>
  <component v-if="customRenderer" :is="customRenderer" :message="message" />

  <article
    v-else
    class="msg"
    :class="{
      'msg-user': message.author === 'user',
      'msg-error': message.author === 'error',
      'msg-assistant': message.author === 'assistant',
    }"
  >
    <div class="msg-meta">
      <span class="msg-author">
        <strong>
          {{ authorLabel }}
          <span v-if="message.model" class="mono"> · {{ message.model }}</span>
        </strong>
      </span>
      <span class="msg-meta-right">
        <span v-if="message.status === 'interrupted'" class="msg-status-badge" :title="t('daemonRestartOrFailureInterruptedThe')">
          {{ t('interruptedStatus') }}
        </span>
        <span class="mono">
          <template v-if="messageMetrics">{{ messageMetrics }} · </template>
          {{ message.author === 'error' ? t('outsideContext') + ' ' : '' }}{{ message.created_at.slice(11, 16) }}
        </span>
        <span
          v-if="variant && variant.total > 1 && message.author !== 'error'"
          class="msg-variant"
          :aria-label="`${t('variant')} ${variant.index} ${t('of')} ${variant.total}`"
        >
          <button
            type="button"
            class="msg-variant-btn"
            :title="t('previousVariant')"
            :aria-label="t('previousVariant')"
            :disabled="controlsDisabled || variant.index <= 1"
            @click.stop="switchVariantBy(-1)"
          >
            &lt;
          </button>
          <span class="mono">{{ variant.index }} / {{ variant.total }}</span>
          <button
            type="button"
            class="msg-variant-btn"
            :title="t('nextVariant')"
            :aria-label="t('nextVariant')"
            :disabled="controlsDisabled || variant.index >= variant.total"
            @click.stop="switchVariantBy(1)"
          >
            &gt;
          </button>
        </span>
        <button
          v-if="showRewind && !editing"
          type="button"
          class="msg-fork"
          :title="t('restoreChatOrFilesToTheir')"
          :aria-label="t('rewindToThisMessage')"
          :disabled="controlsDisabled"
          @click.stop="openRewind"
        >
          <CatIcon name="history" :size="11" />
          {{ t('rewind') }}
        </button>
        <button
          v-if="message.author === 'user' && !editing"
          type="button"
          class="msg-fork"
          :title="t('editAndResend')"
          :aria-label="t('editAndResend')"
          :disabled="controlsDisabled"
          @click.stop="startEdit"
        >
          <CatIcon name="pencil" :size="11" />
          {{ t('edit') }}
        </button>
        <button
          v-if="message.author === 'assistant'"
          type="button"
          class="msg-fork"
          :title="t('regenerateResponse')"
          :aria-label="t('regenerateResponse')"
          :disabled="controlsDisabled"
          @click.stop="regenerate"
        >
          <CatIcon name="refresh" :size="11" />
          {{ t('regenerate') }}
        </button>
        <button
          v-if="message.content"
          type="button"
          class="msg-fork"
          :title="copied ? t('copySuccess') : t('copyMessage')"
          :aria-label="copied ? t('copySuccess') : t('copyMessage')"
          @click.stop="copyMessage"
        >
          <CatIcon :name="copied ? 'check' : 'copy'" :size="11" />
        </button>
        <button
          v-if="message.author !== 'error'"
          type="button"
          class="msg-fork"
          :title="t('branchConversationFromThisMessage')"
          :aria-label="t('branchConversationFromThisMessage')"
          @click.stop="emit('fork', message.id)"
        >
          <CatIcon name="branch" :size="11" />
          {{ t('branchOff') }}
        </button>
      </span>
    </div>
    <div v-if="regenConfirmOpen && message.author === 'assistant'" class="msg-regen-confirm">
      <label v-if="regenCheckpoint?.git_available" class="msg-rewind-check">
        <input v-model="regenRewindFiles" type="checkbox" :disabled="actionBusy" />
        {{ t('alsoRestoreFilesToThisTurn') }}
      </label>
      <span class="msg-edit-actions">
        <button type="button" class="msg-fork" :disabled="actionBusy" @click.stop="regenConfirmOpen = false">
          {{ t('cancel') }}
        </button>
        <button type="button" class="msg-fork" :disabled="actionBusy" @click.stop="regenerate">
          {{ t('regenerate') }}
        </button>
      </span>
    </div>
    <TurnParts
      v-if="message.author === 'assistant' && parts.length"
      :parts="parts"
      :message="message"
      :session-id="message.session_id"
      :message-id="message.id"
      :on-widget-reply="onWidgetReply"
      :on-ui-reply="onUiReply"
    />
    <TurnParts
      v-else-if="message.author === 'error' && errorParts.length"
      :parts="errorParts"
      :message="message"
      :session-id="message.session_id"
      :message-id="message.id"
      :on-widget-reply="onWidgetReply"
      :on-ui-reply="onUiReply"
    />
    <div v-if="replyError" class="msg-reply-error" role="alert">{{ replyError }}</div>
    <AgentChangesBar v-if="message.author === 'assistant' && parts.length" :parts="parts" />
    <div v-if="attachments.length" class="msg-attachments" :aria-label="t('images')">
      <button
        v-for="attachment in attachments"
        :key="attachment.id"
        type="button"
        class="msg-attachment"
        :title="attachment.name"
        :aria-label="t('open') + ' ' + attachment.name"
        @click="openAttachment(attachment.id, attachment.name)"
      >
        <img
          :src="attachmentUrl(message.session_id, attachment.id, attachment.has_thumbnail)"
          :alt="attachment.name"
          loading="lazy"
          decoding="async"
        />
      </button>
    </div>
    <div v-if="textAttachments.length" class="msg-text-attachments" :aria-label="t('textAttachments')">
      <button
        v-for="attachment in textAttachments"
        :key="attachment.id"
        type="button"
        class="msg-text-attachment"
        :title="attachment.name"
        @click="openTextAttachment(attachment.id, attachment.name, attachment.size, attachment.line_count || 0)"
      >
        <CatIcon name="file-text" :size="12" />
        <span class="mono">{{ attachment.name }}</span>
        <span>{{ formatBytes(attachment.size) }}</span>
        <span v-if="attachment.line_count">{{ attachment.line_count }} {{ t('lines') }}</span>
      </button>
    </div>
    <div v-if="turnSkills.length" class="msg-skills" :aria-label="t('turnSkills')">
      <button
        v-for="skill in turnSkills"
        :key="skill.name"
        type="button"
        class="msg-skill"
        :title="skill.location || skill.name"
        @click="openSkill(skill)"
      >
        <CatIcon name="sparkles" :size="12" />
        <span class="mono">{{ t('skillPrefix') }} {{ skill.name }}</span>
        <span class="msg-skill-source">{{ skill.source }}</span>
      </button>
    </div>
    <div v-if="turnReferences.length" class="msg-references" :aria-label="t('references')">
      <button
        v-for="(reference, refIndex) in turnReferences"
        :key="reference.reference_kind + ':' + reference.target + ':' + refIndex"
        type="button"
        class="msg-reference"
        :class="{
          'msg-reference--missing': reference.status === 'missing',
          'msg-reference--truncated': reference.status === 'truncated',
        }"
        :title="reference.target"
        :aria-label="t('open') + ' ' + referenceName(reference)"
        @click="openReference(reference)"
      >
        <CatIcon :name="referenceIcon(reference)" :size="12" />
        <span class="mono msg-reference-name">{{ referenceName(reference) }}</span>
        <span class="msg-reference-kind">{{ referenceKindLabel(reference) }}</span>
        <span
          v-if="referenceStatusLabel(reference)"
          class="msg-reference-status mono"
          :class="`msg-reference-status--${reference.status}`"
        >{{ referenceStatusLabel(reference) }}</span>
      </button>
    </div>
    <div v-if="editing" class="msg-edit">
      <UiBlock
        v-if="uiReply && uiReplyFormCode"
        :code="uiReplyFormCode"
        :initial="uiReply.values"
        :disabled="controlsDisabled"
        :on-reply="submitFormEdit"
      />
      <textarea
        v-else
        ref="editInput"
        v-model="editDraft"
        class="msg-edit-input"
        rows="4"
        :aria-label="t('editMessage')"
        :disabled="actionBusy"
        @keydown="onEditKeydown"
        @click.stop
      />
      <label v-if="ownCheckpoint?.git_available" class="msg-rewind-check">
        <input v-model="editRewindFiles" type="checkbox" :disabled="actionBusy" />
        {{ t('alsoRestoreFilesToThisTurn') }}
      </label>
      <div class="msg-edit-actions">
        <span v-if="!uiReplyFormCode" class="msg-edit-hint mono">{{ t('ctrlCmdEnterToSendEsc') }}</span>
        <button
          type="button"
          class="msg-fork"
          :disabled="actionBusy"
          @click.stop="cancelEdit"
        >
          {{ t('cancel') }}
        </button>
        <button
          v-if="!uiReplyFormCode"
          type="button"
          class="msg-fork"
          :disabled="actionBusy || !canSubmitEdit"
          @click.stop="submitEdit"
        >
          {{ t('send') }}
        </button>
      </div>
    </div>
    <div v-else-if="uiReplySnapshot" class="msg-ui-reply-snapshot">
      <div v-if="uiReplySnapshot.title" class="msg-ui-reply-title">{{ uiReplySnapshot.title }}</div>
      <dl v-if="uiReplySnapshot.entries.length" class="msg-ui-reply-list">
        <div
          v-for="entry in uiReplySnapshot.entries"
          :key="entry.name"
          class="msg-ui-reply-row"
        >
          <dt class="msg-ui-reply-label">{{ entry.label }}</dt>
          <dd class="msg-ui-reply-value">{{ entry.text }}</dd>
        </div>
      </dl>
      <div v-else class="msg-ui-reply-empty">{{ t('noValues') }}</div>
    </div>
    <div v-else-if="uiReply" class="msg-body" style="white-space: pre-wrap">{{ uiReplyFallbackText }}</div>
    <div v-else-if="message.author !== 'assistant' && message.content" class="msg-body" style="white-space: pre-wrap">{{ message.author === 'error' ? localizeServerMessage(message.content) : message.content }}</div>
  </article>
  <ImageViewer v-if="viewer" :src="viewer.src" :alt="viewer.alt" :name="viewer.name" @close="viewer = null" />
  <SkillViewerModal
    v-if="skillViewer"
    :open="Boolean(skillViewer)"
    :name="skillViewer.name"
    :source="skillViewer.source"
    :location="skillViewer.location"
    :content="skillViewer.content"
    @close="skillViewer = null"
  />
  <ContextReferenceModal
    v-if="referenceViewer"
    :open="Boolean(referenceViewer)"
    :session-id="message.session_id"
    :kind="referenceViewer.reference_kind"
    :target="referenceViewer.target"
    :label="referenceName(referenceViewer)"
    :snapshot="referenceViewer"
    @close="referenceViewer = null"
  />
  <RewindDialog
    :open="rewindOpen"
    :preview="rewindPreview"
    :target="message.author === 'user' ? message : null"
    :busy="rewindBusy"
    :error="rewindError"
    @close="rewindOpen = false"
    @confirm="confirmRewind"
  />
  <TextAttachmentModal
    v-if="textViewer"
    :open="Boolean(textViewer)"
    :name="textViewer.name"
    :src="textViewer.src"
    :bytes="textViewer.bytes"
    :lines="textViewer.lines"
    @close="textViewer = null"
  />
</template>

<style scoped>
.msg-reply-error {
  margin: 8px 0;
  padding: 8px 12px;
  border: 1px solid var(--err-border);
  border-radius: var(--ds-radius-lg);
  background: var(--diff-del);
  color: var(--err);
  font-size: 12px;
  line-height: 1.5;
}

.msg-ui-reply-snapshot {
  margin: 4px 0;
  padding: 10px 12px;
  border: 1px solid var(--border-subtle);
  border-radius: var(--ds-radius-lg, 8px);
  background: var(--surface, transparent);
}

.msg-ui-reply-title {
  font-weight: 600;
  line-height: 1.4;
  overflow-wrap: anywhere;
}

.msg-ui-reply-list {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(180px, 100%), 1fr));
  gap: 8px 16px;
  margin: 0;
}

.msg-ui-reply-title + .msg-ui-reply-list {
  margin-top: 8px;
}

.msg-ui-reply-row {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.msg-ui-reply-label {
  font-size: 11px;
  line-height: 1.4;
  color: var(--text-muted);
  overflow-wrap: anywhere;
}

.msg-ui-reply-value {
  margin: 0;
  font-size: 13px;
  line-height: 1.5;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}

.msg-ui-reply-empty {
  font-size: 13px;
  color: var(--text-muted);
}
</style>
