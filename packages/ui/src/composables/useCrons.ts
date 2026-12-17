import { t } from '../i18n/index.ts';
import { ref, shallowRef } from 'vue';
import { api, type CronPayload } from '../api';
import { applyCronRunUpdated, upsertCronRun } from '../crons';
import { errorMessage } from '../lib/errors';
import type { CronJob, CronRun } from '../types';

export type CronModalTab = 'runs' | 'settings';

export interface CronsDeps {
  showNotice(text: string): void;
}

/** Cron jobs, their run history, and the cron modal state. */
export function useCrons(deps: CronsDeps) {
  const crons = shallowRef<CronJob[]>([]);
  const cronRunsByCronId = shallowRef<Record<string, CronRun[]>>({});
  const cronModalOpen = ref(false);
  /** null = create mode. */
  const cronModalCronId = ref<string | null>(null);
  const cronModalTab = ref<CronModalTab>('settings');
  const selectedCronRunId = ref('');
  const cronRunsLoading = ref(false);

  let cronsLoaded = false;

  function upsertCron(cron: CronJob) {
    const index = crons.value.findIndex((entry) => entry.id === cron.id);
    crons.value =
      index >= 0
        ? crons.value.map((entry) => (entry.id === cron.id ? cron : entry))
        : [cron, ...crons.value];
  }

  function openCronModal(cronId: string | null = null, tab?: CronModalTab) {
    cronModalCronId.value = cronId;
    if (cronId) {
      const cron = crons.value.find((entry) => entry.id === cronId);
      cronRunsLoading.value = true;
      void loadCronRuns(cronId)
        .catch(() => {})
        .finally(() => {
          cronRunsLoading.value = false;
        });
      cronModalTab.value =
        tab ?? (cron?.last_run_at || cron?.running_run_id ? 'runs' : 'settings');
    } else {
      cronModalTab.value = tab ?? 'settings';
      selectedCronRunId.value = '';
    }
    cronModalOpen.value = true;
  }

  function closeCronModal() {
    cronModalOpen.value = false;
  }

  async function loadCrons(force = false) {
    if (cronsLoaded && !force) return;
    try {
      crons.value = (await api.listCrons()).crons;
      cronsLoaded = true;
    } catch (err) {
      deps.showNotice(t('couldNotLoadScheduledTasks') + ' ' + errorMessage(err));
    }
  }

  async function loadCronRuns(cronId: string) {
    if (!cronId) return;
    const res = await api.listCronRuns(cronId);
    const runs = [...(res.runs || [])].sort(
      (a, b) => Date.parse(b.started_at || '') - Date.parse(a.started_at || ''),
    );
    cronRunsByCronId.value = { ...cronRunsByCronId.value, [cronId]: runs };
    if (!selectedCronRunId.value || !runs.some((run) => run.id === selectedCronRunId.value)) {
      // Prefer a live run, otherwise the newest one.
      const preferred = runs.find((run) => run.status === 'running') || runs[0];
      selectedCronRunId.value = preferred?.id || '';
    }
  }

  function selectCronRun(runId: string) {
    selectedCronRunId.value = runId;
  }

  /** Saves a create payload or a partial patch; throws so the modal can show the API error inline. */
  async function saveCron(payload: CronPayload, existingId?: string | null): Promise<CronJob> {
    const saved = existingId
      ? await api.updateCron(existingId, payload)
      : await api.createCron(payload);
    cronsLoaded = true;
    upsertCron(saved);
    if (!existingId) {
      cronModalCronId.value = saved.id;
      cronRunsByCronId.value = { ...cronRunsByCronId.value, [saved.id]: cronRunsByCronId.value[saved.id] || [] };
    }
    return saved;
  }

  async function toggleCronEnabled(cron: CronJob) {
    try {
      const saved = await api.updateCron(cron.id, { enabled: !cron.enabled });
      upsertCron(saved);
      return saved;
    } catch (err) {
      deps.showNotice(t('couldNotToggleSchedule') + ' ' + errorMessage(err));
      return undefined;
    }
  }

  async function runCronNow(cronId: string): Promise<CronRun | undefined> {
    try {
      const { run } = await api.runCron(cronId);
      const runs = upsertCronRun(cronRunsByCronId.value[cronId] || [], run);
      cronRunsByCronId.value = { ...cronRunsByCronId.value, [cronId]: runs };
      const applied = applyCronRunUpdated(crons.value, {}, run);
      if (applied.crons !== crons.value) crons.value = applied.crons;
      selectedCronRunId.value = run.id;
      cronModalCronId.value = cronId;
      cronModalTab.value = 'runs';
      cronModalOpen.value = true;
      return run;
    } catch (err) {
      deps.showNotice(t('couldNotStartScheduledTask') + ' ' + errorMessage(err));
      return undefined;
    }
  }

  async function cancelCronRun(cronId: string, runId: string) {
    try {
      await api.cancelCronRun(cronId, runId);
      const runs = (cronRunsByCronId.value[cronId] || []).map((run) =>
        run.id === runId ? { ...run, status: 'cancelled' as const } : run,
      );
      cronRunsByCronId.value = { ...cronRunsByCronId.value, [cronId]: runs };
      crons.value = crons.value.map((cron) =>
        cron.id === cronId && cron.running_run_id === runId
          ? { ...cron, running_run_id: '', last_run_status: 'cancelled' as const }
          : cron,
      );
    } catch (err) {
      deps.showNotice(t('couldNotStopRun') + ' ' + errorMessage(err));
    }
  }

  async function removeCron(cronId: string) {
    try {
      await api.deleteCron(cronId);
      crons.value = crons.value.filter((cron) => cron.id !== cronId);
      const nextRuns = { ...cronRunsByCronId.value };
      delete nextRuns[cronId];
      cronRunsByCronId.value = nextRuns;
      if (cronModalCronId.value === cronId) closeCronModal();
    } catch (err) {
      deps.showNotice(t('couldNotDeleteScheduledTask') + ' ' + errorMessage(err));
    }
  }

  function applyCronRun(run: CronRun) {
    if (!run?.id || !run.cron_id) return;
    const applied = applyCronRunUpdated(crons.value, cronRunsByCronId.value, run);
    crons.value = applied.crons;
    cronRunsByCronId.value = applied.runsByCronId;
    if (
      cronModalCronId.value === run.cron_id &&
      run.status === 'running' &&
      !selectedCronRunId.value
    ) {
      selectedCronRunId.value = run.id;
    }
  }

  return {
    crons,
    cronRunsByCronId,
    cronModalOpen,
    cronModalCronId,
    cronModalTab,
    selectedCronRunId,
    cronRunsLoading,
    openCronModal,
    closeCronModal,
    loadCrons,
    loadCronRuns,
    selectCronRun,
    saveCron,
    toggleCronEnabled,
    runCronNow,
    cancelCronRun,
    removeCron,
    applyCronRun,
  };
}
