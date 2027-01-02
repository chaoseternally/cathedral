import { computed, ref, watch } from 'vue';
import { SIDEBAR_OVERLAY_MAX_WIDTH } from '../responsive.ts';

export type AppTheme =
  | 'blooming-dark'
  | 'blooming-light'
  | 'catppuccin-mocha'
  | 'catppuccin-latte'
  | 'gruvbox-dark'
  | 'rose-pine'
  | 'tokyo-night'
  | 'kanagawa'
  | 'everforest-dark'
  | 'nord'
  | 'dracula'
  | 'vesper'
  | 'oxocarbon';
export type AppDensity = 'default' | 'compact';
export type ThemeScheme = 'dark' | 'light';

export interface ThemeOption {
  id: AppTheme;
  name: string;
  scheme: ThemeScheme;
  swatches: [string, string, string, string, string];
}

export const THEMES: ThemeOption[] = [
  { id: 'blooming-dark', name: 'Blooming Dark', scheme: 'dark', swatches: ['#0a0b0b', '#181b1e', '#95bcb6', '#8fc185', '#ebeae6'] },
  { id: 'blooming-light', name: 'Blooming Light', scheme: 'light', swatches: ['#f6f5f1', '#ffffff', '#2d6a63', '#2c6b46', '#16191b'] },
  { id: 'catppuccin-mocha', name: 'Catppuccin Mocha', scheme: 'dark', swatches: ['#1e1e2e', '#313244', '#cba6f7', '#a6e3a1', '#cdd6f4'] },
  { id: 'catppuccin-latte', name: 'Catppuccin Latte', scheme: 'light', swatches: ['#eff1f5', '#ffffff', '#8839ef', '#28751c', '#4c4f69'] },
  { id: 'gruvbox-dark', name: 'Gruvbox Dark', scheme: 'dark', swatches: ['#282828', '#3c3836', '#fabd2f', '#b8bb26', '#ebdbb2'] },
  { id: 'rose-pine', name: 'Rosé Pine', scheme: 'dark', swatches: ['#191724', '#1f1d2e', '#ebbcba', '#9ccfd8', '#e0def4'] },
  { id: 'tokyo-night', name: 'Tokyo Night', scheme: 'dark', swatches: ['#1a1b26', '#292e42', '#7aa2f7', '#9ece6a', '#c0caf5'] },
  { id: 'kanagawa', name: 'Kanagawa', scheme: 'dark', swatches: ['#1f1f28', '#2a2a37', '#7e9cd8', '#98bb6c', '#dcd7ba'] },
  { id: 'everforest-dark', name: 'Everforest Dark', scheme: 'dark', swatches: ['#2d353b', '#343f44', '#a7c080', '#83c092', '#d3c6aa'] },
  { id: 'nord', name: 'Nord', scheme: 'dark', swatches: ['#2e3440', '#3b4252', '#88c0d0', '#a3be8c', '#eceff4'] },
  { id: 'dracula', name: 'Dracula', scheme: 'dark', swatches: ['#282a36', '#44475a', '#bd93f9', '#50fa7b', '#f8f8f2'] },
  { id: 'vesper', name: 'Vesper', scheme: 'dark', swatches: ['#101010', '#1a1a1a', '#ffc799', '#99ffe4', '#f5f5f5'] },
  { id: 'oxocarbon', name: 'Oxocarbon', scheme: 'dark', swatches: ['#161616', '#262626', '#3ddbd9', '#78a9ff', '#f2f4f8'] },
];

const THEME_BY_ID = new Map<string, ThemeOption>(THEMES.map((item) => [item.id, item]));

export function isDarkTheme(id: AppTheme): boolean {
  return (THEME_BY_ID.get(id)?.scheme ?? 'dark') === 'dark';
}

export function resolveThemeId(raw: string | null | undefined, fallback: AppTheme = 'blooming-dark'): AppTheme {
  if (!raw) return fallback;
  if (raw === 'fuji-morning') return 'blooming-light';
  const match = THEME_BY_ID.get(raw);
  return match ? match.id : fallback;
}

const THEME_STORAGE_KEY = 'cathedral.theme';
const LAST_DARK_KEY = 'cathedral.theme.lastDark';
const LAST_LIGHT_KEY = 'cathedral.theme.lastLight';

function readStorage(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeStorage(key: string, value: string): void {
  try {
    localStorage.setItem(key, value);
  } catch {
    // ignore storage errors
  }
}

function loadStoredTheme(): AppTheme {
  return resolveThemeId(readStorage(THEME_STORAGE_KEY), 'blooming-dark');
}

function loadPairedTheme(scheme: ThemeScheme): AppTheme {
  const key = scheme === 'dark' ? LAST_DARK_KEY : LAST_LIGHT_KEY;
  const fallback: AppTheme = scheme === 'dark' ? 'blooming-dark' : 'blooming-light';
  const resolved = resolveThemeId(readStorage(key), fallback);
  return (THEME_BY_ID.get(resolved)?.scheme ?? 'dark') === scheme ? resolved : fallback;
}

const DENSITY_STORAGE_KEY = 'cathedral.density';

function loadStoredDensity(): AppDensity {
  return readStorage(DENSITY_STORAGE_KEY) === 'compact' ? 'compact' : 'default';
}

export interface UiShellDeps {
  onChange(): void;
}

/** Theme/density preferences, sidebar visibility/width, and the activity-bar tab. */
export function useUiShell(deps: UiShellDeps) {
  const initialTheme = loadStoredTheme();
  const theme = ref<AppTheme>(initialTheme);
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.theme = initialTheme;
    document.documentElement.dataset.dsTheme = initialTheme;
  }
  const lastDarkTheme = ref<AppTheme>(isDarkTheme(initialTheme) ? initialTheme : loadPairedTheme('dark'));
  const lastLightTheme = ref<AppTheme>(isDarkTheme(initialTheme) ? loadPairedTheme('light') : initialTheme);
  const density = ref<AppDensity>(loadStoredDensity());
  const leftOpen = ref(true);
  const leftWidth = ref(245);
  const leftTab = ref<string>('chats');
  const sidebarResizing = ref(false);
  const sidebarOverlay = ref(false);

  const isDark = computed(() => isDarkTheme(theme.value));

  // On narrow viewports the sidebar floats over the workspace. Keeping the
  // grid at two columns (activity bar + main) means an open sidebar can never
  // squeeze the chat/composer down to a sliver.
  const gridCols = computed(() =>
    leftOpen.value && !sidebarOverlay.value
      ? `48px ${leftWidth.value}px 1px minmax(0, 1fr)`
      : '48px minmax(0, 1fr)',
  );

  let viewportQuery: MediaQueryList | undefined;
  const syncSidebarOverlay = () => {
    sidebarOverlay.value = Boolean(viewportQuery?.matches);
  };
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    viewportQuery = window.matchMedia(`(max-width: ${SIDEBAR_OVERLAY_MAX_WIDTH}px)`);
    syncSidebarOverlay();
    viewportQuery.addEventListener?.('change', syncSidebarOverlay);
  }

  function closeLeftIfOverlay() {
    if (sidebarOverlay.value) leftOpen.value = false;
  }

  function applyTheme(next: AppTheme) {
    theme.value = next;
    if (isDarkTheme(next)) {
      lastDarkTheme.value = next;
      writeStorage(LAST_DARK_KEY, next);
    } else {
      lastLightTheme.value = next;
      writeStorage(LAST_LIGHT_KEY, next);
    }
    document.documentElement.dataset.theme = next;
    document.documentElement.dataset.dsTheme = next;
    writeStorage(THEME_STORAGE_KEY, next);
  }

  function toggleTheme() {
    applyTheme(isDark.value ? lastLightTheme.value : lastDarkTheme.value);
  }

  function applyDensity(next: AppDensity) {
    density.value = next;
    writeStorage(DENSITY_STORAGE_KEY, next);
  }

  function toggleLeft(tab: string) {
    if (leftOpen.value && leftTab.value === tab) {
      leftOpen.value = false;
    } else {
      leftTab.value = tab;
      leftOpen.value = true;
    }
  }

  function openDesignSystem() {
    window.open('?design-system', '_blank', 'noopener,noreferrer');
  }

  // Sidebar resize listeners live behind an AbortController so unmount and
  // pointercancel share one cleanup path.
  let finishResize: (() => void) | undefined;

  function startLeftResize(e: PointerEvent) {
    if (e.button !== 0 || finishResize) return;
    e.preventDefault();
    const startX = e.clientX;
    const startW = leftWidth.value;
    const drag = new AbortController();
    const options = { signal: drag.signal };
    sidebarResizing.value = true;
    document.body.classList.add('resizing-x');
    finishResize = () => {
      drag.abort();
      finishResize = undefined;
      sidebarResizing.value = false;
      document.body.classList.remove('resizing-x');
    };
    const onMove = (ev: PointerEvent) => {
      if (ev.pointerId !== e.pointerId) return;
      leftWidth.value = Math.max(150, Math.min(520, startW + (ev.clientX - startX)));
    };
    const onEnd = (ev: PointerEvent) => {
      if (ev.pointerId === e.pointerId) finishResize?.();
    };
    window.addEventListener('pointermove', onMove, options);
    window.addEventListener('pointerup', onEnd, options);
    window.addEventListener('pointercancel', onEnd, options);
    window.addEventListener('blur', finishResize, options);
  }

  watch([leftOpen, leftWidth, leftTab], () => deps.onChange());

  function dispose() {
    finishResize?.();
    viewportQuery?.removeEventListener?.('change', syncSidebarOverlay);
    viewportQuery = undefined;
  }

  return {
    theme,
    isDark,
    density,
    themes: THEMES,
    leftOpen,
    leftWidth,
    leftTab,
    sidebarResizing,
    sidebarOverlay,
    gridCols,
    applyTheme,
    toggleTheme,
    applyDensity,
    toggleLeft,
    closeLeftIfOverlay,
    openDesignSystem,
    startLeftResize,
    dispose,
  };
}
