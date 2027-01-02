/**
 * Builds the sandboxed `srcdoc` document for an interactive widget and
 * reads Cathedral's theme tokens for it.
 *
 * Host variables (src/styles.css bridge over src/ui/tokens.css) use the
 * `--ds-*` design tokens aliased to short names; the widget-facing names
 * below are the clean contract (`--bg`, `--surface`, `--danger`, …).
 */

export const WIDGET_TOKEN_NAMES = [
  '--bg',
  '--surface',
  '--border',
  '--text',
  '--text-muted',
  '--accent',
  '--ok',
  '--warn',
  '--danger',
  '--radius',
  '--font-sans',
  '--font-mono',
] as const;

export type WidgetTokenName = (typeof WIDGET_TOKEN_NAMES)[number];

/** Host variables tried, in order, for each widget-facing token. */
const TOKEN_SOURCES: Record<WidgetTokenName, readonly string[]> = {
  '--bg': ['--bg', '--ds-bg'],
  '--surface': ['--surface', '--bg-elev', '--ds-bg-elev', '--bg-panel', '--ds-bg-panel'],
  '--border': ['--border', '--ds-border'],
  '--text': ['--text', '--ds-text'],
  '--text-muted': ['--text-muted', '--ds-text-muted'],
  '--accent': ['--accent', '--ds-accent'],
  '--ok': ['--ok', '--ds-ok'],
  '--warn': ['--warn', '--ds-warn'],
  '--danger': ['--danger', '--err', '--ds-err'],
  '--radius': ['--radius', '--ds-radius-md'],
  '--font-sans': ['--font-sans', '--ds-font-sans'],
  '--font-mono': ['--font-mono', '--ds-font-mono'],
};

/** Reads the current theme from Cathedral's active app scope as clean tokens. */
export function readThemeTokens(): Record<string, string> {
  const doc = (globalThis as { document?: Document }).document;
  if (!doc?.documentElement || typeof getComputedStyle !== 'function') return {};
  // Theme tokens are scoped to .app (CathedralShell), not necessarily <html>.
  const target = doc.querySelector<HTMLElement>('.app') ?? doc.documentElement;
  let style: CSSStyleDeclaration;
  try {
    style = getComputedStyle(target);
  } catch {
    return {};
  }
  const tokens: Record<string, string> = {};
  for (const name of WIDGET_TOKEN_NAMES) {
    for (const source of TOKEN_SOURCES[name]) {
      const value = style.getPropertyValue(source).trim();
      if (value) {
        tokens[name] = value;
        break;
      }
    }
  }
  const rawScheme = (style.colorScheme || style.getPropertyValue('color-scheme') || '').trim();
  if (rawScheme === 'light' || rawScheme === 'dark' || rawScheme === 'light dark') {
    tokens['color-scheme'] = rawScheme;
  }
  return tokens;
}

const CSP =
  "<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:;\">";

function escapeStyleValue(value: string): string {
  // Token values come from the host stylesheet, but a stray `}` or `<`
  // must never break out of the style block.
  return value.replace(/[<}]/g, '').trim();
}

function resolveColorScheme(tokens: Record<string, string>): string {
  const rawScheme = tokens['color-scheme'];
  return rawScheme === 'light' || rawScheme === 'dark' || rawScheme === 'light dark'
    ? rawScheme
    : 'light dark';
}

function themeStyle(tokens: Record<string, string>): string {
  const declarations = Object.entries(tokens)
    .filter(([name]) => /^--[a-zA-Z0-9-_]+$/.test(name))
    .map(([name, value]) => `${name}: ${escapeStyleValue(value)};`)
    .join('\n');
  return `:root {\n${declarations}\ncolor-scheme: ${resolveColorScheme(tokens)};\n}`;
}

const BASE_CSS = `
*, *::before, *::after { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  max-width: 100%;
  overflow-x: hidden;
  background: transparent;
  color: var(--text, #ebeae6);
  font-family: var(--font-sans, system-ui, sans-serif);
  font-size: 13px;
  line-height: 1.5;
}
body { padding: 12px; }
button, input, select, textarea {
  font: inherit;
  color: inherit;
  background: var(--surface, #181b1e);
  border: 1px solid var(--border, #252a30);
  border-radius: var(--radius, 8px);
  max-width: 100%;
}
button { cursor: pointer; padding: 6px 12px; }
button:hover { border-color: var(--accent, #95bcb6); }
input, select { padding: 6px 8px; }
input[type="number"] { -moz-appearance: textfield; appearance: textfield; }
input[type="number"]::-webkit-inner-spin-button,
input[type="number"]::-webkit-outer-spin-button { -webkit-appearance: none; margin: 0; }
select {
  appearance: none;
  -webkit-appearance: none;
  padding-right: 28px;
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12' fill='none'%3E%3Cpath d='M3 4.5L6 7.5L9 4.5' stroke='%238b95a1' stroke-width='1.5' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
  background-repeat: no-repeat;
  background-position: right 9px center;
  cursor: pointer;
}
input[type="checkbox"], input[type="radio"] {
  appearance: none;
  -webkit-appearance: none;
  position: relative;
  display: inline-grid;
  place-content: center;
  width: 16px;
  height: 16px;
  padding: 0;
  margin: 0;
  vertical-align: middle;
  background: var(--bg, #0a0b0b);
  cursor: pointer;
}
input[type="checkbox"] { border-radius: 4px; }
input[type="radio"] { border-radius: 50%; }
input[type="checkbox"]:checked, input[type="radio"]:checked {
  background: var(--accent, #95bcb6);
  border-color: var(--accent, #95bcb6);
}
input[type="checkbox"]:checked::after {
  content: "";
  width: 4.5px;
  height: 8px;
  margin-bottom: 1px;
  border: solid var(--bg, #0a0b0b);
  border-width: 0 2px 2px 0;
  transform: rotate(45deg);
}
input[type="radio"]:checked::after {
  content: "";
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--bg, #0a0b0b);
}
textarea { padding: 6px 8px; }
input::placeholder, textarea::placeholder { color: var(--text-muted, #a4abb3); }
:focus-visible { outline: 2px solid var(--accent, #95bcb6); outline-offset: 1px; }
table { border-collapse: collapse; max-width: 100%; font-size: 12.5px; }
th, td { border: 1px solid var(--border, #252a30); padding: 6px 8px; text-align: left; }
th { background: var(--surface, #181b1e); color: var(--text-muted, #a4abb3); font-weight: 600; }
code {
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 0.92em;
  background: var(--surface, #181b1e);
  border: 1px solid var(--border, #252a30);
  border-radius: 4px;
  padding: 1px 4px;
}
pre {
  max-width: 100%;
  overflow-x: auto;
  margin: 8px 0;
  padding: 8px 10px;
  background: var(--surface, #181b1e);
  border: 1px solid var(--border, #252a30);
  border-radius: var(--radius, 8px);
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 12px;
}
hr { border: 0; border-top: 1px solid var(--border, #252a30); margin: 12px 0; }
a { color: var(--accent, #95bcb6); }
img, svg, video { max-width: 100%; height: auto; }
`;

/**
 * Bridge injected before the widget code. It must obtain `widgetId` as
 * data, never markup: the id is serialized with JSON.stringify below.
 */
function bridgeScript(widgetId: string): string {
  return [
    '(function () {',
    '  var WIDGET_ID = ' + JSON.stringify(widgetId) + ';',
    '  function post(message) {',
    "    try { window.parent.postMessage(message, '*'); } catch (e) { /* discarded */ }",
    '  }',
    '  function height() {',
    '    var body = document.body;',
    "    // Body-based: the root element's scrollHeight tracks the iframe",
    '    // viewport the host set, which would ratchet the height upward only.',
    '    if (body) return Math.ceil(Math.max(body.scrollHeight, body.offsetHeight) || 0);',
    '    var docEl = document.documentElement;',
    '    return Math.ceil(Math.max(docEl ? docEl.scrollHeight : 0, docEl ? docEl.offsetHeight : 0) || 0);',
    '  }',
    '  function reportError(message) {',
    "    post({ type: 'cathedral:error', widgetId: WIDGET_ID, message: String(message == null ? 'Widget error' : message) });",
    '  }',
    '  function describe(reason) {',
    "    if (reason == null) return 'Unknown error';",
    "    if (typeof reason === 'string') return reason;",
    "    if (reason && reason.message) return String(reason.message);",
    '    try { return String(JSON.stringify(reason)); } catch (e) { return String(reason); }',
    '  }',
    '  // cathedral.reply is the widget-facing bridge: only a real user',
    '  // activation (click/tap/keypress) may send a reply to the chat.',
    '  window.cathedral = Object.freeze({',
    '    reply: function (data, label) {',
    '      if (!navigator.userActivation || !navigator.userActivation.isActive) return;',
    "      post({ type: 'cathedral:reply', widgetId: WIDGET_ID, data: data, label: label });",
    '    }',
    '  });',
    "  window.addEventListener('message', function (event) {",
    '    var data = event.data;',
    "    if (!data || data.type !== 'cathedral:theme' || data.widgetId !== WIDGET_ID) return;",
    '    var tokens = data.tokens || {};',
    '    Object.keys(tokens).forEach(function (key) {',
    "      if (key.indexOf('--') === 0) document.documentElement.style.setProperty(key, String(tokens[key]));",
    "      else if (key === 'color-scheme' && (tokens[key] === 'light' || tokens[key] === 'dark' || tokens[key] === 'light dark')) {",
    "        document.documentElement.style.setProperty('color-scheme', tokens[key]);",
    "        var meta = document.querySelector('meta[name=\"color-scheme\"]');",
    "        if (meta) meta.setAttribute('content', tokens[key]);",
    '      }',
    '    });',
    '  });',
    "  window.addEventListener('error', function (event) {",
    "    reportError((event && event.message) || describe(event && event.error));",
    '  });',
    "  window.addEventListener('unhandledrejection', function (event) {",
    '    reportError(describe(event && event.reason));',
    '  });',
    "  document.addEventListener('securitypolicyviolation', function (event) {",
    "    reportError('CSP violation: ' + (event.violatedDirective || '') + ' ' + (event.blockedURI || ''));",
    '  });',
    '  if (typeof ResizeObserver !== \'undefined\') {',
    '    var observer = new ResizeObserver(function () {',
    "      post({ type: 'cathedral:resize', widgetId: WIDGET_ID, height: height() });",
    '    });',
    '    if (document.documentElement) observer.observe(document.documentElement);',
    '    if (document.body) observer.observe(document.body);',
    '  }',
    "  window.addEventListener('load', function () {",
    '    requestAnimationFrame(function () {',
    "      post({ type: 'cathedral:ready', widgetId: WIDGET_ID, height: height() });",
    '    });',
    '  });',
    '})();',
  ].join('\n');
}

/**
 * Wraps widget code in a strict-CSP document: theme tokens and base CSS in
 * the head, the bridge script first in the body, then the widget verbatim.
 */
export function buildWidgetSrcdoc(
  code: string,
  widgetId: string,
  tokens: Record<string, string>,
): string {
  return [
    '<!doctype html>',
    '<html lang="ru">',
    '<head>',
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    `<meta name="color-scheme" content="${resolveColorScheme(tokens)}">`,
    CSP,
    '<style id="cathedral-theme">',
    themeStyle(tokens),
    '</style>',
    '<style>',
    BASE_CSS,
    '</style>',
    '</head>',
    '<body>',
    '<script>',
    bridgeScript(widgetId),
    '</script>',
    String(code ?? ''),
    '</body>',
    '</html>',
  ].join('\n');
}
