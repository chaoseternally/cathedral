/** Encodes a model selection as `provider::model` for a SelectMenu value. */
export function modelKey(provider: string, model: string): string {
  return model ? `${provider}::${model}` : '';
}

export function parseModelKey(key: string): { provider: string; model: string } {
  const idx = key.indexOf('::');
  if (idx === -1) return { provider: '', model: key };
  return { provider: key.slice(0, idx), model: key.slice(idx + 2) };
}
