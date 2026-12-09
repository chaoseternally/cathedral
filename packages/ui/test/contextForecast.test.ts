import test from 'node:test';
import assert from 'node:assert/strict';
import { buildContextEstimate, sameReferencePayloads, splitTextDrafts } from '../src/contextForecast.ts';
import type { TextDraft } from '../src/types.ts';

function textDraft(patch: Partial<TextDraft>): TextDraft {
  return {
    key: 'k1',
    name: 'pasted-1.txt',
    mime: 'text/plain',
    content: 'x'.repeat(40),
    bytes: 40,
    lines: 1,
    ...patch,
  };
}

test('a plain estimate carries only the draft and the session model pair', () => {
  assert.deepEqual(buildContextEstimate({}), {});
  assert.deepEqual(buildContextEstimate({ draft: 'hello' }), { draft: 'hello' });
  // Provider/model travel together; a model without a provider still sends
  // the empty provider so the daemon falls back to the session pair.
  assert.deepEqual(buildContextEstimate({ provider: 'fake', model: 'fake-default' }), {
    provider: 'fake',
    model: 'fake-default',
  });
  assert.deepEqual(buildContextEstimate({ provider: 'fake' }), {});
});

test('skills and references are copied into the estimate in pick order', () => {
  const estimate = buildContextEstimate({
    skills: ['go-backend', 'plan'],
    references: [
      { kind: 'file', target: 'src/a.ts' },
      { kind: 'session', target: 'ses_1' },
    ],
  });
  assert.deepEqual(estimate.skills, ['go-backend', 'plan']);
  assert.deepEqual(estimate.references, [
    { kind: 'file', target: 'src/a.ts' },
    { kind: 'session', target: 'ses_1' },
  ]);
});

test('uploaded text drafts travel by id and pending drafts by byte length', () => {
  const drafts = [
    textDraft({ key: 'a', attachmentId: 'att_1', bytes: 4000 }),
    textDraft({ key: 'b', bytes: 8000 }),
    // A draft whose stored byte count was never filled falls back to the
    // UTF-8 length of the body it carries locally.
    textDraft({ key: 'c', bytes: 0, content: 'яя' }),
  ];
  assert.deepEqual(splitTextDrafts(drafts), {
    text_attachment_ids: ['att_1'],
    text_attachments: [{ bytes: 8000 }, { bytes: 4 }],
  });
  const estimate = buildContextEstimate({ textDrafts: drafts });
  assert.deepEqual(estimate.text_attachment_ids, ['att_1']);
  assert.deepEqual(estimate.text_attachments, [{ bytes: 8000 }, { bytes: 4 }]);
  // No text drafts at all: both fields omitted, forecasting a plain turn.
  assert.deepEqual(buildContextEstimate({ textDrafts: [] }), {});
});

test('reference payload comparison is order-sensitive and target-exact', () => {
  const refs = [
    { kind: 'file' as const, target: 'a.txt' },
    { kind: 'session' as const, target: 'ses_1' },
  ];
  assert.equal(sameReferencePayloads(refs, refs.map((ref) => ({ ...ref }))), true);
  assert.equal(sameReferencePayloads(refs, [...refs].reverse()), false);
  assert.equal(sameReferencePayloads(refs, refs.slice(0, 1)), false);
  assert.equal(sameReferencePayloads([], []), true);
});
