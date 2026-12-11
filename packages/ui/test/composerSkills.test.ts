import test from 'node:test';
import assert from 'node:assert/strict';
import {
  activeSlash,
  attachSkill,
  availableEntries,
  detachSkill,
  missingSkillNames,
  rankSlashEntries,
  removeSlashToken,
  skillChipLabel,
  slashEntries,
  slashSourceBadge,
  toggleSkill,
  type SlashEntry,
} from '../src/composerSkills.ts';

const skills = [
  { name: 'go-backend', description: 'Go services in Cathedral', source: 'project', location: 'p/go/SKILL.md' },
  { name: 'plan', description: 'Writes plans', source: 'global', location: 'g/plan/SKILL.md' },
];
const prompts = [{ name: 'review', description: 'Review the diff', source: 'project' }];
const entries = slashEntries(skills, prompts);

test('activeSlash opens only at the start of a line', () => {
  assert.deepEqual(activeSlash('/', 1), { start: 0, end: 1, query: '' });
  assert.deepEqual(activeSlash('/go', 3), { start: 0, end: 3, query: 'go' });
  assert.deepEqual(activeSlash('first\n/go', 9), { start: 6, end: 9, query: 'go' });
  assert.equal(activeSlash('  /go', 5), null, 'indented slash is not a command');
});

test('paths and URLs never trigger the slash palette', () => {
  assert.equal(activeSlash('src/foo/bar', 11), null);
  assert.equal(activeSlash('https://example.com/a/b', 22), null);
  assert.equal(activeSlash('see /go', 7), null);
  assert.equal(activeSlash('/go arg', 7), null, 'whitespace closes the query');
  assert.equal(activeSlash('', 0), null);
});

test('rankSlashEntries lists skills before prompts and ranks by name', () => {
  const empty = rankSlashEntries(entries, '');
  assert.deepEqual(
    empty.map((entry) => `${entry.kind}:${entry.name}`),
    ['skill:go-backend', 'skill:plan', 'prompt:review'],
  );
  const go = rankSlashEntries(entries, 'go');
  assert.deepEqual(go.map((entry) => entry.name), ['go-backend']);
  const desc = rankSlashEntries(entries, 'diff');
  assert.deepEqual(desc.map((entry) => entry.name), ['review']);
  assert.deepEqual(rankSlashEntries(entries, 'zzz'), []);
});

test('prompts are offered only when the slash starts the draft', () => {
  const atStart = activeSlash('/rev', 4)!;
  assert.deepEqual(
    availableEntries(entries, atStart).map((entry) => `${entry.kind}:${entry.name}`),
    ['skill:go-backend', 'skill:plan', 'prompt:review'],
  );
  const secondLine = 'ask about it\n/rev';
  const range = activeSlash(secondLine, secondLine.length)!;
  assert.deepEqual(
    availableEntries(entries, range).map((entry) => entry.name),
    ['go-backend', 'plan'],
  );
  assert.deepEqual(availableEntries(entries, null), []);
});

test('a skill wins a tie against a prompt with the same name', () => {
  const both = slashEntries(
    [{ name: 'review', description: '', source: 'project', location: 'p/review/SKILL.md' }],
    [{ name: 'review', description: '', source: 'project' }],
  );
  assert.deepEqual(
    rankSlashEntries(both, 'review').map((entry) => entry.kind),
    ['skill', 'prompt'],
  );
});

test('attachSkill deduplicates and keeps pick order', () => {
  assert.deepEqual(attachSkill([], 'plan'), ['plan']);
  assert.deepEqual(attachSkill(['plan'], 'go-backend'), ['plan', 'go-backend']);
  assert.deepEqual(attachSkill(['plan'], 'plan'), ['plan']);
  assert.deepEqual(attachSkill(['plan'], '  '), ['plan']);
  assert.deepEqual(attachSkill(['plan', 'a'], 'plan'), ['plan', 'a']);
});

test('detachSkill and toggleSkill remove one chip', () => {
  assert.deepEqual(detachSkill(['plan', 'audit'], 'plan'), ['audit']);
  assert.deepEqual(detachSkill(['plan'], 'missing'), ['plan']);
  assert.deepEqual(toggleSkill(['plan'], 'audit'), ['plan', 'audit']);
  assert.deepEqual(toggleSkill(['plan', 'audit'], 'plan'), ['audit']);
  assert.equal(skillChipLabel('go-backend'), 'Skill: go-backend');
});

test('removeSlashToken keeps the rest of the draft and the caret', () => {
  const text = 'first\n/go';
  assert.deepEqual(removeSlashToken(text, activeSlash(text, text.length)!), {
    text: 'first\n',
    caret: 6,
  });
  const solo = '/go';
  assert.deepEqual(removeSlashToken(solo, activeSlash(solo, solo.length)!), { text: '', caret: 0 });
  const nextLine = '/go\ndo the thing';
  assert.deepEqual(removeSlashToken(nextLine, activeSlash(nextLine, 3)!), {
    text: 'do the thing',
    caret: 0,
  });
});

test('missing skills are reported for the chip warning', () => {
  assert.deepEqual(missingSkillNames(['plan'], entries), []);
  assert.deepEqual(missingSkillNames(['plan', 'deleted'], entries), ['deleted']);
  // A prompt name is never a skill, even when a prompt of that name exists.
  assert.deepEqual(missingSkillNames(['review'], entries), ['review']);
});

test('rankSlashEntries returns all matching skills by default so the palette can scroll', () => {
  const many = Array.from({ length: 15 }, (_, index) => ({
    name: `skill-${String(index + 1).padStart(2, '0')}`,
    description: 'Skill',
    source: 'global',
    location: `g/${index + 1}/SKILL.md`,
  }));
  const all = slashEntries(many, []);
  assert.equal(rankSlashEntries(all, '').length, 15);
  assert.equal(rankSlashEntries(all, 'skill').length, 15);
  assert.equal(rankSlashEntries(all, '', 5).length, 5);
});

test('the badge falls back to local for an empty source', () => {
  const entry: SlashEntry = { kind: 'prompt', name: 'x', description: '', source: '' };
  assert.equal(slashSourceBadge(entry), 'local');
  assert.equal(slashSourceBadge(entries[1]), 'global');
});

test('agent commands merge as prompts with the agent source', () => {
  const merged = slashEntries(skills, prompts, [
    { name: 'compact', description: 'Summarize the session' },
    { name: 'review-pr', description: 'Review a pull request' },
  ]);
  assert.deepEqual(
    merged.filter((entry) => entry.source === 'agent'),
    [
      { kind: 'prompt', name: 'compact', description: 'Summarize the session', source: 'agent' },
      { kind: 'prompt', name: 'review-pr', description: 'Review a pull request', source: 'agent' },
    ],
  );
  // Agent prompts rank among the other prompts, after the skills.
  assert.deepEqual(
    rankSlashEntries(merged, '').map((entry) => `${entry.kind}:${entry.name}`),
    ['skill:go-backend', 'skill:plan', 'prompt:compact', 'prompt:review', 'prompt:review-pr'],
  );
  const found = rankSlashEntries(merged, 'compact');
  assert.equal(found[0]?.source, 'agent');
});

test('agent commands lose to a skill or prompt with the same name', () => {
  const merged = slashEntries(skills, prompts, [
    { name: 'plan', description: 'agent plan should lose to the skill' },
    { name: 'REVIEW', description: 'agent review should lose to the prompt' },
    { name: 'compact', description: 'kept' },
    { name: 'Compact', description: 'duplicate agent command' },
    { name: '  ', description: 'blank name' },
  ]);
  assert.deepEqual(
    merged.map((entry) => `${entry.kind}:${entry.name}`),
    ['skill:go-backend', 'skill:plan', 'prompt:review', 'prompt:compact'],
  );
  assert.equal(merged.find((entry) => entry.name === 'compact')?.description, 'kept');
});

test('slashEntries without agent commands keeps the previous shape', () => {
  assert.deepEqual(slashEntries(skills, prompts), entries);
  assert.deepEqual(slashEntries(skills, prompts, []), entries);
});
