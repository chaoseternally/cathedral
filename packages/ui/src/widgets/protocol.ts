import { t } from '../i18n/index.ts';
/**
 * Declarative `ui` fence protocol: one JSON `UiNode` per block.
 *
 * This is a data contract only — no HTML, scripts, or arbitrary code.
 * `parseUi` strictly validates the JSON (unknown properties, sizes,
 * nesting depth, node count, duplicate field names, placement rules)
 * and throws an `Error` whose message starts with the JSON path of the
 * offending value (e.g. `$.c[1].items[0].value: ...`).
 *
 * Placement rules:
 * - `form` is allowed only as the root node and auto-submits.
 * - `field` nodes are allowed only inside a `form` subtree, and their
 *   names must be unique within the form. A form must contain a field.
 * - `button` nodes are standalone actions and must not appear in a form.
 * - `tabs` children must be `card` nodes, each with a required `title`.
 */

export type StatTone = 'success' | 'danger' | 'warn';

export type FieldType =
  | 'text'
  | 'number'
  | 'slider'
  | 'select'
  | 'radio'
  | 'switch'
  | 'checks'
  | 'segmented';

export interface ContainerNode {
  c: UiNode[];
  title?: string;
}

export interface RowNode extends ContainerNode {
  t: 'row';
}

export interface ColumnsNode extends ContainerNode {
  t: 'columns';
}

export interface CardNode extends ContainerNode {
  t: 'card';
}

export interface FormNode extends ContainerNode {
  t: 'form';
}

export interface TabsNode {
  t: 'tabs';
  c: CardNode[];
  title?: string;
}

export interface StatNode {
  t: 'stat';
  label: string;
  value: string | number;
  tone?: StatTone;
  unit?: string;
  max?: number;
  trend?: number[];
}

export interface TableNode {
  t: 'table';
  columns: string[];
  rows: (string | number)[][];
  title?: string;
}

export interface ProgressNode {
  t: 'progress';
  label: string;
  value: number;
  max?: number;
  unit?: string;
}

export interface SparklineNode {
  t: 'sparkline';
  label: string;
  values: number[];
  unit?: string;
}

export interface TimelineNode {
  t: 'timeline';
  items: { time: string; label: string }[];
}

export interface AlertNode {
  t: 'alert';
  text: string;
  tone?: StatTone | 'info';
}

export interface ChipsNode {
  t: 'chips';
  items: string[];
}

export interface StepsNode {
  t: 'steps';
  items: string[];
}

export interface ChartItem {
  label: string;
  value: number;
}

interface ChartProps {
  title?: string;
  unit?: string;
  items: ChartItem[];
}

export interface BarsNode extends ChartProps { t: 'bars' }
export interface LineNode extends ChartProps { t: 'line' }
export interface DonutNode extends ChartProps { t: 'donut' }

export interface FieldNode {
  t: 'field';
  name: string;
  label: string;
  type: FieldType;
  options?: string[];
  min?: number;
  max?: number;
  step?: number;
  required?: boolean;
  initial?: string | number | boolean | string[];
}

export interface ButtonNode {
  t: 'button';
  label: string;
  value: string;
}

export type UiNode =
  | RowNode
  | ColumnsNode
  | CardNode
  | FormNode
  | TabsNode
  | TableNode
  | ProgressNode
  | SparklineNode
  | TimelineNode
  | AlertNode
  | StatNode
  | ChipsNode
  | StepsNode
  | BarsNode
  | LineNode
  | DonutNode
  | FieldNode
  | ButtonNode;

export const UI_LIMITS = {
  maxSourceChars: 32_768,
  maxDepth: 8,
  maxNodes: 256,
  maxChildren: 64,
  maxItems: 64,
  maxStringChars: 1_000,
  maxFieldNameChars: 64,
} as const;

const FIELD_TYPES: readonly FieldType[] = [
  'text',
  'number',
  'slider',
  'select',
  'radio',
  'switch',
  'checks',
  'segmented',
];

const CHOICE_FIELD_TYPES: readonly FieldType[] = ['select', 'radio', 'checks', 'segmented'];

interface NodeSpec {
  readonly allowed: readonly string[];
  readonly summary: string;
}

/** Single source of truth for node shapes; `uiGuide()` is generated from it. */
const REGISTRY: Record<UiNode['t'], NodeSpec> = {
  row: {
    allowed: ['t', 'c', 'title'],
    summary: '{c:[node...],title?}',
  },
  columns: {
    allowed: ['t', 'c', 'title'],
    summary: '{c:[node...],title?}',
  },
  card: {
    allowed: ['t', 'c', 'title'],
    summary: '{c:[node...],title?}',
  },
  form: {
    allowed: ['t', 'c', 'title'],
    summary: '{c:[node...],title?}',
  },
  tabs: {
    allowed: ['t', 'c', 'title'],
    summary: '{c:[card...],title?}',
  },
  table: {
    allowed: ['t', 'title', 'columns', 'rows'],
    summary: '{title?,columns:[string],rows:[[string|number]]} sortable, filterable',
  },
  progress: {
    allowed: ['t', 'label', 'value', 'max', 'unit'],
    summary: '{label,value,max?,unit?} 0..max (default 100)',
  },
  sparkline: {
    allowed: ['t', 'label', 'values', 'unit'],
    summary: '{label,values:[number],unit?} mini trend',
  },
  timeline: {
    allowed: ['t', 'items'],
    summary: '{items:[{time,label}]} chronological strings',
  },
  alert: {
    allowed: ['t', 'text', 'tone'],
    summary: '{text,tone?} info|success|warn|danger',
  },
  stat: {
    allowed: ['t', 'label', 'value', 'tone', 'unit', 'max', 'trend'],
    summary: '{label,value,tone?,unit?,max?,trend?:[number]} numeric value in [0,max] for meter, unit e.g. %, USD; tone is success|danger|warn',
  },
  chips: {
    allowed: ['t', 'items'],
    summary: '{items:[string...]}',
  },
  steps: {
    allowed: ['t', 'items'],
    summary: '{items:[string...]} ordered steps',
  },
  bars: {
    allowed: ['t', 'items', 'title', 'unit'],
    summary: '{title?,unit?,items:[{label,value}...]} values >= 0',
  },
  line: {
    allowed: ['t', 'items', 'title', 'unit'],
    summary: '{title?,unit?,items:[{label,value}...]}',
  },
  donut: {
    allowed: ['t', 'items', 'title', 'unit'],
    summary: '{title?,unit?,items:[{label,value}...]} values >= 0, sum > 0',
  },
  field: {
    allowed: ['t', 'name', 'label', 'type', 'options', 'min', 'max', 'step', 'required', 'initial'],
    summary:
      '{name,label,type,options?,min?,max?,step?,required?,initial?} ' +
      'type is text|number|slider|select|radio|switch|checks|segmented; ' +
      'unique string options only for the last four (required); ' +
      'min/max/step only for number|slider; typed initial',
  },
  button: {
    allowed: ['t', 'label', 'value'],
    summary: '{label,value} value:string',
  },
};

interface Context {
  nodes: number;
  inForm: boolean;
  fieldNames: Set<string>;
  fieldCount: number;
  skipped?: string[];
}

function fail(path: string, message: string): never {
  throw new Error(`${path}: ${message}`);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function checkUnknownProps(
  node: Record<string, unknown>,
  path: string,
  allowed: readonly string[],
): void {
  for (const key of Object.keys(node)) {
    if (!allowed.includes(key)) fail(`${path}.${key}`, `unknown property "${key}"`);
  }
}

function reqString(value: unknown, path: string, what: string, allowEmpty = false): string {
  if (typeof value !== 'string') fail(path, `${what} must be a string`);
  if (value.length > UI_LIMITS.maxStringChars) {
    fail(path, `${what} exceeds ${UI_LIMITS.maxStringChars} characters`);
  }
  if (!allowEmpty && value.trim() === '') fail(path, `${what} must not be empty`);
  return value;
}

function optString(value: unknown, path: string, what: string): string | undefined {
  if (value === undefined) return undefined;
  return reqString(value, path, what);
}

function reqFiniteNumber(value: unknown, path: string, what: string): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    fail(path, `${what} must be a finite number`);
  }
  return value;
}

function reqBoolean(value: unknown, path: string, what: string): boolean {
  if (typeof value !== 'boolean') fail(path, `${what} must be a boolean`);
  return value;
}

function stringArray(
  value: unknown,
  path: string,
  what: string,
  opts: { unique?: boolean } = {},
): string[] {
  if (!Array.isArray(value)) fail(path, `${what} must be an array of strings`);
  if (value.length === 0) fail(path, `${what} must not be empty`);
  if (value.length > UI_LIMITS.maxItems) {
    fail(path, `${what} exceeds ${UI_LIMITS.maxItems} items`);
  }
  const seen = new Set<string>();
  return value.map((item, i) => {
    const s = reqString(item, `${path}[${i}]`, 'item');
    if (opts.unique) {
      if (seen.has(s)) fail(`${path}[${i}]`, `duplicate item "${s}"`);
      seen.add(s);
    }
    return s;
  });
}

function list(value: unknown, path: string): unknown[] {
  if (!Array.isArray(value) || !value.length || value.length > UI_LIMITS.maxItems) {
    fail(path, `expected 1..${UI_LIMITS.maxItems} items`);
  }
  return value;
}

function series(value: unknown, path: string): number[] {
  return list(value, path).map((v, i) => reqFiniteNumber(v, `${path}[${i}]`, 'value'));
}

function chartItems(
  value: unknown,
  path: string,
  kind: 'bars' | 'line' | 'donut',
): ChartItem[] {
  if (!Array.isArray(value)) fail(path, 'items must be an array');
  if (value.length === 0) fail(path, 'items must not be empty');
  if (value.length > UI_LIMITS.maxItems) {
    fail(path, `items exceeds ${UI_LIMITS.maxItems} items`);
  }
  const items = value.map((raw, i) => {
    const itemPath = `${path}[${i}]`;
    if (!isRecord(raw)) fail(itemPath, 'item must be an object');
    checkUnknownProps(raw, itemPath, ['label', 'value']);
    const label = reqString(raw.label, `${itemPath}.label`, 'label');
    const itemValue = reqFiniteNumber(raw.value, `${itemPath}.value`, 'value');
    if ((kind === 'bars' || kind === 'donut') && itemValue < 0) {
      fail(`${itemPath}.value`, 'value must be >= 0');
    }
    return { label, value: itemValue };
  });
  if (kind === 'donut' && items.reduce((sum, item) => sum + item.value, 0) <= 0) {
    fail(path, 'donut values must sum to a positive total');
  }
  return items;
}

function children(
  raw: Record<string, unknown>,
  path: string,
  depth: number,
  ctx: Context,
): UiNode[] {
  const c = raw.c;
  if (!Array.isArray(c)) fail(`${path}.c`, 'c must be an array of nodes');
  if (c.length === 0) fail(`${path}.c`, 'c must not be empty');
  if (c.length > UI_LIMITS.maxChildren) {
    fail(`${path}.c`, `c exceeds ${UI_LIMITS.maxChildren} children`);
  }
  return validateChildren(c, path, ctx, (child, childPath) => validateNode(child, childPath, depth + 1, ctx));
}

// Only the read-only fallback opts into skipping broken siblings. All limits still apply.
function validateChildren<T>(items: unknown[], path: string, ctx: Context, check: (child: unknown, path: string) => T): T[] {
  const children: T[] = [];
  for (const [i, child] of items.entries()) {
    const childPath = `${path}.c[${i}]`;
    try {
      children.push(check(child, childPath));
    } catch (error) {
      if (!ctx.skipped || ctx.inForm || ctx.nodes > UI_LIMITS.maxNodes) throw error;
      ctx.skipped.push(childPath);
    }
  }
  if (!children.length) fail(path, 'no valid children');
  return children;
}

export function partialLayout(source: string): { node: UiNode; warning: string } | undefined {
  if (source.length > UI_LIMITS.maxSourceChars) return;
  try {
    const raw: unknown = JSON.parse(source);
    if (!isRecord(raw) || !['card', 'row', 'columns', 'tabs'].some(t => raw.t === t)) return;
    const skipped: string[] = [];
    const node = validateNode(raw, '$', 1, { ...newContext(), skipped });
    if (skipped.length) return { node, warning: `${t('skippedInvalid')} — ${skipped.slice(0, 3).join(', ')}${skipped.length > 3 ? '…' : ''}` };
  } catch {
    // The caller retains the original strict diagnostic.
  }
}

function containerTitle(raw: Record<string, unknown>, path: string): string | undefined {
  return optString(raw.title, `${path}.title`, 'title');
}

function validateField(raw: Record<string, unknown>, path: string, ctx: Context): FieldNode {
  if (!ctx.inForm) fail(path, 'field is only allowed inside a form');

  const name = reqString(raw.name, `${path}.name`, 'name');
  if (name.length > UI_LIMITS.maxFieldNameChars) {
    fail(`${path}.name`, `name exceeds ${UI_LIMITS.maxFieldNameChars} characters`);
  }
  if (/\s/.test(name)) fail(`${path}.name`, 'name must not contain whitespace');
  if (['__proto__', 'constructor', 'prototype'].includes(name)) fail(`${path}.name`, 'reserved name');
  if (ctx.fieldNames.has(name)) fail(`${path}.name`, `duplicate field name "${name}"`);
  ctx.fieldNames.add(name);
  ctx.fieldCount += 1;

  const label = reqString(raw.label, `${path}.label`, 'label');

  const type = raw.type;
  if (typeof type !== 'string' || !(FIELD_TYPES as readonly string[]).includes(type)) {
    fail(
      `${path}.type`,
      `type must be one of ${FIELD_TYPES.map((t) => `"${t}"`).join('|')}`,
    );
  }
  const fieldType = type as FieldType;

  const node: FieldNode = { t: 'field', name, label, type: fieldType };

  if (CHOICE_FIELD_TYPES.includes(fieldType)) {
    node.options = stringArray(raw.options, `${path}.options`, 'options', { unique: true });
  } else if (raw.options !== undefined) {
    fail(`${path}.options`, `options is not allowed for type "${fieldType}"`);
  }

  const numeric = fieldType === 'number' || fieldType === 'slider';
  for (const key of ['min', 'max', 'step'] as const) {
    if (raw[key] === undefined) continue;
    if (!numeric) fail(`${path}.${key}`, `${key} is only allowed for number|slider fields`);
    node[key] = reqFiniteNumber(raw[key], `${path}.${key}`, key);
  }
  if (node.min !== undefined && node.max !== undefined && node.min > node.max) {
    fail(path, 'min must be <= max');
  }
  if (node.step !== undefined && node.step <= 0) fail(`${path}.step`, 'step must be > 0');

  if (raw.required !== undefined) {
    node.required = reqBoolean(raw.required, `${path}.required`, 'required');
  }

  if (raw.initial !== undefined) {
    const initPath = `${path}.initial`;
    const init = raw.initial;
    switch (fieldType) {
      case 'text':
        node.initial = reqString(init, initPath, 'initial', true);
        break;
      case 'number':
      case 'slider': {
        const n = reqFiniteNumber(init, initPath, 'initial');
        if ((node.min !== undefined && n < node.min) || (node.max !== undefined && n > node.max)) {
          fail(initPath, 'initial is outside [min,max]');
        }
        node.initial = n;
        break;
      }
      case 'switch':
        node.initial = reqBoolean(init, initPath, 'initial');
        break;
      case 'select':
      case 'radio':
      case 'segmented': {
        const s = reqString(init, initPath, 'initial');
        if (!node.options?.includes(s)) fail(initPath, 'initial must be one of options');
        node.initial = s;
        break;
      }
      case 'checks': {
        if (!Array.isArray(init)) fail(initPath, 'initial must be an array of strings for checks');
        const values = init.map((v, i) => reqString(v, `${initPath}[${i}]`, 'initial item'));
        const seen = new Set<string>();
        for (let i = 0; i < values.length; i += 1) {
          if (!node.options?.includes(values[i])) {
            fail(`${initPath}[${i}]`, 'initial item must be one of options');
          }
          if (seen.has(values[i])) fail(`${initPath}[${i}]`, `duplicate initial item "${values[i]}"`);
          seen.add(values[i]);
        }
        node.initial = values;
        break;
      }
    }
  }

  return node;
}

function validateNode(raw: unknown, path: string, depth: number, ctx: Context): UiNode {
  if (depth > UI_LIMITS.maxDepth) fail(path, `exceeds maximum nesting depth ${UI_LIMITS.maxDepth}`);
  ctx.nodes += 1;
  if (ctx.nodes > UI_LIMITS.maxNodes) fail(path, `exceeds maximum node count ${UI_LIMITS.maxNodes}`);
  if (!isRecord(raw)) fail(path, 'node must be an object');

  const t = raw.t;
  if (typeof t !== 'string' || t === '') fail(`${path}.t`, 't must be a non-empty string');
  if (!Object.prototype.hasOwnProperty.call(REGISTRY, t)) {
    fail(`${path}.t`, `unknown node type "${t}"`);
  }
  const kind = t as UiNode['t'];
  checkUnknownProps(raw, path, REGISTRY[kind].allowed);

  switch (kind) {
    case 'row':
    case 'columns':
    case 'card': {
      const node: ContainerNode = { c: children(raw, path, depth, ctx) };
      const title = containerTitle(raw, path);
      if (title !== undefined) node.title = title;
      return { t: kind, ...node };
    }
    case 'form': {
      if (depth !== 1) fail(path, 'form is only allowed at the root');
      const fieldsBefore = ctx.fieldCount;
      const wasInForm = ctx.inForm;
      ctx.inForm = true;
      let kids: UiNode[];
      try {
        kids = children(raw, path, depth, ctx);
      } finally {
        ctx.inForm = wasInForm;
      }
      if (ctx.fieldCount === fieldsBefore) fail(path, 'form must contain at least one field');
      const node: ContainerNode = { c: kids };
      const title = containerTitle(raw, path);
      if (title !== undefined) node.title = title;
      return { t: 'form', ...node };
    }
    case 'tabs': {
      const c = raw.c;
      if (!Array.isArray(c)) fail(`${path}.c`, 'c must be an array of card nodes');
      if (c.length === 0) fail(`${path}.c`, 'c must not be empty');
      if (c.length > UI_LIMITS.maxChildren) {
        fail(`${path}.c`, `c exceeds ${UI_LIMITS.maxChildren} children`);
      }
      const cards = validateChildren(c, path, ctx, (child, childPath) => {
        const node = validateNode(child, childPath, depth + 1, ctx);
        if (node.t !== 'card') fail(`${childPath}.t`, 'tabs children must be card nodes');
        if (node.title === undefined) fail(`${childPath}.title`, 'card in tabs requires a title');
        return node;
      });
      const node: TabsNode = { t: 'tabs', c: cards };
      const title = containerTitle(raw, path);
      if (title !== undefined) node.title = title;
      return node;
    }
    case 'table': {
      const columns = stringArray(raw.columns, `${path}.columns`, 'columns', { unique: true });
      const rows = list(raw.rows, `${path}.rows`).map((row, i) => {
        const rowPath = `${path}.rows[${i}]`;
        if (!Array.isArray(row) || row.length !== columns.length) fail(rowPath, 'expected one cell per column');
        return row.map((cell, j) => {
          const cellPath = `${rowPath}[${j}]`;
          return typeof cell === 'string' ? reqString(cell, cellPath, 'cell', true) : reqFiniteNumber(cell, cellPath, 'cell');
        });
      });
      const node: TableNode = { t: kind, columns, rows };
      if (raw.title !== undefined) node.title = containerTitle(raw, path);
      return node;
    }
    case 'progress': {
      const label = reqString(raw.label, `${path}.label`, 'label');
      const value = reqFiniteNumber(raw.value, `${path}.value`, 'value');
      const max = raw.max === undefined ? 100 : reqFiniteNumber(raw.max, `${path}.max`, 'max');
      if (max <= 0 || value < 0 || value > max) fail(path, 'expected 0 <= value <= positive max');
      const node: ProgressNode = { t: kind, label, value };
      if (raw.max !== undefined) node.max = max;
      if (raw.unit !== undefined) node.unit = reqString(raw.unit, `${path}.unit`, 'unit');
      return node;
    }
    case 'sparkline': {
      const label = reqString(raw.label, `${path}.label`, 'label');
      const node: SparklineNode = { t: kind, label, values: series(raw.values, `${path}.values`) };
      if (raw.unit !== undefined) node.unit = reqString(raw.unit, `${path}.unit`, 'unit');
      return node;
    }
    case 'timeline': {
      const items = list(raw.items, `${path}.items`).map((item, i) => {
        const at = `${path}.items[${i}]`;
        if (!isRecord(item)) fail(at, 'expected event');
        checkUnknownProps(item, at, ['time', 'label']);
        return { time: reqString(item.time, `${at}.time`, 'time'), label: reqString(item.label, `${at}.label`, 'label') };
      });
      return { t: kind, items };
    }
    case 'alert': {
      const node: AlertNode = { t: kind, text: reqString(raw.text, `${path}.text`, 'text') };
      if (raw.tone !== undefined) {
        if (raw.tone !== 'info' && raw.tone !== 'success' && raw.tone !== 'warn' && raw.tone !== 'danger') {
          fail(`${path}.tone`, 'expected info|success|warn|danger');
        }
        node.tone = raw.tone;
      }
      return node;
    }
    case 'stat': {
      const label = reqString(raw.label, `${path}.label`, 'label');
      let value: string | number;
      if (typeof raw.value === 'string') {
        value = reqString(raw.value, `${path}.value`, 'value');
      } else if (typeof raw.value === 'number') {
        value = reqFiniteNumber(raw.value, `${path}.value`, 'value');
      } else {
        fail(`${path}.value`, 'value must be a string or number');
      }
      const node: StatNode = { t: 'stat', label, value };
      if (raw.trend !== undefined) node.trend = series(raw.trend, `${path}.trend`);
      if (raw.unit !== undefined) node.unit = reqString(raw.unit, `${path}.unit`, 'unit');
      if (raw.max !== undefined) {
        node.max = reqFiniteNumber(raw.max, `${path}.max`, 'max');
        if (node.max <= 0 || typeof value !== 'number' || value < 0 || value > node.max) {
          fail(path, 'meter requires positive max and numeric value in [0,max]');
        }
      }
      if (raw.tone !== undefined) {
        if (raw.tone !== 'success' && raw.tone !== 'danger' && raw.tone !== 'warn') {
          fail(`${path}.tone`, 'tone must be one of "success"|"danger"|"warn"');
        }
        node.tone = raw.tone;
      }
      return node;
    }
    case 'chips':
      return { t: 'chips', items: stringArray(raw.items, `${path}.items`, 'items') };
    case 'steps':
      return { t: 'steps', items: stringArray(raw.items, `${path}.items`, 'items') };
    case 'bars':
    case 'line':
    case 'donut': {
      const node: BarsNode | LineNode | DonutNode = { t: kind, items: chartItems(raw.items, `${path}.items`, kind) };
      if (raw.title !== undefined) node.title = reqString(raw.title, `${path}.title`, 'title');
      if (raw.unit !== undefined) node.unit = reqString(raw.unit, `${path}.unit`, 'unit');
      return node;
    }
    case 'field':
      return validateField(raw, path, ctx);
    case 'button': {
      if (ctx.inForm) fail(path, 'button is a standalone node and is not allowed inside a form');
      return {
        t: 'button',
        label: reqString(raw.label, `${path}.label`, 'label'),
        value: reqString(raw.value, `${path}.value`, 'value'),
      };
    }
  }
}

/**
 * Parses and strictly validates one JSON `UiNode` from a `ui` fence body.
 * Throws `Error` with a `$`-rooted path (e.g. `$.c[0].label: ...`) on any
 * violation: invalid JSON, unknown node types/properties, wrong types,
 * size/depth/node limits, misplaced `form`/`field`/`button`, untitled
 * tab cards, or duplicate field names.
 */
export function parseUi(source: string): UiNode {
  if (typeof source !== 'string') fail('$', 'source must be a string');
  if (source.length > UI_LIMITS.maxSourceChars) {
    fail('$', `source exceeds ${UI_LIMITS.maxSourceChars} characters`);
  }
  if (source.trim() === '') fail('$', 'source must not be empty');

  let raw: unknown;
  try {
    raw = JSON.parse(source);
  } catch (err) {
    fail('$', `invalid JSON (${err instanceof Error ? err.message : String(err)})`);
  }

  return validateUi(raw);
}

/** Validate a decoded tree after the caller has bounded the source length. */
export function validateUi(raw: unknown): UiNode {
  return validateNode(raw, '$', 1, newContext());
}

function newContext(): Context {
  return { nodes: 0, inForm: false, fieldNames: new Set(), fieldCount: 0 };
}

/** A layout has no cross-child constraints beyond the shared validation budget.
 * Keep validated siblings by reference while a single root array grows. */
export function layoutDecoder(header: Record<string, unknown>) {
  const ctx = newContext();
  let layout: RowNode | CardNode | ColumnsNode | undefined;
  return (items: unknown[]) => {
    if (!layout) {
      const first = validateNode({ ...header, c: items }, '$', 1, ctx);
      if (first.t !== 'row' && first.t !== 'card' && first.t !== 'columns') fail('$.t', 'expected layout');
      layout = first;
    } else {
      if (items.length > UI_LIMITS.maxChildren) fail('$.c', 'too many children');
      const c = layout.c.slice();
      for (let i = c.length; i < items.length; i++) {
        c.push(validateNode(items[i], `$.c[${i}]`, 2, ctx));
      }
      layout = { ...layout, c };
    }
    return layout;
  };
}

/**
 * Compact agent guide generated from the node registry: embed exactly one
 * fenced `ui` block with one JSON node, following the shapes and rules below.
 */
export function uiGuide(): string {
  const nodes = (Object.keys(REGISTRY) as UiNode['t'][])
    .map(kind => `"${kind}" ${REGISTRY[kind].summary}`)
    .join('\n');
  return [
    'For visuals or choices use one JSON object per `ui` fence. End with a form to replace the composer.',
    'Data only. Use only listed properties.',
    'Node t → properties (? optional):',
    nodes,
    'Charts: use unit for shared units, keep numbers out of category labels.',
    'Rules: form is root-only with built-in submit; field only inside form, unique name, form needs >= 1 field;',
    'button is standalone (never inside form); tabs children are cards with required titles.',
    `Limits: depth <= ${UI_LIMITS.maxDepth}, nodes <= ${UI_LIMITS.maxNodes}, ` +
      `children/items <= ${UI_LIMITS.maxChildren}, strings <= ${UI_LIMITS.maxStringChars} chars.`,
    'Example:',
    '```ui',
    '{"t":"form","title":"Profile","c":[{"t":"field","name":"age","label":"Age","type":"number","min":0,"max":120,"initial":30}]}',
    '```',
  ].join('\n');
}
