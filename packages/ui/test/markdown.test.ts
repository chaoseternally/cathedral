import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// markdown.ts imports the bundler-style extensionless './highlight'.
register('./ts-extension-hooks.mjs', import.meta.url);
const { parseFileCitation, parseFileLineAttr, parseFileUrl, renderMarkdown, resolveFileCitationPath } =
  await import('../src/markdown.ts');
const { normalizeHighlightLanguage } = await import('../src/highlight.ts');

test('loose ordered list stays one list (blank lines between items)', () => {
  // The exact shape that rendered as "1. 1. 1." — every item became its own <ol>.
  assert.equal(
    renderMarkdown('1. one\n\n2. two\n\n3. three\n'),
    '<ol><li>one</li><li>two</li><li>three</li></ol>',
  );
});

test('tight ordered list and lazy all-ones numbering stay one list', () => {
  assert.equal(renderMarkdown('1. one\n2. two\n'), '<ol><li>one</li><li>two</li></ol>');
  assert.equal(renderMarkdown('1. one\n1. two\n1. three\n'), '<ol><li>one</li><li>two</li><li>three</li></ol>');
});

test('ordered list keeps its start number', () => {
  assert.equal(renderMarkdown('7. seven\n8. eight\n'), '<ol start="7"><li>seven</li><li>eight</li></ol>');
  assert.equal(renderMarkdown('7. seven\n\n8. eight\n'), '<ol start="7"><li>seven</li><li>eight</li></ol>');
});

test('loose unordered list stays one list', () => {
  assert.equal(renderMarkdown('- a\n\n- b\n'), '<ul><li>a</li><li>b</li></ul>');
});

test('multi-line item continuation stays inside the item', () => {
  assert.equal(
    renderMarkdown('1. first line\n   continued\n2. second\n'),
    '<ol><li>first line<br>continued</li><li>second</li></ol>',
  );
  assert.equal(
    renderMarkdown('1. first line\ncontinued lazily\n2. second\n'),
    '<ol><li>first line<br>continued lazily</li><li>second</li></ol>',
  );
});

test('multi-paragraph item keeps balanced markup', () => {
  assert.equal(
    renderMarkdown('1. para1\n\n   para2\n2. next\n'),
    '<ol><li><p>para1</p>\n<p>para2</p></li><li>next</li></ol>',
  );
});

test('blank line followed by unrelated paragraph ends the list', () => {
  assert.equal(renderMarkdown('1. one\n\nAfter\n'), '<ol><li>one</li></ol>\n<p>After</p>');
});

test('nested list renders inside its parent item', () => {
  assert.equal(
    renderMarkdown('- a\n  - nested\n- b\n'),
    '<ul><li><p>a</p>\n<ul><li>nested</li></ul></li><li>b</li></ul>',
  );
  assert.equal(
    renderMarkdown('1. a\n   - sub\n2. b\n'),
    '<ol><li><p>a</p>\n<ul><li>sub</li></ul></li><li>b</li></ol>',
  );
});

test('fenced code inside a list item stays inside the item', () => {
  const html = renderMarkdown('1. text\n   ```ts\n   code\n   ```\n2. next\n');
  assert.equal((html.match(/<ol[ >]/g) || []).length, 1);
  assert.match(html, /<li><p>text<\/p>\s*<div class="md-code">/);
  assert.match(html, /<li>next<\/li><\/ol>$/);
});

test('task list items render checkboxes', () => {
  assert.equal(
    renderMarkdown('- [ ] todo\n- [x] done\n'),
    '<ul><li class="md-task"><input type="checkbox" disabled> todo</li>' +
      '<li class="md-task"><input type="checkbox" disabled checked> done</li></ul>',
  );
});

test('inline formatting and escaping inside items are preserved', () => {
  assert.equal(
    renderMarkdown('1. **bold** and `code` <script>\n\n2. second\n'),
    '<ol><li><strong>bold</strong> and <code>code</code> &lt;script&gt;</li><li>second</li></ol>',
  );
});

test('underscore emphasis renders _italic_ and __bold__', () => {
  assert.equal(renderMarkdown('_italic_ word'), '<p><em>italic</em> word</p>');
  assert.equal(renderMarkdown('__bold__ word'), '<p><strong>bold</strong> word</p>');
  assert.equal(
    renderMarkdown('a _em_ and __strong__ b'),
    '<p>a <em>em</em> and <strong>strong</strong> b</p>',
  );
});

test('underscore emphasis does not break snake_case identifiers', () => {
  assert.equal(renderMarkdown('foo_bar_baz'), '<p>foo_bar_baz</p>');
  assert.equal(renderMarkdown('call foo_bar_baz() now'), '<p>call foo_bar_baz() now</p>');
  assert.equal(renderMarkdown('a__b__c'), '<p>a__b__c</p>');
  assert.equal(
    renderMarkdown('snake_case_name and _real_ emphasis'),
    '<p>snake_case_name and <em>real</em> emphasis</p>',
  );
});

test('escaped backticks render literally without opening a code span', () => {
  assert.equal(renderMarkdown('a \\`not code\\` b'), '<p>a `not code` b</p>');
  assert.equal(renderMarkdown('\\`x'), '<p>`x</p>');
  assert.equal(renderMarkdown('real `code` span'), '<p>real <code>code</code> span</p>');
});

test('file citation code spans carry data-file-line', () => {
  const html = renderMarkdown('see `src/a.ts:12` here');
  assert.match(html, /class="md-file-ref" data-file-path="src\/a\.ts" data-file-line="12"/);
});

test('file citations accept bare names, absolute, home and parent paths', () => {
  assert.deepEqual(parseFileCitation('SessionTurn.fl:1192-1193'), { path: 'SessionTurn.fl', line: 1192 });
  assert.deepEqual(parseFileCitation('/home/user/other/src/main.rs:42'), {
    path: '/home/user/other/src/main.rs',
    line: 42,
  });
  assert.deepEqual(parseFileCitation('~/notes/todo.md'), { path: '~/notes/todo.md', line: undefined });
  assert.deepEqual(parseFileCitation('../shared/util.go:3-9'), { path: '../shared/util.go', line: 3 });
  assert.deepEqual(parseFileCitation('./local.ts#L7'), { path: './local.ts', line: 7 });
  assert.deepEqual(parseFileCitation('big.txt'), { path: 'big.txt', line: undefined });
  const html = renderMarkdown('see `/tmp/scratch/outside.log:5` here');
  assert.match(html, /class="md-file-ref" data-file-path="\/tmp\/scratch\/outside\.log" data-file-line="5"/);
});

test('non-file code spans stay plain', () => {
  assert.equal(parseFileCitation('foo.bar'), null);
  assert.equal(parseFileCitation('/api/users'), null);
  assert.equal(parseFileCitation('GET /v1/chat/completions'), null);
  assert.equal(parseFileCitation('--help'), null);
  assert.equal(renderMarkdown('a `foo.bar` b'), '<p>a <code>foo.bar</code> b</p>');
});

test('resolveFileCitationPath canonicalizes loose citations', () => {
  const files = [
    'packages/core/src/Cathedral/Core/Api/SessionTurn.fl',
    'packages/core/src/Cathedral/Core/Storage/Fs.fl',
    'src/main.go',
    'src/app/main.go',
  ];
  const root = '/home/user/cathedral';
  assert.equal(resolveFileCitationPath('src/main.go', files, root), 'src/main.go');
  assert.equal(
    resolveFileCitationPath('SessionTurn.fl', files, root),
    'packages/core/src/Cathedral/Core/Api/SessionTurn.fl',
  );
  assert.equal(
    resolveFileCitationPath('Storage/Fs.fl', files, root),
    'packages/core/src/Cathedral/Core/Storage/Fs.fl',
  );
  assert.equal(resolveFileCitationPath('./src/main.go', files, root), 'src/main.go');
  assert.equal(
    resolveFileCitationPath('/home/user/cathedral/packages/core/src/Cathedral/Core/Storage/Fs.fl', files, root),
    'packages/core/src/Cathedral/Core/Storage/Fs.fl',
  );
});

test('resolveFileCitationPath leaves outside and unmatched paths untouched', () => {
  const files = ['src/main.go', 'src/app/main.go'];
  assert.equal(resolveFileCitationPath('/tmp/scratch/outside.log', files, '/proj'), '/tmp/scratch/outside.log');
  assert.equal(resolveFileCitationPath('~/notes/todo.md', files, '/proj'), '~/notes/todo.md');
  assert.equal(resolveFileCitationPath('../shared/util.go', files, '/proj'), '../shared/util.go');
  assert.equal(resolveFileCitationPath('missing.ts', files, '/proj'), 'missing.ts');
  // Ambiguous basename: shortest path wins.
  assert.equal(resolveFileCitationPath('main.go', files, '/proj'), 'src/main.go');
});

test('parseFileUrl parses file:// URLs with optional line suffixes', () => {
  assert.deepEqual(
    parseFileUrl('file:///home/chaos/coding/cathedral/packages/core/src/Cathedral/Core/Main.fl'),
    { path: '/home/chaos/coding/cathedral/packages/core/src/Cathedral/Core/Main.fl', line: undefined },
  );
  assert.deepEqual(parseFileUrl('file:///proj/src/app.ts#L42'), { path: '/proj/src/app.ts', line: 42 });
  assert.deepEqual(parseFileUrl('file:///proj/src/app.ts#L10-L20'), { path: '/proj/src/app.ts', line: 10 });
  assert.deepEqual(parseFileUrl('file:///proj/src/app.ts:15'), { path: '/proj/src/app.ts', line: 15 });
  assert.deepEqual(parseFileUrl('file:///proj/src/app.ts:15:3'), { path: '/proj/src/app.ts', line: 15 });
  assert.deepEqual(parseFileUrl('file://localhost/proj/src/app.ts#L7'), { path: '/proj/src/app.ts', line: 7 });
  assert.deepEqual(parseFileUrl('file:///C:/Users/dev/Main.fl#L5'), { path: 'C:/Users/dev/Main.fl', line: 5 });
  assert.deepEqual(parseFileUrl('file:///proj/my%20file.md'), { path: '/proj/my file.md', line: undefined });

  assert.equal(parseFileUrl('file:///'), null);
  assert.equal(parseFileUrl('file:///proj/dir/'), null);
  assert.equal(parseFileUrl('file://remote-host/share/file.ts'), null);
  assert.equal(parseFileUrl('https://example.com/file.ts'), null);
});

test('file:// markdown links render as clickable md-file-ref elements', () => {
  const html = renderMarkdown(
    '([Main.fl](file:///home/user/cathedral/Main.fl), [Api/ProjectGit.fl](file:///home/user/cathedral/Api/ProjectGit.fl#L10-L20))',
  );
  assert.match(
    html,
    /<code class="md-file-ref" data-file-path="\/home\/user\/cathedral\/Main\.fl" role="button" tabindex="0"[^>]*>Main\.fl<\/code>/,
  );
  assert.match(
    html,
    /<code class="md-file-ref" data-file-path="\/home\/user\/cathedral\/Api\/ProjectGit\.fl" data-file-line="10" role="button" tabindex="0"[^>]*>Api\/ProjectGit\.fl<\/code>/,
  );
  assert.equal(html.includes('href="file://'), false);
});

test('file:// markdown links escape decoded quotes and leave invalid file:// URLs unrendered', () => {
  const quoted = renderMarkdown('[bad](file:///tmp/a%22b.ts)');
  assert.match(quoted, /data-file-path="\/tmp\/a&quot;b\.ts"/);
  const dir = renderMarkdown('[dir](file:///tmp/folder/)');
  assert.equal(dir.includes('md-file-ref'), false);
  const http = renderMarkdown('[site](https://example.com/docs)');
  assert.equal(http, '<p><a href="https://example.com/docs" target="_blank" rel="noopener noreferrer">site</a></p>');
});

test('file:// links render inside emphasis and emphasis inside link labels', () => {
  const url = 'file:///home/chaos/gits/flick-lang/packages/std/src/List/Core.fl#L301';
  const bold = renderMarkdown(`**см. [Core.fl](${url})**`);
  assert.match(bold, /<strong>см\. <code class="md-file-ref" data-file-path="[^"]+" data-file-line="301"/);
  assert.equal(bold.includes(']('), false);
  const italic = renderMarkdown(`_курсив [Core.fl](${url})_`);
  assert.match(italic, /<em>курсив <code class="md-file-ref"/);
  const del = renderMarkdown(`~~[Core.fl](${url})~~`);
  assert.match(del, /<del><code class="md-file-ref"/);
  const strongLabel = renderMarkdown(`[**Core.fl**](${url})`);
  assert.match(strongLabel, /data-file-line="301"[^>]*><strong>Core\.fl<\/strong><\/code>/);
});

test('parseFileLineAttr parses positive lines only', () => {
  assert.equal(parseFileLineAttr('12'), 12);
  assert.equal(parseFileLineAttr('12x'), 12);
  assert.equal(parseFileLineAttr(undefined), undefined);
  assert.equal(parseFileLineAttr(null), undefined);
  assert.equal(parseFileLineAttr(''), undefined);
  assert.equal(parseFileLineAttr('0'), undefined);
  assert.equal(parseFileLineAttr('-3'), undefined);
  assert.equal(parseFileLineAttr('abc'), undefined);
});

test('normalizeHighlightLanguage maps common aliases', () => {
  assert.equal(normalizeHighlightLanguage('ts'), 'ts');
  assert.equal(normalizeHighlightLanguage('typescript'), 'ts');
  assert.equal(normalizeHighlightLanguage('tsx'), 'ts');
  assert.equal(normalizeHighlightLanguage('js'), 'ts');
  assert.equal(normalizeHighlightLanguage('javascript'), 'ts');
  assert.equal(normalizeHighlightLanguage('py'), 'python');
  assert.equal(normalizeHighlightLanguage('python'), 'python');
  assert.equal(normalizeHighlightLanguage('sh'), 'shell');
  assert.equal(normalizeHighlightLanguage('bash'), 'shell');
  assert.equal(normalizeHighlightLanguage('go'), 'go');
  assert.equal(normalizeHighlightLanguage('golang'), 'go');
  assert.equal(normalizeHighlightLanguage('fl'), 'flick');
  assert.equal(normalizeHighlightLanguage('vue'), 'ts');
  assert.equal(normalizeHighlightLanguage('TS'), 'ts');
  assert.equal(normalizeHighlightLanguage(''), 'plain');
  assert.equal(normalizeHighlightLanguage('brainfuck'), 'plain');
});

test('fenced code blocks get token spans, keep the copy button, and escape HTML', () => {
  const html = renderMarkdown('```ts\nconst x = 1; // note\nconst s = "<b>";\n```\n');
  assert.match(html, /<button type="button" class="md-copy" title="Копировать код">Копировать<\/button>/);
  assert.match(html, /<span class="tok-kw">const<\/span>/);
  assert.match(html, /<span class="tok-num">1<\/span>/);
  assert.match(html, /<span class="tok-com">\/\/ note<\/span>/);
  assert.match(html, /&lt;b&gt;/);
  assert.equal(html.includes('<b>'), false);
  assert.match(html, /data-lang="ts"/);
});

test('fenced code language aliases highlight with the canonical language', () => {
  const py = renderMarkdown('```py\ndef f():\n    return 1\n```\n');
  assert.match(py, /data-lang="python"/);
  assert.match(py, /<span class="tok-kw">def<\/span>/);
  const tsAlias = renderMarkdown('```typescript\nconst a = 2\n```\n');
  assert.match(tsAlias, /data-lang="ts"/);
  assert.match(tsAlias, /<span class="tok-kw">const<\/span>/);
  const sh = renderMarkdown('```sh\nexport PATH=1\n```\n');
  assert.match(sh, /data-lang="shell"/);
  const vue = renderMarkdown('```vue\nconst a = 1\n```\n');
  assert.match(vue, /data-lang="ts"/);
});

test('unknown fenced languages stay plain and escaped', () => {
  const html = renderMarkdown('```brainfuck\n+++<script>\n```\n');
  assert.match(html, /<pre><code>\+\+\+&lt;script&gt;<\/code><\/pre>/);
  assert.equal(html.includes('tok-'), false);
});

test('display math \\[ ... \\] renders logic and set formulas', () => {
  const input = [
    '\\[',
    'A\\oplus A=0',
    '\\]',
    '',
    '\\[',
    'A\\oplus0=A',
    '\\]',
    '',
    '\\[',
    'A\\oplus1=\\neg A',
    '\\]',
    '',
    '\\[',
    'G=(V,E)',
    '\\]',
    '',
    '\\[',
    '\\neg\\forall x\\,P(x)=\\exists x\\,\\neg P(x)',
    '\\]',
    '',
    '\\[',
    '\\neg\\exists x\\,P(x)=\\forall x\\,\\neg P(x)',
    '\\]',
  ].join('\n');
  const html = renderMarkdown(input);
  assert.equal(
    html,
    [
      '<div class="md-math-block">A⊕ A=0</div>',
      '<div class="md-math-block">A⊕0=A</div>',
      '<div class="md-math-block">A⊕1=¬ A</div>',
      '<div class="md-math-block">G=(V,E)</div>',
      '<div class="md-math-block">¬∀ x&#8201;P(x)=∃ x&#8201;¬ P(x)</div>',
      '<div class="md-math-block">¬∃ x&#8201;P(x)=∀ x&#8201;¬ P(x)</div>',
    ].join('\n'),
  );
});

test('single-line \\[...\\], $$...$$, and inline \\(...\\) math render safely', () => {
  assert.equal(
    renderMarkdown('\\[x^2 + y_{1} = \\frac{a}{b}\\]'),
    '<div class="md-math-block">x<sup>2</sup> + y<sub>1</sub> = <span class="md-frac"><span class="md-num">a</span><span class="md-den">b</span></span></div>',
  );
  assert.equal(
    renderMarkdown('$$\\forall x \\in \\mathbb{R}: \\sqrt{x^2} \\ge 0$$'),
    '<div class="md-math-block">∀ x ∈ ℝ: <span class="md-sqrt">√<span class="md-sqrt-body">x<sup>2</sup></span></span> ≥ 0</div>',
  );
  assert.equal(
    renderMarkdown('Formula \\(x_1 + x_2\\) and `\\(raw\\)`'),
    '<p>Formula <span class="md-math">x<sub>1</sub> + x<sub>2</sub></span> and <code>\\(raw\\)</code></p>',
  );
  assert.equal(
    renderMarkdown('\\[<script>x<y\\]'),
    '<div class="md-math-block">&lt;script&gt;x&lt;y</div>',
  );
  assert.equal(
    renderMarkdown('\\[\nA\\oplus B'),
    '<div class="md-math-block">A⊕ B</div>',
  );
});

test('math renders \\boxed, \\mathcal, standard functions, and matrices', () => {
  assert.equal(
    renderMarkdown('\\[\\boxed{A\\lor B=A\\oplus B\\oplus AB}\\]'),
    '<div class="md-math-block"><span class="md-boxed">A∨ B=A⊕ B⊕ AB</span></div>',
  );
  assert.equal(
    renderMarkdown('\\[\\sum_{v\\in V}\\deg(v)=2|E|\\]'),
    '<div class="md-math-block">∑<sub>v∈ V</sub><span class="md-math-rm">deg</span>(v)=2|E|</div>',
  );
  assert.equal(
    renderMarkdown('\\[\\boxed{\\mathcal{P}(X\\times Y)}\\]'),
    '<div class="md-math-block"><span class="md-boxed">𝒫(X× Y)</span></div>',
  );
  assert.equal(
    renderMarkdown('\\[2^{3\\cdot 2}=2^6=\\boxed{64}\\]'),
    '<div class="md-math-block">2<sup>3· 2</sup>=2<sup>6</sup>=<span class="md-boxed">64</span></div>',
  );
  assert.equal(
    renderMarkdown('\\[\\overline{A}=U\\setminus A\\]'),
    '<div class="md-math-block"><span class="md-overline">A</span>=U∖ A</div>',
  );
  const matrix = renderMarkdown(
    '\\[\n\\begin{pmatrix}\n0&1&1&1\\\\\n1&0&1&0\\\\\n1&1&0&0\\\\\n1&0&0&0\n\\end{pmatrix}\n\\]',
  );
  assert.equal(
    matrix,
    '<div class="md-math-block"><span class="md-matrix"><span class="md-matrix-delim">(</span>' +
      '<span class="md-matrix-body"><table><tbody>' +
      '<tr><td>0</td><td>1</td><td>1</td><td>1</td></tr>' +
      '<tr><td>1</td><td>0</td><td>1</td><td>0</td></tr>' +
      '<tr><td>1</td><td>1</td><td>0</td><td>0</td></tr>' +
      '<tr><td>1</td><td>0</td><td>0</td><td>0</td></tr>' +
      '</tbody></table></span><span class="md-matrix-delim">)</span></span></div>',
  );
});

test('table rows preserve escaped pipes inside cells and code spans', () => {
  const md = [
    '| Обозначение | Название | В коде | Когда истина |',
    '| --- | --- | --- | --- |',
    '| A ∨ B | Дизъюнкция, ИЛИ | `A \\|\\| B` | Хотя бы один 1 |',
    '| A → B | Импликация | `!A \\|\\| B` | Не (1 и 0) |',
  ].join('\n');
  assert.equal(
    renderMarkdown(md),
    '<div class="md-table-wrap"><table>' +
      '<thead><tr><th>Обозначение</th><th>Название</th><th>В коде</th><th>Когда истина</th></tr></thead>' +
      '<tbody>' +
      '<tr><td>A ∨ B</td><td>Дизъюнкция, ИЛИ</td><td><code>A || B</code></td><td>Хотя бы один 1</td></tr>' +
      '<tr><td>A → B</td><td>Импликация</td><td><code>!A || B</code></td><td>Не (1 и 0)</td></tr>' +
      '</tbody></table></div>',
  );
});
