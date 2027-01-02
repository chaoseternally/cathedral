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
  numbers: ReturnType<typeof import('./uiNumbers').uiNumbers>,
  reply: (values: Record<string, unknown>) => void,
  initial: Record<string, unknown> | undefined,
  readOnly: boolean | undefined,
  draft: ((values: Record<string, unknown>) => void) | undefined,
  labels: Record<string, string>,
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
.cu-control[type="number"]{font-family:var(--font-mono,ui-monospace,monospace);font-variant-numeric:tabular-nums;-moz-appearance:textfield;appearance:textfield;}
.cu-control[type="number"]::-webkit-inner-spin-button,.cu-control[type="number"]::-webkit-outer-spin-button{-webkit-appearance:none;margin:0;}
select.cu-control{appearance:none;-webkit-appearance:none;padding-right:28px;background-image:url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12' fill='none'%3E%3Cpath d='M3 4.5L6 7.5L9 4.5' stroke='%238b95a1' stroke-width='1.5' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");background-repeat:no-repeat;background-position:right 9px center;cursor:pointer;}
.cu-field-value{font-family:var(--font-mono,ui-monospace,monospace);font-size:12px;font-variant-numeric:tabular-nums;color:var(--text,#ebeae6);min-width:40px;padding:2px 6px;border:1px solid var(--border,#252a30);border-radius:var(--radius,8px);background:var(--surface,#181b1e);text-align:center;}
.cu-check{position:relative;appearance:none;-webkit-appearance:none;width:16px;height:16px;flex:none;margin:0;border:1px solid var(--border,#252a30);background:var(--bg,#0a0b0b);cursor:pointer;transition:background .12s ease,border-color .12s ease;}
.cu-check[type="checkbox"]{border-radius:4px;}
.cu-check[type="radio"]{border-radius:50%;}
.cu-check:hover:not(:disabled){border-color:var(--accent,#95bcb6);}
.cu-check:checked{background:var(--accent,#95bcb6);border-color:var(--accent,#95bcb6);}
.cu-check[type="checkbox"]:checked::after{content:"";position:absolute;left:4.5px;top:1.5px;width:4.5px;height:8px;border:solid var(--bg,#0a0b0b);border-width:0 2px 2px 0;transform:rotate(45deg);}
.cu-check[type="radio"]:checked::after{content:"";position:absolute;inset:4px;border-radius:50%;background:var(--bg,#0a0b0b);}
.cu-check:disabled{opacity:.55;cursor:not-allowed;}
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
.cu{overflow-wrap:anywhere;container-type:inline-size;min-width:0;}
.cu-spark{display:block;width:100%;max-width:220px;color:var(--accent)}
.cu-scroll{overflow:auto;max-width:100%;max-height:360px}
.cu-scroll th{position:sticky;top:0;background:var(--surface)}
.cu-scroll td,.cu-scroll th{min-width:6em;white-space:pre-wrap;font-variant-numeric:tabular-nums}
.cu-sort{padding:0;border:0;background:none;color:inherit;text-align:start;width:100%}
.cu-sort::after{content:" ↕";color:var(--text-muted)}
[aria-sort=ascending] .cu-sort::after{content:" ↑";color:var(--accent)}
[aria-sort=descending] .cu-sort::after{content:" ↓";color:var(--accent)}
.cu-events{list-style:none;margin:0;padding:0 0 0 6px}
.cu-events li{position:relative;display:flex;gap:4px 12px;flex-wrap:wrap;padding:0 0 12px 14px;border-left:1px solid var(--border)}
.cu-events li::before{content:"";position:absolute;top:6px;left:-4px;width:7px;height:7px;background:var(--accent);border-radius:50%}
.cu-events li:last-child{border-color:transparent;padding-bottom:0}
.cu-events span{flex:1 1 120px}
.cu-events time{color:var(--text-muted);font-variant-numeric:tabular-nums}
.cu-alert{padding:10px 12px;background:var(--surface);border-inline-start:3px solid var(--tone);white-space:pre-wrap}
.cu-alert strong{color:var(--tone)}
.cu-meter{width:100%;height:5px;appearance:none;border:0;border-radius:4px;background:var(--border);overflow:hidden;accent-color:var(--accent);}
.cu-meter::-webkit-progress-bar{background:var(--border);}
.cu-meter::-webkit-progress-value{background:var(--accent);}
.cu-meter::-moz-progress-bar{background:var(--accent);}
.cu-chart-tip{padding:4px 6px;font-size:12px;text-align:center;font-variant-numeric:tabular-nums;color:var(--text);background:var(--surface);border-radius:5px;}
.cu-chart-tip:empty{display:none}
.cu-legend-item,.cu-bar,.cu-donut-svg circle{cursor:help}
.cu-bar-value,.cu-legend-value,.cu-legend-pct{white-space:normal;min-width:0}
.cu-control,.cu-range,.cu-segmented,.cu-btn,.cu-label{min-width:0;max-width:100%}
@container (max-width:360px){
  .cu-columns{grid-template-columns:minmax(0,1fr)}
  .cu-bar{grid-template-columns:minmax(0,1fr) minmax(0,auto);gap:4px}
  .cu-bar-track{grid-row:2;grid-column:1/-1;min-width:0}
  .cu-bar-label{white-space:normal}
  .cu-legend-item{flex-wrap:wrap;gap:4px}
  .cu-segmented{border-radius:8px}
  .cu-axis{font-size:13px}
}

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
      select.add(new Option(labels.choose, ''));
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
        const state = element('span', 'switch-state', input.checked ? labels.on : labels.off);
        state.setAttribute('aria-hidden', 'true');
        const syncSwitch = () => {
          input.setAttribute('aria-checked', String(input.checked));
          state.textContent = input.checked ? labels.on : labels.off;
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
            out.value = numbers.format(input.valueAsNumber);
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

    const fmtAxis = new Intl.NumberFormat(document.documentElement.lang, {notation: 'compact', maximumFractionDigits: 1});
    // Keep the theme palette for small charts. Spread larger sets around
    // the hue wheel in golden-angle order so neighbours stay distinct.
    const colorAt = (i: number) => items.length <= 8
      ? 'var(--cu-c' + (i + 1) + ')'
      : 'hsl(' + Math.round((172 + i * 137.508) % 360) + ', 53%, ' + (i % 2 ? 56 : 44) + '%)';
    const text = (value: number) => numbers.format(value, unit);
    const svgEl = (tag: string, attrs: Record<string, string | number>) => {
      const el = document.createElementNS(NS, tag);
      for (const [key, val] of Object.entries(attrs)) el.setAttribute(key, String(val));
      return el;
    };
    const box = element('div', 'chart');
    const tip = element('div', 'chart-tip');
    function describe(target: Element, detail: string) {
      target.setAttribute('aria-label', detail);
      for (const event of ['pointerenter', 'focus', 'click']) {
        target.addEventListener(event, () => { tip.textContent = detail; });
      }
      for (const event of ['pointerleave', 'blur']) {
        target.addEventListener(event, () => { if (tip.textContent === detail) tip.textContent = ''; });
      }
    }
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
        fill.style.background = colorAt(i);
        track.append(fill);
        row.append(name, track, element('span', 'bar-value', amount));
        row.tabIndex = 0;
        describe(row, name.textContent + ' — ' + amount);
        rows.append(row);
      });
      box.append(rows, tip);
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
        const color = colorAt(i);
        const size = total > 0 ? value / total * 100 : 0;
        svg.append(svgEl('circle', {cx: 20, cy: 20, r: 16, fill: 'none', stroke: color, pathLength: 100,
          'stroke-width': 6, 'stroke-dasharray': size + ' 100', 'stroke-dashoffset': -offset}));
        offset += size;
        const row = element('div', 'legend-item');
        const dot = element('span', 'swatch');
        dot.style.background = color;
        const share = numbers.donutShare(value, total, unit);
        const amount = text(value);
        const category = label.replace(/\s+·\s+([\d.,]+)\s*%$/, (suffix, digits: string) =>
          Number(digits.replace(',', '.')) === (share ? Number(share.replace(/[^\d,]/g, '').replace(',', '.')) : value)
            ? '' : suffix);
        row.append(dot, element('span', '', category), element('span', 'legend-value', amount));
        if (share) row.append(element('span', 'legend-pct', share));
        row.tabIndex = 0;
        const detail = category + ' — ' + amount + (share ? ' (' + share + ')' : '');
        describe(row, detail);
        describe(svg.lastElementChild!, detail);
        legend.append(row);
      });
      const center = element('div', 'donut-center');
      center.append(element('span', 'donut-total', text(total)));

      donutBox.append(svg, center);
      wrap.append(donutBox, legend);
      box.append(wrap, tip);
      return box;
    }
    const W = 360, H = 170, padL = 46, padR = 10, padT = 12, padB = 26;
    const axis = numbers.ticks(min, max);
    const lo = axis[0], hi = axis[axis.length - 1];
    const x = (i: number) => items.length === 1 ? padL + (W - padL - padR) / 2 : padL + i * (W - padL - padR) / (items.length - 1);
    const y = (value: number) => padT + (1 - (value - lo) / (hi - lo)) * (H - padT - padB);
    const wrap = element('div', 'line-wrap');
    svg.setAttribute('viewBox', '0 0 ' + W + ' ' + H);
    for (const tick of axis) {
      const yy = y(tick);
      svg.append(svgEl('line', {x1: padL, x2: W - padR, y1: yy, y2: yy, 'class': 'cu-line-grid'}));
      const label = svgEl('text', {x: padL - 6, y: yy + 3, 'text-anchor': 'end', 'class': 'cu-axis'});
      const full = numbers.format(tick);
      label.textContent = full.length <= 6 ? full : fmtAxis.format(tick);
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

  function meter(label: string, value: number, max: number) {
    const bar = element('progress', 'meter');
    bar.max = max;
    bar.value = value;
    bar.setAttribute('aria-label', label);
    return bar;
  }

  function sparkline(values: number[], unit?: string) {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 160 36');
    svg.setAttribute('class', 'cu-spark');
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', values.map(v => numbers.format(v, unit)).join(', '));
    const min = Math.min(...values);
    const max = Math.max(...values);
    const points = values.map((v, i) => {
      const x = values.length === 1 ? 80 : 3 + 154 * i / (values.length - 1);
      const y = max === min ? 18 : 33 - 30 * (v - min) / (max - min);
      return [x, y];
    });
    const line = document.createElementNS(svg.namespaceURI, 'polyline');
    line.setAttribute('points', points.join(' '));
    line.setAttribute('fill', 'none');
    line.setAttribute('stroke', 'currentColor');
    line.setAttribute('stroke-width', '2');
    const last = document.createElementNS(svg.namespaceURI, 'circle');
    const [x, y] = points[points.length - 1];
    last.setAttribute('cx', String(x));
    last.setAttribute('cy', String(y));
    last.setAttribute('r', '3');
    last.setAttribute('fill', 'currentColor');
    svg.append(line, last);
    return svg;
  }

  function table(n: Extract<UiNode, { t: 'table' }>) {
    const wrap = element('div', 'block');
    const filter = element('input', 'control');
    filter.type = 'search';
    filter.placeholder = labels.search;
    filter.setAttribute('aria-label', filter.placeholder);
    const scroll = element('div', 'scroll');
    const grid = element('table');
    grid.setAttribute('aria-label', n.title || labels.data);
    const header = grid.createTHead().insertRow();
    const body = grid.createTBody();
    const empty = element('span', 'label', labels.empty);
    empty.setAttribute('role', 'status');
    const collator = new Intl.Collator('ru', { numeric: true, sensitivity: 'base' });
    let sort = -1;
    let direction = 1;
    const rows = n.rows.map(values => {
      const row = element('tr');
      const cells = values.map(v => typeof v === 'number' ? numbers.format(v) : v);
      for (const text of cells) row.append(element('td', '', text));
      return { row, values, search: [...cells, ...values].join(' ').toLowerCase() };
    });
    function update() {
      const query = filter.value.trim().toLowerCase();
      const visible = rows.filter(r => r.search.includes(query));
      if (sort >= 0) visible.sort((a, b) => {
        const left = a.values[sort], right = b.values[sort];
        return direction * (typeof left === 'number' && typeof right === 'number'
          ? left - right : collator.compare(String(left), String(right)));
      });
      body.replaceChildren(...visible.map(r => r.row));
      empty.hidden = visible.length > 0;
    }
    n.columns.forEach((label, i) => {
      const th = element('th');
      th.scope = 'col';
      const button = element('button', 'sort', label);
      button.type = 'button';
      button.onclick = () => {
        direction = sort === i ? -direction : 1;
        if (sort >= 0) header.cells[sort].removeAttribute('aria-sort');
        sort = i;
        th.setAttribute('aria-sort', direction === 1 ? 'ascending' : 'descending');
        update();
      };
      th.append(button);
      header.append(th);
    });
    filter.oninput = update;
    update();
    scroll.append(grid);
    wrap.append(filter, scroll, empty);
    return wrap;
  }

  function render(n: UiNode): HTMLElement {
    const box = element('div', 'block');
    if ('title' in n && n.title) box.append(element('strong', 'title', n.title));
    switch (n.t) {
      case 'field': return field(n);
      case 'line': case 'bars': case 'donut': box.append(chart(n.t, n.items, n.unit)); break;
      case 'stat': {
        box.className = 'cu-stat cu-stat--' + (n.tone ?? 'default');
        box.append(element('span', 'stat-label', n.label), element('strong', 'stat-value',
          typeof n.value === 'number' ? numbers.format(n.value, n.unit) : n.value));
        const gauge = numbers.gauge(n.value, n.unit, n.max);
        if (gauge) box.append(meter(n.label, gauge.value, gauge.max));
        if (n.trend) box.append(sparkline(n.trend, n.unit));
        break;
      }
      case 'progress': {
        const max = n.max ?? 100;
        const value = n.max === undefined && !n.unit ? numbers.format(n.value, '%')
          : numbers.format(n.value) + ' / ' + numbers.format(max, n.unit);
        box.append(element('span', 'label', n.label), element('strong', '', value), meter(n.label, n.value, max));
        break;
      }
      case 'sparkline':
        box.append(element('span', 'label', n.label),
          element('strong', '', numbers.format(n.values[n.values.length - 1], n.unit)),
          sparkline(n.values, n.unit));
        break;
      case 'table':
        box.append(table(n));
        break;
      case 'timeline': {
        const list = element('ol', 'events');
        for (const event of n.items) {
          const item = element('li');
          item.append(element('time', '', event.time), element('span', '', event.label));
          list.append(item);
        }
        box.append(list);
        break;
      }
      case 'alert': {
        const tone = n.tone ?? 'info';
        const colors = { info: 'accent', success: 'ok', warn: 'warn', danger: 'danger' };
        const alertLabels = { info: labels.info, success: labels.done, warn: labels.warn, danger: labels.failure };
        box.classList.add('cu-alert');
        box.style.setProperty('--tone', 'var(--' + colors[tone] + ')');
        box.append(element('strong', '', alertLabels[tone]), element('span', '', n.text));
        break;
      }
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
          const values = () => Object.fromEntries(Array.from(fields, ([key, get]) => [key, get()]));
          if (draft) form.oninput = () => draft(values());
          const submit = element('button', 'btn cu-submit', labels.submit);
          submit.type = 'button';
          submit.onclick = () => {
            for (const control of form.querySelectorAll('input, select')) {
              if (!(control as HTMLInputElement | HTMLSelectElement).reportValidity()) return;
            }
            reply(values());
          };
          form.onkeydown = event => {
            if (event.key === 'Enter' && !event.isComposing && event.target instanceof HTMLInputElement && event.target.type !== 'search') {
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
