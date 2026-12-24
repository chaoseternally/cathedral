<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { isPrivateNetOptIn, scopeGrantRisk, scopeGrantSummary } from '../pluginScopes';
import { CatBadge, CatButton, CatCallout, CatModal } from '../ui';

const workspace = useWorkspace();
const { pendingScopeGrant, resolveScopeGrant } = workspace;

const submitting = ref(false);
const req = computed(() => pendingScopeGrant.value);
const hasPrivateNet = computed(() => Boolean(req.value?.grants.some(isPrivateNetOptIn)));
const subtitle = computed(() =>
  req.value ? `${req.value.plugin_id} · ${req.value.scope_label || req.value.scope_id}` : '',
);

watch(
  () => req.value?.req_id,
  () => {
    submitting.value = false;
  },
  { immediate: true },
);

function riskTone(risk: string): 'ok' | 'warn' | 'err' {
  if (risk === 'high') return 'err';
  if (risk === 'medium') return 'warn';
  return 'ok';
}

async function decide(approved: boolean) {
  if (submitting.value) return;
  submitting.value = true;
  try {
    await resolveScopeGrant(approved);
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <CatModal
    :open="!!req"
    :title="t('scopeGrantRequestTitle')"
    :subtitle="subtitle"
    size="md"
    @close="decide(false)"
  >
    <div v-if="req" class="scope-grant-body">
      <p v-if="req.reason" class="scope-grant-reason">{{ req.reason }}</p>
      <ul class="scope-grant-list">
        <li
          v-for="(grant, idx) in req.grants"
          :key="`${grant.kind}-${grant.target || ''}-${idx}`"
          class="scope-grant-row"
        >
          <span class="mono scope-grant-text">{{ scopeGrantSummary(grant) }}</span>
          <CatBadge :tone="riskTone(scopeGrantRisk(grant))">{{ scopeGrantRisk(grant) }}</CatBadge>
        </li>
      </ul>
      <CatCallout v-if="hasPrivateNet" tone="warn" :title="t('scopeGrantPrivateNetWarn')" />
    </div>

    <template #footer>
      <CatButton variant="secondary" size="sm" :disabled="submitting" @click="decide(false)">
        {{ t('scopeGrantDeny') }}
      </CatButton>
      <CatButton variant="primary" size="sm" :disabled="submitting" @click="decide(true)">
        {{ t('scopeGrantApprove') }}
      </CatButton>
    </template>
  </CatModal>
</template>

<style scoped>
.scope-grant-body {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.scope-grant-reason {
  margin: 0;
  color: var(--ds-text);
  font-size: var(--ds-text-base);
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.scope-grant-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.scope-grant-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 10px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg);
}

.scope-grant-text {
  font-size: var(--ds-text-sm);
  color: var(--ds-text);
  word-break: break-word;
}
</style>
