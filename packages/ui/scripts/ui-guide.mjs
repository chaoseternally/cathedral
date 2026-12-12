import { readFileSync, writeFileSync } from 'node:fs';
import { uiGuide } from '../src/widgets/protocol.ts';

const path = new URL('../../core/src/Cathedral/Core/AgentContext.fl', import.meta.url);
const original = readFileSync(path, 'utf8');
const start = original.indexOf('"Interactive widgets:\\n"');
const end = original.indexOf('    ++ "For custom simulations', start);
if (start < 0 || end < 0) throw new Error('Missing widget instructions');
const prefix = original.slice(0, original.indexOf('\n', start) + 1);
const guide = uiGuide() + '\n';
const updated = prefix + '    ++ ' + JSON.stringify(guide) + '\n' + original.slice(end);
if (updated !== original) {
  if (!process.argv.includes('--write')) throw new Error('Run node packages/ui/scripts/ui-guide.mjs --write');
  writeFileSync(path, updated);
}

// Flick embeds this entire string literal in the Go executable.
if (process.argv.includes('--binary')) {
  const binary = new URL('../../core/dist/flick-main', import.meta.url);
  if (!readFileSync(binary).includes(guide)) {
    console.error('Widget catalog in flick-main is stale. Run just build and restart Cathedral.');
    process.exitCode = 1;
  }
}
