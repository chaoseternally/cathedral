import { api } from './api';

/**
 * Flat workspace file list shared by every mounted composer. The list is a
 * validated source of @ mention targets, so it is cached briefly instead of
 * being re-walked on every keystroke.
 */
interface FilesCacheEntry {
  files: string[];
  at: number;
}

const CACHE_TTL_MS = 15_000;
const cache = new Map<string, FilesCacheEntry>();
const pending = new Map<string, Promise<string[]>>();

export async function loadWorkspaceFiles(projectId = '', force = false): Promise<string[]> {
  const key = projectId || '';
  const hit = cache.get(key);
  if (!force && hit && Date.now() - hit.at < CACHE_TTL_MS) return hit.files;
  const inflight = pending.get(key);
  if (!force && inflight) return inflight;
  const request = api
    .workspaceFiles(key)
    .then((res) => {
      const files = Array.isArray(res.files) ? res.files : [];
      cache.set(key, { files, at: Date.now() });
      return files;
    })
    .finally(() => pending.delete(key));
  pending.set(key, request);
  return request;
}

export function invalidateWorkspaceFiles(projectId?: string): void {
  if (projectId === undefined) cache.clear();
  else cache.delete(projectId);
}
