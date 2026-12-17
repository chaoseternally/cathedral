// Minimal SFC loader for node:test: compiles a `.vue` file with
// `vue/compiler-sfc` (SSR template), rewrites its import specifiers to
// absolute file URLs (or caller-provided stub files), writes it as a
// `.ts` module under a temp dir, and imports it. Repo tests run under
// plain `node --test` (no jsdom), so rendering is asserted via SSR.

import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
// @ts-expect-error -- vue/compiler-sfc ships no types entry for node test files.
import { compileScript, compileTemplate, parse } from 'vue/compiler-sfc';

const testDir = dirname(fileURLToPath(import.meta.url));

export interface LoadedSfc {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  component: any;
  cleanup(): void;
}

export async function loadSfc(
  relativePath: string,
  options: {
    /** Exact import specifier -> absolute file URL replacement. */
    specifiers?: Record<string, string>;
    /** Stub files written into the temp dir: name -> source. */
    stubs?: Record<string, string>;
  } = {},
): Promise<LoadedSfc> {
  const sourcePath = join(testDir, relativePath);
  const { descriptor } = parse(readFileSync(sourcePath, 'utf8'), { filename: sourcePath });
  const script = compileScript(descriptor, { id: 'wave0-test' });
  const template = compileTemplate({
    source: descriptor.template?.content ?? '',
    filename: sourcePath,
    id: 'wave0-test',
    ssr: true,
    cssVars: false,
    compilerOptions: { bindingMetadata: script.bindings },
  });
  const tmpDir = mkdtempSync(join(testDir, '.sfc-tmp-'));
  try {
    const stubUrls: Record<string, string> = {};
    for (const [name, content] of Object.entries(options.stubs ?? {})) {
      const stubPath = join(tmpDir, name);
      writeFileSync(stubPath, content);
      stubUrls[name] = pathToFileURL(stubPath).href;
    }
    const specifiers: Record<string, string> = {
      vue: pathToFileURL(join(testDir, '../node_modules/vue/index.mjs')).href,
      'vue/server-renderer': pathToFileURL(
        join(testDir, '../node_modules/vue/server-renderer/index.mjs'),
      ).href,
      ...options.specifiers,
    };
    let code = `${script.content}\n${template.code}`;
    code = code.replace(/from\s+['"]([^'"]+)['"]/g, (whole, specifier: string) => {
      let replacement = specifiers[specifier];
      if (!replacement && specifier.startsWith('.') && specifier.endsWith('.ts')) {
        replacement = pathToFileURL(join(dirname(sourcePath), specifier)).href;
      }
      if (replacement?.startsWith('stub:')) replacement = stubUrls[replacement.slice('stub:'.length)];
      return replacement ? `from '${replacement}'` : whole;
    });
    const modulePath = join(tmpDir, 'Component.ts');
    writeFileSync(modulePath, code);
    const mod = await import(pathToFileURL(modulePath).href);
    const component = mod.default;
    component.ssrRender = mod.ssrRender;
    return { component, cleanup: () => rmSync(tmpDir, { recursive: true, force: true }) };
  } catch (error) {
    rmSync(tmpDir, { recursive: true, force: true });
    throw error;
  }
}

export function srcUrl(relativePath: string): string {
  return pathToFileURL(join(testDir, '../src', relativePath)).href;
}
