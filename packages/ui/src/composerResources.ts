import { api } from './api';
import type { SkillMeta } from './types';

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

/**
 * Discovered skills, cached per project. Discovery scans three roots on every
 * call, so the composer keeps one listing per project for a short while instead
 * of shelling out to the filesystem on each keystroke.
 */
interface SkillsCacheEntry {
  skills: SkillMeta[];
  at: number;
}

const skillsCache = new Map<string, SkillsCacheEntry>();
const skillsPending = new Map<string, Promise<SkillMeta[]>>();

export async function loadSkills(projectId = '', force = false): Promise<SkillMeta[]> {
  const key = projectId || '';
  const hit = skillsCache.get(key);
  if (!force && hit && Date.now() - hit.at < CACHE_TTL_MS) return hit.skills;
  const inflight = skillsPending.get(key);
  if (!force && inflight) return inflight;
  const request = api
    .listSkills()
    .then((res) => {
      const skills = Array.isArray(res.skills) ? res.skills : [];
      skillsCache.set(key, { skills, at: Date.now() });
      return skills;
    })
    .finally(() => skillsPending.delete(key));
  skillsPending.set(key, request);
  return request;
}

export function invalidateSkills(projectId?: string): void {
  if (projectId === undefined) skillsCache.clear();
  else skillsCache.delete(projectId);
}

/**
 * Seeds the per-project skills cache from a listing the caller already
 * fetched (the `cathedral-skills` UI plugin fetches through
 * `ui.callBackend`). An empty list is cached too: that is exactly what a
 * disabled plugin reports, and it keeps the palette skill-free until the
 * plugin is enabled and re-primes the cache.
 */
export function primeSkills(projectId: string, skills: SkillMeta[]): void {
  skillsCache.set(projectId || '', { skills, at: Date.now() });
}
