#!/usr/bin/env node
// Copies the subset of material-icon-theme SVGs that our file tree can actually
// resolve into public/material-icons/, plus a compact name/extension -> icon
// manifest. The browser fetches icons as individual static files (cached, never
// bundled into the JS entry); this script only decides which files must exist.
import { copyFileSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { basename, dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const pkgDir = join(dirname(fileURLToPath(import.meta.url)), '..');
const themeDir = join(pkgDir, 'node_modules/material-icon-theme');
const iconsDir = join(themeDir, 'icons');
const outDir = join(pkgDir, 'public/material-icons');

const theme = JSON.parse(readFileSync(join(themeDir, 'dist/material-icons.json'), 'utf8'));

/** Icon definition id -> `x.svg` file name inside the theme's icons/ directory. */
function iconFile(id) {
  const def = theme.iconDefinitions[id];
  const iconPath = def?.iconPath;
  if (typeof iconPath !== 'string') throw new Error(`material-icon-theme: no iconPath for "${id}"`);
  return basename(iconPath);
}

function iconMap(source) {
  const out = {};
  for (const [key, id] of Object.entries(source ?? {})) out[key] = iconFile(id);
  return out;
}

/**
 * Folder theme keys come with separator variants (`src`, `.src`, `_src`, `src_`).
 * The tree only ever sees real directory names, so collapse them to one
 * case-insensitive core: strip `[._-]`/spaces at both ends, lower-case.
 * Must stay in sync with `folderKey()` in packages/ui/src/treeIcons.ts.
 */
function folderMap(source) {
  const out = {};
  for (const [key, id] of Object.entries(source ?? {})) {
    const core = key.replace(/^[._\-\s]+|[._\-\s]+$/g, '').toLowerCase();
    if (!core) continue;
    const file = iconFile(id);
    // Prefer the plain key when variants disagree.
    if (out[core] === undefined || key === core) out[core] = file;
  }
  return out;
}

// Canonical names for the fallbacks, so the UI can render a sane default icon
// before the manifest request resolves (and when it fails).
const fileIcon = iconFile(theme.file);
const folderIcon = iconFile(theme.folder);
const folderOpenIcon = iconFile(theme.folderExpanded);

const manifest = {
  file: 'file.svg',
  folder: 'folder.svg',
  folderExpanded: 'folder-open.svg',
  fileNames: iconMap(theme.fileNames),
  fileExtensions: iconMap(theme.fileExtensions),
  folderNames: folderMap(theme.folderNames),
  folderNamesExpanded: folderMap(theme.folderNamesExpanded),
};

const used = new Set([
  fileIcon,
  folderIcon,
  folderOpenIcon,
  ...Object.values(manifest.fileNames),
  ...Object.values(manifest.fileExtensions),
  ...Object.values(manifest.folderNames),
  ...Object.values(manifest.folderNamesExpanded),
]);

rmSync(outDir, { recursive: true, force: true });
mkdirSync(outDir, { recursive: true });

for (const name of used) {
  copyFileSync(join(iconsDir, name), join(outDir, name));
}
copyFileSync(join(iconsDir, fileIcon), join(outDir, 'file.svg'));
copyFileSync(join(iconsDir, folderIcon), join(outDir, 'folder.svg'));
copyFileSync(join(iconsDir, folderOpenIcon), join(outDir, 'folder-open.svg'));

writeFileSync(join(outDir, 'manifest.json'), JSON.stringify(manifest));

console.log(
  `material icons: ${used.size} svg -> public/material-icons (manifest ${(
    JSON.stringify(manifest).length / 1024
  ).toFixed(1)} KiB)`,
);
