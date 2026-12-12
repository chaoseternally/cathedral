import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync } from 'node:child_process';

const host = process.argv[2];
if (!host) {
  console.error('usage: node git.mjs <host>');
  process.exit(1);
}

async function j(url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}
const post = (url, payload) =>
  j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });

function fail(message, extra) {
  console.error('GIT FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(condition, message, extra) {
  if (!condition) fail(message, extra);
}

const base = fs.mkdtempSync(path.join(os.tmpdir(), 'cath-git-'));
const repo = path.join(base, 'repo');
fs.mkdirSync(path.join(repo, 'src'), { recursive: true });
const git = (...args) =>
  execFileSync('git', ['-C', repo, ...args], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });

const write = (rel, data) => fs.writeFileSync(path.join(repo, rel), data);
const read = (rel) => fs.readFileSync(path.join(repo, rel), 'utf8');

try {
  git('init', '-q');
  // Keep the test hermetic: never depend on the machine's git identity or
  // GPG signing agent, both of which can be unset or locked.
  git('config', 'user.name', 'Cathedral Smoke');
  git('config', 'user.email', 'smoke@cathedral.local');
  git('config', 'commit.gpgsign', 'false');
  write('both.txt', 'one\n');
  write('move.txt', 'move\n');
  write('src/app.ts', 'export const a = 1;\n');
  git('add', '-A');
  // A real commit through git, with the hermetic identity configured above.
  git('commit', '-q', '-m', 'init');

  write('both.txt', 'two\n');
  git('add', 'both.txt');
  write('both.txt', 'three\n');
  write('work.txt', 'work\n');
  write('new.txt', 'new file\n');
  write('blob.bin', Buffer.from([0, 1, 2, 3, 0, 255]));
  write('big.txt', 'x'.repeat(1024 * 1024 + 64));
  git('mv', 'move.txt', 'renamed.txt');

  const opened = await post('/api/projects/open', { path: repo });
  expect(opened.status === 200, 'open repository', opened);
  const projectId = opened.body.id;

  const status = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/status');
  expect(status.status === 200 && status.body.is_git === true, 'git status', status);
  const stagedPaths = status.body.staged.map((c) => c.path);
  const unstagedPaths = status.body.unstaged.map((c) => c.path);
  expect(status.body.staged.every((c) => c.status !== '??'), 'untracked must not be staged', status.body.staged);
  expect(stagedPaths.includes('both.txt'), 'both.txt staged', status.body.staged);
  expect(unstagedPaths.includes('both.txt'), 'both.txt changed in the worktree too', status.body.unstaged);
  expect(unstagedPaths.includes('work.txt'), 'worktree-only change listed', status.body.unstaged);
  const untracked = status.body.unstaged.filter((c) => c.untracked).map((c) => c.path);
  expect(['new.txt', 'blob.bin', 'big.txt'].every((p) => untracked.includes(p)), 'untracked listed in Unstaged', status.body.unstaged);
  const rename = status.body.staged.find((c) => c.path === 'renamed.txt');
  expect(rename && rename.old_path === 'move.txt' && rename.status === 'R', 'rename keeps old and new path', rename);

  const textFile = await j('/api/projects/' + projectId + '/file?path=src/app.ts');
  expect(textFile.status === 200 && textFile.body.content === 'export const a = 1;\n', 'file read', textFile);
  expect(textFile.body.is_binary === false && textFile.body.truncated === false, 'text metadata', textFile.body);

  const binaryFile = await j('/api/projects/' + projectId + '/file?path=blob.bin');
  expect(binaryFile.status === 200 && binaryFile.body.is_binary === true && binaryFile.body.content === '', 'binary placeholder', binaryFile.body);
  expect(binaryFile.body.size === 6, 'binary size', binaryFile.body);

  const bigFile = await j('/api/projects/' + projectId + '/file?path=big.txt');
  expect(bigFile.status === 200 && bigFile.body.truncated === true, 'large file truncated', bigFile.body);
  expect(bigFile.body.content.length <= 1024 * 1024, 'large file content bounded', bigFile.body.content.length);

  // The viewer read behind chat file links may leave the project on an
  // explicit path: an absolute or `../` sibling opens normally, while a
  // missing target is a plain 404 naming the resolved path.
  fs.writeFileSync(path.join(base, 'outside.txt'), 'OUTSIDE\n');
  const siblingAbs = await j(
    '/api/projects/' + projectId + '/file?path=' + encodeURIComponent(path.join(base, 'outside.txt')),
  );
  expect(siblingAbs.status === 200 && siblingAbs.body.content === 'OUTSIDE\n', 'absolute outside file read', siblingAbs);
  const siblingRel = await j('/api/projects/' + projectId + '/file?path=' + encodeURIComponent('../outside.txt'));
  expect(siblingRel.status === 200 && siblingRel.body.content === 'OUTSIDE\n', 'parent-relative outside file read', siblingRel);
  const escape = await j('/api/projects/' + projectId + '/file?path=' + encodeURIComponent('../etc/passwd'));
  expect(escape.status === 404, 'missing parent-relative file is 404', escape);
  // Loose citations resolve inside the workspace by suffix and basename.
  const byName = await j('/api/projects/' + projectId + '/file?path=app.ts');
  expect(
    byName.status === 200 && byName.body.content === 'export const a = 1;\n' && byName.body.path === 'src/app.ts',
    'bare-name citation resolves',
    byName,
  );
  const escapeStage = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/stage', { path: '../x' });
  expect(escapeStage.status === 400, 'stage traversal rejected', escapeStage);

  const stagedBoth = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/diff?scope=staged&path=both.txt');
  expect(stagedBoth.status === 200 && stagedBoth.body.files.length === 1, 'staged diff', stagedBoth);
  const stagedFile = stagedBoth.body.files[0];
  expect(stagedFile.diff_scope === 'staged', 'staged diff scope', stagedFile);
  expect(stagedFile.hunks.length === 1 && stagedFile.hunks[0].hunk_hash.length === 64, 'precomputed hunk hash', stagedFile.hunks);
  expect(stagedFile.hunks[0].lines.includes('-one') && stagedFile.hunks[0].lines.includes('+two'), 'staged hunk content', stagedFile.hunks[0].lines);

  const unstagedBoth = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/diff?scope=unstaged&path=both.txt');
  expect(unstagedBoth.body.files.length === 1, 'unstaged diff', unstagedBoth);
  expect(unstagedBoth.body.files[0].hunks[0].lines.includes('+three'), 'worktree hunk content', unstagedBoth.body.files[0].hunks[0].lines);
  const oldHash = unstagedBoth.body.files[0].hunks[0].hunk_hash;
  expect(oldHash !== stagedFile.hunks[0].hunk_hash, 'staged and worktree hashes differ', [oldHash, stagedFile.hunks[0].hunk_hash]);

  write('both.txt', 'four\n');
  const changedBoth = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/diff?scope=unstaged&path=both.txt');
  expect(changedBoth.body.files[0].hunks[0].hunk_hash !== oldHash, 'hash changes when the hunk changes', changedBoth.body.files[0].hunks[0]);

  const untrackedDiff = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/diff?scope=unstaged&path=new.txt');
  expect(untrackedDiff.body.files.length === 1, 'untracked file has a diff', untrackedDiff);
  expect(untrackedDiff.body.files[0].hunks[0].lines.includes('+new file'), 'untracked synthetic diff', untrackedDiff.body.files[0].hunks[0].lines);

  const binaryDiff = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/diff?scope=unstaged&path=blob.bin');
  expect(binaryDiff.body.files.length === 1 && binaryDiff.body.files[0].is_binary === true, 'binary diff flag', binaryDiff.body.files);

  const fullDiff = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/diff?scope=all');
  const bothScopes = fullDiff.body.files.filter((f) => f.path === 'both.txt').map((f) => f.diff_scope).sort();
  expect(bothScopes.join(',') === 'staged,unstaged', 'full diff merges both groups per file', fullDiff.body.files);
  expect(fullDiff.body.files.every((f) => f.hunks.every((h) => h.hunk_hash.length === 64)), 'all hunks hashed', fullDiff.body.files);

  const stagedNew = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/stage', { path: 'new.txt' });
  expect(stagedNew.status === 200 && stagedNew.body.staged.some((c) => c.path === 'new.txt'), 'stage untracked file', stagedNew.body);
  expect(!stagedNew.body.unstaged.some((c) => c.path === 'new.txt'), 'staged file leaves Unstaged', stagedNew.body.unstaged);
  const unstagedNew = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/unstage', { path: 'new.txt' });
  expect(unstagedNew.status === 200 && unstagedNew.body.unstaged.some((c) => c.path === 'new.txt' && c.untracked), 'unstage returns file to untracked', unstagedNew.body);

  const stagedWork = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/stage', { path: 'work.txt' });
  expect(stagedWork.body.staged.some((c) => c.path === 'work.txt'), 'stage whole worktree file', stagedWork.body);
  const unstagedWork = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/unstage', { path: 'work.txt' });
  expect(unstagedWork.body.unstaged.some((c) => c.path === 'work.txt'), 'unstage whole file', unstagedWork.body);

  const emptyMessage = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/commit', { message: '   ' });
  expect(emptyMessage.status === 400 && /message is required/.test(emptyMessage.body.error || ''), 'empty commit message rejected', emptyMessage);

  const hook = path.join(repo, '.git', 'hooks', 'pre-commit');
  fs.writeFileSync(hook, '#!/bin/sh\necho smoke hook rejected >&2\nexit 1\n', { mode: 0o755 });
  const hookFailure = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/commit', { message: 'should fail' });
  expect(hookFailure.status === 400 && /smoke hook rejected/.test(hookFailure.body.error || ''), 'hook failure surfaces git error', hookFailure);
  const afterHook = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/status');
  expect(afterHook.body.staged.some((c) => c.path === 'both.txt'), 'staged content survives a failed commit', afterHook.body.staged);
  fs.rmSync(hook, { force: true });

  const committed = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/commit', { message: 'smoke commit' });
  expect(committed.status === 200 && committed.body.commit, 'commit succeeds', committed);
  expect(git('show', 'HEAD:both.txt') === 'two\n', 'commit contains only the staged content', git('show', 'HEAD:both.txt'));
  expect(read('both.txt') === 'four\n', 'working copy is not overwritten by commit', read('both.txt'));
  const afterCommit = await j('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/status');
  expect(afterCommit.body.staged.length === 0, 'index is empty after commit', afterCommit.body.staged);
  expect(afterCommit.body.unstaged.some((c) => c.path === 'both.txt'), 'unstaged change remains after commit', afterCommit.body.unstaged);
  expect(afterCommit.body.unstaged.some((c) => c.path === 'new.txt' && c.untracked), 'untracked stays untracked', afterCommit.body.unstaged);

  const nothingStaged = await post('/api/projects/' + projectId + '/plugins/cathedral-git/api/git/commit', { message: 'empty' });
  expect(nothingStaged.status === 400 && /nothing staged/.test(nothingStaged.body.error || ''), 'empty index rejected', nothingStaged);

  const nonGit = path.join(base, 'plain');
  fs.mkdirSync(nonGit);
  const plain = await post('/api/projects/open', { path: nonGit });
  const plainStatus = await j('/api/projects/' + plain.body.id + '/plugins/cathedral-git/api/git/status');
  expect(plainStatus.status === 200 && plainStatus.body.is_git === false, 'non-git project status', plainStatus.body);
  const plainDiff = await j('/api/projects/' + plain.body.id + '/plugins/cathedral-git/api/git/diff?scope=all');
  expect(plainDiff.status === 200 && plainDiff.body.files.length === 0, 'non-git project diff', plainDiff.body);

  // Dependency proof: cathedral-worktree requires cathedral-git, so
  // disabling git cascades onto worktree and both plugin route families
  // go away together; re-enabling restores them.
  const put = (url, payload) =>
    j(url, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const probeSession = await post('/api/sessions', { title: 'worktree probe' });
  expect((probeSession.status === 200 || probeSession.status === 201) && probeSession.body.id, 'probe session created', probeSession);
  const gitStatusUrl = '/api/projects/' + projectId + '/plugins/cathedral-git/api/git/status';
  const worktreeStatusUrl =
    '/api/plugins/cathedral-worktree/api/sessions/' + probeSession.body.id + '/worktree/status';
  const beforeDisable = await j(worktreeStatusUrl);
  expect(beforeDisable.status === 200, 'worktree status before disable', beforeDisable);

  const disabled = await put('/api/plugins/cathedral-git', { enabled: false });
  expect(
    disabled.status === 200 &&
      disabled.body.enabled === false &&
      (disabled.body.cascaded_disabled || []).includes('cathedral-worktree'),
    'disabling cathedral-git cascades to cathedral-worktree',
    disabled,
  );
  const gitWhileDisabled = await j(gitStatusUrl);
  expect(gitWhileDisabled.status !== 200, 'git routes fail while cathedral-git is disabled', gitWhileDisabled);
  const worktreeWhileDisabled = await j(worktreeStatusUrl);
  expect(
    worktreeWhileDisabled.status !== 200,
    'worktree routes fail while cascade-disabled',
    worktreeWhileDisabled,
  );

  const reGit = await put('/api/plugins/cathedral-git', { enabled: true });
  expect(reGit.status === 200 && reGit.body.enabled === true, 're-enable cathedral-git', reGit);
  const reWorktree = await put('/api/plugins/cathedral-worktree', { enabled: true });
  expect(reWorktree.status === 200 && reWorktree.body.enabled === true, 're-enable cathedral-worktree', reWorktree);
  const gitRestored = await j(gitStatusUrl);
  expect(gitRestored.status === 200 && gitRestored.body.is_git === true, 'git routes restored', gitRestored);
  const worktreeRestored = await j(worktreeStatusUrl);
  expect(worktreeRestored.status === 200, 'worktree routes restored', worktreeRestored);

  console.log('Git workspace ok: split staged/unstaged, renames and untracked, binary + large files, hashed hunks, file-scoped stage/unstage, staged-only commit with hook error surfaced, git->worktree cascade disable');
} finally {
  fs.rmSync(base, { recursive: true, force: true });
}
