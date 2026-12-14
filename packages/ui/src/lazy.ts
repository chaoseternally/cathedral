// Async component boundaries. Kept in one module so a recursive pane tree
// shares a single loader per component instead of creating a wrapper per leaf.

import { defineAsyncComponent } from 'vue';

export const CodeViewer = defineAsyncComponent(() => import('./CodeViewer.vue'));
export const DiffReview = defineAsyncComponent(() => import('./DiffReview.vue'));
export const ContextPane = defineAsyncComponent(() => import('./panes/ContextPane.vue'));
export const SettingsModal = defineAsyncComponent(() => import('./components/SettingsModal.vue'));
export const BranchesModal = defineAsyncComponent(() => import('./components/BranchesModal.vue'));
export const CronModal = defineAsyncComponent(() => import('./components/CronModal.vue'));
export const CommandPalette = defineAsyncComponent(() => import('./components/CommandPalette.vue'));
export const ProjectPickerModal = defineAsyncComponent(() => import('./components/ProjectPickerModal.vue'));
export const TerminalConfigSettings = defineAsyncComponent(() => import('./TerminalConfigSettings.vue'));
export const TerminalPane = defineAsyncComponent(() => import('./TerminalPane.vue'));
