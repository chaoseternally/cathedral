<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatIcon, CatModal } from '../ui';
import type { CatIconName } from '../ui';
import SettingsChatTab from './settings/SettingsChatTab.vue';
import SettingsContextTab from './settings/SettingsContextTab.vue';
import SettingsPolicyTab from './settings/SettingsPolicyTab.vue';
import SettingsProvidersTab from './settings/SettingsProvidersTab.vue';
import SettingsSkillsTab from './settings/SettingsSkillsTab.vue';
import SettingsSyncTab from './settings/SettingsSyncTab.vue';
import SettingsThemeTab from './settings/SettingsThemeTab.vue';
import SettingsPluginsTab from './settings/SettingsPluginsTab.vue';

interface SettingsNavItem {
  id: string;
  label: string;
  icon: CatIconName;
}

interface SettingsNavGroup {
  heading: string;
  items: SettingsNavItem[];
}

const navGroups = computed<SettingsNavGroup[]>(() => [
  {
    heading: t('general'),
    items: [
      { id: 'providers', label: t('providers'), icon: 'bot' },
      { id: 'chat', label: t('chat'), icon: 'chat' },
      { id: 'context', label: t('context'), icon: 'layers' },
    ],
  },
  {
    heading: t('agents'),
    items: [
      { id: 'policy', label: t('permissions'), icon: 'shield' },
      { id: 'skills', label: 'Skills & MCP', icon: 'globe' },
    ],
  },
  {
    heading: t('interface'),
    items: [{ id: 'theme', label: t('appearance'), icon: 'palette' }],
  },
  {
    heading: t('system'),
    items: [
      { id: 'plugins', label: t('plugins'), icon: 'plug' },
      { id: 'sync', label: 'Export / Import', icon: 'database' },
    ],
  },
]);

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const { settingsOpen, settingsTab, ensureSettingsTab, closeSettings } = workspace;

const pluginSections = computed(() =>
  [...pluginHost.settingsSections.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
const pluginSectionComponent = computed(
  () => pluginSections.value.find((section) => section.value.id === settingsTab.value)?.value.component,
);

const EXTENSION_ICONS: Record<string, CatIconName> = {
  hooks: 'command',
  terminal: 'terminal',
  roles: 'users',
};

function extensionIcon(id: string): CatIconName {
  return EXTENSION_ICONS[id] ?? 'layers';
}
</script>

<template>
  <CatModal
    :open="settingsOpen"
    :title="t('settings')"
    size="lg"
    class="settings-modal"
    body-class="settings-modal-body"
    @close="closeSettings"
  >
    <div class="settings-shell">
      <nav class="settings-nav" :aria-label="t('settingsSections')">
        <div v-for="group in navGroups" :key="group.heading" class="snav-group">
          <h3 class="snav-heading">{{ group.heading }}</h3>
          <button
            v-for="item in group.items"
            :key="item.id"
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === item.id }"
            :aria-current="settingsTab === item.id ? 'page' : undefined"
            @click="ensureSettingsTab(item.id)"
          >
            <CatIcon :name="item.icon" :size="14" class="snav-icon" />
            <span class="snav-label">{{ item.label }}</span>
          </button>
        </div>

        <div v-if="pluginSections.length" class="snav-group">
          <h3 class="snav-heading">{{ t('extensions') }}</h3>
          <button
            v-for="section in pluginSections"
            :key="section.value.id"
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === section.value.id }"
            :aria-current="settingsTab === section.value.id ? 'page' : undefined"
            @click="ensureSettingsTab(section.value.id)"
          >
            <CatIcon :name="extensionIcon(section.value.id)" :size="14" class="snav-icon" />
            <span class="snav-label">{{ section.value.title }}</span>
          </button>
        </div>
      </nav>

      <div class="settings-content">
        <SettingsProvidersTab v-if="settingsTab === 'providers'" />
        <SettingsChatTab v-else-if="settingsTab === 'chat'" />
        <SettingsPolicyTab v-else-if="settingsTab === 'policy'" />
        <SettingsContextTab v-else-if="settingsTab === 'context'" />
        <SettingsSyncTab v-else-if="settingsTab === 'sync'" />
        <SettingsSkillsTab v-else-if="settingsTab === 'skills'" />
        <SettingsThemeTab v-else-if="settingsTab === 'theme'" />
        <SettingsPluginsTab v-else-if="settingsTab === 'plugins'" />
        <component :is="pluginSectionComponent" v-else />
      </div>
    </div>
  </CatModal>
</template>
