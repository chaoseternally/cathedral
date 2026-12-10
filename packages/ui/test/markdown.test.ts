import assert from 'node:assert/strict';
import test from 'node:test';
import { renderMarkdown } from '../src/markdown.ts';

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
