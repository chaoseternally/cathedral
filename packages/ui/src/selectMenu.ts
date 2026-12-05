import type { SelectOption } from './SelectMenu.vue';

/** Filters model/thinking options by label, value or provider hint. */
export function filterSelectOptions(options: SelectOption[], query: string): SelectOption[] {
  const q = query.trim().toLowerCase();
  if (!q) return options;
  return options.filter(
    (option) =>
      option.label.toLowerCase().includes(q) ||
      option.value.toLowerCase().includes(q) ||
      (option.hint || '').toLowerCase().includes(q),
  );
}

/** Wraps keyboard navigation around a list of any length (0 stays 0). */
export function nextActiveIndex(current: number, length: number, delta: number): number {
  if (length <= 0) return 0;
  return (current + delta + length) % length;
}
