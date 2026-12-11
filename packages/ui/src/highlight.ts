// Lightweight, line-oriented syntax highlighter.
//
// This module is deliberately separate from the app bundle: CodeViewer and
// DiffReview load it with a dynamic import only when a code or diff tab opens
// (FILES-GIT-DIFF-SPEC), keeping the start page cheap for a ThinkPad T440.

export type TokenKind = 'plain' | 'kw' | 'type' | 'str' | 'num' | 'com' | 'punct';

export interface Token {
  text: string;
  kind: TokenKind;
}

export interface Highlighter {
  languageForPath(path: string): string;
  highlightLine(line: string, lang: string): Token[];
}

const EXTENSIONS: Record<string, string> = {
  ts: 'ts', tsx: 'ts', mts: 'ts', cts: 'ts',
  js: 'ts', jsx: 'ts', mjs: 'ts', cjs: 'ts', vue: 'ts',
  go: 'go',
  rs: 'rust',
  py: 'python', pyi: 'python',
  fl: 'flick',
  json: 'json', jsonc: 'json',
  css: 'css', scss: 'css', less: 'css',
  html: 'html', htm: 'html', xml: 'html', svg: 'html',
  md: 'markdown', markdown: 'markdown',
  nix: 'nix',
  sh: 'shell', bash: 'shell', zsh: 'shell',
  yml: 'yaml', yaml: 'yaml',
  toml: 'toml',
  sql: 'sql',
  c: 'c', h: 'c',
  cc: 'c', cpp: 'c', hpp: 'c',
  java: 'java', kt: 'java', kts: 'java',
  swift: 'swift',
  rb: 'ruby',
  php: 'php',
  lua: 'lua',
  hs: 'haskell',
};

const KEYWORDS: Record<string, string[]> = {
  ts: ['const', 'let', 'var', 'function', 'return', 'if', 'else', 'for', 'while', 'do', 'switch', 'case', 'break', 'continue', 'new', 'class', 'extends', 'implements', 'interface', 'type', 'enum', 'import', 'from', 'export', 'default', 'async', 'await', 'try', 'catch', 'finally', 'throw', 'typeof', 'instanceof', 'in', 'of', 'as', 'void', 'yield', 'static', 'public', 'private', 'protected', 'readonly', 'this', 'super'],
  go: ['package', 'import', 'func', 'return', 'if', 'else', 'for', 'range', 'switch', 'case', 'default', 'break', 'continue', 'fallthrough', 'go', 'defer', 'select', 'chan', 'map', 'struct', 'interface', 'type', 'var', 'const', 'new', 'make', 'nil', 'true', 'false', 'iota'],
  rust: ['fn', 'let', 'mut', 'const', 'static', 'return', 'if', 'else', 'match', 'for', 'while', 'loop', 'break', 'continue', 'struct', 'enum', 'impl', 'trait', 'pub', 'use', 'mod', 'crate', 'self', 'Self', 'super', 'where', 'as', 'in', 'move', 'async', 'await', 'unsafe', 'dyn', 'ref', 'some', 'none', 'true', 'false'],
  python: ['def', 'class', 'return', 'if', 'elif', 'else', 'for', 'while', 'break', 'continue', 'import', 'from', 'as', 'try', 'except', 'finally', 'raise', 'with', 'lambda', 'yield', 'async', 'await', 'pass', 'global', 'nonlocal', 'assert', 'del', 'and', 'or', 'not', 'in', 'is', 'None', 'True', 'False'],
  flick: ['module', 'exposing', 'type', 'alias', 'untagged', 'deriving', 'let', 'in', 'match', 'with', 'if', 'then', 'else', 'foreign', 'effect', 'from', 'import', 'fun', 'true', 'false'],
  json: ['true', 'false', 'null'],
  css: ['important', 'media', 'supports', 'keyframes', 'from', 'to', 'var'],
  html: [],
  markdown: [],
  nix: ['let', 'in', 'with', 'rec', 'inherit', 'if', 'then', 'else', 'assert', 'true', 'false', 'null', 'import', 'builtins'],
  shell: ['if', 'then', 'else', 'elif', 'fi', 'for', 'while', 'do', 'done', 'case', 'esac', 'in', 'function', 'return', 'export', 'local', 'set', 'unset', 'readonly', 'shift', 'source', 'alias'],
  yaml: ['true', 'false', 'null', 'yes', 'no'],
  toml: ['true', 'false'],
  sql: ['select', 'from', 'where', 'insert', 'into', 'values', 'update', 'set', 'delete', 'create', 'table', 'index', 'drop', 'alter', 'join', 'left', 'right', 'inner', 'outer', 'on', 'group', 'by', 'order', 'limit', 'offset', 'and', 'or', 'not', 'null', 'primary', 'key', 'foreign', 'references', 'as', 'distinct', 'having', 'union', 'case', 'when', 'then', 'else', 'end'],
  c: ['int', 'char', 'void', 'long', 'short', 'float', 'double', 'unsigned', 'signed', 'const', 'static', 'struct', 'union', 'enum', 'typedef', 'return', 'if', 'else', 'for', 'while', 'do', 'switch', 'case', 'break', 'continue', 'goto', 'sizeof', 'extern', 'inline', 'volatile', 'class', 'public', 'private', 'protected', 'namespace', 'template', 'typename', 'using', 'new', 'delete', 'nullptr', 'true', 'false'],
  java: ['class', 'interface', 'enum', 'record', 'extends', 'implements', 'public', 'private', 'protected', 'static', 'final', 'abstract', 'void', 'return', 'if', 'else', 'for', 'while', 'do', 'switch', 'case', 'break', 'continue', 'new', 'try', 'catch', 'finally', 'throw', 'throws', 'import', 'package', 'this', 'super', 'null', 'true', 'false'],
  swift: ['func', 'let', 'var', 'class', 'struct', 'enum', 'protocol', 'extension', 'import', 'return', 'if', 'else', 'guard', 'for', 'while', 'repeat', 'switch', 'case', 'break', 'continue', 'try', 'catch', 'throw', 'throws', 'async', 'await', 'public', 'private', 'internal', 'static', 'nil', 'true', 'false', 'self'],
  ruby: ['def', 'class', 'module', 'end', 'return', 'if', 'elsif', 'else', 'unless', 'while', 'until', 'for', 'in', 'do', 'begin', 'rescue', 'ensure', 'raise', 'yield', 'require', 'nil', 'true', 'false', 'self'],
  php: ['function', 'return', 'if', 'else', 'elseif', 'for', 'foreach', 'while', 'do', 'switch', 'case', 'break', 'continue', 'class', 'public', 'private', 'protected', 'static', 'new', 'try', 'catch', 'finally', 'throw', 'use', 'namespace', 'echo', 'null', 'true', 'false'],
  lua: ['local', 'function', 'end', 'return', 'if', 'then', 'elseif', 'else', 'for', 'while', 'do', 'repeat', 'until', 'break', 'goto', 'in', 'and', 'or', 'not', 'nil', 'true', 'false'],
  haskell: ['module', 'where', 'import', 'let', 'in', 'data', 'type', 'newtype', 'class', 'instance', 'deriving', 'case', 'of', 'if', 'then', 'else', 'do', 'return', 'foreign', 'IO', 'True', 'False', 'Nothing', 'Just'],
};

const COMMENT_PREFIX: Record<string, string> = {
  ts: '//', go: '//', rust: '//', flick: '//', c: '//', java: '//', swift: '//',
  php: '//', json: '//', css: '/*',
  python: '#', nix: '#', shell: '#', yaml: '#', toml: '#', ruby: '#',
  sql: '--', lua: '--', haskell: '--',
  html: '<!--',
};

function esc(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

const regexCache = new Map<string, RegExp>();

function lineRegex(lang: string): RegExp {
  const cached = regexCache.get(lang);
  if (cached) return cached;
  const prefix = COMMENT_PREFIX[lang];
  const parts = [
    `"(?:\\\\.|[^"\\\\])*"`,
    `'(?:\\\\.|[^'\\\\])*'`,
    '`(?:\\\\.|[^`\\\\])*`',
    '\\b\\d[\\w.]*\\b',
    '\\b[A-Za-z_$][\\w$]*\\b',
  ];
  // No line comments in JSON/markdown/HTML to avoid mistaking `#` or `//` in
  // URLs and colours for comments.
  if (prefix && lang !== 'json' && lang !== 'markdown' && lang !== 'html') {
    parts.unshift(`${esc(prefix)}.*$`);
  }
  const re = new RegExp(parts.join('|'), 'g');
  regexCache.set(lang, re);
  return re;
}

const keywordSets = new Map<string, Set<string>>(
  Object.entries(KEYWORDS).map(([lang, words]) => [lang, new Set(words)]),
);

const LANGUAGE_ALIASES: Record<string, string> = {
  ts: 'ts',
  typescript: 'ts',
  tsx: 'ts',
  mts: 'ts',
  cts: 'ts',
  js: 'ts',
  javascript: 'ts',
  jsx: 'ts',
  mjs: 'ts',
  cjs: 'ts',
  node: 'ts',
  vue: 'ts',
  go: 'go',
  golang: 'go',
  rs: 'rust',
  rust: 'rust',
  py: 'python',
  python: 'python',
  python3: 'python',
  pyi: 'python',
  fl: 'flick',
  flick: 'flick',
  json: 'json',
  jsonc: 'json',
  css: 'css',
  scss: 'css',
  less: 'css',
  html: 'html',
  htm: 'html',
  xml: 'html',
  svg: 'html',
  md: 'markdown',
  markdown: 'markdown',
  nix: 'nix',
  sh: 'shell',
  bash: 'shell',
  zsh: 'shell',
  shell: 'shell',
  yml: 'yaml',
  yaml: 'yaml',
  toml: 'toml',
  sql: 'sql',
  c: 'c',
  h: 'c',
  cc: 'c',
  cpp: 'c',
  'c++': 'c',
  hpp: 'c',
  java: 'java',
  kt: 'java',
  kts: 'java',
  kotlin: 'java',
  swift: 'swift',
  rb: 'ruby',
  ruby: 'ruby',
  php: 'php',
  lua: 'lua',
  hs: 'haskell',
  haskell: 'haskell',
  plain: 'plain',
  text: 'plain',
  txt: 'plain',
};

/**
 * Maps a fenced-code info string (`ts`, `python`, `sh`, …) to the canonical
 * language key used by `highlightLine`; unknown languages stay plain.
 */
export function normalizeHighlightLanguage(lang: string): string {
  const clean = (lang || '').trim().toLowerCase();
  if (!clean) return 'plain';
  return LANGUAGE_ALIASES[clean] || 'plain';
}

export function languageForPath(path: string): string {
  const clean = path.split('?')[0];
  const base = clean.split('/').pop() || clean;
  if (base === 'Dockerfile' || base.startsWith('Dockerfile.')) return 'shell';
  if (base === 'Justfile' || base === 'justfile' || base === 'makefile' || base === 'Makefile') return 'shell';
  const ext = base.includes('.') ? base.slice(base.lastIndexOf('.') + 1).toLowerCase() : '';
  return EXTENSIONS[ext] || 'plain';
}

export function highlightLine(line: string, rawLang: string): Token[] {
  if (!line) return [];
  const lang = normalizeHighlightLanguage(rawLang);
  if (lang === 'plain') return [{ text: line, kind: 'plain' }];
  const re = lineRegex(lang);
  re.lastIndex = 0;
  const tokens: Token[] = [];
  let last = 0;
  const keywords = keywordSets.get(lang);
  let match: RegExpExecArray | null;
  while ((match = re.exec(line)) !== null) {
    if (match.index > last) tokens.push({ text: line.slice(last, match.index), kind: 'plain' });
    const text = match[0];
    let kind: TokenKind = 'plain';
    if (text.startsWith('//') || text.startsWith('#') || text.startsWith('--') || text.startsWith('/*') || text.startsWith('<!--')) {
      kind = 'com';
    } else if (text.startsWith('"') || text.startsWith("'") || text.startsWith('`')) {
      kind = 'str';
    } else if (/^\d/.test(text)) {
      kind = 'num';
    } else if (keywords?.has(text)) {
      kind = 'kw';
    } else if (/^[A-Z][A-Za-z0-9_$]*$/.test(text) && lang !== 'shell') {
      kind = 'type';
    }
    tokens.push({ text, kind });
    last = match.index + text.length;
    if (text.length === 0) re.lastIndex++;
  }
  if (last < line.length) tokens.push({ text: line.slice(last), kind: 'plain' });
  return tokens;
}

export const highlighter: Highlighter = { languageForPath, highlightLine };

export default highlighter;
