# Image Attachments

Status: implemented. Builds on the global `~/.cathedral` home from
`docs/specs/home-layout.md`.

## Purpose

Cathedral accepts images from the clipboard or a native file picker, keeps
them as local drafts until send, uploads them to the owning session, persists
metadata in SQLite, serves the original and a thumbnail, and serializes real
images to vision-capable providers. Workspace files and folders keep using
`@` references and drag-and-drop; the paperclip is only the image picker.

## Contract

`Cathedral.Contract.Attachment` is the public metadata:

```text
id, session_id, name, mime, size, width, height, has_thumbnail, created_at
```

No filesystem path ever crosses the wire contract. `MessageNode.attachments`
is a list, so one message may carry many images. `ModelInfo.supports_images`
is three-state:

- `Some true` / `true`: insert images;
- `Some false` / `false`: block insertion and reject a send server-side;
- `None` / absent: allow, but show
  `Vision support has not been confirmed for this model.`

## Limits and formats

| Limit | Value |
|---|---:|
| One image | 10 MiB |
| Aggregate per message | 80 MiB |
| Count per message | 100 |
| Upload request body | 16 MiB |

Supported real content: `image/gif`, `image/jpeg`, `image/png`, `image/webp`.
The Go boundary decodes the base64 data URL, sniffs the magic bytes, rejects a
declared MIME that does not match the bytes and enforces the 10 MiB limit
before writing. Flick enforces the count and aggregate limits when a message
is submitted. The browser applies the same limits early.

## Storage

```text
~/.cathedral/attachments/<session_id>/
├── <attachment_id>.png|jpg|gif|webp
└── <attachment_id>_thumbnail.webp|jpg|png
```

The `attachments` table stores metadata plus `storage_path` and
`thumbnail_path`; the bytes live only on disk. `messages.attachments_json`
stores the public metadata snapshot for the message tree. The session id in a
request is always checked against the stored row, so an id from another session
is a 404. Missing or unreadable files answer 404 instead of a daemon error.

Schema migration adds `messages.attachments_json`, the `attachments` table and
`idx_attachments_session`; existing databases migrate in place.

## Upload and send lifecycle

`POST /api/sessions/:id/attachments` accepts one image:

```json
{
  "name": "image.png",
  "mime": "image/png",
  "data_url": "data:image/png;base64,...",
  "thumbnail": "data:image/webp;base64,...",
  "width": 1600,
  "height": 900
}
```

`thumbnail` may be omitted. `GET .../attachments/:attachment_id` serves the
original, `GET .../attachments/:attachment_id/thumbnail` the thumbnail, and
`DELETE .../attachments/:attachment_id` removes row and files.

Nothing uploads when an image is pasted. The per-session draft holds the
browser `File`, an object URL, dimensions and, after a successful upload, the
attachment id. Sending:

1. uploads only drafts without an id (two concurrent workers);
2. keeps successful ids when another upload fails;
3. submits `attachment_ids` with the message;
4. clears text and image drafts only after the message is accepted.

A failed upload or send preserves the text draft, previews and completed ids,
so retry never duplicates a successful upload. Drafts are keyed by session, so
pane switching and switching away/back keep independent drafts. Object URLs are
revoked when a draft is removed, sent, its session is deleted, or the workspace
disposes. Page reload does not persist drafts.

## Preprocessing and viewing

Before upload, PNG/JPEG over 2000px on the long side are downscaled with aspect
ratio preserved and never upscaled. GIF and WebP bytes are not modified.
Thumbnails are ~320px WebP with JPEG as the encoder fallback. The timeline
renders thumbnails; clicking one opens a `Teleport`-based overlay viewer with
the original, Escape/close/backdrop dismissal and a scroll lock. No image
viewer dependency is added.

## Vision capability

- OpenAI-compatible: an explicit `supports_images`/`vision`/`attachment`
  boolean or `capabilities.vision/images`, then `modalities.input` containing
  `image` or any `image/*` MIME type (OpenCode Go publishes concrete MIME
  types), then `architecture.input_modalities`. Missing metadata stays unknown.
- ACP: `initialize.agentCapabilities.promptCapabilities.image` is carried to
  every model of that agent.
- Fake provider: `fake-default` is true, `fake-alt` is false,
  `fake-no-window` is unknown, so all three UI states are testable.

Changing the model recomputes the composer state; explicitly false disables
clipboard, picker and send entry points.

## Provider serialization

- OpenAI-compatible: each branch user message with images becomes content parts
  `text` + `image_url` with a `data:` URL read from the attachment row. Images on
  the active branch are rebuilt for every turn, including follow-ups and forks.
- ACP: the current prompt carries `text` plus `{type:"image", mimeType, data}`
  blocks. Text history is transferred to a new ACP session; previous images are
  intentionally not replayed as native history.
- Fake: accepts the same message flow and reports `[images: N]` in its reply.
- Missing files are skipped during serialization instead of sending a path.

Context estimation adds, per image, `85 + 170 × ceil(width/512) × ceil(height/512)`
tokens, or 1000 when dimensions are unknown. This is an approximation, not a
provider-reported count.

## Fork and deletion

A fork clones each message attachment with a fresh id, copies original and
thumbnail bytes into the new session directory and inserts the new rows in the
same transaction as the forked messages. A fork keeps working if the original
session is deleted. Deleting a session removes its attachment directory.

## Verification

- `AttachmentsTest`: MIME set, extensions, limits, paths, image-token estimate.
- `packages/ui/test/attachments.test.ts`: early validation, count/aggregate
  limits, naming, size formatting.
- `tests/smoke/attachments.mjs`: upload, metadata, byte-identical serving,
  thumbnail, 10 MiB and 16 MiB request limits, cross-session 404, delete,
  message + history, fake-provider view, fork file copy and deletion
  independence, missing-file 404.
- `tests/smoke/vision.mjs`: three OpenAI capability states, `image_url` parts,
  image history across turns, backend rejection for an explicit text-only model.
- `tests/smoke/acp.mjs`: ACP capability mapping, image blocks in the current
  prompt, text-only transfer to a new ACP session.
