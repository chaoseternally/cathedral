// Node's ESM loader needs explicit extensions; the UI sources import
// extensionless paths (bundler-style). Resolve `<path>` to `<path>.ts`.
export async function resolve(specifier, context, nextResolve) {
  if (specifier.startsWith('.') && !/\.(ts|js|mjs|json)$/.test(specifier)) {
    try {
      return await nextResolve(specifier + '.ts', context);
    } catch {
      // fall through to the default resolution / error
    }
  }
  return nextResolve(specifier, context);
}
