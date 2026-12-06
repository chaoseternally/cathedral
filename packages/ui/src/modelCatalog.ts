import type { SelectOption } from './SelectMenu.vue';
import type { ModelInfo, ProviderStatus } from './types';

/** Compact context window for a hint: 1000k renders as 1M, 1049k as 1.05M. */
export function formatContextTokens(limit: number): string {
  if (!Number.isFinite(limit) || limit <= 0) return '';
  if (limit >= 1_000_000) {
    const millions = limit / 1_000_000;
    const digits = millions >= 10 ? 0 : 2;
    return Number(millions.toFixed(digits)).toString() + 'M';
  }
  return Math.round(limit / 1000) + 'k';
}

/**
 * Model options grouped by provider in the provider list's order. The group
 * label is the provider's display name, while an unknown provider falls back to
 * its raw id so the entry never loses its category.
 */
/** Models with a usable context window, ordered by provider list then catalog order. */
export function sortedModels(models: ModelInfo[], providers: ProviderStatus[]): ModelInfo[] {
  const order = new Map(providers.map((provider, index) => [provider.id, index]));
  return models
    .filter((model) => model.context_limit > 0)
    .map((model, index) => ({ model, index }))
    .sort(
      (a, b) =>
        (order.get(a.model.provider) ?? providers.length) - (order.get(b.model.provider) ?? providers.length) ||
        a.index - b.index,
    )
    .map(({ model }) => model);
}

export function buildModelOptions(models: ModelInfo[], providers: ProviderStatus[]): SelectOption[] {
  const names = new Map(providers.map((provider) => [provider.id, provider.name]));
  return sortedModels(models, providers).map((model) => ({
    value: model.provider + '::' + model.id,
    label: model.name || model.id,
    hint: formatContextTokens(model.context_limit),
    group: names.get(model.provider) || model.provider,
  }));
}
