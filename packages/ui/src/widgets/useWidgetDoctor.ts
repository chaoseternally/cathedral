import { t } from '../i18n/index.ts';
import { computed, ref, watch, type Ref } from 'vue';
import { api } from '../api';

export type WidgetDoctorStatus = 'idle' | 'repairing' | 'repaired' | 'failed';

export const WIDGET_DOCTOR_LIMIT = 3;
export const WIDGET_DOCTOR_FAILED_KEY = 'cathedral:widget-doctor-failed';

export interface WidgetProbeOutcome {
  ok: boolean;
  error?: string;
  height?: number;
}

export interface UseWidgetDoctorOptions {
  /** Original widget code, read lazily so a patched message re-baselines. */
  code: () => string;
  sessionId: () => string | undefined;
  messageId: () => string | undefined;
  live: () => boolean | undefined;
  /** Mount a candidate in the iframe and report whether it renders clean. */
  probe: (candidateCode: string) => Promise<WidgetProbeOutcome>;
  onRepaired?: (code: string) => void;
}

/** FNV-1a (32-bit) over UTF-16 code units, as 8 hex digits. */
export function fnv1aHash(input: string): string {
  let hash = 0x811c9dc5;
  for (let i = 0; i < input.length; i += 1) {
    hash ^= input.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return hash.toString(16).padStart(8, '0');
}

function stringifyReplyValue(value: unknown): string {
  if (typeof value === 'string') return value;
  if (value === null) return '';
  try {
    const json = JSON.stringify(value);
    return json === undefined ? String(value) : json;
  } catch {
    return String(value);
  }
}

/**
 * Formats a `cathedral.reply(data, label)` call as the user message the
 * widget sends back into the chat. Empty when there is nothing to send.
 */
export function formatWidgetReply(data: unknown, label?: unknown): string {
  const text = typeof label === 'string' ? label : label === undefined || label === null ? '' : String(label);
  const hasData = data !== undefined;
  if (text && hasData) {
    const value = stringifyReplyValue(data);
    return value ? `${text}: ${value}` : text;
  }
  if (text) return text;
  if (hasData) return stringifyReplyValue(data);
  return '';
}

interface FailedEntry {
  hash: string;
  error: string;
}

function storage(): Storage | null {
  try {
    return (globalThis as { localStorage?: Storage }).localStorage ?? null;
  } catch {
    return null;
  }
}

/** Reads the failed-hash cache; tolerates legacy/plain-string entries. */
export function readFailedEntries(): FailedEntry[] {
  const store = storage();
  if (!store) return [];
  let raw: string | null = null;
  try {
    raw = store.getItem(WIDGET_DOCTOR_FAILED_KEY);
  } catch {
    return [];
  }
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      return parsed.flatMap((item): FailedEntry[] => {
        if (typeof item === 'string') return [{ hash: item, error: '' }];
        if (item && typeof item === 'object') {
          const record = item as { hash?: unknown; error?: unknown };
          if (typeof record.hash === 'string') {
            return [{ hash: record.hash, error: typeof record.error === 'string' ? record.error : '' }];
          }
        }
        return [];
      });
    }
    if (parsed && typeof parsed === 'object') {
      const record = parsed as { hash?: unknown; error?: unknown };
      if (typeof record.hash === 'string') {
        return [{ hash: record.hash, error: typeof record.error === 'string' ? record.error : '' }];
      }
    }
    return [];
  } catch {
    // A bare hash string from a simpler writer: treat the whole value as one entry.
    return [{ hash: raw, error: '' }];
  }
}

export function failedEntryFor(hash: string): FailedEntry | null {
  return readFailedEntries().find((entry) => entry.hash === hash) ?? null;
}

function writeFailedEntries(entries: FailedEntry[]) {
  const store = storage();
  if (!store) return;
  try {
    if (entries.length === 0) store.removeItem(WIDGET_DOCTOR_FAILED_KEY);
    else store.setItem(WIDGET_DOCTOR_FAILED_KEY, JSON.stringify(entries));
  } catch {
    // Storage is best-effort: the in-memory status still reports the failure.
  }
}

export function rememberFailedHash(hash: string, error: string) {
  const entries = readFailedEntries().filter((entry) => entry.hash !== hash);
  entries.push({ hash, error });
  writeFailedEntries(entries);
}

export function forgetFailedHash(hash: string) {
  writeFailedEntries(readFailedEntries().filter((entry) => entry.hash !== hash));
}

function errorText(error: unknown): string {
  if (error instanceof Error && error.message) return error.message;
  return String(error ?? 'Widget repair failed');
}

/**
 * Auto-Doctor: when a closed widget errors in a settled session, asks the
 * daemon for a repair (up to {@link WIDGET_DOCTOR_LIMIT} attempts), probes
 * every candidate in the iframe, and persists a clean repair into the
 * message. Permanently failed code hashes are cached in localStorage so a
 * page reload does not re-run the loop; the manual retry bypasses that.
 */
export function useWidgetDoctor(options: UseWidgetDoctorOptions) {
  const status = ref<WidgetDoctorStatus>('idle') as Ref<WidgetDoctorStatus>;
  const attempt = ref(0);
  const lastError = ref('');
  /** Original runtime error that first triggered the doctor. */
  const originalError = ref('');
  const repairedCode = ref<string | null>(null);
  const repairProvider = ref('');
  const repairModel = ref('');

  const repairing = computed(() => status.value === 'repairing');

  const detail = computed(() => {
    const parts: string[] = [];
    if (repairProvider.value || repairModel.value) {
      parts.push([repairProvider.value, repairModel.value].filter(Boolean).join(' / '));
    }
    if (attempt.value > 0) parts.push(`${t('attempt')} ${attempt.value}/${WIDGET_DOCTOR_LIMIT}`);
    if (lastError.value) parts.push(lastError.value);
    return parts.join(' · ');
  });

  // A re-rendered message (the patch landed, or a new turn streamed a
  // different block) re-baselines the doctor — except when the new code is
  // exactly the repair we just mounted, which keeps the repaired badge.
  let baseline = options.code();
  watch(
    () => options.code(),
    (next) => {
      if (next === baseline) return;
      baseline = next;
      if (repairedCode.value !== null && next === repairedCode.value) return;
      if (status.value === 'repairing') return;
      status.value = 'idle';
      attempt.value = 0;
      lastError.value = '';
      originalError.value = '';
      repairedCode.value = null;
      repairProvider.value = '';
      repairModel.value = '';
    },
  );

  function eligible(): boolean {
    return !options.live() && Boolean(options.sessionId()) && status.value === 'idle';
  }

  /** Seeds the failed state from the cache without running the loop. */
  function checkFailedCache(): boolean {
    if (status.value !== 'idle') return false;
    const entry = failedEntryFor(fnv1aHash(options.code()));
    if (!entry) return false;
    status.value = 'failed';
    lastError.value = entry.error || t('previousWidgetRepairFailed');
    originalError.value = lastError.value;
    return true;
  }

  async function runLoop(firstError: string, force: boolean): Promise<boolean> {
    const sessionId = options.sessionId() || '';
    const original = options.code();
    if (!sessionId || !original) return false;
    const hash = fnv1aHash(original);
    if (!force) {
      const entry = failedEntryFor(hash);
      if (entry) {
        status.value = 'failed';
        lastError.value = entry.error || firstError;
        originalError.value = firstError;
        return false;
      }
    } else {
      forgetFailedHash(hash);
    }

    status.value = 'repairing';
    attempt.value = 0;
    repairedCode.value = null;
    repairProvider.value = '';
    repairModel.value = '';
    originalError.value = firstError;
    lastError.value = firstError;

    let previous = '';
    let currentError = firstError;

    for (let nextAttempt = 1; nextAttempt <= WIDGET_DOCTOR_LIMIT; nextAttempt += 1) {
      attempt.value = nextAttempt;
      let candidate = '';
      try {
        const repaired = await api.widgetRepair(sessionId, {
          original,
          original_error: firstError,
          ...(previous ? { previous } : {}),
          error: currentError,
          attempt: nextAttempt,
          limit: WIDGET_DOCTOR_LIMIT,
        });
        candidate = repaired.code || '';
        repairProvider.value = repaired.provider || '';
        repairModel.value = repaired.model || '';
      } catch (error) {
        // Endpoint-level refusal (e.g. no native model configured) will not
        // fix itself within this loop: fail now, manual retry stays available.
        currentError = errorText(error);
        lastError.value = currentError;
        break;
      }

      if (!candidate.trim()) {
        currentError = 'Daemon returned an empty repair.';
        lastError.value = currentError;
        previous = candidate;
        continue;
      }

      let outcome: WidgetProbeOutcome;
      try {
        outcome = await options.probe(candidate);
      } catch (error) {
        outcome = { ok: false, error: errorText(error) };
      }

      if (outcome.ok) {
        repairedCode.value = candidate;
        status.value = 'repaired';
        lastError.value = '';
        forgetFailedHash(hash);
        const messageId = options.messageId() || '';
        if (messageId) {
          try {
            await api.widgetPatch(sessionId, messageId, {
              original_code: original,
              repaired_code: candidate,
            });
          } catch {
            // The repair still renders locally; only persistence failed, so
            // a reload simply re-runs the doctor instead of showing failed.
          }
        }
        options.onRepaired?.(candidate);
        return true;
      }

      currentError = outcome.error || 'Widget error';
      lastError.value = currentError;
      previous = candidate;
    }

    status.value = 'failed';
    if (!lastError.value) lastError.value = currentError;
    rememberFailedHash(hash, lastError.value);
    return false;
  }

  /** Entry point for a runtime error from the mounted (original) widget. */
  function handleError(message: string): Promise<boolean> {
    if (status.value === 'repairing') return Promise.resolve(false);
    if (!eligible()) {
      if (status.value === 'idle') checkFailedCache();
      return Promise.resolve(false);
    }
    if (checkFailedCache()) return Promise.resolve(false);
    return runLoop(message || 'Widget error', false);
  }

  /** Manual retry from the failed banner: bypasses the failed-hash cache. */
  function retry(): Promise<boolean> {
    if (status.value === 'repairing') return Promise.resolve(false);
    if (options.live() || !options.sessionId()) return Promise.resolve(false);
    const firstError = originalError.value || lastError.value || 'Widget error';
    status.value = 'idle';
    return runLoop(firstError, true);
  }

  return {
    status,
    attempt,
    limit: WIDGET_DOCTOR_LIMIT,
    lastError,
    originalError,
    repairedCode,
    repairProvider,
    repairModel,
    repairing,
    detail,
    checkFailedCache,
    handleError,
    retry,
  };
}

export type WidgetDoctor = ReturnType<typeof useWidgetDoctor>;
