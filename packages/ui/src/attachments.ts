import type { ImageDraft } from './types';

export const MAX_IMAGE_BYTES = 10 * 1024 * 1024;
export const MAX_TOTAL_BYTES = 80 * 1024 * 1024;
export const MAX_IMAGE_COUNT = 100;
export const MAX_LONG_SIDE = 2000;
export const THUMBNAIL_SIDE = 320;

export const SUPPORTED_IMAGE_TYPES = ['image/gif', 'image/jpeg', 'image/png', 'image/webp'] as const;

export type VisionState = 'yes' | 'no' | 'unknown';

/** Three-state model capability: unknown is never treated as unsupported. */
export function visionStateFor(support: boolean | null | undefined): VisionState {
  if (support === false) return 'no';
  if (support === true) return 'yes';
  return 'unknown';
}

export function isSupportedImageType(mime: string): boolean {
  return (SUPPORTED_IMAGE_TYPES as readonly string[]).includes(mime.toLowerCase());
}

/** Early usability check; the daemon re-validates real bytes and size. */
export function validateImageFile(file: { type: string; size: number }): string {
  if (!isSupportedImageType(file.type)) return 'Только GIF, JPEG, PNG и WebP.';
  if (file.size > MAX_IMAGE_BYTES) return 'Изображение больше 10 MiB.';
  if (file.size === 0) return 'Файл изображения пуст.';
  return '';
}

export function formatBytes(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KiB`;
  return `${bytes} B`;
}

export function extensionFor(mime: string): string {
  switch (mime.toLowerCase()) {
    case 'image/png': return 'png';
    case 'image/jpeg': return 'jpg';
    case 'image/gif': return 'gif';
    case 'image/webp': return 'webp';
    default: return 'bin';
  }
}

export function uploadName(name: string, mime: string): string {
  return name.trim() || `image.${extensionFor(mime)}`;
}

export function totalBytes(drafts: readonly ImageDraft[]): number {
  return drafts.reduce((sum, draft) => sum + draft.size, 0);
}

export function draftLimitError(
  drafts: readonly ImageDraft[],
  incomingCount: number,
  incomingBytes: number,
): string {
  if (drafts.length + incomingCount > MAX_IMAGE_COUNT) return 'Не больше 100 изображений в сообщении.';
  if (totalBytes(drafts) + incomingBytes > MAX_TOTAL_BYTES) return 'Суммарный размер изображений больше 80 MiB.';
  return '';
}

interface LoadedImage {
  image: HTMLImageElement;
  url: string;
  width: number;
  height: number;
}

function loadImage(file: File): Promise<LoadedImage> {
  const url = URL.createObjectURL(file);
  return new Promise((resolve, reject) => {
    const image = new Image();
    image.onload = () => resolve({ image, url, width: image.naturalWidth, height: image.naturalHeight });
    image.onerror = () => {
      URL.revokeObjectURL(url);
      reject(new Error('Не удалось прочитать изображение.'));
    };
    image.src = url;
  });
}

function fitted(width: number, height: number, maxSide: number): { width: number; height: number } {
  const longest = Math.max(width, height);
  if (longest <= maxSide) return { width, height };
  const scale = maxSide / longest;
  return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) };
}

function canvasBlob(canvas: HTMLCanvasElement, mime: string, quality: number): Promise<Blob> {
  return new Promise((resolve, reject) => {
    canvas.toBlob((blob) => (blob ? resolve(blob) : reject(new Error('Не удалось подготовить изображение.'))), mime, quality);
  });
}

async function downscaleOriginal(file: File, loaded: LoadedImage): Promise<{ blob: Blob; width: number; height: number }> {
  const size = fitted(loaded.width, loaded.height, MAX_LONG_SIDE);
  if (size.width === loaded.width && size.height === loaded.height) {
    return { blob: file, width: loaded.width, height: loaded.height };
  }
  const canvas = document.createElement('canvas');
  canvas.width = size.width;
  canvas.height = size.height;
  const context = canvas.getContext('2d');
  if (!context) return { blob: file, width: loaded.width, height: loaded.height };
  context.drawImage(loaded.image, 0, 0, size.width, size.height);
  const quality = file.type === 'image/jpeg' ? 0.9 : 1;
  return { blob: await canvasBlob(canvas, file.type, quality), ...size };
}

async function thumbnail(source: CanvasImageSource, width: number, height: number): Promise<Blob | null> {
  const size = fitted(width, height, THUMBNAIL_SIDE);
  const canvas = document.createElement('canvas');
  canvas.width = size.width;
  canvas.height = size.height;
  const context = canvas.getContext('2d');
  if (!context) return null;
  context.drawImage(source, 0, 0, size.width, size.height);
  try {
    const webp = await canvasBlob(canvas, 'image/webp', 0.8);
    if (webp.type === 'image/webp') return webp;
  } catch {
    // Fall back to JPEG below.
  }
  try {
    return await canvasBlob(canvas, 'image/jpeg', 0.8);
  } catch {
    return null;
  }
}

/** Builds a draft preview without uploading anything. */
export async function createDraftImage(file: File): Promise<ImageDraft> {
  const problem = validateImageFile(file);
  if (problem) throw new Error(problem);
  const loaded = await loadImage(file);
  // loadImage's URL is the preview; do not revoke it here.
  return {
    key: crypto.randomUUID(),
    file,
    previewUrl: loaded.url,
    name: uploadName(file.name, file.type),
    mime: file.type,
    size: file.size,
    width: loaded.width,
    height: loaded.height,
  };
}

export interface PreparedUpload {
  name: string;
  mime: string;
  file: Blob;
  thumbnail: Blob | null;
  width: number;
  height: number;
}

/**
 * Downscales PNG/JPEG above 2000px, leaves GIF/WebP untouched, and always
 * renders a ~320px binary thumbnail. Runs only when the user sends the message.
 */
export async function prepareUpload(draft: ImageDraft): Promise<PreparedUpload> {
  const loaded = await loadImage(draft.file);
  try {
    const modifiable = draft.mime === 'image/png' || draft.mime === 'image/jpeg';
    const original = modifiable
      ? await downscaleOriginal(draft.file, loaded)
      : { blob: draft.file, width: loaded.width, height: loaded.height };
    const thumb = await thumbnail(loaded.image, loaded.width, loaded.height);
    return {
      name: draft.name,
      mime: draft.mime,
      file: original.blob,
      thumbnail: thumb,
      width: original.width,
      height: original.height,
    };
  } finally {
    URL.revokeObjectURL(loaded.url);
  }
}
