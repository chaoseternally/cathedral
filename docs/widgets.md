# Interactive answers: `ui` blocks and `widget` blocks

An agent answer can contain two kinds of interactive block. Both render
inline in the message, both run offline, and neither can reach your files,
your session, or the network. They differ in who defines the shape:

- **`` ```ui `` blocks** — declarative JSON, validated strictly. The agent
  picks from a fixed catalog of nodes (cards, tables, charts, forms…). Use
  these for data and choices.
- **`` ```widget `` blocks** — raw HTML/CSS/JS in a sandboxed iframe. Use
  only when the catalog cannot express the visualization.

Plain Markdown is still the default. Most answers should be prose, code,
and ordinary tables; reach for a block when a picture or a structured
answer beats paragraphs.

Both renderers (and the auto-repair below) are the `cathedral-widgets`
built-in plugin. Disabling it in Settings → Plugins makes `ui` and
`widget` fences render as ordinary Markdown code blocks, stops repair, and
stops agents from receiving the widget instructions — existing messages
keep their fence text, just without behaviour.

## `ui` blocks: the declarative catalog

One fenced block holds exactly one JSON object — a single root node:

````text
```ui
{"t":"form","title":"Profile","c":[{"t":"field","name":"age","label":"Age","type":"number","min":0,"max":120,"initial":30}]}
```
````

Data only: no HTML, no scripts, no arbitrary properties. Unknown
properties, wrong types, and violated limits are rejected with an error
naming the JSON path (for example `$.c[1].items[0].value: …`) instead of
being silently dropped. A `row`, `card`, `columns`, or `tabs` root with a
few broken children degrades during streaming (the valid siblings render
with a warning); a finished block is validated strictly.

### Node catalog

Every node has a `t` (type) discriminator. Optional properties end in `?`.

| `t` | Properties | Notes |
| --- | --- | --- |
| `row`, `columns`, `card` | `{c:[node…], title?}` | Containers |
| `form` | `{c:[node…], title?}` | Root only (see below); auto-submit |
| `tabs` | `{c:[card…], title?}` | Children must be `card` nodes, each with a required `title` |
| `table` | `{title?, columns:[string], rows:[[string\|number]]}` | Sortable and filterable in the UI; columns unique; one cell per column |
| `progress` | `{label, value, max?, unit?}` | `0 ≤ value ≤ max`; `max` defaults to 100 |
| `sparkline` | `{label, values:[number], unit?}` | Mini trend line |
| `timeline` | `{items:[{time, label}]}` | Both fields are plain strings, shown as given |
| `alert` | `{text, tone?}` | `tone`: `info` (default), `success`, `warn`, `danger` |
| `stat` | `{label, value, tone?, unit?, max?, trend?}` | `value` is a string or finite number; a meter (`max`) requires a numeric value within `[0, max]`; `tone`: `success`, `danger`, `warn` |
| `chips` | `{items:[string]}` | |
| `steps` | `{items:[string]}` | Ordered list |
| `bars` | `{title?, unit?, items:[{label, value}]}` | Values ≥ 0 |
| `line` | `{title?, unit?, items:[{label, value}]}` | Values may be negative |
| `donut` | `{title?, unit?, items:[{label, value}]}` | Values ≥ 0 and must sum to more than 0 |
| `field` | `{name, label, type, options?, min?, max?, step?, required?, initial?}` | Only inside a `form` (see below) |
| `button` | `{label, value}` | Standalone action; clicking sends its string `value` back as a user message (only while no turn is streaming — same restriction as `cathedral.reply` below) |

For charts, the shared `unit` carries the unit (`%`, `USD`, `ms`) — keep
numbers out of the category labels themselves.

### Limits

| Limit | Value |
| --- | --- |
| Source length per block | 32,768 characters |
| Nesting depth | 8 |
| Total nodes | 256 |
| Children / items per list | 64 |
| String length | 1,000 characters |
| Field name length | 64 characters, no whitespace, not `__proto__`/`constructor`/`prototype` |

### Placement rules

Three rules are structural, not stylistic:

- **`form` is root-only.** A form nested inside a card is rejected. A form
  must contain at least one `field`.
- **`field` lives only inside a form**, and field names must be unique
  within the form.
- **`button` is never inside a form.** It is a standalone node; clicking it
  sends its `value` back as a user message.

`tabs` children must be `card` nodes with a `title` — an untitled tab has
no label to click.

### Fields

| `type` | Extra rules |
| --- | --- |
| `text` | `initial` is a string |
| `number`, `slider` | `min`/`max`/`step` allowed here only (`min ≤ max`, `step > 0`); `initial` is a number inside `[min, max]` |
| `select`, `radio`, `segmented` | `options` required: unique, non-empty strings; `initial` must be one of them |
| `checks` | `options` required as above; `initial` is an array of distinct options |
| `switch` | `initial` is a boolean |

`options` on any other field type, and `min`/`max`/`step` on
`text`/`switch`/choice fields, are rejected. `required` is a boolean on
any type.

### Forms replace the composer

If the **last completed** assistant message ends with a closed `ui` block
whose root is a `form`, that form takes the composer's place until you
answer it or switch back to text ("Write text" in the form bar; your text
draft, attachments, skills, and references are untouched and restored
exactly). Details:

- The form is inert while streaming and while an approval is pending; it
  re-enables when the turn settles.
- Unsent field values are remembered **in memory only**, for the most
  recent form of the session. Reloading the page loses them (your text
  draft, by contrast, is persisted — see
  [sessions-and-chat.md](sessions-and-chat.md)).
- Submitting sends one user message whose content is a small versioned
  JSON payload — `{"v":1,"kind":"ui-reply","messageId":"<assistant
  message id>","values":{…}}`. That JSON is what the model receives; the
  chat bubble renders a readable snapshot of the submitted values instead.
  If the originating form can no longer be found (pruned or regenerated),
  the bubble falls back to one `name: value` line per field.
- Editing that submitted user message re-opens the full form prefilled
  with the submitted values. Regenerating or forking keeps the reply JSON
  intact and still bound to its form.

### Streaming behaviour

`ui` blocks render incrementally as the JSON streams in (layout roots
first), so a long answer does not pop in all at once. While the turn is
live — or the fence is still open — the block is inert: nothing in it can
be clicked until the assistant message is complete.

## `widget` blocks: raw HTML in a sandbox

For a custom simulation the catalog cannot express, the agent may emit:

````text
```widget Optional title
<button id="pick">Option A</button>
<script>
  document.getElementById('pick').addEventListener('click', () => {
    cathedral.reply({choice: 'a'}, 'Picked');
  });
</script>
```
````

The code is inserted verbatim into a sandboxed iframe document. Nothing is
fetched, built, or transpiled. The title after `widget` is only a label
for the code view.

### What the sandbox allows and forbids

- The iframe carries `sandbox="allow-scripts"` and **no**
  `allow-same-origin`: the widget runs on an opaque origin with no access
  to the host page, your cookies, `localStorage`, or Cathedral's session.
- A Content Security Policy allows only inline scripts/styles and
  `data:`/`blob:` images and fonts:
  `default-src 'none'; script-src 'unsafe-inline'; style-src
  'unsafe-inline'; img-src data: blob:; font-src data:`. External
  scripts, CDNs, stylesheets, and `fetch` calls are blocked by
  construction — assume you are offline.
- Use inline SVG/Canvas and vanilla JS. There is no module system and no
  network.
- Errors (`window` errors, unhandled promise rejections, CSP violations)
  are reported to the host, not swallowed silently (see auto-repair below).

### Theme and base styles

The host injects Cathedral's current theme as CSS custom properties and
pushes updates when the theme changes (without reloading the widget):

`--bg`, `--surface`, `--border`, `--text`, `--text-muted`, `--accent`,
`--ok`, `--warn`, `--danger`, `--radius`, `--font-sans`, `--font-mono`.

Base styles are preloaded for `button`, `input`, `select`, `textarea`,
`table`, `code`, `pre`, `hr`, and links, on a transparent background at
13px. The iframe height follows the widget's content, clamped to
48–760px — design for the container width; assume no fixed viewport
height, and let the layout reflow instead of measuring pixels.

### `cathedral.reply(data, label)`

The one bridge back to the chat:

- `cathedral.reply(data, label)` sends a user message. With both
  arguments it reads `"<label>: <data>"`; with only a label it sends the
  label; with only data it sends the data stringified (strings verbatim,
  other values as JSON).
- It works **only inside a real user activation** (click, tap, keypress).
  Calls from timers, page load, or animation loops are silently dropped.
  Call it directly in the click/key handler — never debounce it into a
  `setTimeout`, or the activation window will have closed.
- The reply becomes a plain user turn through a low-level send — but
  **only while no turn is streaming**. A click during streaming is refused
  with a visible error; it is never queued or steered for you. Your
  composer draft and attachments are left untouched either way: the send
  carries only the widget's own text.

### Auto-repair ("widget doctor")

A widget that throws at runtime gets up to **three** repair attempts once
the turn has settled (errors seen mid-stream are held until then). Each
attempt asks the session's model for a corrected, self-contained version
of the code; the candidate is mounted in a probe iframe and must report
ready, render non-empty, and stay error-free for about 800 ms (4 s probe
timeout) before it replaces the broken block in the message. If all
attempts fail, the original broken code stays, and the failure is
remembered in your browser so the same widget is not retried on every
render of the same message. Repair is best-effort convenience, not a
correctness guarantee — a widget can render without errors and still be
wrong.

Every widget also has a code/preview toggle, so you can read exactly what
ran.

## Choosing between the three

| Need | Use |
| --- | --- |
| Explanation, code, ordinary table | Markdown |
| A chart, a status summary, a comparison table | `ui` block |
| Pick one of a few options / fill in details | `ui` `button`, or a trailing `ui` `form` |
| A simulation, a custom diagram, bespoke interaction | `widget` block |

If you are writing the prompt that produces these: ask for a `ui` form
when you want the answer collected in fields, a `button` when one click
should answer, and reserve `widget` for visuals that genuinely need
canvas/SVG. A block that errors on validation shows its JSON-path error
in the chat — that is deliberate, so a malformed answer is visible rather
than quietly missing.
