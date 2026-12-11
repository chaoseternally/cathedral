<script setup lang="ts">
import { computed, inject, ref } from 'vue';
import { attachmentTextUrl, attachmentUrl } from '../api';
import { formatBytes } from '../attachments';
import { TEXT_ATTACHMENT_KIND } from '../textAttachments';
import { CatIcon } from '../ui';
import { usePluginHost } from '../plugins/context';
import { resolveMessageParts } from '../turnParts';
import { formatTps, messageTps } from '../streamMetrics';
import { workspaceKey } from '../context';
import type { MessageNode, ReferenceSnapshot } from '../types';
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
  props.message.author === 'user' ? 'Ты' : props.message.author === 'error' ? 'Ошибка' : 'Cathedral',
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
        <span v-if="message.status === 'interrupted'" class="msg-status-badge" title="Ответ прерван перезапуском или сбоем демона">
          Прервано
        </span>
        <span class="mono">
          <template v-if="messageMetrics">{{ messageMetrics }} · </template>
          {{ message.author === 'error' ? 'не в контексте · ' : '' }}{{ message.created_at.slice(11, 16) }}
        </span>
        <button
          v-if="message.content"
          type="button"
          class="msg-fork"
          :title="copied ? 'Скопировано' : 'Копировать сообщение'"
          :aria-label="copied ? 'Скопировано' : 'Копировать сообщение'"
          @click.stop="copyMessage"
        >
          <CatIcon :name="copied ? 'check' : 'copy'" :size="11" />
        </button>
        <button
          v-if="message.author !== 'error'"
          type="button"
          class="msg-fork"
          title="Ответвить диалог от этого сообщения"
          aria-label="Ответвить диалог от этого сообщения"
          @click.stop="emit('fork', message.id)"
        >
          <CatIcon name="branch" :size="11" />
          Ответвить
        </button>
      </span>
    </div>
    <TurnParts v-if="message.author === 'assistant' && parts.length" :parts="parts" :message="message" />
    <TurnParts v-else-if="message.author === 'error' && errorParts.length" :parts="errorParts" :message="message" />
    <AgentChangesBar v-if="message.author === 'assistant' && parts.length" :parts="parts" />
    <div v-if="attachments.length" class="msg-attachments" aria-label="Изображения">
      <button
        v-for="attachment in attachments"
        :key="attachment.id"
        type="button"
        class="msg-attachment"
        :title="attachment.name"
        :aria-label="'Открыть ' + attachment.name"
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
    <div v-if="textAttachments.length" class="msg-text-attachments" aria-label="Текстовые вложения">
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
        <span v-if="attachment.line_count">{{ attachment.line_count }} строк</span>
      </button>
    </div>
    <div v-if="turnSkills.length" class="msg-skills" aria-label="Скиллы хода">
      <button
        v-for="skill in turnSkills"
        :key="skill.name"
        type="button"
        class="msg-skill"
        :title="skill.location || skill.name"
        @click="openSkill(skill)"
      >
        <CatIcon name="sparkles" :size="12" />
        <span class="mono">Скилл: {{ skill.name }}</span>
        <span class="msg-skill-source">{{ skill.source }}</span>
      </button>
    </div>
    <div v-if="turnReferences.length" class="msg-references" aria-label="Ссылки @">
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
        :aria-label="'Открыть ' + referenceName(reference)"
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
    <div v-if="message.author !== 'assistant' && message.content" class="msg-body" style="white-space: pre-wrap">{{ message.content }}</div>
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
