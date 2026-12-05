// File/folder icons for the workspace tree, from the official
// `material-icon-theme` package. The mapping manifest and the icons themselves
// are generated into public/material-icons by scripts/sync-material-icons.mjs
// and fetched as static files at runtime, so no SVG ends up in the JS bundle.
import type { TreeNode } from './types';

export interface IconManifest {
  file: string;
  folder: string;
  folderExpanded: string;
  fileNames: Record<string, string>;
  fileExtensions: Record<string, string>;
  folderNames: Record<string, string>;
  folderNamesExpanded: Record<string, string>;
}

const ICON_ROOT = `${import.meta.env.BASE_URL}material-icons/`;

// Stable canonical names written by the sync script: usable before the
// manifest arrives (avoids a layout shift of empty icon slots).
export const DEFAULT_FILE_ICON = `${ICON_ROOT}file.svg`;
export const DEFAULT_FOLDER_ICON = `${ICON_ROOT}folder.svg`;
export const DEFAULT_FOLDER_OPEN_ICON = `${ICON_ROOT}folder-open.svg`;

interface PreparedManifest {
  fileNames: Map<string, string>;
  fileExtensions: Map<string, string>;
  folderNames: Map<string, string>;
  folderNamesExpanded: Map<string, string>;
  file: string;
  folder: string;
  folderExpanded: string;
}

let manifestPromise: Promise<PreparedManifest | null> | null = null;

/** Same rule as folderMap() in scripts/sync-material-icons.mjs. */
function folderKey(name: string): string {
  return name.replace(/^[._\-\s]+|[._\-\s]+$/g, '').toLowerCase();
}

function prepare(manifest: IconManifest): PreparedManifest {
  const lower = (source: Record<string, string>) =>
    new Map(Object.entries(source).map(([key, file]) => [key.toLowerCase(), file]));
  return {
    fileNames: lower(manifest.fileNames),
    fileExtensions: lower(manifest.fileExtensions),
    folderNames: lower(manifest.folderNames),
    folderNamesExpanded: lower(manifest.folderNamesExpanded),
    file: manifest.file,
    folder: manifest.folder,
    folderExpanded: manifest.folderExpanded,
  };
}

/** Loads the icon manifest once; failures degrade to the default icons. */
export function loadTreeIcons(): Promise<PreparedManifest | null> {
  manifestPromise ??= fetch(`${ICON_ROOT}manifest.json`)
    .then((res) => (res.ok ? (res.json() as Promise<IconManifest>) : null))
    .then((manifest) => (manifest ? prepare(manifest) : null))
    .catch(() => null);
  return manifestPromise;
}

/**
 * Resolves a file name: exact theme name first, then the longest dotted suffix
 * (`foo.test.ts` -> `test.ts` -> `ts`), then the theme default.
 */
function fileIconName(name: string, manifest: PreparedManifest | null): string {
  if (!manifest) return DEFAULT_FILE_ICON;
  const lower = name.toLowerCase();
  const exact = manifest.fileNames.get(lower);
  if (exact) return ICON_ROOT + exact;
  const parts = lower.split('.');
  for (let i = 1; i < parts.length; i += 1) {
    const suffix = parts.slice(i).join('.');
    const match = manifest.fileExtensions.get(suffix) ?? manifest.fileExtensions.get(`.${suffix}`);
    if (match) return ICON_ROOT + match;
  }
  return ICON_ROOT + manifest.file;
}

/** Resolves a directory name to its closed/open themed icon. */
function folderIconName(name: string, expanded: boolean, manifest: PreparedManifest | null): string {
  if (!manifest) return expanded ? DEFAULT_FOLDER_OPEN_ICON : DEFAULT_FOLDER_ICON;
  const key = folderKey(name);
  const themed = expanded
    ? (manifest.folderNamesExpanded.get(key) ?? manifest.folderNames.get(key))
    : (manifest.folderNames.get(key) ?? manifest.folderNamesExpanded.get(key));
  if (themed) return ICON_ROOT + themed;
  return ICON_ROOT + (expanded ? manifest.folderExpanded : manifest.folder);
}

/**
 * Icon URL for a tree node. Symlinks and unknown extensions fall back to the
 * default file icon; open/closed folder state switches the folder icon.
 */
export function treeIconUrl(
  node: Pick<TreeNode, 'name' | 'kind'>,
  expanded: boolean,
  manifest: PreparedManifest | null,
): string {
  if (node.kind === 'dir') return folderIconName(node.name, expanded, manifest);
  return fileIconName(node.name, manifest);
}

export type { PreparedManifest };
