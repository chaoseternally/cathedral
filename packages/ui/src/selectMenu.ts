import type { CatSelectOption } from './ui/CatSelect.vue';

/** Filters select options by label, value, provider hint, and group. */
export function filterSelectOptions(options: CatSelectOption[], query: string): CatSelectOption[] {
  const q = query.trim().toLowerCase();
  if (!q) return options;
  return options.filter(
    (option) =>
      option.label.toLowerCase().includes(q) ||
      option.value.toLowerCase().includes(q) ||
      (option.hint || '').toLowerCase().includes(q) ||
      (option.group || '').toLowerCase().includes(q),
  );
}

/** Wraps keyboard navigation around a list of any length (0 stays 0). */
export function nextActiveIndex(current: number, length: number, delta: number): number {
  if (length <= 0) return 0;
  return (current + delta + length) % length;
}
