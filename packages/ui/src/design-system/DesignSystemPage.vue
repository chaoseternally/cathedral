<script setup lang="ts">
import { locale, setLocale, t } from '../i18n/index.ts';
import { ds } from './messages.ts';
import { computed, ref } from 'vue';
import '../ui/tokens.css';
import {
  CatBadge,
  CatButton,
  CatCallout,
  CatCard,
  CatEmptyState,
  CatIcon,
  CatInput,
  CatKbd,
  CatModal,
  CatSelect,
  CatSkeleton,
  CatSwitch,
  CatTabs,
  CatTextarea,
  type CatIconName,
  type CatSelectOption,
  type CatTabItem,
} from '../ui';

type DsTheme = 'blooming-dark' | 'blooming-light';
type DsDensity = 'default' | 'compact';

const theme = ref<DsTheme>('blooming-dark');
const density = ref<DsDensity>('default');
const activeSection = ref('overview');
const navFilter = ref('');
const copiedToken = ref('');
let copyTimer: number | undefined;

const sections = [
  { id: 'overview', get label() { return ds('overviewAndThemes'); }, icon: 'layers' as CatIconName },
  { id: 'colors', get label() { return ds('colorsAndSurfaces'); }, icon: 'sparkles' as CatIconName },
  { id: 'typography', get label() { return ds('typography'); }, icon: 'file-code' as CatIconName },
  { id: 'layout', get label() { return ds('spacingAndRadii'); }, icon: 'split' as CatIconName },
  { id: 'icons', get label() { return ds('icons'); }, icon: 'sliders' as CatIconName },
  { id: 'buttons', get label() { return ds('buttons'); }, icon: 'play' as CatIconName },
  { id: 'badges', get label() { return ds('badgesAndShortcuts'); }, icon: 'branch' as CatIconName },
  { id: 'forms', get label() { return ds('formsAndSelects'); }, icon: 'settings' as CatIconName },
  { id: 'tabs', get label() { return ds('tabsAndNavigation'); }, icon: 'folder' as CatIconName },
  { id: 'feedback', get label() { return ds('notificationsAndDialogs'); }, icon: 'shield' as CatIconName },
  { id: 'patterns', get label() { return ds('cathedralPatterns'); }, icon: 'terminal' as CatIconName },
];

const visibleSections = computed(() => {
  const q = navFilter.value.trim().toLowerCase();
  if (!q) return sections;
  return sections.filter((s) => s.label.toLowerCase().includes(q) || s.id.includes(q));
});

const surfaceTokens = [
  { name: '--ds-bg', get role() { return ds('workspaceCanvas'); }, dark: '#0a0b0b', light: '#f6f5f1' },
  { name: '--ds-bg-panel', get role() { return ds('sidebarTabBarAndWindow'); }, dark: '#111315', light: '#eeece6' },
  { name: '--ds-bg-elev', get role() { return ds('cardsInputsAndPopovers'); }, dark: '#181b1e', light: '#ffffff' },
  { name: '--ds-bg-hover', get role() { return ds('hoverState'); }, dark: '#202429', light: '#e6e3db' },
  { name: '--ds-bg-active', get role() { return ds('selectedOrPressedItem'); }, dark: '#272c32', light: '#dcd8ce' },
  { name: '--ds-bg-inset', get role() { return ds('codeBlocksAndTerminalSnippets'); }, dark: '#070809', light: '#e9e7e0' },
];

const borderTokens = [
  { name: '--ds-border-subtle', get role() { return ds('innerDividersAndTableRows'); }, dark: '#1a1e22', light: '#e5e2d9' },
  { name: '--ds-border', get role() { return ds('count1pxPanelBorder'); }, dark: '#252a30', light: '#d5d1c7' },
  { name: '--ds-border-strong', get role() { return ds('interactiveControlOutline'); }, dark: '#3c434c', light: '#b2ada1' },
  { name: '--ds-border-focus', get role() { return ds('keyboardFocusRing'); }, dark: '#95bcb6', light: '#2d6a63' },
];

const semanticTokens = [
  { name: '--ds-accent', get role() { return ds('primaryActionAndActiveSelection'); }, dark: '#95bcb6', light: '#2d6a63' },
  { name: '--ds-ok', get role() { return ds('successAddedLinesAllow'); }, dark: '#8fc185', light: '#2c6b46' },
  { name: '--ds-warn', get role() { return ds('approvalRequestAskModified'); }, dark: '#d4b475', light: '#8f5f16' },
  { name: '--ds-err', get role() { return ds('errorDeletionDeny'); }, dark: '#e08686', light: '#b33b42' },
  { name: '--ds-info', get role() { return ds('helpAndBackgroundProcesses'); }, dark: '#89aac4', light: '#2d5d85' },
  { name: '--ds-branch', get role() { return ds('conversationAndGitBranches'); }, dark: '#b597b3', light: '#734b71' },
];

const inkTokens = [
  { name: '--ds-text', get role() { return ds('bodyTextAndHeadings'); }, dark: '#ebeae6', light: '#16191b', ratio: '15.8:1' },
  { name: '--ds-text-muted', get role() { return ds('secondaryLabelsAndMetadata'); }, dark: '#a4abb3', light: '#495158', ratio: '7.4:1' },
  { name: '--ds-text-dim', get role() { return ds('placeholdersAndCountersAA'); }, dark: '#79828c', light: '#616971', ratio: '4.9:1' },
];

const spacingScale = [
  { token: '--ds-space-1', px: 4 },
  { token: '--ds-space-2', px: 8 },
  { token: '--ds-space-3', px: 12 },
  { token: '--ds-space-4', px: 16 },
  { token: '--ds-space-5', px: 20 },
  { token: '--ds-space-6', px: 24 },
  { token: '--ds-space-8', px: 32 },
];

const radiusScale = [
  { token: '--ds-radius-xs', val: '3px', get use() { return ds('inlineCode'); } },
  { token: '--ds-radius-sm', val: '4px', get use() { return ds('smallButtonsKeyboardShortcuts'); } },
  { token: '--ds-radius-md', val: '6px', get use() { return ds('controlsInputsAndTabs'); } },
  { token: '--ds-radius-lg', val: '8px', get use() { return ds('cardsAndPopovers'); } },
  { token: '--ds-radius-xl', val: '12px', get use() { return ds('modalDialogs'); } },
  { token: '--ds-radius-pill', val: '999px', get use() { return ds('badgesAndSwitches'); } },
];

const allIcons: CatIconName[] = [
  'chat', 'files', 'git', 'branch', 'terminal', 'settings',
  'search', 'plus', 'close', 'check', 'warn', 'error',
  'info', 'copy', 'eye', 'eye-off', 'sun', 'moon',
  'play', 'stop', 'refresh', 'sparkles', 'shield', 'chevron-down', 'chevron-right',
  'arrow-left', 'arrow-right', 'split', 'sliders', 'folder', 'file-code',
  'file-text', 'message-square', 'pencil', 'globe', 'bot', 'clock', 'layers',
  'paperclip', 'at', 'send', 'palette', 'plug', 'users', 'database', 'trash', 'history', 'command',
];

// Interactive playground states
const demoSearch = ref('');
const demoName = ref('plan-architect');
const demoSecret = ref('sk-cathedral-demo-9f3a2c');
const demoInvalid = ref('http://');
const demoPrompt = ref(ds('youAreTheLocalCathedral'));
const demoSwitchBwrap = ref(true);
const demoSwitchCompact = ref(false);
const demoModel = ref('agy::gemini-2.5-pro');
const demoLoadingBtn = ref(false);
const demoModalOpen = ref(false);
const demoTabUnderline = ref('general');
const demoTabSegmented = ref('ask');
const demoTabPane = ref('chat');
const approvalDecision = ref<'pending' | 'allowed' | 'denied'>('pending');
const composerText = ref('');

const modelOptions: CatSelectOption[] = [
  { value: 'agy::gemini-2.5-pro', label: 'Gemini 2.5 Pro', hint: '1M ctx', group: 'Antigravity ACP' },
  { value: 'agy::gemini-2.5-flash', label: 'Gemini 2.5 Flash', hint: '1M ctx', group: 'Antigravity ACP' },
  { value: 'codex::gpt-5.2-codex', label: 'GPT-5.2 Codex', hint: '256k ctx', group: 'OpenAI Codex OAuth' },
  { value: 'codex::o4-mini', label: 'o4-mini', hint: '200k ctx', group: 'OpenAI Codex OAuth' },
  { value: 'opencode::qwen3-coder', label: 'Qwen3 Coder 32B', hint: 'local', group: 'OpenCode Go' },
  { value: 'opencode::deepseek-r1', label: 'DeepSeek R1', hint: '128k ctx', group: 'OpenCode Go' },
];

const underlineTabs: CatTabItem[] = [
  { id: 'general', get label() { return t('general'); } },
  { id: 'providers', get label() { return t('providers'); }, badge: 3 },
  { id: 'roles', get label() { return ds('roles'); }, badge: 2 },
  { id: 'export', label: 'Export / Import' },
];

const segmentedTabs: CatTabItem[] = [
  { id: 'allow', label: 'Allow' },
  { id: 'ask', label: 'Ask' },
  { id: 'deny', label: 'Deny' },
];

const paneTabs: CatTabItem[] = [
  { id: 'chat', get label() { return ds('chatCorePolicy'); }, icon: 'chat' },
  { id: 'diff', label: 'Diff · PolicyLayer.fl', icon: 'git', badge: '+24' },
  { id: 'term', label: 'Terminal', icon: 'terminal' },
];

function scrollToSection(id: string) {
  activeSection.value = id;
  document.getElementById(`ds-sec-${id}`)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    // clipboard may be blocked in insecure context
  }
  copiedToken.value = text;
  window.clearTimeout(copyTimer);
  copyTimer = window.setTimeout(() => {
    copiedToken.value = '';
  }, 1800);
}

function triggerDemoLoading() {
  demoLoadingBtn.value = true;
  window.setTimeout(() => {
    demoLoadingBtn.value = false;
  }, 1400);
}

function backToApp() {
  const url = new URL(window.location.href);
  url.searchParams.delete('design-system');
  url.hash = '';
  window.location.href = url.toString();
}
</script>

<template>
  <div class="ds-workbench ds-scope" :data-ds-theme="theme" :data-ds-density="density">
    <!-- Top Workbench Bar -->
    <header class="ds-topbar">
      <div class="ds-topbar__left">
        <CatButton variant="ghost" size="xs" @click="backToApp">
          <CatIcon name="arrow-left" :size="13" />
          <span>Cathedral</span>
        </CatButton>
        <span class="ds-topbar__sep" aria-hidden="true">/</span>
        <span class="ds-topbar__title">Design System</span>
        <CatBadge tone="accent" mono>v1 · 2 themes</CatBadge>
      </div>

      <div class="ds-topbar__right">
        <span v-if="copiedToken" class="ds-copied ds-mono">
          <CatIcon name="check" :size="12" />
          {{ t('copied') }} {{ copiedToken }}
        </span>

        <div class="ds-control-group" role="group" :aria-label="t('interfaceDensity')">
          <CatButton
            variant="ghost"
            size="xs"
            :active="density === 'default'"
            @click="density = 'default'"
          >
            Default
          </CatButton>
          <CatButton
            variant="ghost"
            size="xs"
            :active="density === 'compact'"
            @click="density = 'compact'"
          >
            Compact
          </CatButton>
        </div>

        <div class="ds-control-group" role="group" :aria-label="ds('chooseTheme')">
          <CatButton
            variant="ghost"
            size="xs"
            :active="theme === 'blooming-dark'"
            @click="theme = 'blooming-dark'"
          >
            <CatIcon name="moon" :size="13" />
            <span>Blooming Dark</span>
          </CatButton>
          <CatButton
            variant="ghost"
            size="xs"
            :active="theme === 'blooming-light'"
            @click="theme = 'blooming-light'"
          >
            <CatIcon name="sun" :size="13" />
            <span>Blooming Light</span>
          </CatButton>
        </div>
      </div>
    </header>

    <div class="ds-shell">
      <!-- Left Rail Navigation -->
      <aside class="ds-nav" :aria-label="ds('designSystemSections')">
        <div class="ds-nav__search">
          <CatInput
            v-model="navFilter"
            type="search"
            size="sm"
            :placeholder="ds('searchSections')"
            clearable
          />
        </div>
        <nav class="ds-nav__list">
          <button
            v-for="sec in visibleSections"
            :key="sec.id"
            type="button"
            class="ds-nav__item"
            :class="{ 'is-active': activeSection === sec.id }"
            @click="scrollToSection(sec.id)"
          >
            <CatIcon :name="sec.icon" :size="14" />
            <span>{{ sec.label }}</span>
          </button>
        </nav>
        <div class="ds-nav__foot">
          <div class="ds-nav__meta ds-mono">Geist + Geist Mono</div>
          <div class="ds-nav__meta">Zero blur · 1px borders</div>
        </div>
      </aside>

      <!-- Main Scrollable Canvas -->
      <main class="ds-canvas">
        <div class="ds-content">
          <!-- Overview & Dual-Theme Comparison -->
          <section id="ds-sec-overview" class="ds-section">
            <div class="ds-hero">
              <h1 class="ds-h1">Cathedral UI</h1>
              <p class="ds-lead">
                {{ ds('designTokensAndVueComponents') }}
              </p>
            </div>

            <div class="ds-dual-preview">
              <div class="ds-theme-card ds-scope" data-ds-theme="blooming-dark">
                <div class="ds-theme-card__head">
                  <div class="ds-theme-card__title">
                    <CatIcon name="moon" :size="14" />
                    <span>Blooming Dark</span>
                  </div>
                  <CatButton
                    size="xs"
                    :variant="theme === 'blooming-dark' ? 'primary' : 'secondary'"
                    @click="theme = 'blooming-dark'"
                  >
                    {{ theme === 'blooming-dark' ? ds('active') : t('enable') }}
                  </CatButton>
                </div>
                <div class="ds-theme-card__body">
                  <div class="ds-mini-row">
                    <CatBadge tone="accent" dot>celadon #95bcb6</CatBadge>
                    <CatBadge tone="ok" mono>+42</CatBadge>
                    <CatBadge tone="err" mono>-11</CatBadge>
                    <CatBadge tone="branch" mono>main</CatBadge>
                  </div>
                  <div class="ds-mini-actions">
                    <CatButton variant="primary" size="xs">{{ t('send') }}</CatButton>
                    <CatButton variant="secondary" size="xs">{{ ds('branch') }}</CatButton>
                    <CatButton variant="ghost" size="xs">{{ t('context') }}</CatButton>
                  </div>
                </div>
              </div>

              <div class="ds-theme-card ds-scope" data-ds-theme="blooming-light">
                <div class="ds-theme-card__head">
                  <div class="ds-theme-card__title">
                    <CatIcon name="sun" :size="14" />
                    <span>Blooming Light</span>
                  </div>
                  <CatButton
                    size="xs"
                    :variant="theme === 'blooming-light' ? 'primary' : 'secondary'"
                    @click="theme = 'blooming-light'"
                  >
                    {{ theme === 'blooming-light' ? ds('active') : t('enable') }}
                  </CatButton>
                </div>
                <div class="ds-theme-card__body">
                  <div class="ds-mini-row">
                    <CatBadge tone="accent" dot>pine #2d6a63</CatBadge>
                    <CatBadge tone="ok" mono>+42</CatBadge>
                    <CatBadge tone="err" mono>-11</CatBadge>
                    <CatBadge tone="branch" mono>main</CatBadge>
                  </div>
                  <div class="ds-mini-actions">
                    <CatButton variant="primary" size="xs">{{ t('send') }}</CatButton>
                    <CatButton variant="secondary" size="xs">{{ ds('branch') }}</CatButton>
                    <CatButton variant="ghost" size="xs">{{ t('context') }}</CatButton>
                  </div>
                </div>
              </div>
            </div>
          </section>

          <!-- Colors & Surfaces -->
          <section id="ds-sec-colors" class="ds-section">
            <h2 class="ds-h2">{{ ds('colorsAndSurfaces') }}</h2>
            <p class="ds-desc">
              {{ ds('fourNeutralShadesDistinguishThe') }}
            </p>

            <h3 class="ds-h3">{{ ds('surfaces') }}</h3>
            <div class="ds-swatch-grid">
              <button
                v-for="t in surfaceTokens"
                :key="t.name"
                type="button"
                class="ds-swatch"
                @click="copyText(`var(${t.name})`)"
              >
                <span class="ds-swatch__chip" :style="{ background: `var(${t.name})` }" />
                <span class="ds-swatch__meta">
                  <span class="ds-swatch__name ds-mono">{{ t.name }}</span>
                  <span class="ds-swatch__role">{{ t.role }}</span>
                  <span class="ds-swatch__hex ds-mono">{{ theme === 'blooming-dark' ? t.dark : t.light }}</span>
                </span>
              </button>
            </div>

            <h3 class="ds-h3">{{ ds('borders') }}</h3>
            <div class="ds-swatch-grid">
              <button
                v-for="t in borderTokens"
                :key="t.name"
                type="button"
                class="ds-swatch"
                @click="copyText(`var(${t.name})`)"
              >
                <span
                  class="ds-swatch__chip ds-swatch__chip--border"
                  :style="{ borderColor: `var(${t.name})` }"
                />
                <span class="ds-swatch__meta">
                  <span class="ds-swatch__name ds-mono">{{ t.name }}</span>
                  <span class="ds-swatch__role">{{ t.role }}</span>
                  <span class="ds-swatch__hex ds-mono">{{ theme === 'blooming-dark' ? t.dark : t.light }}</span>
                </span>
              </button>
            </div>

            <h3 class="ds-h3">{{ ds('accentAndSemanticColors') }}</h3>
            <div class="ds-swatch-grid">
              <button
                v-for="t in semanticTokens"
                :key="t.name"
                type="button"
                class="ds-swatch"
                @click="copyText(`var(${t.name})`)"
              >
                <span class="ds-swatch__chip" :style="{ background: `var(${t.name})` }" />
                <span class="ds-swatch__meta">
                  <span class="ds-swatch__name ds-mono">{{ t.name }}</span>
                  <span class="ds-swatch__role">{{ t.role }}</span>
                  <span class="ds-swatch__hex ds-mono">{{ theme === 'blooming-dark' ? t.dark : t.light }}</span>
                </span>
              </button>
            </div>

            <h3 class="ds-h3">{{ ds('textContrastScale') }}</h3>
            <div class="ds-ink-table">
              <button
                v-for="t in inkTokens"
                :key="t.name"
                type="button"
                class="ds-ink-row"
                @click="copyText(`var(${t.name})`)"
              >
                <span class="ds-ink-sample" :style="{ color: `var(${t.name})` }">Aa · Cathedral ADE</span>
                <span class="ds-ink-role">{{ t.role }}</span>
                <span class="ds-ink-code ds-mono">{{ t.name }}</span>
                <CatBadge tone="ok" mono>{{ t.ratio }}</CatBadge>
              </button>
            </div>
          </section>

          <!-- Typography -->
          <section id="ds-sec-typography" class="ds-section">
            <h2 class="ds-h2">{{ ds('typography') }}</h2>
            <p class="ds-desc">
              {{ ds('geistVariableIsThePrimary') }}
            </p>

            <div class="ds-type-list">
              <div class="ds-type-row">
                <div class="ds-type-meta ds-mono">26px / 600 · -0.025em</div>
                <div class="ds-type-2xl">{{ ds('workspaceHeading') }}</div>
              </div>
              <div class="ds-type-row">
                <div class="ds-type-meta ds-mono">20px / 600 · -0.02em</div>
                <div class="ds-type-xl">{{ ds('settingsAndDocumentationSection') }}</div>
              </div>
              <div class="ds-type-row">
                <div class="ds-type-meta ds-mono">16px / 600 · -0.01em</div>
                <div class="ds-type-lg">{{ ds('panelOrCardHeading') }}</div>
              </div>
              <div class="ds-type-row">
                <div class="ds-type-meta ds-mono">13px / 400 · 1.45</div>
                <div class="ds-type-base">
                  {{ ds('bodyTextForMessagesAnd') }}
                </div>
              </div>
              <div class="ds-type-row">
                <div class="ds-type-meta ds-mono">12px / 500 · UI</div>
                <div class="ds-type-sm">{{ ds('tabsFileListsButtonsAnd') }}</div>
              </div>
              <div class="ds-type-row">
                <div class="ds-type-meta ds-mono">12px · Geist Mono · tnum</div>
                <div class="ds-type-mono ds-mono">
                  packages/core/policy/PolicyLayer.fl · 14,820 / 128,000 tok · +184 -42
                </div>
              </div>
            </div>
          </section>

          <!-- Spacing & Radii -->
          <section id="ds-sec-layout" class="ds-section">
            <h2 class="ds-h2">{{ ds('spacingAndRadii') }}</h2>
            <p class="ds-desc">
              {{ ds('theGridUses4pxIncrements') }}
            </p>

            <div class="ds-two-col">
              <CatCard surface="panel" padding="md">
                <template #header>
                  <span class="ds-card-title">{{ ds('spacingScale') }}</span>
                  <span class="ds-card-meta ds-mono">base 4px</span>
                </template>
                <div class="ds-space-list">
                  <div v-for="s in spacingScale" :key="s.token" class="ds-space-row">
                    <span class="ds-mono ds-space-name">{{ s.token }}</span>
                    <span class="ds-space-bar-wrap">
                      <span class="ds-space-bar" :style="{ width: `${s.px * 4}px` }" />
                    </span>
                    <span class="ds-mono ds-space-val">{{ s.px }}px</span>
                  </div>
                </div>
              </CatCard>

              <CatCard surface="panel" padding="md">
                <template #header>
                  <span class="ds-card-title">{{ ds('cornerRadii') }}</span>
                  <span class="ds-card-meta ds-mono">{{ ds('count6Tokens') }}</span>
                </template>
                <div class="ds-radius-grid">
                  <div v-for="r in radiusScale" :key="r.token" class="ds-radius-item">
                    <span class="ds-radius-box" :style="{ borderRadius: `var(${r.token})` }" />
                    <span class="ds-mono ds-radius-val">{{ r.val }}</span>
                    <span class="ds-radius-use">{{ r.use }}</span>
                  </div>
                </div>
              </CatCard>
            </div>
          </section>

          <!-- Icons -->
          <section id="ds-sec-icons" class="ds-section">
            <h2 class="ds-h2">{{ ds('icons') }}</h2>
            <p class="ds-desc">
              {{ ds('caticonUsesA145px') }}
            </p>
            <div class="ds-icon-grid">
              <button
                v-for="name in allIcons"
                :key="name"
                type="button"
                class="ds-icon-cell"
                @click="copyText(name)"
              >
                <CatIcon :name="name" :size="16" />
                <span class="ds-mono ds-icon-label">{{ name }}</span>
              </button>
            </div>
          </section>

          <!-- Buttons -->
          <section id="ds-sec-buttons" class="ds-section">
            <h2 class="ds-h2">{{ ds('buttons') }}</h2>
            <p class="ds-desc">
              {{ ds('fiveVariantsPrimarySecondaryGhost') }}
            </p>

            <div class="ds-demo-block">
              <div class="ds-demo-label">{{ ds('variants') }}</div>
              <div class="ds-row">
                <CatButton variant="primary">{{ t('send') }}</CatButton>
                <CatButton variant="secondary">{{ ds('openOriginal') }}</CatButton>
                <CatButton variant="ghost">{{ t('cancel') }}</CatButton>
                <CatButton variant="ok">
                  <CatIcon name="check" :size="13" />
                  <span>{{ t('allow') }}</span>
                </CatButton>
                <CatButton variant="danger">
                  <CatIcon name="stop" :size="13" />
                  <span>{{ t('deny') }}</span>
                </CatButton>
              </div>
            </div>

            <div class="ds-demo-block">
              <div class="ds-demo-label">{{ ds('sizesAndStates') }}</div>
              <div class="ds-row">
                <CatButton variant="primary" size="xs">XS · 24px</CatButton>
                <CatButton variant="primary" size="sm">SM · 28px</CatButton>
                <CatButton variant="primary" size="md">MD · 34px</CatButton>
                <CatButton variant="secondary" :loading="demoLoadingBtn" @click="triggerDemoLoading">
                  {{ demoLoadingBtn ? ds('building') : ds('testLoading') }}
                </CatButton>
                <CatButton variant="secondary" active>Active</CatButton>
                <CatButton variant="secondary" disabled>Disabled</CatButton>
                <CatButton variant="ghost" size="sm" icon-only :aria-label="t('newSession')">
                  <CatIcon name="plus" :size="14" />
                </CatButton>
                <CatButton variant="secondary" size="sm" icon-only :aria-label="t('settings')">
                  <CatIcon name="settings" :size="14" />
                </CatButton>
              </div>
            </div>
          </section>

          <!-- Badges & Shortcuts -->
          <section id="ds-sec-badges" class="ds-section">
            <h2 class="ds-h2">{{ ds('badgesAndShortcuts') }}</h2>
            <p class="ds-desc">
              {{ ds('providerStatusGitCountersConversation') }}
            </p>

            <div class="ds-demo-block">
              <div class="ds-demo-label">CatBadge</div>
              <div class="ds-row">
                <CatBadge tone="neutral">{{ t('default') }}</CatBadge>
                <CatBadge tone="accent" dot>{{ ds('activeRole') }}</CatBadge>
                <CatBadge tone="ok" dot>{{ ds('connected') }}</CatBadge>
                <CatBadge tone="warn" dot>{{ ds('awaitingApproval') }}</CatBadge>
                <CatBadge tone="err" dot>{{ ds('oauthError') }}</CatBadge>
                <CatBadge tone="info" mono>bwrap</CatBadge>
                <CatBadge tone="branch" mono>feat/ui-system</CatBadge>
              </div>
            </div>

            <div class="ds-demo-block">
              <div class="ds-demo-label">CatKbd</div>
              <div class="ds-row ds-row--wide">
                <span class="ds-shortcut-pair">
                  <span>{{ ds('branchTree') }}</span>
                  <CatKbd :keys="['Alt', 'B']" />
                </span>
                <span class="ds-shortcut-pair">
                  <span>{{ ds('projectPalette') }}</span>
                  <CatKbd :keys="['Ctrl', 'K']" />
                </span>
                <span class="ds-shortcut-pair">
                  <span>{{ t('newTerminal') }}</span>
                  <CatKbd :keys="['Ctrl', 'Shift', '`']" />
                </span>
              </div>
            </div>
          </section>

          <!-- Forms & Selects -->
          <section id="ds-sec-forms" class="ds-section">
            <h2 class="ds-h2">{{ ds('formsAndSelects') }}</h2>
            <p class="ds-desc">
              {{ ds('customControlsCatSelectRendersIts') }}
            </p>

            <div class="ds-form-grid">
              <CatInput
                v-model="demoName"
                :label="t('roleName')"
                :placeholder="ds('eGPlanOrReview')"
                :hint="ds('aSnapshotOfTheRole')"
              />
              <CatInput
                v-model="demoSecret"
                type="password"
                :label="ds('providerAPIKey')"
                mono
                :hint="ds('hiddenByDefaultExportRequires')"
              />
              <CatInput
                v-model="demoSearch"
                type="search"
                :label="ds('searchSessions')"
                :placeholder="ds('searchHistoryWithFTS5')"
                clearable
              />
              <CatInput
                v-model="demoInvalid"
                :label="ds('baseURLValidationError')"
                mono
                :error="ds('enterAValidHostSuch')"
              />
              <CatSelect
                v-model="demoModel"
                :label="ds('defaultModel')"
                :options="modelOptions"
                searchable
                :hint="ds('supportsFilteringAndArrowKey')"
              />
              <CatInput
                model-value="read-only-workspace"
                :label="ds('disabledField')"
                disabled
              />
            </div>

            <div class="ds-form-stack">
              <CatTextarea
                v-model="demoPrompt"
                :label="ds('roleSystemPrompt')"
                :rows="3"
                :hint="ds('includedAtTheStartOf')"
              />
              <div class="ds-two-col">
                <CatSwitch
                  v-model="demoSwitchBwrap"
                  :label="ds('shellIsolationWithBubblewrap')"
                  :description="ds('runsAgentCommandsInA')"
                />
                <CatSwitch
                  v-model="demoSwitchCompact"
                  :label="ds('automaticContextCompaction')"
                  :description="ds('compactsOlderTurnsWhenUsage')"
                />
              </div>
            </div>
          </section>

          <!-- Tabs -->
          <section id="ds-sec-tabs" class="ds-section">
            <h2 class="ds-h2">{{ ds('tabsAndNavigation') }}</h2>
            <p class="ds-desc">
              {{ ds('cattabsOffersThreeLayoutsUse') }}
            </p>

            <div class="ds-tabs-stack">
              <div class="ds-demo-block">
                <div class="ds-demo-label">Underline</div>
                <CatTabs v-model="demoTabUnderline" :items="underlineTabs" variant="underline" />
              </div>
              <div class="ds-demo-block">
                <div class="ds-demo-label">Segmented</div>
                <CatTabs v-model="demoTabSegmented" :items="segmentedTabs" variant="segmented" />
              </div>
              <div class="ds-demo-block">
                <div class="ds-demo-label">Pane Tab Strip</div>
                <CatTabs v-model="demoTabPane" :items="paneTabs" variant="pane" />
              </div>
            </div>
          </section>

          <!-- Feedback & Overlays -->
          <section id="ds-sec-feedback" class="ds-section">
            <h2 class="ds-h2">{{ ds('notificationsSkeletonsAndDialogs') }}</h2>
            <p class="ds-desc">
              {{ ds('statusBannersLightweightLoadingPlaceholders') }}
            </p>

            <div class="ds-callout-stack">
              <CatCallout tone="info" :title="ds('contextUpdated')">
                {{ ds('theTokenBudgetAndContext') }}
              </CatCallout>
              <CatCallout tone="ok" :title="ds('configurationExported')">
                {{ ds('theBase64URLStringIsReady') }}
              </CatCallout>
              <CatCallout tone="warn" :title="ds('policylayerRequiresApproval')">
                {{ ds('shellIsSetToAsk') }}
              </CatCallout>
              <CatCallout tone="err" :title="ds('antigravityACPIsUnresponsive')">
                {{ ds('checkThatAgyIsOn') }}
                <template #actions>
                  <CatButton variant="secondary" size="xs">{{ t('retry') }}</CatButton>
                </template>
              </CatCallout>
            </div>

            <div class="ds-two-col">
              <CatCard surface="panel" padding="md">
                <template #header>
                  <span class="ds-card-title">{{ ds('loadingStateCatSkeleton') }}</span>
                  <CatBadge tone="neutral" mono>zero-gpu</CatBadge>
                </template>
                <div class="ds-skel-demo">
                  <div class="ds-skel-row">
                    <CatSkeleton width="28px" height="28px" radius="var(--ds-radius-md)" />
                    <CatSkeleton :lines="2" height="11px" />
                  </div>
                  <CatSkeleton :lines="3" height="10px" />
                </div>
              </CatCard>

              <CatEmptyState
                icon="sparkles"
                :title="t('noRolesYet')"
                :description="ds('createARoleAndAssign')"
              >
                <template #actions>
                  <CatButton variant="primary" size="sm" @click="demoModalOpen = true">
                    <CatIcon name="plus" :size="13" />
                    <span>{{ ds('openSampleDialog') }}</span>
                  </CatButton>
                </template>
              </CatEmptyState>
            </div>
          </section>

          <!-- Composed Cathedral ADE Patterns -->
          <section id="ds-sec-patterns" class="ds-section">
            <h2 class="ds-h2">{{ ds('cathedralPatterns') }}</h2>
            <p class="ds-desc">
              {{ ds('examplesBuiltFromDesignSystem') }}
            </p>

            <div class="ds-patterns-grid">
              <!-- 1. PolicyLayer Approval Card -->
              <CatCard surface="elev" padding="md">
                <template #header>
                  <div class="ds-pat-head">
                    <CatIcon name="shield" :size="14" />
                    <span class="ds-card-title">{{ ds('policylayerRequestShell') }}</span>
                  </div>
                  <CatBadge
                    :tone="approvalDecision === 'allowed' ? 'ok' : approvalDecision === 'denied' ? 'err' : 'warn'"
                    dot
                  >
                    {{
                      approvalDecision === 'allowed'
                        ? t('allowed')
                        : approvalDecision === 'denied'
                          ? t('denied')
                          : t('awaitingDecision')
                    }}
                  </CatBadge>
                </template>

                <div class="ds-pat-body">
                  <p class="ds-pat-copy">
                    {{ ds('theAgentWantsToRun') }}
                  </p>
                  <pre class="ds-code-box ds-mono">flick check --warnings-as-errors --diagnostics json</pre>
                </div>

                <template #footer>
                  <CatButton
                    v-if="approvalDecision !== 'pending'"
                    variant="ghost"
                    size="xs"
                    @click="approvalDecision = 'pending'"
                  >
                    {{ t('reset') }}
                  </CatButton>
                  <CatButton
                    variant="danger"
                    size="sm"
                    :disabled="approvalDecision !== 'pending'"
                    @click="approvalDecision = 'denied'"
                  >
                    {{ t('deny') }}
                  </CatButton>
                  <CatButton
                    variant="ok"
                    size="sm"
                    :disabled="approvalDecision !== 'pending'"
                    @click="approvalDecision = 'allowed'"
                  >
                    <CatIcon name="check" :size="13" />
                    <span>{{ t('allowOnce') }}</span>
                  </CatButton>
                </template>
              </CatCard>

              <!-- 2. Chat Composer + Context Budget -->
              <CatCard surface="elev" padding="none">
                <template #header>
                  <div class="ds-pat-head">
                    <CatIcon name="chat" :size="14" />
                    <span class="ds-card-title">{{ ds('chatComposer') }}</span>
                  </div>
                  <span class="ds-ctx-meter ds-mono">18.4k / 128k tok</span>
                </template>

                <div class="ds-composer-demo">
                  <textarea
                    v-model="composerText"
                    class="ds-composer-input"
                    rows="3"
                    :placeholder="ds('describeATaskForThe')"
                  />
                  <div class="ds-composer-bar">
                    <div class="ds-composer-bar__left">
                      <div class="ds-composer-select">
                        <CatSelect v-model="demoModel" :options="modelOptions" size="sm" searchable />
                      </div>
                      <CatBadge tone="branch" mono>main</CatBadge>
                    </div>
                    <CatButton variant="primary" size="sm" :disabled="!composerText.trim()">
                      <span>{{ t('send') }}</span>
                      <CatIcon name="arrow-right" :size="13" />
                    </CatButton>
                  </div>
                </div>
              </CatCard>
            </div>
          </section>
        </div>
      </main>
    </div>

    <!-- Interactive Modal Example -->
    <CatModal
      :open="demoModalOpen"
      :title="ds('newAgentRole')"
      :subtitle="ds('aRoleStoresTheModel')"
      size="sm"
      :theme="theme"
      @close="demoModalOpen = false"
    >
      <CatInput v-model="demoName" :label="ds('roleName')" placeholder="review" />
      <CatSelect v-model="demoModel" :label="t('model')" :options="modelOptions" searchable />
      <CatSwitch
        v-model="demoSwitchBwrap"
        :label="ds('isolateShellInBwrap')"
        :description="ds('recommendedForRolesThatAllow')"
      />
      <template #footer>
        <CatButton variant="ghost" @click="demoModalOpen = false">{{ t('cancel') }}</CatButton>
        <CatButton variant="primary" @click="demoModalOpen = false">{{ t('createRole') }}</CatButton>
      </template>
    </CatModal>
  </div>
</template>

<style scoped>
.ds-workbench {
  height: 100vh;
  width: 100vw;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--ds-bg);
  color: var(--ds-text);
}

/* Top Bar */
.ds-topbar {
  height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 0 14px;
  background: var(--ds-bg-panel);
  border-bottom: 1px solid var(--ds-border);
}

.ds-topbar__left,
.ds-topbar__right {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.ds-topbar__sep {
  color: var(--ds-text-dim);
}

.ds-topbar__title {
  font-weight: 600;
  font-size: var(--ds-text-base);
  color: var(--ds-text);
}

.ds-control-group {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg);
}

.ds-copied {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--ds-text-xs);
  color: var(--ds-ok);
  padding: 0 8px;
}

/* Shell */
.ds-shell {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 232px minmax(0, 1fr);
  overflow: hidden;
}

/* Sidebar */
.ds-nav {
  display: flex;
  flex-direction: column;
  min-height: 0;
  background: var(--ds-bg-panel);
  border-right: 1px solid var(--ds-border);
}

.ds-nav__search {
  padding: 10px 10px 6px;
}

.ds-nav__list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 4px 8px 12px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ds-nav__item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 30px;
  padding: 0 9px;
  border-radius: var(--ds-radius-md);
  border: 1px solid transparent;
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.ds-nav__item:hover {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.ds-nav__item.is-active {
  background: var(--ds-bg-active);
  border-color: var(--ds-border);
  color: var(--ds-text);
  font-weight: 500;
}

.ds-nav__foot {
  padding: 10px 12px;
  border-top: 1px solid var(--ds-border);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ds-nav__meta {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

/* Canvas */
.ds-canvas {
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  padding: 28px 36px 80px;
}

.ds-content {
  max-width: 980px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 44px;
}

.ds-section {
  display: flex;
  flex-direction: column;
  gap: 14px;
  scroll-margin-top: 24px;
}

.ds-h1 {
  margin: 0;
  font-size: var(--ds-text-2xl);
  font-weight: 600;
  letter-spacing: -0.025em;
  line-height: var(--ds-leading-tight);
  color: var(--ds-text);
}

.ds-lead {
  margin: 8px 0 0;
  max-width: 68ch;
  font-size: var(--ds-text-md);
  line-height: var(--ds-leading-relaxed);
  color: var(--ds-text-muted);
}

.ds-h2 {
  margin: 8px 0 0;
  padding-top: 20px;
  border-top: 1px solid var(--ds-border-subtle);
  font-size: var(--ds-text-xl);
  font-weight: 600;
  letter-spacing: -0.02em;
  line-height: var(--ds-leading-tight);
  color: var(--ds-text);
}

.ds-h3 {
  margin: 8px 0 0;
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text-muted);
}

.ds-desc {
  margin: 0;
  max-width: 68ch;
  font-size: var(--ds-text-base);
  color: var(--ds-text-muted);
  line-height: var(--ds-leading-normal);
}

/* Dual Theme Preview */
.ds-dual-preview {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
  margin-top: 6px;
}

.ds-theme-card {
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg);
  overflow: hidden;
}

.ds-theme-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 14px;
  background: var(--ds-bg-panel);
  border-bottom: 1px solid var(--ds-border);
}

.ds-theme-card__title {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.ds-theme-card__body {
  padding: 14px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.ds-mini-row,
.ds-mini-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

/* Swatches */
.ds-swatch-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 8px;
}

.ds-swatch {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 10px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.ds-swatch:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-elev);
}

.ds-swatch__chip {
  width: 32px;
  height: 32px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid var(--ds-border-strong);
  flex: none;
}

.ds-swatch__chip--border {
  background: var(--ds-bg);
  border-width: 2px;
}

.ds-swatch__meta {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}

.ds-swatch__name {
  font-size: var(--ds-text-xs);
  font-weight: 600;
  color: var(--ds-text);
}

.ds-swatch__role {
  font-size: 11px;
  color: var(--ds-text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ds-swatch__hex {
  font-size: 10.5px;
  color: var(--ds-text-dim);
}

/* Ink table */
.ds-ink-table {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-lg);
  overflow: hidden;
}

.ds-ink-row {
  display: grid;
  grid-template-columns: 180px 1fr 140px auto;
  align-items: center;
  gap: 12px;
  padding: 10px 14px;
  border: 0;
  border-bottom: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-panel);
  text-align: left;
  cursor: pointer;
}

.ds-ink-row:last-child {
  border-bottom: 0;
}

.ds-ink-row:hover {
  background: var(--ds-bg-elev);
}

.ds-ink-sample {
  font-weight: 600;
  font-size: var(--ds-text-md);
}

.ds-ink-role {
  font-size: var(--ds-text-sm);
  color: var(--ds-text-muted);
}

.ds-ink-code {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

/* Typography */
.ds-type-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-lg);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.ds-type-row {
  display: grid;
  grid-template-columns: 200px minmax(0, 1fr);
  align-items: baseline;
  gap: 16px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.ds-type-row:last-child {
  border-bottom: 0;
}

.ds-type-meta {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.ds-type-2xl { font-size: var(--ds-text-2xl); font-weight: 600; letter-spacing: -0.025em; }
.ds-type-xl { font-size: var(--ds-text-xl); font-weight: 600; letter-spacing: -0.02em; }
.ds-type-lg { font-size: var(--ds-text-lg); font-weight: 600; letter-spacing: -0.01em; }
.ds-type-base { font-size: var(--ds-text-base); max-width: 66ch; color: var(--ds-text); }
.ds-type-sm { font-size: var(--ds-text-sm); font-weight: 500; color: var(--ds-text-muted); }
.ds-type-mono { font-size: var(--ds-text-sm); color: var(--ds-accent); }

/* Spacing & Radii */
.ds-two-col {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.ds-card-title {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.ds-card-meta {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.ds-space-list {
  display: flex;
  flex-direction: column;
  gap: 9px;
}

.ds-space-row {
  display: grid;
  grid-template-columns: 112px 1fr 38px;
  align-items: center;
  gap: 10px;
}

.ds-space-name,
.ds-space-val {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
}

.ds-space-val {
  text-align: right;
  color: var(--ds-text-dim);
}

.ds-space-bar-wrap {
  display: flex;
  align-items: center;
}

.ds-space-bar {
  height: 10px;
  border-radius: 3px;
  background: var(--ds-accent);
}

.ds-radius-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}

.ds-radius-item {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
}

.ds-radius-box {
  width: 44px;
  height: 30px;
  border: 1px solid var(--ds-accent);
  background: var(--ds-accent-soft);
}

.ds-radius-val {
  font-size: var(--ds-text-xs);
  font-weight: 600;
  color: var(--ds-text);
}

.ds-radius-use {
  font-size: 11px;
  color: var(--ds-text-dim);
}

/* Icons */
.ds-icon-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(104px, 1fr));
  gap: 6px;
}

.ds-icon-cell {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 12px 6px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.ds-icon-cell:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-text);
}

.ds-icon-label {
  font-size: 10.5px;
  color: var(--ds-text-dim);
}

/* Demo Blocks */
.ds-demo-block {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 14px 16px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.ds-demo-label {
  font-size: var(--ds-text-xs);
  font-weight: 600;
  color: var(--ds-text-dim);
}

.ds-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.ds-row--wide {
  gap: 18px;
}

.ds-shortcut-pair {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: var(--ds-text-sm);
  color: var(--ds-text-muted);
}

/* Forms */
.ds-form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
  padding: 16px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.ds-form-stack,
.ds-tabs-stack,
.ds-callout-stack {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

/* Skeleton demo */
.ds-skel-demo {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.ds-skel-row {
  display: flex;
  align-items: center;
  gap: 10px;
}

/* Composed Patterns */
.ds-patterns-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.ds-pat-head {
  display: flex;
  align-items: center;
  gap: 7px;
  color: var(--ds-text-muted);
}

.ds-pat-body {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.ds-pat-copy {
  margin: 0;
  font-size: var(--ds-text-sm);
  color: var(--ds-text-muted);
}

.ds-code-box {
  margin: 0;
  padding: 9px 11px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-inset);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  overflow-x: auto;
}

.ds-ctx-meter {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.ds-composer-demo {
  display: flex;
  flex-direction: column;
}

.ds-composer-input {
  width: 100%;
  padding: 12px 14px;
  border: 0;
  background: transparent;
  color: var(--ds-text);
  font-family: var(--ds-font-sans);
  font-size: var(--ds-text-base);
  line-height: var(--ds-leading-normal);
  resize: none;
  outline: none;
}

.ds-composer-input:focus-visible {
  outline: none;
}

.ds-composer-input::placeholder {
  color: var(--ds-text-dim);
}

.ds-composer-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 12px;
  border-top: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.ds-composer-bar__left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.ds-composer-select {
  width: 196px;
}

/* Responsive */
@media (max-width: 900px) {
  .ds-shell {
    grid-template-columns: 1fr;
    grid-template-rows: auto minmax(0, 1fr);
  }

  .ds-nav {
    border-right: 0;
    border-bottom: 1px solid var(--ds-border);
  }

  .ds-nav__search,
  .ds-nav__foot {
    display: none;
  }

  .ds-nav__list {
    flex-direction: row;
    overflow-x: auto;
    padding: 6px 10px;
  }

  .ds-nav__item {
    width: auto;
    flex: none;
  }

  .ds-canvas {
    padding: 20px 18px 60px;
  }

  .ds-dual-preview,
  .ds-two-col,
  .ds-form-grid,
  .ds-patterns-grid {
    grid-template-columns: 1fr;
  }

  .ds-type-row,
  .ds-ink-row {
    grid-template-columns: 1fr;
    gap: 4px;
  }
}
</style>
