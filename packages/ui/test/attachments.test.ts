import test from 'node:test';
import assert from 'node:assert/strict';
import {
  MAX_IMAGE_BYTES,
  draftLimitError,
  extensionFor,
  formatBytes,
  isSupportedImageType,
  totalBytes,
  uploadName,
  validateImageFile,
  visionStateFor,
} from '../src/attachments.ts';
import type { ImageDraft } from '../src/types.ts';

function draft(size: number): ImageDraft {
  return {
    key: 'k',
    file: { name: 'x.png', type: 'image/png', size } as File,
    previewUrl: 'blob:x',
    name: 'x.png',
    mime: 'image/png',
    size,
    width: 1,
    height: 1,
  };
}

test('accepts exactly GIF, JPEG, PNG and WebP', () => {
  for (const mime of ['image/gif', 'image/jpeg', 'image/png', 'image/webp', 'IMAGE/PNG']) {
    assert.equal(isSupportedImageType(mime), true);
  }
  assert.equal(isSupportedImageType('image/svg+xml'), false);
  assert.equal(isSupportedImageType('application/pdf'), false);
});

test('vision capability keeps unknown distinct from unsupported', () => {
  assert.equal(visionStateFor(true), 'yes');
  assert.equal(visionStateFor(false), 'no');
  assert.equal(visionStateFor(undefined), 'unknown');
  assert.equal(visionStateFor(null), 'unknown');
});

test('rejects oversized and empty files before any upload', () => {
  assert.equal(validateImageFile({ type: 'image/png', size: MAX_IMAGE_BYTES }), '');
  assert.match(validateImageFile({ type: 'image/png', size: MAX_IMAGE_BYTES + 1 }), /10 MiB/);
  assert.match(validateImageFile({ type: 'image/png', size: 0 }), /пуст/);
  assert.match(validateImageFile({ type: 'image/svg+xml', size: 10 }), /GIF/);
});

test('enforces the 100-image and 80 MiB message limits', () => {
  const hundred = Array.from({ length: 100 }, () => draft(1));
  assert.equal(draftLimitError(hundred, 1, 1), 'Не больше 100 изображений в сообщении.');
  assert.equal(draftLimitError([draft(MAX_IMAGE_BYTES)], 0, 0), '');
  assert.equal(draftLimitError([], 0, MAX_IMAGE_BYTES * 9), 'Суммарный размер изображений больше 80 MiB.');
});

test('names and extensions keep the resulting MIME type', () => {
  assert.equal(extensionFor('image/jpeg'), 'jpg');
  assert.equal(extensionFor('image/webp'), 'webp');
  assert.equal(uploadName('', 'image/png'), 'image.png');
  assert.equal(uploadName('shot.png', 'image/png'), 'shot.png');
});

test('formats sizes compactly and sums drafts', () => {
  assert.equal(formatBytes(512), '512 B');
  assert.equal(formatBytes(2048), '2 KiB');
  assert.equal(formatBytes(1.5 * 1024 * 1024), '1.5 MiB');
  assert.equal(totalBytes([draft(4), draft(6)]), 10);
});
