<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, reactive, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import type { AcpElicitation } from '../types';
import { CatIcon } from '../ui';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();

interface SchemaField {
  key: string;
  title: string;
  description: string;
  type: 'select' | 'multiselect' | 'boolean' | 'number' | 'text';
  required: boolean;
  options: Array<{ value: string; label: string }>;
  defaultValue: unknown;
}

const elicitations = computed<AcpElicitation[]>(
  () => workspace.acpElicitationsBySession.value[props.sessionId] ?? [],
);

const active = computed<AcpElicitation | null>(() => elicitations.value[0] ?? null);
const submitting = ref(false);
const values = reactive<Record<string, unknown>>({});

function parseOptions(prop: Record<string, unknown>): Array<{ value: string; label: string }> {
  const oneOf = Array.isArray(prop.oneOf) ? prop.oneOf : Array.isArray(prop.anyOf) ? prop.anyOf : null;
  if (oneOf) {
    const out: Array<{ value: string; label: string }> = [];
    for (const item of oneOf) {
      if (!item || typeof item !== 'object') continue;
      const obj = item as Record<string, unknown>;
      const val = obj.const ?? (Array.isArray(obj.enum) ? obj.enum[0] : undefined);
      if (val === undefined || val === null) continue;
      const value = String(val);
      const label = typeof obj.title === 'string' && obj.title.trim() ? obj.title.trim() : value;
      out.push({ value, label });
    }
    if (out.length > 0) return out;
  }
  if (Array.isArray(prop.enum)) {
    const names = Array.isArray(prop.enumNames) ? prop.enumNames : [];
    return prop.enum.map((val, idx) => ({
      value: String(val),
      label: typeof names[idx] === 'string' && names[idx].trim() ? String(names[idx]).trim() : String(val),
    }));
  }
  return [];
}

const fields = computed<SchemaField[]>(() => {
  const schema = active.value?.requested_schema;
  if (!schema || typeof schema !== 'object') return [];
  const rawProps = (schema as Record<string, unknown>).properties;
  if (!rawProps || typeof rawProps !== 'object') return [];
  const requiredSet = new Set<string>(
    Array.isArray((schema as Record<string, unknown>).required)
      ? ((schema as Record<string, unknown>).required as unknown[]).map(String)
      : [],
  );
  const out: SchemaField[] = [];
  for (const [key, raw] of Object.entries(rawProps as Record<string, unknown>)) {
    if (!raw || typeof raw !== 'object') continue;
    const prop = raw as Record<string, unknown>;
    const title = typeof prop.title === 'string' && prop.title.trim() ? prop.title.trim() : key;
    const description = typeof prop.description === 'string' ? prop.description.trim() : '';
    const rawType = typeof prop.type === 'string' ? prop.type : '';
    const directOptions = parseOptions(prop);

    if (rawType === 'array') {
      const items = prop.items && typeof prop.items === 'object' ? (prop.items as Record<string, unknown>) : {};
      const itemOptions = parseOptions(items);
      out.push({
        key,
        title,
        description,
        type: itemOptions.length > 0 ? 'multiselect' : 'text',
        required: requiredSet.has(key),
        options: itemOptions,
        defaultValue: Array.isArray(prop.default) ? [...prop.default] : [],
      });
      continue;
    }
    if (directOptions.length > 0) {
      out.push({
        key,
        title,
        description,
        type: 'select',
        required: requiredSet.has(key),
        options: directOptions,
        defaultValue: prop.default !== undefined ? String(prop.default) : '',
      });
      continue;
    }
    if (rawType === 'boolean') {
      out.push({
        key,
        title,
        description,
        type: 'boolean',
        required: requiredSet.has(key),
        options: [],
        defaultValue: typeof prop.default === 'boolean' ? prop.default : true,
      });
      continue;
    }
    if (rawType === 'number' || rawType === 'integer') {
      out.push({
        key,
        title,
        description,
        type: 'number',
        required: requiredSet.has(key),
        options: [],
        defaultValue: prop.default !== undefined ? String(prop.default) : '',
      });
      continue;
    }
    out.push({
      key,
      title,
      description,
      type: 'text',
      required: requiredSet.has(key),
      options: [],
      defaultValue: prop.default !== undefined ? String(prop.default) : '',
    });
  }
  return out;
});

watch(
  () => active.value?.id,
  () => {
    for (const key of Object.keys(values)) delete values[key];
    for (const field of fields.value) {
      values[field.key] = Array.isArray(field.defaultValue)
        ? [...field.defaultValue]
        : field.defaultValue;
    }
  },
  { immediate: true },
);

function isSelectedMulti(key: string, val: string): boolean {
  const list = values[key];
  return Array.isArray(list) && list.includes(val);
}

function toggleMulti(key: string, val: string) {
  const current = Array.isArray(values[key]) ? [...(values[key] as string[])] : [];
  const idx = current.indexOf(val);
  if (idx >= 0) current.splice(idx, 1);
  else current.push(val);
  values[key] = current;
}

const canSubmit = computed(() => {
  if (!active.value || submitting.value) return false;
  for (const field of fields.value) {
    if (!field.required) continue;
    const val = values[field.key];
    if (field.type === 'multiselect') {
      if (!Array.isArray(val) || val.length === 0) return false;
    } else if (field.type === 'boolean') {
      if (typeof val !== 'boolean') return false;
    } else if (val === undefined || val === null || String(val).trim() === '') {
      return false;
    }
  }
  return true;
});

function buildContent(): Record<string, unknown> {
  const content: Record<string, unknown> = {};
  for (const field of fields.value) {
    const val = values[field.key];
    if (field.type === 'number') {
      if (val !== undefined && String(val).trim() !== '') {
        const num = Number(val);
        if (!Number.isNaN(num)) content[field.key] = num;
      }
      continue;
    }
    if (field.type === 'boolean') {
      content[field.key] = Boolean(val);
      continue;
    }
    if (field.type === 'multiselect') {
      content[field.key] = Array.isArray(val) ? val : [];
      continue;
    }
    if (val !== undefined && String(val).trim() !== '') {
      content[field.key] = String(val);
    }
  }
  return content;
}

async function respond(action: 'accept' | 'decline' | 'cancel') {
  if (!active.value || submitting.value) return;
  submitting.value = true;
  try {
    await workspace.resolveAcpElicitation(
      props.sessionId,
      active.value.id,
      action,
      action === 'accept' ? buildContent() : undefined,
    );
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <div v-if="active" class="questions-wrap">
    <section class="questions-card" :aria-label="t('agentQuestion')">
      <header class="questions-head">
        <span class="questions-icon"><CatIcon name="message-square" :size="14" /></span>
        <span class="questions-title">{{ t('agentAsks') }}</span>
        <span v-if="elicitations.length > 1" class="questions-queue mono">
          {{ t('count1Of') }} {{ elicitations.length }}
        </span>
      </header>

      <p class="questions-message">{{ active.message }}</p>

      <div v-if="active.mode === 'url' && active.url" class="questions-url">
        <a :href="active.url" target="_blank" rel="noopener noreferrer" class="mono">
          {{ active.url }}
        </a>
      </div>

      <form v-if="fields.length > 0" class="questions-form" @submit.prevent="respond('accept')">
        <div v-for="field in fields" :key="field.key" class="questions-field">
          <label class="questions-label">
            <span>{{ field.title }}</span>
            <span v-if="field.required" class="questions-req">*</span>
          </label>
          <p v-if="field.description" class="questions-desc">{{ field.description }}</p>

          <div v-if="field.type === 'select'" class="questions-options">
            <button
              v-for="opt in field.options"
              :key="opt.value"
              type="button"
              class="questions-opt"
              :class="{ 'is-selected': values[field.key] === opt.value }"
              @click="values[field.key] = opt.value"
            >
              {{ opt.label }}
            </button>
          </div>

          <div v-else-if="field.type === 'multiselect'" class="questions-options">
            <button
              v-for="opt in field.options"
              :key="opt.value"
              type="button"
              class="questions-opt"
              :class="{ 'is-selected': isSelectedMulti(field.key, opt.value) }"
              @click="toggleMulti(field.key, opt.value)"
            >
              {{ opt.label }}
            </button>
          </div>

          <div v-else-if="field.type === 'boolean'" class="questions-options">
            <button
              type="button"
              class="questions-opt"
              :class="{ 'is-selected': values[field.key] === true }"
              @click="values[field.key] = true"
            >
              {{ t('yes') }}
            </button>
            <button
              type="button"
              class="questions-opt"
              :class="{ 'is-selected': values[field.key] === false }"
              @click="values[field.key] = false"
            >
              {{ t('no') }}
            </button>
          </div>

          <input
            v-else-if="field.type === 'number'"
            v-model="values[field.key]"
            type="number"
            class="questions-input mono"
            :required="field.required"
          />

          <input
            v-else
            v-model="values[field.key]"
            type="text"
            class="questions-input"
            :placeholder="field.description || t('enterYourAnswer')"
            :required="field.required"
          />
        </div>

        <footer class="questions-actions">
          <button
            type="submit"
            class="questions-btn questions-btn--primary"
            :disabled="!canSubmit"
          >
            {{ t('reply') }}
          </button>
          <button
            type="button"
            class="questions-btn"
            :disabled="submitting"
            @click="respond('decline')"
          >
            {{ t('deny') }}
          </button>
          <button
            type="button"
            class="questions-btn questions-btn--ghost"
            :disabled="submitting"
            @click="respond('cancel')"
          >
            {{ t('cancel') }}
          </button>
        </footer>
      </form>

      <footer v-else class="questions-actions">
        <button
          type="button"
          class="questions-btn questions-btn--primary"
          :disabled="submitting"
          @click="respond('accept')"
        >
          {{ t('confirm') }}
        </button>
        <button
          type="button"
          class="questions-btn"
          :disabled="submitting"
          @click="respond('decline')"
        >
          {{ t('deny') }}
        </button>
        <button
          type="button"
          class="questions-btn questions-btn--ghost"
          :disabled="submitting"
          @click="respond('cancel')"
        >
          {{ t('cancel') }}
        </button>
      </footer>
    </section>
  </div>
</template>

<style scoped>
.questions-wrap {
  flex: none;
  padding: 6px 20px 4px;
}

.questions-card {
  max-width: 72ch;
  margin: 0 auto;
  padding: 12px 14px;
  border: 1px solid var(--accent-border, var(--border-strong));
  border-radius: var(--ds-radius-lg);
  background: var(--bg-elev);
  box-shadow: var(--ds-shadow-raised);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.questions-head {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text);
}

.questions-icon {
  display: inline-flex;
  color: var(--accent);
}

.questions-queue {
  margin-left: auto;
  font-size: 11px;
  font-weight: 400;
  color: var(--text-dim);
}

.questions-message {
  margin: 0;
  font-size: 13px;
  line-height: 1.5;
  color: var(--text);
  white-space: pre-wrap;
}

.questions-url a {
  font-size: 12px;
  color: var(--accent);
  word-break: break-all;
}

.questions-form {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.questions-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.questions-label {
  font-size: 12px;
  font-weight: 500;
  color: var(--text);
}

.questions-req {
  color: var(--err, #f87171);
  margin-left: 3px;
}

.questions-desc {
  margin: 0;
  font-size: 11.5px;
  color: var(--text-dim);
}

.questions-options {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.questions-opt {
  padding: 5px 10px;
  border-radius: 6px;
  border: 1px solid var(--border-subtle);
  background: var(--bg);
  color: var(--text-muted);
  font-size: 12px;
  cursor: pointer;
  transition: border-color 120ms ease, background 120ms ease, color 120ms ease;
}

.questions-opt:hover {
  border-color: var(--border-strong);
  color: var(--text);
}

.questions-opt.is-selected {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--text);
  font-weight: 500;
}

.questions-input {
  width: 100%;
  box-sizing: border-box;
  padding: 7px 10px;
  border-radius: 6px;
  border: 1px solid var(--border-subtle);
  background: var(--bg);
  color: var(--text);
  font-size: 12.5px;
}

.questions-input:focus {
  outline: none;
  border-color: var(--accent);
}

.questions-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  padding-top: 2px;
}

.questions-btn {
  padding: 5px 12px;
  border-radius: 6px;
  border: 1px solid var(--border-subtle);
  background: var(--bg);
  color: var(--text-muted);
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
}

.questions-btn:hover:not(:disabled) {
  color: var(--text);
  border-color: var(--border-strong);
}

.questions-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.questions-btn--primary {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--accent-ink, #fff);
}

.questions-btn--primary:hover:not(:disabled) {
  filter: brightness(1.08);
  color: var(--accent-ink, #fff);
}

.questions-btn--ghost {
  margin-left: auto;
  border-color: transparent;
  background: transparent;
}
</style>
