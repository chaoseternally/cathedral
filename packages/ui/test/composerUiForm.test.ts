import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// UI sources use bundler-style extensionless imports.
register('./ts-extension-hooks.mjs', import.meta.url);
const { extractTrailingUiFormCode, findPendingComposerForm, isUiFormCode } = await import(
  '../src/composerUiForm.ts'
);

const FIELD = { t: 'field', name: 'count', label: 'Count', type: 'number' };
const FORM = JSON.stringify({ t: 'form', title: 'Настройки', c: [FIELD] });
const CARD = JSON.stringify({ t: 'card', c: [{ t: 'stat', label: 'Всего', value: 3 }] });

function assistant(content: string, extra: Record<string, unknown> = {}) {
  return { id: 'msg_1', author: 'assistant', content, status: 'done', ...extra };
}
function trailingForm(prefix = 'Заполните форму:\n') {
  return `${prefix}\`\`\`ui\n${FORM}\n\`\`\`\n`;
}

test('extractTrailingUiFormCode: closed ui fence at the end (trailing blanks allowed)', () => {
  assert.equal(extractTrailingUiFormCode(trailingForm()), FORM);
  assert.equal(extractTrailingUiFormCode(trailingForm().trimEnd()), FORM);
  assert.equal(extractTrailingUiFormCode(`\`\`\`ui\n${FORM}\n\`\`\``), FORM);
  // A longer closing fence still closes.
  assert.equal(extractTrailingUiFormCode(`\`\`\`ui\n${FORM}\n\`\`\`\``), FORM);
  // Windows line endings inside the fence are normalized.
  assert.equal(
    extractTrailingUiFormCode(`текст\r\n\`\`\`ui\r\n${FORM}\r\n\`\`\`\r\n`),
    FORM,
  );
});

test('extractTrailingUiFormCode: text after the fence or unclosed fence is not trailing', () => {
  assert.equal(extractTrailingUiFormCode(`${trailingForm()}после формы текст`), null);
  assert.equal(extractTrailingUiFormCode(`\`\`\`ui\n${FORM}\nпосле`), null);
  assert.equal(extractTrailingUiFormCode('просто текст без fence'), null);
  assert.equal(extractTrailingUiFormCode(''), null);
});

test('extractTrailingUiFormCode: ui fence inside another code fence stays literal', () => {
  const text = ['````markdown', '```ui', FORM, '```', '````'].join('\n');
  assert.equal(extractTrailingUiFormCode(text), null);
});

test('extractTrailingUiFormCode: the last ui block wins when several are present', () => {
  const text = `\`\`\`ui\n${CARD}\n\`\`\`\nпромежуточный текст\n\`\`\`ui\n${FORM}\n\`\`\``;
  assert.equal(extractTrailingUiFormCode(text), FORM);
});

test('isUiFormCode: only a form root with children qualifies', () => {
  assert.equal(isUiFormCode(FORM), true);
  assert.equal(isUiFormCode(CARD), false);
  assert.equal(isUiFormCode('{"t":"form"}'), false);
  assert.equal(isUiFormCode(JSON.stringify(FIELD)), false);
  assert.equal(isUiFormCode('не json'), false);
  assert.equal(isUiFormCode('[1,2]'), false);
});

test('findPendingComposerForm: last completed assistant message ending in a ui form', () => {
  const messages = [
    { id: 'u1', author: 'user', content: 'привет', status: 'done' },
    assistant(trailingForm()),
  ];
  assert.deepEqual(findPendingComposerForm(messages), { messageId: 'msg_1', code: FORM });
});

test('findPendingComposerForm: legacy assistant row without status still counts as completed', () => {
  const messages = [{ id: 'msg_9', author: 'assistant', content: trailingForm() }];
  assert.deepEqual(findPendingComposerForm(messages as never), { messageId: 'msg_9', code: FORM });
});

test('findPendingComposerForm: answered, streaming or unfinished forms never take over', () => {
  const answered = [
    assistant(trailingForm()),
    { id: 'u2', author: 'user', content: 'ответ текстом', status: 'done' },
  ];
  assert.equal(findPendingComposerForm(answered), null);

  const pending = [assistant(trailingForm())];
  assert.equal(findPendingComposerForm(pending, { streaming: true }), null);

  for (const status of ['streaming', 'error', 'cancelled', 'interrupted']) {
    assert.equal(
      findPendingComposerForm([assistant(trailingForm(), { status })]),
      null,
      `status ${status} is not completed`,
    );
  }
  assert.equal(findPendingComposerForm([]), null);
  assert.equal(findPendingComposerForm([assistant('обычный ответ без формы')]), null);
});

test('findPendingComposerForm: display-only ui blocks and invalid JSON stay in the message', () => {
  assert.equal(findPendingComposerForm([assistant(`\`\`\`ui\n${CARD}\n\`\`\``)]), null);
  assert.equal(findPendingComposerForm([assistant('```ui\n{не json}\n```')]), null);
  assert.equal(findPendingComposerForm([assistant(`${trailingForm()}подпись после`)]), null);
});

test('findPendingComposerForm: form assembled from saved text parts is detected', () => {
  const message = assistant('', {
    parts: [
      { part_type: 'thinking', text: 'думаю', tool_calls: [] },
      { part_type: 'text', text: trailingForm(), tool_calls: [] },
    ],
  });
  assert.deepEqual(findPendingComposerForm([message]), { messageId: 'msg_1', code: FORM });
});

test('titled forms are supported and invalid forms never replace the composer', () => {
  assert.equal(findPendingComposerForm([assistant(trailingForm().replace('ui', 'ui Title'))])?.code, FORM);
  assert.equal(findPendingComposerForm([assistant(trailingForm().replace(FORM, '{"t":"form","c":[]}'))]), null);
});

test('switching sessions isolates unsubmitted fields; fork and rewind follow active message IDs', async () => {
  const { formDraft, replyFormSource } = await import('../src/composerUiForm.ts');
  const workspace = {};
  const original = assistant(trailingForm());
  const draft = formDraft(workspace, 'session', original.id);
  draft.save({ count: 0 });
  assert.equal(formDraft(workspace, 'other', original.id).initial, undefined);
  assert.deepEqual(formDraft(workspace, 'session', original.id).initial, { count: 0 });
  const fork = { ...original, id: 'cloned' };
  assert.deepEqual(replyFormSource([fork], original.id, fork.id), { messageId: fork.id, code: FORM });
  assert.equal(replyFormSource([fork], original.id, 'missing'), null);
  const history = [original, { author: 'user', id: 'reply', content: 'answer' }];
  draft.clear();
  assert.equal(findPendingComposerForm(history), null);
  assert.equal(findPendingComposerForm(history.slice(0, 1))?.messageId, original.id);
  assert.equal(formDraft(workspace, 'session', original.id).initial, undefined);
});
