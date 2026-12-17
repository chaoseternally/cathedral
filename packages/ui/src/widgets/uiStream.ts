import { t } from '../i18n/index.ts';
import { layoutDecoder, partialLayout, parseUi, UI_LIMITS, validateUi, type UiNode } from './protocol';
import type { UiSource } from './parseWidgets';

export interface UiView {
  node?: UiNode;
  title: string;
  note?: string;
  error?: string;
}

// Track structural characters only outside strings, including split escape sequences.
class Cursor {
  stack: string[] = [];
  quoted = false;
  escaped = false;

  step(ch: string) {
    if (this.quoted) {
      if (this.escaped) this.escaped = false;
      else if (ch === '\\') this.escaped = true;
      else if (ch === '"') this.quoted = false;
      return;
    }
    if (ch === '"') this.quoted = true;
    else if (ch === '{' || ch === '[') this.stack.push(ch === '{' ? '}' : ']');
    else if (ch === '}' || ch === ']') {
      if (this.stack.pop() !== ch) throw new Error('Mismatched delimiter');
    }
    if (this.stack.length > UI_LIMITS.maxDepth * 2 + 2) throw new Error('Excess depth');
  }
}

// Never complete strings, invent fields or activate a truncated action.
function repair(source: string): UiNode | undefined {
  if (source.length > UI_LIMITS.maxSourceChars) return;
  const cursor = new Cursor();
  let start = 0;
  let clean = '';
  for (let i = 0; i < source.length; i++) {
    const ch = source[i];
    if (!cursor.quoted && ch === ',') {
      let next = i + 1;
      while (/\s/.test(source[next] ?? '')) next++;
      if (source[next] === '}' || source[next] === ']') {
        clean += source.slice(start, i);
        start = i + 1;
      }
    }
    cursor.step(ch);
  }
  if (cursor.quoted) return;
  const fixed = clean + source.slice(start) + cursor.stack.reverse().join('');
  if (fixed.length > UI_LIMITS.maxSourceChars) return;
  const raw = JSON.parse(fixed);
  // Some models copy the optional field flag onto the form (#77).
  // Only false is redundant. Never infer requirements for individual fields.
  if (raw?.t === 'form' && raw.required === false) delete raw.required;
  else if (!start && !cursor.stack.length) return;
  const node = validateUi(raw);
  function interactive(n: UiNode): boolean {
    return n.t === 'form' || n.t === 'button' || ('c' in n && n.c.some(interactive));
  }
  if (cursor.stack.length && interactive(node)) return;
  return node;
}

export function resolveUi(source: string): { node: UiNode; repaired: boolean } {
  try {
    return { node: parseUi(source), repaired: false };
  } catch (error) {
    let node;
    try { node = repair(source); } catch { /* Keep the original path and diagnostic. */ }
    if (!node) throw error;
    return { node, repaired: true };
  }
}

/** One append-only decoder per open fence. Decode each complete top-level child once.
 * Partial trees are display-only; the final fence always goes through the full schema. */
export class UiStream {
  private source = '';
  private cursor = new Cursor();
  private decode?: (items: unknown[]) => UiNode | undefined;
  private items: unknown[] = [];
  private start = 0;
  private stopped = false;
  private node?: UiNode;

  preview(source: string): UiNode | undefined {
    if (source.length > UI_LIMITS.maxSourceChars) return;
    if (!source.startsWith(this.source)) Object.assign(this, new UiStream());
    const from = this.source.length;
    this.source = source;
    if (this.stopped) return this.node;
    const count = this.items.length;
    const cursor = this.cursor;
    try {
      for (let i = from; i < source.length; i++) {
        const ch = source[i];
        const depth = cursor.stack.length;
        cursor.step(ch);
        if (cursor.quoted) continue;
        if (depth === 1 && ch === '[') {
          if (this.decode) throw new Error('Multiple root arrays');
          const header = JSON.parse(source.slice(0, i + 1) + ']}');
          const key = 'c' in header ? 'c' : 'items';
          if (!Array.isArray(header[key])) throw new Error('Unknown array property');
          this.decode = key === 'c' && ['row', 'card', 'columns'].includes(header.t)
            ? layoutDecoder(header)
            : items => {
                // A zero subtotal is valid while more donut segments are arriving.
                if (header.t === 'donut' && items.every(item =>
                  item && typeof item === 'object' && 'value' in item && item.value === 0
                )) return undefined;
                return validateUi({ ...header, [key]: items });
              };
          this.start = i + 1;
        } else if (depth === 1 && ch === '}') {
          this.node = parseUi(source.slice(0, i + 1));
          this.stopped = true;
          return this.node;
        } else if (this.decode && cursor.stack.length === 2 && (ch === '}' || ch === '"')) {
          if (this.items.length >= UI_LIMITS.maxItems) throw new Error('Too many children');
          const item = source.slice(this.start, i + 1);
          if (this.items.length && !/^\s*,/.test(item)) throw new Error('Missing separator');
          this.items.push(JSON.parse(this.items.length ? item.slice(item.indexOf(',') + 1) : item));
          this.start = i + 1;
        }
      }
      if (this.decode && count !== this.items.length) {
        this.node = this.decode(this.items);
      }
    } catch {
      this.stopped = true;
    }
    return this.node;
  }
}

export function createUiGroup() {
  const cache: { source: UiSource; live: boolean; stream?: UiStream; view: UiView }[] = [];
  return (blocks: readonly UiSource[], live: boolean): UiView[] => {
    cache.length = blocks.length;
    return blocks.map((source, index) => {
      const old = cache[index];
      const { code, title, closed } = source;
      if (old && old.source.code === code && old.source.title === title &&
          old.source.closed === closed && (closed || old.live === live)) return old.view;
      const stream = !closed && live ? old?.stream ?? new UiStream() : undefined;
      const view: UiView = { title };
      if (stream) {
        view.node = stream.preview(code);
        if (!view.node) view.note = t('buildingWidget');
      } else if (!closed) {
        view.error = t('unclosedUiBlock');
      } else {
        try {
          const result = resolveUi(code);
          view.node = result.node;
          if (result.repaired) view.note = t('markupRepairedAutomatically');
        } catch (error) {
          const partial = partialLayout(code);
          if (partial) view.node = partial.node;
          view.error = partial?.warning ?? String(error);
        }
      }
      cache[index] = { source, live, stream, view };
      return view;
    });
  };
}

export type UiPatch =
  | { index: number; view: UiView }
  | { index: number; append: UiNode[] };

export function diffUi(before: readonly UiView[], after: readonly UiView[]): UiPatch[] {
  const patches: UiPatch[] = [];
  after.forEach((view, index) => {
    const old = before[index];
    if (old === view) return;
    const a = old?.node;
    const b = view.node;
    if (old && old.title === view.title && old.note === view.note && old.error === view.error) {
      if (a === b) return;
      if (a && b && (a.t === 'card' || a.t === 'row' || a.t === 'columns') &&
          b.t === a.t && a.title === b.title && a.c.length <= b.c.length &&
          a.c.every((child, i) => child === b.c[i] || JSON.stringify(child) === JSON.stringify(b.c[i]))) {
        if (a.c.length < b.c.length) patches.push({ index, append: b.c.slice(a.c.length) });
        return;
      }
    }
    patches.push({ index, view });
  });
  return patches;
}
