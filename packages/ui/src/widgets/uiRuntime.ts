/**
 * Self-contained declarative UI runtime.
 *
 * `mountUi` intentionally references nothing from module scope (types are
 * erased), so its source can be serialized with `toString()` and evaluated
 * inside the offline widget iframe. Keep every helper, constant and style
 * rule inside the function body, and build all DOM through the standard
 * node APIs only. Theme values come from the host bridge variables
 * (`--bg`, `--surface`, `--accent`, ...) with literal fallbacks.
 */
import type { UiNode, FieldNode, ChartItem } from './protocol.ts';

export function mountUi(
  root: HTMLElement,
  node: UiNode,
  reply: (values: Record<string, unknown>) => void,
  initial?: Record<string, unknown>,
  readOnly?: boolean,
): ((children: UiNode[]) => void) | undefined {
  const css = `
.cu{font-family:var(--font-sans,system-ui,sans-serif);color:var(--text,#ebeae6);font-size:13px;line-height:1.5;display:flex;flex-direction:column;gap:12px;max-width:100%;}
.cu *{box-sizing:border-box;}
.cu [hidden]{display:none!important;}
.cu button,.cu input,.cu select,.cu output{font:inherit;}
.cu :focus-visible{outline:2px solid var(--accent,#95bcb6);outline-offset:1px;}
.cu-title{font-weight:600;font-size:13px;color:var(--text,#ebeae6);}
.cu-block{display:flex;flex-direction:column;gap:10px;min-width:0;}
.cu-row{display:flex;flex-wrap:wrap;gap:12px;min-width:0;}
.cu-row>*{flex:1 1 160px;min-width:0;}
.cu-columns{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(150px,100%),1fr));gap:12px;min-width:0;}
.cu-columns>*{min-width:0;}
.cu-card{border:1px solid var(--border,#252a30);border-radius:var(--radius,8px);background:var(--surface,#181b1e);padding:12px;display:flex;flex-direction:column;gap:10px;min-width:0;}
.cu-form{display:flex;flex-direction:column;gap:12px;min-width:0;}
.cu-btn{cursor:pointer;padding:6px 14px;background:var(--accent,#95bcb6);color:var(--bg,#0a0b0b);border:1px solid var(--accent,#95bcb6);border-radius:var(--radius,8px);font-weight:600;max-width:100%;}
.cu-btn:hover{opacity:.88;}
.cu-submit{align-self:flex-start;}
.cu-stat{display:flex;flex-direction:column;gap:2px;padding:10px 12px;border:1px solid var(--border,#252a30);border-radius:var(--radius,8px);background:var(--surface,#181b1e);min-width:0;}
.cu-stat-label{font-size:11px;letter-spacing:.04em;text-transform:uppercase;color:var(--text-muted,#a4abb3);}
.cu-stat-value{font-size:20px;font-weight:700;line-height:1.25;color:var(--text,#ebeae6);overflow-wrap:anywhere;}
.cu-stat--success .cu-stat-value{color:var(--ok,#8fc185);}
.cu-stat--danger .cu-stat-value{color:var(--danger,#e08686);}
.cu-stat--warn .cu-stat-value{color:var(--warn,#d4b475);}
.cu-chips{display:flex;flex-wrap:wrap;gap:6px;}
.cu-chip{display:inline-flex;align-items:center;padding:2px 10px;border:1px solid var(--border,#252a30);border-radius:999px;background:var(--surface,#181b1e);color:var(--text,#ebeae6);font-size:12px;max-width:100%;overflow-wrap:anywhere;}
.cu-steps{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px;}
.cu-step{display:flex;align-items:center;gap:8px;min-width:0;}
.cu-step-badge{flex:none;width:22px;height:22px;border-radius:50%;background:var(--accent,#95bcb6);color:var(--bg,#0a0b0b);font-size:12px;font-weight:700;display:inline-flex;align-items:center;justify-content:center;}
.cu-tablist{display:flex;flex-wrap:wrap;gap:4px;border-bottom:1px solid var(--border,#252a30);}
.cu-tab{cursor:pointer;padding:6px 12px;background:transparent;color:var(--text-muted,#a4abb3);border:1px solid transparent;border-bottom:0;border-radius:var(--radius,8px) var(--radius,8px) 0 0;font-weight:600;}
.cu-tab:hover{color:var(--text,#ebeae6);}
.cu-tab[aria-pressed="true"]{background:var(--surface,#181b1e);color:var(--text,#ebeae6);border-color:var(--border,#252a30);}
.cu-bars{display:flex;flex-direction:column;gap:8px;}
.cu-line-svg{display:block;width:100%;height:auto;}
.cu-line-line{fill:none;stroke:var(--accent,#95bcb6);stroke-width:2;}
.cu-donut-wrap{display:flex;align-items:center;gap:14px;flex-wrap:wrap;}
.cu-donut-svg{width:128px;height:128px;flex:none;max-width:100%;}
.cu-legend{display:flex;flex-direction:column;gap:5px;min-width:0;flex:1 1 140px;}
.cu-legend-item{display:flex;align-items:center;gap:7px;font-size:12px;min-width:0;}
.cu-swatch{flex:none;width:10px;height:10px;border-radius:3px;}
.cu-legend-value{font-family:var(--font-mono,ui-monospace,monospace);margin-left:auto;}
.cu-field{display:flex;flex-direction:column;gap:6px;min-width:0;}
.cu-label{font-size:12.5px;font-weight:600;color:var(--text,#ebeae6);}
.cu-field--required>.cu-label::after{content:"*";color:var(--danger,#e08686);margin-left:2px;}
.cu-control{width:100%;max-width:100%;padding:6px 8px;background:var(--bg,#0a0b0b);border:1px solid var(--border,#252a30);border-radius:var(--radius,8px);color:var(--text,#ebeae6);}
.cu-control:disabled{opacity:.55;cursor:not-allowed;}
.cu-control[aria-invalid="true"]{border-color:var(--danger,#e08686);}
.cu-field-value{font-family:var(--font-mono,ui-monospace,monospace);font-size:12px;color:var(--text-muted,#a4abb3);min-width:32px;text-align:right;}
.cu-check{width:16px;height:16px;flex:none;accent-color:var(--accent,#95bcb6);margin:0;}
.cu-range{width:100%;max-width:100%;accent-color:var(--accent,#95bcb6);background:transparent;border:0;padding:0;}
.cu-options{display:flex;flex-direction:column;gap:6px;}
.cu-option{display:flex;align-items:center;gap:7px;cursor:pointer;font-weight:400;}
.cu-segmented{display:flex;flex-direction:row;flex-wrap:wrap;gap:6px;}
.cu-seg{position:relative;display:inline-flex;cursor:pointer;}
.cu-seg-input{position:absolute;opacity:0;width:14px;height:14px;margin:0;}
.cu-seg-text{display:inline-flex;align-items:center;padding:5px 12px;border:1px solid var(--border,#252a30);border-radius:999px;background:var(--surface,#181b1e);color:var(--text-muted,#a4abb3);font-size:12.5px;}
.cu-seg input:checked+.cu-seg-text{background:var(--accent,#95bcb6);color:var(--bg,#0a0b0b);border-color:var(--accent,#95bcb6);font-weight:600;}
.cu-seg input:focus-visible+.cu-seg-text{outline:2px solid var(--accent,#95bcb6);outline-offset:1px;}
.cu-seg input:disabled+.cu-seg-text{opacity:.55;cursor:not-allowed;}
.cu {overflow-wrap:anywhere}
.cu progress{width:100%;accent-color:var(--accent)}
`;
  function element<K extends keyof HTMLElementTagNameMap>(tag: K, cls = '', text?: string | number) {
    const el = document.createElement(tag);
    if (cls) el.className = 'cu-' + cls;
    if (text !== undefined) el.textContent = String(text);
    return el;
  }

  const fields = new Map<string, () => unknown>();
  function field(f: FieldNode) {
    const group = element('div', f.required ? 'field cu-field--required' : 'field');
    const id = 'field-' + fields.size;
    const label = element('label', 'label', f.label);
    label.htmlFor = id;
    label.id = id + '-label';
    group.append(label);
    const value = initial && Object.hasOwn(initial, f.name) ? initial[f.name] : f.initial;
    const setup = (input: HTMLInputElement | HTMLSelectElement) => {
      input.id = id;
      input.required = !!f.required;
      input.disabled = !!readOnly;
    };
    if (f.type === 'checks' || f.type === 'radio' || f.type === 'segmented') {
      const multi = f.type === 'checks';
      const segmented = f.type === 'segmented';
      const options = element('div', segmented ? 'segmented' : 'options');
      options.setAttribute('role', 'group');
      options.setAttribute('aria-labelledby', label.id);
      const inputs = f.options!.map((item, index) => {
        const option = element('label', segmented ? 'seg' : 'option');
        const input = element('input', segmented ? 'seg-input' : 'check');
        setup(input);
        input.type = multi ? 'checkbox' : 'radio';
        input.id = index ? id + '-' + index : id;
        input.name = id;
        input.value = item;
        input.checked = multi ? Array.isArray(value) && value.includes(item) : value === item;
        option.append(input, element('span', segmented ? 'seg-text' : '', item));
        options.append(option);
        return input;
      });
      const selected = () => inputs.filter(i => i.checked).map(i => i.value);
      if (multi && f.required) {
        const update = () => {
          const empty = !selected().length;
          inputs.forEach(i => { i.required = empty; });
        };
        options.onchange = update;
        update();
      }
      fields.set(f.name, multi ? selected : () => selected()[0] ?? null);
      group.append(options);
    } else if (f.type === 'select') {
      const select = element('select', 'control');
      setup(select);
      select.add(new Option('Выберите вариант', ''));
      for (const item of f.options!) select.add(new Option(item, item));
      if (typeof value === 'string') select.value = value;
      fields.set(f.name, () => select.value);
      group.append(select);
    } else {
      const input = element('input', 'control');
      setup(input);
      group.append(input);
      if (f.type === 'switch') {
        input.type = 'checkbox';
        input.className = 'cu-check';
        input.checked = value === true;
        fields.set(f.name, () => input.checked);
      } else {
        input.type = f.type === 'slider' ? 'range' : f.type;
        for (const key of ['min', 'max', 'step'] as const) {
          if (f[key] !== undefined) input[key] = String(f[key]);
        }
        if (f.type === 'number' && !f.step) input.step = 'any';
        if (value != null) input.value = String(value);
        if (f.type === 'slider') {
          input.className = 'cu-range';
          const out = element('output', 'field-value', input.value);
          input.oninput = () => { out.value = input.value; };
          group.append(out);
        }
        fields.set(f.name, () => f.type === 'text' ? input.value : input.value === '' ? null : input.valueAsNumber);
      }
    }
    return group;
  }

  function chart(type: 'line' | 'donut' | 'bars', items: ChartItem[]) {
    const box = element('div', type === 'donut' ? 'donut-wrap' : 'block');
    const legend = element('div', 'legend');
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('class', 'cu-' + type + '-svg');
    const values = items.map(i => i.value);
    const max = Math.max(...values);
    const min = Math.min(...values);
    const total = values.reduce((a, b) => a + b, 0);
    let offset = 0;
    const points: string[] = [];
    if (type !== 'bars') box.append(svg);
    svg.setAttribute('viewBox', type === 'line' ? '0 0 320 100' : '0 0 40 40');
    items.forEach(({ label, value }, i) => {
      const row = element('div', 'legend-item');
      if (type === 'donut') {
        const color = 'hsl(' + i * 137.5 + ' 55% 55%)';
        const dot = element('span', 'swatch');
        dot.style.background = color;
        row.append(dot);
        const arc = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
        const size = value / total * 100;
        const attrs = {cx:20, cy:20, r:16, fill:'none', stroke:color, pathLength:100,
          'stroke-width':6, 'stroke-dasharray':size + ' 100', 'stroke-dashoffset':-offset};
        for (const [key, val] of Object.entries(attrs)) arc.setAttribute(key, String(val));
        svg.append(arc);
        offset += size;
      } else if (type === 'line') {
        const x = items.length === 1 ? 160 : 5 + i * 310 / (items.length - 1);
        const y = max === min ? 50 : 95 - (value - min) / (max - min) * 90;
        points.push(x + ',' + y);
        const dot = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
        dot.setAttribute('cx', String(x));
        dot.setAttribute('cy', String(y));
        dot.setAttribute('r', '3');
        dot.setAttribute('fill', 'var(--accent)');
        svg.append(dot);
      }
      row.append(element('span', '', label));
      if (type === 'bars') {
        const bar = element('progress');
        bar.max = max || 1;
        bar.value = value;
        bar.setAttribute('aria-label', label);
        row.append(bar);
      }
      row.append(element('span', 'legend-value', value));
      legend.append(row);
    });
    if (type === 'line') {
      const line = document.createElementNS('http://www.w3.org/2000/svg', 'polyline');
      line.setAttribute('points', points.join(' '));
      line.setAttribute('class', 'cu-line-line');
      svg.append(line);
    }
    box.append(legend);
    return box;
  }

  function render(n: UiNode): HTMLElement {
    const box = element('div', 'block');
    if ('title' in n && n.title) box.append(element('strong', 'title', n.title));
    switch (n.t) {
      case 'field': return field(n);
      case 'line': case 'bars': case 'donut': return chart(n.t, n.items);
      case 'stat':
        box.className = 'cu-stat cu-stat--' + (n.tone ?? 'default');
        box.append(element('span', 'stat-label', n.label), element('strong', 'stat-value', n.value));
        break;
      case 'steps':
        return steps(n.items);
      case 'chips':
        box.className = 'cu-chips';
        box.append(...n.items.map(item => element('span', 'chip', item)));
        break;
      case 'button': {
        const button = element('button', 'btn', n.label);
        button.type = 'button';
        button.disabled = !!readOnly;
        button.onclick = () => reply({value: n.value});
        return button;
      }
      case 'tabs': {
        const bar = element('div', 'tablist');
        box.append(bar);
        const panels = n.c.map(card => render({...card, title: undefined}));
        const buttons = n.c.map(card => element('button', 'tab', card.title));
        function select(index: number) {
          panels.forEach((panel, i) => {
            panel.hidden = i !== index;
            buttons[i].setAttribute('aria-pressed', String(i === index));
          });
        }
        buttons.forEach((button, i) => {
          button.type = 'button';
          button.onclick = () => select(i);
          panels[i].addEventListener('invalid', () => select(i), true);
        });
        bar.append(...buttons);
        box.append(...panels);
        select(0);
        break;
      }
      case 'form': {
        const form = element('form', 'form');
        form.append(...n.c.map(render));
        if (!readOnly) {
          const submit = element('button', 'btn cu-submit', 'Отправить');
          submit.type = 'button';
          submit.onclick = () => {
            for (const control of form.querySelectorAll('input, select')) {
              if (!(control as HTMLInputElement | HTMLSelectElement).reportValidity()) return;
            }
            reply(Object.fromEntries(Array.from(fields, ([key, get]) => [key, get()])));
          };
          form.onkeydown = event => {
            if (event.key === 'Enter' && !event.isComposing && event.target instanceof HTMLInputElement) {
              event.preventDefault();
              submit.click();
            }
          };
          form.append(submit);
        }
        box.append(form);
        break;
      }
      case 'card': case 'row': case 'columns': {
        const container = element('div', n.t);
        container.append(...n.c.map(render));
        box.append(container);
        break;
      }
    }
    return box;
  }

  function steps(items: string[]) {
    const list = element('ol', 'steps');
    items.forEach((item, i) => {
      const li = element('li', 'step');
      li.append(element('span', 'step-badge', i + 1), element('span', '', item));
      list.append(li);
    });
    return list;
  }

  root.className = 'cu';
  if (!document.getElementById('ui-styles')) {
    const style = element('style', '', css);
    style.id = 'ui-styles';
    document.head.append(style);
  }
  const tree = render(node);
  root.replaceChildren(tree);
  if (node.t === 'card' || node.t === 'row' || node.t === 'columns') {
    const container = tree.lastElementChild!;
    return children => container.append(...children.map(render));
  }
}
