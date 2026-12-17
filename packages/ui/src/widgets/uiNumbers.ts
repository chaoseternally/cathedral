// Also serialized into the sandbox. No references to module scope.
export function uiNumbers(language = 'ru') {
  const decimal = new Intl.NumberFormat(language, { maximumSignificantDigits: 14, useGrouping: true });
  const currency = new Map<string, Intl.NumberFormat>();
  function format(value: number, unit?: string): string {
    if (unit && /^(USD|EUR|RUB|GBP|CNY|JPY)$/.test(unit)) {
      let fmt = currency.get(unit);
      if (!fmt) {
        fmt = new Intl.NumberFormat(language, { style: 'currency', currency: unit, currencyDisplay: 'narrowSymbol' });
        currency.set(unit, fmt);
      }
      return fmt.format(value);
    }
    return decimal.format(value) + (unit ? '\u00a0' + unit : '');
  }

  function ticks(min: number, max: number): number[] {
    if (min === max) {
      const pad = Math.abs(min) * 0.1 || 1;
      min -= pad;
      max += pad;
    }
    const target = (max - min) / 4;
    const scale = 10 ** Math.floor(Math.log10(target));
    const step = (target / scale <= 1 ? 1 : target / scale <= 2 ? 2 : target / scale <= 5 ? 5 : 10) * scale;
    const first = Math.floor(min / step);
    const last = Math.ceil(max / step);
    if (!Number.isFinite(last - first) || last <= first || last - first > 10) return [min, max];
    const values = Array.from({ length: last - first + 1 }, (_, i) => Number(((first + i) * step).toPrecision(14)));
    return new Set(values).size === values.length ? values : [min, max];
  }
  // Older generated stats used a single localized display string.
  function gauge(raw: string | number, unit?: string, max?: number) {
    let value: number;
    if (typeof raw === 'string') {
      const parts = /^(\d+(?:[.,]\d+)?)\s*(?:%|из\s+(\d+(?:[.,]\d+)?)(?:\s+\p{L}+)?)$/u.exec(raw.trim());
      if (!parts) return;
      value = Number(parts[1].replace(',', '.'));
      max = parts[2] ? Number(parts[2].replace(',', '.')) : 100;
    } else {
      value = raw;
      if (unit === '%') max ??= 100;
    }
    if (max && Number.isFinite(max) && value >= 0 && value <= max) return { value, max };
  }

  const percent = new Intl.NumberFormat(language, { style: 'percent', maximumFractionDigits: 1 });
  function donutShare(value: number, total: number, unit?: string) {
    // When percentages already describe the full circle, the value is the share.
    if (unit?.trim() === '%' && Math.abs(total - 100) < 1e-9) return null;
    return percent.format(value / total);
  }

  return { format, ticks, gauge, donutShare };
}
