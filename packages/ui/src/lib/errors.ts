import { localizeServerMessage } from '../i18n/index.ts';

/** Extracts and localizes the daemon's JSON `error` field from a fetch failure message. */
export function errorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  const brace = raw.indexOf('{');
  if (brace >= 0) {
    try {
      const parsed = JSON.parse(raw.slice(brace)) as { error?: unknown };
      if (typeof parsed.error === 'string') return localizeServerMessage(parsed.error);
    } catch {
      // not a JSON error envelope; show the raw message
    }
  }
  return localizeServerMessage(raw);
}
