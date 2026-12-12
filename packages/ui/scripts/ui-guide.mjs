import { readFileSync, writeFileSync } from 'node:fs';
import { uiGuide } from '../src/widgets/protocol.ts';

const path = new URL('../../core/src/Cathedral/Core/AgentContext.fl', import.meta.url);
const original = readFileSync(path, 'utf8');
const start = original.indexOf('"Interactive widgets:\\n"');
const end = original.indexOf('    ++ "For custom simulations', start);
if (start < 0 || end < 0) throw new Error('Missing widget instructions');
const prefix = original.slice(0, original.indexOf('\n', start) + 1);
const updated = prefix + '    ++ ' + JSON.stringify(uiGuide() + '\n') + '\n' + original.slice(end);
if (process.argv.includes('--write')) writeFileSync(path, updated);
else if (updated !== original) throw new Error('Run node packages/ui/scripts/ui-guide.mjs --write');
