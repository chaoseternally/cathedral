# Cathedral UI Design-System Coverage Audit

**Audit date:** 2026-12-07  
**Scope:** `packages/ui/src` and the repository's design-system documentation.  
**Mode:** Static source audit. No application or source files were changed; this report is the only audit artifact.

## A. Executive summary

The UI source contains **56 Vue single-file components**: 14 shared primitives, 41 application/feature components, and the design-system showcase. All 56 were inventoried and assessed. The showcase is counted separately from production UI when describing application adoption, but included in the source-component count.

| Overall component coverage | Count |
|---|---:|
| Complete | 3 |
| Partial | 38 |
| Inconsistent | 15 |
| Missing components | 0 |
| Audited components | 56 |

“Missing components” counts absent concrete components, not missing support patterns. The principal gaps are missing application-wide compact-density behavior and missing accessible keyboard/ARIA behavior in several existing interactions. The implementation has a coherent two-theme token foundation and a useful set of primitives, but adoption is uneven: several primitives are showcase-only, legacy controls remain in production, and most feature styling still uses local pixel values. The system is best described as **a well-defined foundation with partial application integration**, rather than a consistently applied component system.

| Finding severity | Count |
|---|---:|
| Critical | 0 |
| High | 4 |
| Medium | 8 |
| Low | 3 |

### Established design-system baseline

**Documented rules** are taken from `DESIGN.md` and `packages/ui/src/ui/tokens.css`; **observed conventions** are derived from component implementations. The showcase is not treated as proof that production components comply.

- **Colors and surfaces:** `tokens.css:7-47, 75-119` defines Blooming Dark and Light semantic roles for canvas, panel, elevated surface, hover/active, borders, text hierarchy, celadon accent, and semantic status colors. `DESIGN.md:16-25` documents those roles. `styles.css` bridges older `--bg`, `--panel`, `--text`, `--accent`, and status variables to these tokens; many feature styles therefore use legacy aliases rather than the `--ds-*` names directly. The two themes are applied by `useUiShell` (`composables/useUiShell.ts:38-46`).
- **Typography:** `DESIGN.md:27-30` specifies Geist Variable and Geist Mono Variable, with a seven-step 11/12/13/14/16/20/26px scale and tabular numerals for code/paths/counters. The token values are in `tokens.css:145-160`. Actual source also uses many off-scale values; the static search found 191 declarations of literal `font-size: …px` outside the showcase. This count includes specialized/editor text and is an indicator of drift, not a claim that every such value is defective.
- **Spacing and geometry:** the documented spacing scale is 4/8/12/16/20/24/32px (`tokens.css:163-169`); control heights are 24/28/34px (`:171-174`), compact heights 22/25/30px (`:190-194`), and radii 3/4/6/8/12/999px (`:177-182`). Only seven production declarations reference `--ds-space-*`, all in `CatCard.vue`; global source search found 441 geometry declarations containing literal pixel values. Specialized code/terminal dimensions may be intentional; the finding is the weak use of shared scale, not the existence of every custom value.
- **Component conventions:** `DESIGN.md:32-47` lists the 14 primitives and documented variants. `CatButton` has five variants, three sizes, loading/active/disabled/icon-only states; other primitives expose narrower APIs. A shared global focus-visible outline exists in `styles.css:78-84`, but individual controls do not all preserve or expose it consistently. Native buttons/dialogs and explicit ARIA are used in places; other custom interactions are click-only or incomplete.
- **Themes and density:** the theme token definitions are complete in source and the application writes both theme attributes. Compact density is defined only as control-height overrides in `tokens.css`; the application does not set `data-ds-density`, and `useUiShell` has no density setting. The showcase alone toggles the attribute (`DesignSystemPage.vue:192, 212-227`). Thus, both themes are wired at application level, while compact density is not.
- **Responsive and pane behavior:** responsive behavior exists in the application shell and composer (including the composer container queries in `styles.css:2545-2560`), and some feature panes truncate or scroll content. Other panes retain fixed/minimum widths and custom overlays. Static source inspection cannot establish actual clipping or popover placement at runtime; those observations are explicitly marked as needing visual verification.

## B. Complete component inventory

All paths are relative to `packages/ui/src`. “API / notable behavior” records visible source contracts, not every internal implementation detail. Per-component themes, density, accessibility, responsive behavior, and docs are summarized in the coverage matrix.

### 1. Foundation and shared primitives

| Component | Location | Usage / API, variants, and notable states | Documentation |
|---|---|---|---|
| `CatBadge` | `ui/CatBadge.vue` | Compact semantic label; tones `neutral`, `accent`, `ok`, `warn`, `err`, `info`, `branch`; optional dot/mono. | Listed in `DESIGN.md`; showcased. |
| `CatButton` | `ui/CatButton.vue` | Shared action button; variants `primary`, `secondary`, `ghost`, `ok`, `danger`; sizes `xs`, `sm`, `md`; loading, active, disabled, icon-only. | Listed and showcased. |
| `CatCallout` | `ui/CatCallout.vue` | Semantic message/banner; tones `info`, `ok`, `warn`, `err`, `accent`; optional action slot. | Listed and showcased. |
| `CatCard` | `ui/CatCard.vue` | Surface container; `panel`, `elev`, `subtle`; padding `none`, `sm`, `md`, `lg`; header/body/footer slots. | Listed and showcased. |
| `CatEmptyState` | `ui/CatEmptyState.vue` | Empty-state icon/title/description/actions slots. | Listed and showcased. |
| `CatIcon` | `ui/CatIcon.vue` | Inline SVG icon by `CatIconName`, configurable size; implementation has 39 names. | Listed and showcased, but the documented/showcased name list is incomplete. |
| `CatInput` | `ui/CatInput.vue` | Labeled text/search/email/url/number/password input; `sm`/`md`; hint/error/disabled, clear and password reveal. | Listed and showcased. |
| `CatKbd` | `ui/CatKbd.vue` | Keyboard-shortcut cap. | Listed and showcased. |
| `CatModal` | `ui/CatModal.vue` | Native `<dialog>` overlay; `sm`/`md`/`lg`; theme override; close event, Escape and backdrop behavior. | Listed and showcased. |
| `CatSelect` | `ui/CatSelect.vue` | Searchable grouped dropdown, `sm`/`md`, optional label/hint/error/disabled; arrow/Enter/Escape keyboard handling; teleported panel. | Listed and showcased. |
| `CatSkeleton` | `ui/CatSkeleton.vue` | Lightweight loading placeholder; configurable lines/height/width. | Listed and showcased. |
| `CatSwitch` | `ui/CatSwitch.vue` | Button with `role="switch"`, boolean model, optional label/description and disabled state. | Listed and showcased. |
| `CatTabs` | `ui/CatTabs.vue` | `underline`, `segmented`, `pane` variants; model-driven selection and arrow-key handling. | Listed and showcased. |
| `CatTextarea` | `ui/CatTextarea.vue` | Labeled textarea; rows, mono, hint/error/disabled; model value. | Listed and showcased. |

### 2. Application shell, navigation, and workspace

| Component | Location | Usage / API, variants, and notable states | Documentation |
|---|---|---|---|
| `App` | `App.vue` | Application composition root; registers built-in plugin-host components and mounts workspace surfaces. | No component-level documentation. |
| `Root` | `Root.vue` | Selects the lazy-loaded application or design-system route. | No component-level documentation. |
| `CathedralShell` | `components/CathedralShell.vue` | Workspace shell and layout composition. | No component-level documentation. |
| `AppTopbar` | `components/AppTopbar.vue` | Project/branch controls, notices, subagent access and workspace actions. | No component-level documentation. |
| `ActivityBar` | `components/ActivityBar.vue` | Primary navigation; custom inline SVG buttons for chats/files/git/jobs/settings. | No component-level documentation. |
| `AppSidebar` | `components/AppSidebar.vue` | Active left-panel shell and panel selection. | No component-level documentation. |
| `SidebarChats` | `components/SidebarChats.vue` | Session list, active item, rename and delete actions. | No component-level documentation. |
| `SidebarFileTree` | `components/SidebarFileTree.vue` | File tree, file selection and context actions. | No component-level documentation. |
| `SidebarGit` | `components/SidebarGit.vue` | Git status, staging and commit controls. | No component-level documentation. |
| `SidebarJobs` | `components/SidebarJobs.vue` | Cron/job list and creation/removal controls. | No component-level documentation. |
| `SplitPane` | `SplitPane.vue` | Recursive split tree, draggable tabs, pane resizing and tab closing. | No component-level documentation. |
| `PaneView` | `panes/PaneView.vue` | Resolves a tab into its feature pane. | No component-level documentation. |
| `ContextPane` | `panes/ContextPane.vue` | Context inspector with sectioned context data. | No component-level documentation. |
| `ProjectPickerModal` | `components/ProjectPickerModal.vue` | Recent-project selection and directory browsing; search/filter and keyboard handling. | No component-level documentation. |
| `BranchesModal` | `components/BranchesModal.vue` | Chat-branch chooser. | No component-level documentation. |
| `SettingsModal` | `components/SettingsModal.vue` | Settings shell with section navigation and tab content. | No component-level documentation. |
| `ImageViewer` | `panes/ImageViewer.vue` | Full-size attachment overlay, close button and Escape behavior. | No component-level documentation. |

### 3. Settings and configuration

| Component | Location | Usage / API, variants, and notable states | Documentation |
|---|---|---|---|
| `SettingsChatTab` | `components/settings/SettingsChatTab.vue` | Default model/provider selector and chat settings. | No component-level documentation. |
| `SettingsContextTab` | `components/settings/SettingsContextTab.vue` | Context limits and compaction controls. | No component-level documentation. |
| `SettingsHooksTab` | `components/settings/SettingsHooksTab.vue` | Hook list/editor, enable switch, commands and metadata. | No component-level documentation. |
| `SettingsPluginsTab` | `components/settings/SettingsPluginsTab.vue` | Plugin status, capability and permission callouts, enable switches. | No component-level documentation. |
| `SettingsProvidersTab` | `components/settings/SettingsProvidersTab.vue` | Provider/model configuration and refresh controls. | No component-level documentation. |
| `SettingsRolesTab` | `components/settings/SettingsRolesTab.vue` | Role list/editor and model selection. | No component-level documentation. |
| `SettingsSkillsTab` | `components/settings/SettingsSkillsTab.vue` | Skills configuration and empty state. | No component-level documentation. |
| `SettingsSyncTab` | `components/settings/SettingsSyncTab.vue` | Settings export/import controls and textarea. | No component-level documentation. |
| `SettingsTerminalTab` | `components/settings/SettingsTerminalTab.vue` | Terminal settings section composition. | No component-level documentation. |
| `SettingsThemeTab` | `components/settings/SettingsThemeTab.vue` | Blooming Dark/Light theme selection. | No component-level documentation. |
| `TerminalConfigSettings` | `TerminalConfigSettings.vue` | Ghostty config editor, validation/status messages, apply state, terminal preview and palette. | No component-level documentation. |

### 4. Chat, composer, and agent orchestration

| Component | Location | Usage / API, variants, and notable states | Documentation |
|---|---|---|---|
| `ChatPane` | `panes/ChatPane.vue` | Conversation view, approvals, loading/empty states and composer composition. | No component-level documentation. |
| `ChatMessage` | `panes/ChatMessage.vue` | User/assistant message, attachments, fork/action behavior and message content. | No component-level documentation. |
| `ChatComposer` | `panes/ChatComposer.vue` | Prompt entry, model/reasoning selectors, resource and image attachments, send/stop/settings states. | No component-level documentation. |
| `ComposerResourceList` | `panes/ComposerResourceList.vue` | Keyboard-navigable context-resource suggestions/listbox. | No component-level documentation. |
| `ExecutionGroup` | `panes/execution/ExecutionGroup.vue` | Tool/execution group disclosure, status and child rows. | No component-level documentation. |
| `ReasoningBlock` | `panes/execution/ReasoningBlock.vue` | Expandable reasoning/activity summary. | No component-level documentation. |
| `ToolCallRow` | `panes/execution/ToolCallRow.vue` | Tool call/result disclosure and execution status. | No component-level documentation. |
| `SubagentMonitor` | `components/SubagentMonitor.vue` | Subagent status, parent/child details, timeline, cancel/refresh states. | No component-level documentation. |

### 5. Terminal, editor, diff, and selector components

| Component | Location | Usage / API, variants, and notable states | Documentation |
|---|---|---|---|
| `CodeViewer` | `CodeViewer.vue` | Virtualized code view, loading/error and open-diff action. | No component-level documentation. |
| `DiffReview` | `DiffReview.vue` | Virtualized diff, file/hunk controls, comments and send/review state. | No component-level documentation. |
| `SelectMenu` | `SelectMenu.vue` | Legacy searchable/grouped selector used in composer and settings. | No component-level documentation. |
| `TerminalPane` | `TerminalPane.vue` | Ghostty terminal host, connection/reconnect/lost states. | No component-level documentation. |
| `TerminalSlot` | `panes/TerminalSlot.vue` | Terminal pane slot/lazy component composition. | No component-level documentation. |
| `DesignSystemPage` | `design-system/DesignSystemPage.vue` | Lazy interactive primitive/token showcase, theme and density controls. | Showcase and `DESIGN.md`; it is not the production application. |

## C. Coverage matrix

Status codes: **C** = source evidence supports consistent coverage; **P** = partial or not fully evidenced; **I** = confirmed inconsistency/gap; **N/A** = requirement does not apply. “Default” and “Compact” refer to density modes, not themes. Documentation means coverage in `DESIGN.md`/showcase, not a standalone API reference. Overall status is conservative: it considers applicable dimensions and actual application use.

| Component | Overall | Visual | API | States | Dark | Light | Default | Compact | A11y | Pane | Docs |
|---|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|
| `CatBadge` | P | C | C | P | C | C | C | P | P | C | C |
| `CatButton` | C | C | C | C | C | C | C | C | C | C | C |
| `CatCallout` | P | C | C | P | C | C | C | P | P | C | C |
| `CatCard` | C | C | C | N/A | C | C | C | P | N/A | C | C |
| `CatEmptyState` | P | C | C | N/A | C | C | C | P | P | P | C |
| `CatIcon` | P | C | C | N/A | C | C | C | C | C | C | I |
| `CatInput` | P | C | C | P | C | C | C | P | P | P | C |
| `CatKbd` | C | C | C | N/A | C | C | C | C | C | C | C |
| `CatModal` | P | C | C | P | C | C | C | P | P | P | C |
| `CatSelect` | I | C | P | P | C | C | C | P | P | P | C |
| `CatSkeleton` | P | C | C | P | C | C | C | P | C | C | C |
| `CatSwitch` | I | C | C | P | C | C | C | P | I | P | C |
| `CatTabs` | I | C | C | P | C | C | C | P | P | C | C |
| `CatTextarea` | P | C | C | P | C | C | C | P | P | P | C |
| `App` | P | P | P | P | P | P | P | I | P | P | N/A |
| `Root` | P | N/A | P | N/A | P | P | N/A | N/A | N/A | N/A | N/A |
| `CathedralShell` | P | P | P | P | P | P | P | I | P | P | N/A |
| `AppTopbar` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ActivityBar` | I | I | P | P | P | P | P | I | P | P | N/A |
| `AppSidebar` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SidebarChats` | I | P | P | P | P | P | P | I | I | P | N/A |
| `SidebarFileTree` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SidebarGit` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SidebarJobs` | I | I | P | P | P | P | P | I | P | P | N/A |
| `SplitPane` | I | P | P | I | P | P | P | I | I | I | N/A |
| `PaneView` | P | N/A | P | P | P | P | P | I | P | P | N/A |
| `ContextPane` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ProjectPickerModal` | I | I | P | P | P | P | P | I | I | P | N/A |
| `BranchesModal` | I | I | P | P | P | P | P | I | I | P | N/A |
| `SettingsModal` | I | I | P | P | P | P | P | I | I | P | N/A |
| `ImageViewer` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsChatTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsContextTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsHooksTab` | I | P | P | P | P | P | P | I | I | P | N/A |
| `SettingsPluginsTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsProvidersTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsRolesTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsSkillsTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsSyncTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsTerminalTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SettingsThemeTab` | P | P | P | P | P | P | P | I | P | P | N/A |
| `TerminalConfigSettings` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ChatPane` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ChatMessage` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ChatComposer` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ComposerResourceList` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ExecutionGroup` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ReasoningBlock` | P | P | P | P | P | P | P | I | P | P | N/A |
| `ToolCallRow` | P | P | P | P | P | P | P | I | P | P | N/A |
| `SubagentMonitor` | P | P | P | P | P | P | P | I | P | P | N/A |
| `CodeViewer` | P | P | P | P | P | P | P | I | P | I | N/A |
| `DiffReview` | I | I | P | P | P | P | P | I | P | I | N/A |
| `SelectMenu` | I | I | P | P | P | P | P | I | P | P | N/A |
| `TerminalPane` | I | I | P | P | P | P | P | I | P | P | N/A |
| `TerminalSlot` | P | N/A | P | N/A | P | P | N/A | N/A | N/A | P | N/A |
| `DesignSystemPage` | I | P | P | P | C | C | C | P | P | P | I |

### Reading the matrix

- Theme **P** means the component consumes semantic/legacy theme aliases or inherits the root theme, but a full rendered check in both themes was not performed. **I** is reserved for a source-level conflict or known missing support, not merely unverified appearance.
- Density **I** for production surfaces reflects the absence of an application density attribute/state. It does not assert that every component must shrink in compact mode. Density **P** for a primitive means the component remains usable but does not consistently use density-overridable dimensions.
- Pane **I** identifies a code-level fixed/minimum-width constraint or the split-pane keyboard issue. Other **P** marks source-level responsive behavior without rendered narrow-pane verification.
- `CatButton` is the strongest shared primitive: its variants and dimensions are tokenized, shared focus styling applies, and it is used broadly. `CatCard`/`CatKbd` are well-formed but showcase-only, so their presence does not establish application-wide adoption.

## D. Findings

### High severity

#### H1. Split tabs and split dividers are not keyboard-operable as their visual roles imply

- **Components and locations:** `SplitPane.vue:108-111, 124-137`.
- **Evidence:** divider is a bare `div` with only `pointerdown`; editor tabs are draggable/clickable `div`s with no `tabindex`, tab role, or keyboard handlers. The close control is a separate button.
- **Conflict:** the application exposes pane splitting/resizing and tab selection as core workspace interactions, but the interactive elements are not keyboard controls and do not expose separator/tab semantics or selected state to assistive technology.
- **Impact:** keyboard-only users cannot select/reorder tabs or resize splits; screen-reader users do not receive a reliable tab/separator model. This is a confirmed source-level issue.

#### H2. Three custom overlays do not provide modal focus management

- **Components and locations:** `SettingsModal.vue:29-40`, `BranchesModal.vue:9-18`, `ProjectPickerModal.vue:26-41`.
- **Evidence:** these overlays use ordinary `div`/`section` containers, not `CatModal`/native dialog. The project picker sets `role="dialog"` but not `aria-modal`; settings and branches have no dialog role. Source does not implement a focus trap or inert background. The project picker uses `autofocus`, but that does not trap or restore focus.
- **Conflict:** unlike the shared `CatModal` implementation (`ui/CatModal.vue`), these overlays do not use native dialog focus behavior or equivalent management.
- **Impact:** focus can move into page content behind an open overlay, and closing does not have consistent focus restoration. Confirmed from source; exact focus order needs runtime assistive-technology verification.

#### H3. Hooks enable switch has no accessible name

- **Component and location:** `SettingsHooksTab.vue:145-149`; `CatSwitch.vue:23-40`.
- **Evidence:** the hooks table renders `CatSwitch` without `label`, `description`, or `aria-label`. The bare switch's only child is `aria-hidden` track/thumb; the button has `role="switch"` and `aria-checked`, but no accessible name.
- **Conflict:** the documented switch is an accessible toggle row (`DESIGN.md:40`), but this use does not identify which hook it toggles to assistive technology.
- **Impact:** users of screen readers cannot distinguish the enabled state control for each hook. Confirmed source-level issue.

#### H4. Sidebar session actions are not consistently keyboard accessible or discoverable

- **Component and locations:** `SidebarChats.vue:42-48`; `styles.css:480-482`.
- **Evidence:** the session opener is a `span role="button"` with `tabindex="0"` and Enter handler only; Space activation is absent. Rename/delete actions are visually hidden with `opacity: 0` until hover or active state; no `:focus-within` rule reveals them.
- **Conflict:** controls should preserve native button keyboard behavior and remain discoverable when reached by keyboard.
- **Impact:** Space does not activate the session opener; tabbing to visually transparent action buttons can leave users without a visible indication of focus. Confirmed source-level issue.

### Medium severity

#### M1. Two production dropdown implementations overlap, with different contracts

- **Components and locations:** `SelectMenu.vue:213-254`; `ui/CatSelect.vue:174-220`; usage includes `ChatComposer.vue`, `SettingsChatTab.vue`, `SettingsRolesTab.vue`, and `SettingsHooksTab.vue`.
- **Evidence:** `SelectMenu` is the dominant model/provider selector; `CatSelect` is used in fewer settings controls. Both implement search, grouped options, listbox options, keyboard handling, teleporting/positioning and compact styling, but have separate props, states and panel markup. Only `CatSelect` is in the design-system documentation.
- **Conflict:** equivalent select behavior has parallel APIs and separate theme/overlay rules; `CatSelect` documents automatic theme inheritance but the production legacy selector remains in common flows.
- **Impact:** fixes and visual states can diverge. This finding recommends evaluating consolidation, not replacing specialized behavior without a parity check.

#### M2. Shared spacing and typography scales are weakly adopted outside primitives

- **Locations:** `tokens.css:145-182`; `CatCard.vue:68-97`; broad feature styles in `styles.css`, `DiffReview.vue`, `SubagentMonitor.vue`, and settings components.
- **Evidence:** production search found seven `--ds-space-*` uses, all in `CatCard.vue`; 191 literal `font-size: …px` declarations and 441 geometry declarations containing literal pixel values. The documented scale is in `DESIGN.md:27-30` and tokens.css.
- **Conflict:** repeated local values do not reliably follow the documented typography/spacing/geometry scales.
- **Impact:** adjustment and density behavior are fragmented and may drift between comparable controls. Some fixed values are legitimate for editor/terminal details; this is not a claim that each literal value is wrong. Static count is reproducible, but individual visual impact needs rendered review.

#### M3. Density support exists in the showcase but is not configured by the application

- **Locations:** `tokens.css:190-194`; `DesignSystemPage.vue:192, 212-227`; `composables/useUiShell.ts:26-46`.
- **Evidence:** compact mode only overrides control-height variables. The showcase toggles `data-ds-density`; application shell manages theme and layout but does not set density. Token consumers are limited: CatButton, CatInput and CatSelect use control-height variables, while many app controls use fixed dimensions.
- **Conflict:** `DESIGN.md:14` presents density as part of the token contract; production has no selectable/default density state and no app-wide compact mode.
- **Impact:** Compact mode cannot be applied consistently to the workspace, despite the showcase implying it is supported. Confirmed source-level gap.

#### M4. `CatTabs` updates selection with arrow keys without moving focus

- **Component and location:** `ui/CatTabs.vue` (arrow handler and tab markup; `DESIGN.md:42` documents arrow-key navigation).
- **Evidence:** keyboard handling changes the model selection, but the selected tab is not focused and the inactive tabs are not implemented as a roving-tabindex set. Also, `CatTabs` is currently showcase-only; production settings navigation and editor tabs use their own implementations.
- **Conflict:** keyboard tab selection and focus can become desynchronized; the documented navigation behavior is incomplete as an accessible tab pattern.
- **Impact:** keyboard and screen-reader users may remain focused on a different tab from the newly selected content. Confirmed source-level concern.

#### M5. Theme inheritance is mixed with hard-coded/legacy selector styling

- **Locations:** `SelectMenu.vue` and its `.cm-*` styles in `styles.css`; `DiffReview.vue:345`; `styles.css` legacy `.model-select` and `.btn` rules.
- **Evidence:** production selectors still use bespoke trigger/panel styles and legacy aliases; the diff target `<select>` uses the shared legacy `model-select` appearance. Several specialized rules use literal colors/dimensions instead of `--ds-*` semantic names. The root theme is applied globally, so source alone does not prove unreadable contrast.
- **Conflict:** the shared token contract and showcase emphasize semantic colors and theme inheritance, while legacy controls maintain independent styling.
- **Impact:** light-theme borders, icons, hover states, and popover appearance can diverge. Contrast/visibility in both themes requires visual verification; no exact contrast failure is claimed here.

#### M6. Fixed/minimum sizing constrains narrow panes and small viewports

- **Locations:** `composables/useUiShell.ts:34-36` sets a 320px workspace minimum; `styles.css:1601-1610` contains a narrow viewport breakpoint; code/diff components intentionally scroll wide content; `CodeViewer.vue` and `DiffReview.vue` include code-oriented minimum/content widths.
- **Evidence:** source combines the 320px minimum workspace, a fixed-width sidebar, editor/diff minimum content and local overflow rules. The composer has container queries, but not every workspace component has equivalent pane adaptation.
- **Conflict:** a recursive split workspace can produce panes narrower than the viewport-level layout assumptions.
- **Impact:** controls may become cramped or force nested/horizontal scrolling in narrow splits. Whether the current minimums break actual layouts requires visual verification at narrow pane widths.

#### M7. Activity-bar icons bypass the shared icon primitive

- **Component and location:** `components/ActivityBar.vue:25-82`; shared set in `ui/CatIcon.vue`.
- **Evidence:** five inline SVGs use custom paths and `stroke-width="1.75"`; `CatIcon` centralizes 39 paths at a 1.45 stroke. Activity buttons rely on `title` rather than explicit `aria-label`.
- **Conflict:** duplicated icon rendering deviates from the documented unified icon set (`DESIGN.md:34`) and can yield inconsistent weight/accessible naming.
- **Impact:** visual consistency and assistive labels depend on browser tooltip/title behavior. The icons may be intentionally custom; inspect them visually before replacing.

#### M8. Top-bar transient notices are not announced as live status

- **Component and locations:** `composables/useNotices.ts:3-14`; `components/AppTopbar.vue:41-43`.
- **Evidence:** `showNotice` updates a transient ref for five seconds; rendering is a plain `span` with no `role="status"` or live-region attribute. In contrast, terminal config status uses `role="status"` and errors use `role="alert"` (`TerminalConfigSettings.vue:207-208`).
- **Conflict:** feedback intended to report errors/blocked actions may not be announced to assistive technology.
- **Impact:** a user may miss an error or action result that has no other visible affordance. Confirmed source-level gap.

### Low severity

#### L1. Icon inventory is stale in both documentation and showcase

- **Locations:** `DESIGN.md:34`; `DesignSystemPage.vue:104-115`; `ui/CatIcon.vue` `CatIconName`.
- **Evidence:** implementation exports 39 names; docs state 32, and the showcase's `allIcons` omits `file-text`, `pencil`, `globe`, `bot`, `paperclip`, `at`, and `send`.
- **Conflict:** docs and showcase do not match the source of truth.
- **Impact:** users cannot discover seven supported icons from the showcase. No production behavior is broken.

#### L2. Overlay stacking uses unrelated numeric layers

- **Locations:** `styles.css:1859, 1890, 2441, 2581, 2747`; `components/SubagentMonitor.vue:546`; `ui/CatSelect.vue:340`.
- **Evidence:** source uses z-index values including 50, 60, 80, 1000 and 2000, without a documented layer scale.
- **Conflict:** overlay priority is based on local numbers rather than shared layer tokens.
- **Impact:** ordering between modal, image viewer, monitor and teleported dropdown may depend on DOM/stacking context. Actual overlap is not asserted without runtime verification.

#### L3. No component-level API/accessibility documentation exists for feature surfaces

- **Locations:** `DESIGN.md:32-47` documents only the shared primitive set; `packages/ui/src/components/`, `panes/`, and top-level feature SFCs contain the application-specific components inventoried above.
- **Evidence:** repository search found no per-component usage/keyboard/ARIA reference for feature components.
- **Conflict:** design-system documentation covers the primitive catalog but not the composed chat, editor, agent, terminal, permission and workspace patterns.
- **Impact:** reviewers and contributors must infer contracts from implementation; source inspection remains required.

## E. Missing coverage

These are missing support patterns, not recommendations to create components solely to increase the count.

- **Application density setting:** compact token overrides exist, but no application preference or root density attribute exists. Existing control heights are only partially density-aware.
- **Accessible split-pane interaction contract:** no keyboard/ARIA separator support or keyboard-operable editor-tab pattern is present in `SplitPane`.
- **Consistent accessible overlay contract:** three custom overlays do not use the existing native `CatModal` behavior or equivalent focus containment/restoration.
- **Feature-level component guidance:** no documented pattern guidance for message/tool/approval rendering, composer states, agent lifecycle, terminal states, file tree, diff review or pane interaction.
- **Primitive coverage gaps:** `CatTabs` has incomplete focus management; `CatSelect` and `SelectMenu` overlap; `CatSwitch` permits an unnamed bare mode that is used in hooks; there is no shared layer/z-index token observed in the token contract.
- **Visually verified responsive/theme coverage:** source suggests dark/light inheritance and some responsive behavior, but no runtime verification was performed for narrow split panes, teleported overlays, or theme contrast of legacy controls.

No wholly absent standard component was identified from source inspection that would justify a new shared primitive without first evaluating the existing primitives and feature-specific requirements.

## F. Duplication and abstraction opportunities

1. **`CatSelect` and `SelectMenu`:** both implement searchable option-list behavior but expose different APIs and appear in overlapping settings/composer domains. First compare keyboard, grouping, custom option, typeahead, model, and popup positioning requirements; consolidate only if feature parity is maintained.
2. **`CatModal` versus Settings/Branches/Project Picker overlays:** the three custom overlays repeat backdrop/header/close behavior but omit native modal focus behavior. Reuse the modal primitive or a shared overlay shell where size/layout requirements permit; preserve their distinct content and keyboard behavior.
3. **`CatButton` versus legacy `.btn` / `.btn-primary` / local icon-action styles:** `DiffReview`, `CodeViewer`, and `TerminalPane` still use legacy buttons. Replace only where size, icon-only, disabled, loading and layout semantics are equivalent; some compact diff actions may need a documented size variant first.
4. **`CatIcon` versus ActivityBar inline SVG and Unicode actions:** ActivityBar paths and text glyph controls (`×`, `✎`, disclosure glyphs) duplicate icon presentation. Reuse `CatIcon` when a matching semantic icon exists; otherwise add/retain a feature-specific icon only after visual and accessibility review. `CatIcon` docs currently omit seven existing symbols.
5. **Shared status patterns:** `CatBadge`, `CatCallout`, execution status labels, approval cards and SubagentMonitor lifecycle indicators encode related semantic roles but should not all be flattened into one primitive. A small documented status/approval pattern could align tone and accessible announcement while keeping task-specific layouts feature-owned.
6. **Settings navigation and editor tabs:** settings use raw button navigation; editor tabs use draggable `div`s; `CatTabs` is not used in production and lacks complete focus behavior. Align semantics and keyboard contract first; the draggable pane tabs may remain feature-specific.
7. **Keep specialized components feature-specific:** virtualized `CodeViewer`/`DiffReview`, terminal host/config preview, composer resource list, execution timeline, and file tree have performance or domain-specific behavior. Their shared needs are tokens, focus, state semantics and layout constraints, not necessarily extracting their entire structure into generic primitives.

## G. Prioritized remediation roadmap

Estimates are qualitative scope bands, not implementation promises: **S** = one component/local pattern; **M** = several components or a shared primitive; **L** = broad application integration. Dependencies and benefits below are derived from the audited source.

### P0 — Critical

No source finding was classified P0/Critical. The audit found serious accessibility gaps, but no evidence of a universally broken core workflow or a major visual failure without runtime verification. High-severity items are listed below.

### P1 — High

| Recommendation | Scope | Dependencies | Shared or feature-specific | Expected benefit |
|---|---|---|---|---|
| Add keyboard and ARIA semantics for split dividers and editor tabs. | M | Define separator resize keys, tab focus/selection contract, and drag coexistence. | Feature-specific workspace (`SplitPane`). | Makes pane resizing and tab selection usable and understandable without a pointer. |
| Bring Settings, Branches, and Project Picker overlays under a consistent focus-management contract. | M | Confirm close/restore behavior and existing `CatModal` sizing/backdrop needs. | Shared overlay primitive plus three feature overlays. | Prevents background focus leakage and provides predictable modal navigation. |
| Give each hooks switch a stable accessible name tied to its hook. | S | Choose a label source already present in the hook row. | Feature-specific usage of shared `CatSwitch`. | Makes each on/off control distinguishable to assistive technology. |
| Make session opener/action controls use native keyboard semantics and reveal actions on focus. | S | None beyond retaining existing action events. | Feature-specific sidebar. | Fixes Space activation and prevents invisible focused actions. |

### P2 — Medium

| Recommendation | Scope | Dependencies | Shared or feature-specific | Expected benefit |
|---|---|---|---|---|
| Decide whether `CatSelect` can replace `SelectMenu`, based on an explicit behavior-parity review. | M | Compare current composer/settings selector requirements before changing usage. | Shared primitive and feature consumers. | Reduces duplicate behavior and theme/API drift without losing selector capabilities. |
| Wire density into the application only if compact mode is intended as a user-facing setting; otherwise narrow the documented contract to showcase/token scope. | M | Product decision on persistence and desired density scope. | Shared tokens plus shell and relevant controls. | Makes the stated density contract match actual app behavior. |
| Align repeated feature typography/spacing/control dimensions with tokens where equivalent, beginning with reused controls rather than code/editor geometry. | L | Inventory repeated values and preserve specialized terminal/code sizes. | Shared token adoption across feature components. | Reduces visual drift and makes future theme/density adjustments coherent. |
| Complete `CatTabs` focus management and use a consistent semantic tab pattern where appropriate. | M | Define automatic/manual activation and focus movement. | Shared primitive and settings/workspace consumers. | Keeps focus and selected content synchronized. |
| Audit legacy selector/button styles in both themes and narrow panes. | M | Runtime visual check in Blooming Light/Dark and representative pane widths. | Legacy feature components and shared aliases. | Finds actual contrast, clipping and hover-state problems before migration. |
| Add a live status announcement to transient top-bar notices, preserving current visual behavior. | S | Decide whether notices are status or alert by message type. | Shared notice mechanism. | Makes blocked actions and results discoverable to screen-reader users. |
| Review minimum widths and overflow in split panes with representative narrow layouts. | M | Manual visual verification at practical pane widths. | Workspace, code/diff, settings and composer features. | Avoids unusable nested overflow while protecting legitimate code-width behavior. |
| Unify icon usage where a shared icon exists and define accessible labels for icon-only navigation/actions. | M | Visual review and inventory of glyph meaning. | Shared icon primitive plus feature components. | Improves icon weight consistency and accessible naming. |

### P3 — Low

| Recommendation | Scope | Dependencies | Shared or feature-specific | Expected benefit |
|---|---|---|---|---|
| Synchronize the 39-name `CatIcon` implementation, `DESIGN.md`, and showcase inventory. | S | None. | Shared primitive/documentation. | Makes the supported icon API discoverable and documentation accurate. |
| Define a documented overlay layer scale and verify actual stacking contexts. | S–M | Runtime overlap scenarios. | Shared token/style contract. | Prevents future overlay-order regressions. |
| Add concise component-level interaction/theme/density notes for feature patterns rather than documenting every internal component mechanically. | M | Select stable public/extension surfaces. | Feature documentation. | Makes important workflows and constraints discoverable to contributors. |

## Audit method and verification limits

- Enumerated every `*.vue` file under `packages/ui/src` (56); read the design-system tokens/documentation, primitive exports and implementations, feature templates/styles, theme application, density usage, and component registration/use sites.
- Cross-checked token adoption and source patterns with repository searches. Counts in findings are static search counts, not runtime metrics.
- Did not install dependencies, run a formatter, modify application/test/configuration files, use a browser, or run tests. This was a read-only code audit, and runtime checks were not required to create the report.
- Not verified visually: theme contrast/rendered colors, hover/focus appearance, modal focus order in assistive technology, z-index overlaps, and actual overflow/clipping across pane sizes. Those items are identified as source-level potential or require visual verification rather than reported as confirmed visual failures.
