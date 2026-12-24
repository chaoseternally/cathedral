import { t } from '../i18n/index.ts';
import { computed, shallowRef } from 'vue';
import { api } from '../api';
import {
  dequeuePluginAsk,
  enqueuePluginAsk,
  sortPluginJobs,
  upsertPluginJob,
} from '../pluginJobs';
import {
  dequeueGrantRequest,
  enqueueGrantRequest,
} from '../pluginScopes';
import type { PluginAskRequest, PluginJob, ScopeGrantRequest } from '../types';

export interface PluginJobsDeps {
  showNotice(text: string): void;
}

/**
 * Plugin background jobs (`jobs/*`) and pending `ui/ask` requests.
 *
 * Jobs load over HTTP once and then stay fresh through `plugin_job_updated`
 * WS frames; asks queue in arrival order and the modal answers the head.
 * Resolving an ask here is what unblocks the waiting plugin RPC call.
 */
export function usePluginJobs(deps: PluginJobsDeps) {
  const pluginJobs = shallowRef<PluginJob[]>([]);
  const pendingAsks = shallowRef<PluginAskRequest[]>([]);
  const pendingPluginAsk = computed(() => pendingAsks.value[0] || null);
  const pendingGrantRequests = shallowRef<ScopeGrantRequest[]>([]);
  const pendingScopeGrant = computed(() => pendingGrantRequests.value[0] || null);

  async function loadPluginJobs(): Promise<void> {
    try {
      const res = await api.listPluginJobs();
      pluginJobs.value = sortPluginJobs(res.jobs || []);
    } catch {
      // The daemon may predates the jobs surface; the WS feed still lands.
    }
  }

  function applyPluginJob(job: PluginJob): void {
    pluginJobs.value = upsertPluginJob(pluginJobs.value, job);
  }

  async function cancelPluginJob(id: string): Promise<void> {
    try {
      const res = await api.cancelPluginJob(id);
      if (res.job) applyPluginJob(res.job);
    } catch (err) {
      deps.showNotice(`${t('stopPluginError')}: ${String(err)}`);
    }
  }

  function applyPluginAskRequested(ask: PluginAskRequest): void {
    pendingAsks.value = enqueuePluginAsk(pendingAsks.value, ask);
  }

  function applyPluginAskResolved(askId: string): void {
    pendingAsks.value = dequeuePluginAsk(pendingAsks.value, askId);
  }

  async function resolvePluginAsk(body: { cancelled?: boolean; value?: string }): Promise<boolean> {
    const ask = pendingPluginAsk.value;
    if (!ask) return false;
    // Drop the ask locally first so the modal closes even if the HTTP
    // answer races the daemon's timeout; the daemon treats a late answer
    // for a settled ask as not-found, which is fine to surface as a notice.
    pendingAsks.value = dequeuePluginAsk(pendingAsks.value, ask.ask_id);
    try {
      await api.resolvePluginAsk(ask.ask_id, body);
      return true;
    } catch (err) {
      deps.showNotice(`${t('replyPluginError')}: ${String(err)}`);
      return false;
    }
  }

  function applyScopeGrantRequested(req: ScopeGrantRequest): void {
    pendingGrantRequests.value = enqueueGrantRequest(pendingGrantRequests.value, req);
  }

  function applyScopeGrantResolved(reqId: string): void {
    pendingGrantRequests.value = dequeueGrantRequest(pendingGrantRequests.value, reqId);
  }

  async function resolveScopeGrant(approved: boolean): Promise<boolean> {
    const req = pendingScopeGrant.value;
    if (!req) return false;
    pendingGrantRequests.value = dequeueGrantRequest(pendingGrantRequests.value, req.req_id);
    try {
      await api.resolvePluginGrantRequest(req.req_id, { approved, cancelled: !approved });
      return true;
    } catch (err) {
      deps.showNotice(`${t('replyPluginError')}: ${String(err)}`);
      return false;
    }
  }

  return {
    pluginJobs,
    pendingAsks,
    pendingPluginAsk,
    pendingGrantRequests,
    pendingScopeGrant,
    loadPluginJobs,
    applyPluginJob,
    cancelPluginJob,
    applyPluginAskRequested,
    applyPluginAskResolved,
    resolvePluginAsk,
    applyScopeGrantRequested,
    applyScopeGrantResolved,
    resolveScopeGrant,
  };
}
