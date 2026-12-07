# Cathedral Design System (`DESIGN.md`)

Unified UI token layer and reusable Vue 3 component primitives for Cathedral ADE.

## Principles

- **Operate-first precision:** built for daily coding, diff review, and agent orchestration. Consistency and scanability outrank decoration.
- **ThinkPad T440 budget:** zero `backdrop-filter: blur`, zero heavy GPU animations, crisp 1px borders, instant tactile transitions (`110ms–160ms`).
- **Two signature themes:** `blooming-dark` (default) and `blooming-light` (warm stone paper). Both share the Blooming sage/celadon accent family and meet WCAG AA (≥4.5:1) across all text tokens.
- **Lazy showcase:** the interactive workbench lives at `?design-system` or `#/design-system` and is loaded via `defineAsyncComponent` so it adds zero cost to the main Cathedral runtime bundle.

## Themes & Token Contract

Defined in `packages/ui/src/ui/tokens.css` under `[data-ds-theme="blooming-dark"]` and `[data-ds-theme="blooming-light"]`; compact density `[data-ds-density="compact"]` is selectable in Settings → «Палитра» and persisted locally.

| Role | Token | Blooming Dark | Blooming Light |
|---|---|---|---|
| Canvas | `--ds-bg` | `#0a0b0b` | `#f6f5f1` |
| Panel / Chrome | `--ds-bg-panel` | `#111315` | `#eeece6` |
| Elevated Surface | `--ds-bg-elev` | `#181b1e` | `#ffffff` |
| Hover / Active | `--ds-bg-hover` / `--ds-bg-active` | `#202429` / `#272c32` | `#e6e3db` / `#dcd8ce` |
| Structural Border | `--ds-border` / `--ds-border-strong` | `#252a30` / `#3c434c` | `#d5d1c7` / `#b2ada1` |
| Primary / Muted / Dim Ink | `--ds-text` / `--ds-text-muted` / `--ds-text-dim` | `#ebeae6` / `#a4abb3` / `#79828c` | `#16191b` / `#495158` / `#616971` |
| Accent | `--ds-accent` / `--ds-accent-fg` | `#95bcb6` / `#091110` | `#2d6a63` / `#f7faf9` |
| Semantic | `--ds-ok` / `--ds-warn` / `--ds-err` / `--ds-info` / `--ds-branch` | `#8fc185` / `#d4b475` / `#e08686` / `#89aac4` / `#b597b3` | `#2c6b46` / `#8f5f16` / `#b33b42` / `#2d5d85` / `#734b71` |

## Typography

- **UI & prose:** `Geist Variable` (`--ds-font-sans`), tight fixed scale (`11px`, `12px`, `13px`, `14px`, `16px`, `20px`, `26px`).
- **Code, paths & counters:** `Geist Mono Variable` (`--ds-font-mono`) with `font-variant-numeric: tabular-nums`.

## Component Inventory (`packages/ui/src/ui/`)

- `CatIcon` — unified 1.45px-stroke 16×16 SVG icon set (39 icons, no emoji/unicode glyphs in the primitive).
- `CatButton` — `primary | secondary | ghost | ok | danger`, `xs | sm | md`, loading, active, disabled, icon-only.
- `CatBadge` — `neutral | accent | ok | warn | err | info | branch`, status dot, mono mode.
- `CatKbd` — keyboard shortcut caps.
- `CatInput` — text, search (clearable), password (with reveal toggle), label, hint, error, disabled.
- `CatTextarea` — multi-line / mono input with validation state.
- `CatSwitch` — accessible `role="switch"` toggle row.
- `CatSelect` — searchable, grouped, keyboard-navigable dropdown teleported to `body` with automatic theme inheritance.
- `CatTabs` — `underline | segmented | pane` variants with arrow-key navigation.
- `CatCard` — crisp 1px-bordered surface container (`panel | elev | subtle`) with header/body/footer slots.
- `CatCallout` — semantic banner (`info | ok | warn | err | accent`) with optional actions.
- `CatModal` — native `<dialog>` overlay (`sm | md | lg`) with Esc/backdrop close.
- `CatSkeleton` — lightweight low-GPU loading placeholder.
- `CatEmptyState` — instructional empty state with action slot.
