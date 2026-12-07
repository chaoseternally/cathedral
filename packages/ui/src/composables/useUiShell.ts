import { computed, ref, watch } from 'vue';

export type AppTheme = 'blooming-dark' | 'blooming-light';
export type AppDensity = 'default' | 'compact';

export const THEMES: { id: AppTheme; name: string; swatches: string[] }[] = [
  { id: 'blooming-dark', name: 'Blooming Dark', swatches: ['#0a0b0b', '#181b1e', '#95bcb6', '#8fc185', '#ebeae6'] },
  { id: 'blooming-light', name: 'Blooming Light', swatches: ['#f6f5f1', '#ffffff', '#2d6a63', '#2c6b46', '#16191b'] },
];

const THEME_STORAGE_KEY = 'cathedral.theme';

function loadStoredTheme(): AppTheme {
  try {
    const raw = localStorage.getItem(THEME_STORAGE_KEY);
    if (raw === 'blooming-light' || raw === 'fuji-morning') return 'blooming-light';
  } catch {
    // ignore storage errors
  }
  return 'blooming-dark';
}
const DENSITY_STORAGE_KEY = 'cathedral.density';

function loadStoredDensity(): AppDensity {
  try {
    return localStorage.getItem(DENSITY_STORAGE_KEY) === 'compact' ? 'compact' : 'default';
  } catch {
    return 'default';
  }
}

export interface UiShellDeps {
  onChange(): void;
}

/** Theme/density preferences, sidebar visibility/width, and the activity-bar tab. */
export function useUiShell(deps: UiShellDeps) {
  const theme = ref<AppTheme>(loadStoredTheme());
  const density = ref<AppDensity>(loadStoredDensity());
  const leftOpen = ref(true);
  const leftWidth = ref(245);
  const leftTab = ref<string>('chats');
  const sidebarResizing = ref(false);

  const gridCols = computed(() =>
    leftOpen.value ? `44px ${leftWidth.value}px 1px minmax(320px, 1fr)` : '44px minmax(320px, 1fr)',
  );

  function applyTheme(next: AppTheme) {
    theme.value = next;
    document.documentElement.dataset.theme = next;
    document.documentElement.dataset.dsTheme = next;
    try {
      localStorage.setItem(THEME_STORAGE_KEY, next);
    } catch {
      // ignore storage errors
    }
  }
  function applyDensity(next: AppDensity) {
    density.value = next;
    try {
      localStorage.setItem(DENSITY_STORAGE_KEY, next);
    } catch {
      // ignore storage errors
    }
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
  }

  return {
    theme,
    density,
    themes: THEMES,
    leftOpen,
    leftWidth,
    leftTab,
    sidebarResizing,
    gridCols,
    applyTheme,
    applyDensity,
    toggleLeft,
    openDesignSystem,
    startLeftResize,
    dispose,
  };
}
