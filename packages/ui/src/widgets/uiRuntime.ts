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
.cu-card .cu-stat{background:transparent;border:0;padding:2px 0;}
.cu-card>.cu-stat+.cu-stat{border-top:1px solid var(--border);border-radius:0;padding-top:10px;}
.cu-card .cu-row>.cu-stat{flex:1 1 110px;}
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
.cu-chart{--cu-c1:var(--accent,#5ea8a0);--cu-c2:var(--chart-2,#d29a44);--cu-c3:var(--chart-3,#7d9ec9);--cu-c4:var(--chart-4,#c66f8d);--cu-c5:var(--chart-5,#8d80c9);--cu-c6:var(--chart-6,#7fae5e);--cu-c7:var(--chart-7,#cd7252);--cu-c8:var(--chart-8,#4fa3ad);display:flex;flex-direction:column;gap:8px;min-width:0;}
.cu-line-wrap{position:relative;min-width:0;width:100%;max-width:560px;margin-inline:auto;}
.cu-line-svg{display:block;width:100%;height:auto;overflow:visible;}
.cu-line-grid{stroke:var(--border,#252a30);stroke-width:1;}
.cu-axis{fill:var(--text-muted,#a4abb3);font-size:10px;font-family:var(--font-sans,system-ui,sans-serif);}
.cu-line-area{fill:var(--cu-c1);opacity:.14;}
.cu-line-line{fill:none;stroke:var(--cu-c1);stroke-width:2.5;stroke-linecap:round;stroke-linejoin:round;}
.cu-line-dot{fill:var(--cu-c1);stroke:var(--surface,#181b1e);stroke-width:1.5;}
.cu-point{position:absolute;width:28px;height:28px;margin:-14px 0 0 -14px;padding:0;border:0;border-radius:50%;background:transparent;cursor:pointer;}
.cu-point-tip{position:absolute;left:50%;bottom:100%;transform:translateX(-50%);background:var(--surface,#181b1e);color:var(--text,#ebeae6);border:1px solid var(--border,#252a30);border-radius:6px;padding:2px 7px;font-size:11.5px;font-weight:600;line-height:1.4;width:max-content;max-width:min(220px,80vw);pointer-events:none;opacity:0;}
.cu-point:hover,.cu-point:focus{z-index:1;}
.cu-point:hover .cu-point-tip,.cu-point:focus .cu-point-tip{opacity:1;}
.cu-bars{display:flex;flex-direction:column;gap:6px;min-width:0;}
.cu-bar{display:grid;grid-template-columns:minmax(56px,120px) 1fr auto;align-items:center;gap:8px;min-width:0;font-size:12px;}
.cu-bar-label{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;}
.cu-bar-track{height:10px;background:var(--border,#252a30);background:color-mix(in srgb,var(--text,#ebeae6) 12%,transparent);border-radius:999px;overflow:hidden;min-width:24px;}
.cu-bar-fill{height:100%;border-radius:inherit;}
.cu-bar-value{font-family:var(--font-mono,ui-monospace,monospace);font-size:12px;white-space:nowrap;font-variant-numeric:tabular-nums;}
.cu-donut-wrap{display:flex;justify-content:center;align-items:center;gap:16px;flex-wrap:wrap;min-width:0;}
.cu-donut-box{position:relative;width:132px;height:132px;flex:none;max-width:100%;}
.cu-donut-svg{display:block;width:100%;height:100%;transform:rotate(-90deg);}
.cu-donut-center{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;text-align:center;padding:0 24px;pointer-events:none;}
.cu-donut-total{font-size:16px;font-weight:700;line-height:1.25;overflow-wrap:anywhere;font-variant-numeric:tabular-nums;}
.cu-donut-unit{font-size:11px;color:var(--text-muted,#a4abb3);overflow-wrap:anywhere;}
.cu-legend{display:flex;flex-direction:column;gap:5px;min-width:0;flex:1 1 160px;}
.cu-legend-item{display:flex;align-items:center;gap:7px;font-size:12px;min-width:0;}
.cu-swatch{flex:none;width:10px;height:10px;border-radius:3px;}
.cu-legend-value{font-family:var(--font-mono,ui-monospace,monospace);margin-left:auto;white-space:nowrap;font-variant-numeric:tabular-nums;}
.cu-legend-pct{color:var(--text-muted,#a4abb3);white-space:nowrap;font-variant-numeric:tabular-nums;}
.cu-field{display:flex;flex-direction:column;gap:6px;min-width:0;}
.cu-label{font-size:12.5px;font-weight:600;color:var(--text,#ebeae6);}
.cu-field--required>.cu-label::after{content:"*";color:var(--danger,#e08686);margin-left:2px;}
.cu-control{width:100%;max-width:100%;padding:6px 8px;background:var(--bg,#0a0b0b);border:1px solid var(--border,#252a30);border-radius:var(--radius,8px);color:var(--text,#ebeae6);}
.cu-control:disabled{opacity:.55;cursor:not-allowed;}
.cu-control[aria-invalid="true"]{border-color:var(--danger,#e08686);}
.cu-control[type="number"]{font-family:var(--font-mono,ui-monospace,monospace);font-variant-numeric:tabular-nums;}
.cu-field-value{font-family:var(--font-mono,ui-monospace,monospace);font-size:12px;font-variant-numeric:tabular-nums;color:var(--text,#ebeae6);min-width:40px;padding:2px 6px;border:1px solid var(--border,#252a30);border-radius:var(--radius,8px);background:var(--surface,#181b1e);text-align:center;}
.cu-check{width:16px;height:16px;flex:none;accent-color:var(--accent,#95bcb6);margin:0;cursor:pointer;}
.cu-switch-row{display:flex;align-items:center;gap:8px;min-width:0;}
.cu-field--required .cu-switch-row .cu-label::after{content:"*";color:var(--danger,#e08686);margin-left:2px;}
.cu-switch-row .cu-label{cursor:pointer;min-width:0;}
.cu-switch{position:relative;padding:0;flex:none;width:36px;height:20px;margin:0;appearance:none;-webkit-appearance:none;background:var(--border,#252a30);border:1px solid var(--border,#252a30);border-radius:999px;cursor:pointer;transition:background .15s ease,border-color .15s ease;}
.cu-switch::after{content:"";position:absolute;top:2px;left:2px;width:14px;height:14px;border-radius:50%;background:var(--text,#ebeae6);transition:transform .15s ease,background .15s ease;}
.cu-switch:checked{background:var(--accent,#95bcb6);border-color:var(--accent,#95bcb6);}
.cu-switch:checked::after{transform:translateX(16px);background:var(--bg,#0a0b0b);}
.cu-switch:focus-visible{outline:2px solid var(--accent,#95bcb6);outline-offset:2px;}
.cu-switch:disabled{opacity:.55;cursor:not-allowed;}
.cu-switch-state{margin-left:auto;flex:none;font-size:12px;color:var(--text-muted,#a4abb3);}
.cu-range-wrap{display:flex;align-items:center;gap:8px;min-width:0;}
.cu-range{flex:1 1 auto;min-width:0;width:auto;max-width:100%;height:20px;margin:0;appearance:none;-webkit-appearance:none;background:transparent;border:0;padding:0;cursor:pointer;--cu-fill:50%;}
.cu-range::-webkit-slider-runnable-track{height:4px;border-radius:999px;background:linear-gradient(to right,var(--accent,#95bcb6) 0,var(--accent,#95bcb6) var(--cu-fill,50%),var(--border,#252a30) var(--cu-fill,50%));}
.cu-range::-webkit-slider-thumb{-webkit-appearance:none;appearance:none;width:16px;height:16px;margin-top:-6px;border-radius:50%;background:var(--text,#ebeae6);border:2px solid var(--accent,#95bcb6);}
.cu-range::-moz-range-track{height:4px;border-radius:999px;background:var(--border,#252a30);}
.cu-range::-moz-range-progress{height:4px;border-radius:999px 0 0 999px;background:var(--accent,#95bcb6);}
.cu-range::-moz-range-thumb{width:12px;height:12px;border-radius:50%;background:var(--text,#ebeae6);border:2px solid var(--accent,#95bcb6);}
.cu-range:focus-visible{outline:2px solid var(--accent,#95bcb6);outline-offset:2px;border-radius:999px;}
.cu-range:disabled{opacity:.55;cursor:not-allowed;}
.cu-options{display:flex;flex-direction:column;gap:6px;}
.cu-option{display:flex;align-items:center;gap:7px;cursor:pointer;font-weight:400;}
.cu-segmented{align-self:flex-start;display:inline-flex;flex-direction:row;flex-wrap:wrap;gap:2px;padding:2px;max-width:100%;border:1px solid var(--border,#252a30);border-radius:999px;background:var(--bg,#0a0b0b);}
.cu-seg{position:relative;display:inline-flex;min-width:0;cursor:pointer;}
.cu-seg-input{position:absolute;inset:0;width:100%;height:100%;opacity:0;margin:0;cursor:pointer;}
.cu-seg-text{display:inline-flex;align-items:center;justify-content:center;padding:4px 10px;border:1px solid transparent;border-radius:999px;background:transparent;color:var(--text-muted,#a4abb3);font-size:12.5px;line-height:1.3;max-width:100%;overflow-wrap:anywhere;}
.cu-seg input:not(:checked):not(:disabled):hover+.cu-seg-text{color:var(--text,#ebeae6);}
.cu-seg input:checked+.cu-seg-text{background:var(--accent,#95bcb6);color:var(--bg,#0a0b0b);border-color:var(--accent,#95bcb6);font-weight:600;}
.cu-seg input:focus-visible+.cu-seg-text{outline:2px solid var(--accent,#95bcb6);outline-offset:1px;}
.cu-seg input:disabled{cursor:not-allowed;}
.cu-seg input:disabled+.cu-seg-text{opacity:.55;cursor:not-allowed;}
@media (prefers-reduced-motion:reduce){.cu-switch,.cu-switch::after{transition:none;}}
.cu {overflow-wrap:anywhere}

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
    if (f.type !== 'switch') group.append(label);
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
      if (f.type !== 'switch' && f.type !== 'slider') group.append(input);
      if (f.type === 'switch') {
        input.type = 'checkbox';
        input.className = 'cu-switch';
        input.setAttribute('role', 'switch');
        input.checked = value === true;
        const row = element('div', 'switch-row');
        const state = element('span', 'switch-state', input.checked ? 'Вкл' : 'Выкл');
        state.setAttribute('aria-hidden', 'true');
        const syncSwitch = () => {
          input.setAttribute('aria-checked', String(input.checked));
          state.textContent = input.checked ? 'Вкл' : 'Выкл';
        };
        input.onchange = syncSwitch;
        syncSwitch();
        row.append(input, label, state);
        group.append(row);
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
          const wrap = element('div', 'range-wrap');
          const out = element('output', 'field-value', input.value);
          out.setAttribute('for', id);
          out.setAttribute('aria-hidden', 'true');
          const syncRange = () => {
            const min = Number(input.min || 0);
            const max = Number(input.max || 100);
            const current = Number(input.value);
            const pct = max > min && Number.isFinite(current)
              ? Math.min(100, Math.max(0, (current - min) / (max - min) * 100))
              : 0;
            input.style.setProperty('--cu-fill', pct + '%');
            out.value = input.value;
          };
          input.oninput = syncRange;
          syncRange();
          wrap.append(input, out);
          group.append(wrap);
        }
        fields.set(f.name, () => f.type === 'text' ? input.value : input.value === '' ? null : input.valueAsNumber);
      }
    }
    return group;
  }

  function chart(type: 'line' | 'donut' | 'bars', items: ChartItem[], unit?: string) {
    const NS = 'http://www.w3.org/2000/svg';
    const fmt = new Intl.NumberFormat('ru-RU', {maximumSignificantDigits: 12});
    const fmtAxis = new Intl.NumberFormat('ru-RU', {notation: 'compact', maximumFractionDigits: 1});
    const fmtPct = new Intl.NumberFormat('ru-RU', {style: 'percent', maximumFractionDigits: 1});
    const palette = Array.from({length: 8}, (_, i) => 'var(--cu-c' + (i + 1) + ')');
    const text = (value: number) => fmt.format(value) + (unit ? ' ' + unit : '');
    const svgEl = (tag: string, attrs: Record<string, string | number>) => {
      const el = document.createElementNS(NS, tag);
      for (const [key, val] of Object.entries(attrs)) el.setAttribute(key, String(val));
      return el;
    };
    const box = element('div', 'chart');
    const values = items.map(i => i.value);
    const max = Math.max(...values);
    const min = Math.min(...values);
    const total = values.reduce((a, b) => a + b, 0);
    if (type === 'bars') {
      const rows = element('div', 'bars');
      items.forEach(({label, value}, i) => {
        const row = element('div', 'bar');
        // Older messages often repeat the value and unit after a middle dot.
        const suffix = /^(.+?)\s+·\s+([\d\s]+(?:[.,]\d+)?)\s*([^\d]*)$/.exec(label);
        const repeated = suffix && Number(suffix[2].replace(/\s/g, '').replace(',', '.')) === value;
        const name = element('span', 'bar-label', repeated ? suffix[1] : label);
        const amount = repeated && !unit ? label.slice(label.lastIndexOf('·') + 1).trim() : text(value);
        name.title = label;
        const track = element('div', 'bar-track');
        track.setAttribute('role', 'progressbar');
        track.setAttribute('aria-label', name.textContent!);
        track.setAttribute('aria-valuemin', '0');
        track.setAttribute('aria-valuemax', String(max || 1));
        track.setAttribute('aria-valuenow', String(value));
        track.setAttribute('aria-valuetext', amount);
        const fill = element('div', 'bar-fill');
        fill.style.width = (max > 0 ? value / max * 100 : 0) + '%';
        fill.style.background = palette[i % palette.length];
        track.append(fill);
        row.append(name, track, element('span', 'bar-value', amount));
        rows.append(row);
      });
      box.append(rows);
      return box;
    }
    const svg = svgEl('svg', {'aria-hidden': 'true', 'class': 'cu-' + type + '-svg'});
    if (type === 'donut') {
      svg.setAttribute('viewBox', '0 0 40 40');
      const wrap = element('div', 'donut-wrap');
      const donutBox = element('div', 'donut-box');
      const legend = element('div', 'legend');
      let offset = 0;
      items.forEach(({label, value}, i) => {
        const color = palette[i % palette.length];
        const size = total > 0 ? value / total * 100 : 0;
        svg.append(svgEl('circle', {cx: 20, cy: 20, r: 16, fill: 'none', stroke: color, pathLength: 100,
          'stroke-width': 6, 'stroke-dasharray': size + ' 100', 'stroke-dashoffset': -offset}));
        offset += size;
        const row = element('div', 'legend-item');
        const dot = element('span', 'swatch');
        dot.style.background = color;
        const percent = fmtPct.format(value / total);
        const category = label.replace(/\s+·\s+([\d.,]+)\s*%$/, (suffix, digits: string) =>
          Number(digits.replace(',', '.')) === Number(percent.replace(/[^\d,]/g, '').replace(',', '.')) ? '' : suffix);
        row.append(dot, element('span', '', category), element('span', 'legend-value', text(value)),
          element('span', 'legend-pct', percent));
        legend.append(row);
      });
      const center = element('div', 'donut-center');
      center.append(element('span', 'donut-total', fmt.format(total)));
      if (unit) center.append(element('span', 'donut-unit', unit));
      donutBox.append(svg, center);
      wrap.append(donutBox, legend);
      box.append(wrap);
      return box;
    }
    const W = 360, H = 170, padL = 46, padR = 10, padT = 12, padB = 26;
    const span = max - min;
    const pad = span ? span * .08 : Math.abs(max) * .1 || 1;
    const lo = min - pad, hi = max + pad;
    const x = (i: number) => items.length === 1 ? padL + (W - padL - padR) / 2 : padL + i * (W - padL - padR) / (items.length - 1);
    const y = (value: number) => padT + (1 - (value - lo) / (hi - lo)) * (H - padT - padB);
    const wrap = element('div', 'line-wrap');
    svg.setAttribute('viewBox', '0 0 ' + W + ' ' + H);
    for (const tick of [hi, (lo + hi) / 2, lo]) {
      const yy = y(tick);
      svg.append(svgEl('line', {x1: padL, x2: W - padR, y1: yy, y2: yy, 'class': 'cu-line-grid'}));
      const label = svgEl('text', {x: padL - 6, y: yy + 3, 'text-anchor': 'end', 'class': 'cu-axis'});
      label.textContent = fmtAxis.format(tick);
      svg.append(label);
    }
    const longest = Math.max(...items.map(item => item.label.length));
    const ticks = Math.min(items.length, longest <= 3 ? 7 : longest <= 10 ? 4 : 2);
    for (let tick = 0; tick < ticks; tick++) {
      const i = Math.round(tick * (items.length - 1) / Math.max(ticks - 1, 1));
      const label = items[i].label;
      const anchor = i === 0 ? 'start' : i === items.length - 1 ? 'end' : 'middle';
      const textEl = svgEl('text', {x: x(i), y: H - 8, 'text-anchor': anchor, 'class': 'cu-axis'});
      textEl.textContent = label.length > 20 ? label.slice(0, 19) + '…' : label;
      svg.append(textEl);
    }
    const points = items.map(({value}, i) => x(i) + ',' + y(value));
    const baseline = y(lo);
    svg.append(svgEl('polygon', {points: points.join(' ') + ' ' + x(items.length - 1) + ',' + baseline + ' ' + x(0) + ',' + baseline, 'class': 'cu-line-area'}));
    svg.append(svgEl('polyline', {points: points.join(' '), 'class': 'cu-line-line'}));
    items.forEach(({value}, i) => svg.append(svgEl('circle', {cx: x(i), cy: y(value), r: 3.5, 'class': 'cu-line-dot'})));
    wrap.append(svg);
    items.forEach(({label, value}, i) => {
      const point = element('button', 'point');
      point.type = 'button';
      point.style.left = x(i) / W * 100 + '%';
      point.style.top = y(value) / H * 100 + '%';
      point.setAttribute('aria-label', label + ': ' + text(value));
      const tip = element('span', 'point-tip', label + ': ' + text(value));
      tip.style.transform = 'translateX(-' + (x(i) / W * 100) + '%)';
      if (y(value) < 50) {
        tip.style.top = '100%';
        tip.style.bottom = 'auto';
      }
      point.append(tip);
      wrap.append(point);
    });
    box.append(wrap);
    return box;
  }

  function render(n: UiNode): HTMLElement {
    const box = element('div', 'block');
    if ('title' in n && n.title) box.append(element('strong', 'title', n.title));
    switch (n.t) {
      case 'field': return field(n);
      case 'line': case 'bars': case 'donut': box.append(chart(n.t, n.items, n.unit)); break;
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
