<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatIcon, CatModal } from '../ui';
import type { CatIconName } from '../ui';
import SettingsChatTab from './settings/SettingsChatTab.vue';
import SettingsContextTab from './settings/SettingsContextTab.vue';
import SettingsHooksTab from './settings/SettingsHooksTab.vue';
import SettingsPolicyTab from './settings/SettingsPolicyTab.vue';
import SettingsProvidersTab from './settings/SettingsProvidersTab.vue';
import SettingsRolesTab from './settings/SettingsRolesTab.vue';
import SettingsSkillsTab from './settings/SettingsSkillsTab.vue';
import SettingsSyncTab from './settings/SettingsSyncTab.vue';
import SettingsTerminalTab from './settings/SettingsTerminalTab.vue';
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

const navGroups: SettingsNavGroup[] = [
  {
    heading: 'Общие',
    items: [
      { id: 'providers', label: 'Провайдеры', icon: 'bot' },
      { id: 'chat', label: 'Чат', icon: 'chat' },
      { id: 'context', label: 'Контекст', icon: 'layers' },
    ],
  },
  {
    heading: 'Агенты',
    items: [
      { id: 'policy', label: 'Права', icon: 'shield' },
      { id: 'roles', label: 'Роли сабагентов', icon: 'users' },
      { id: 'skills', label: 'Skills & MCP', icon: 'globe' },
      { id: 'hooks', label: 'Хуки', icon: 'branch' },
    ],
  },
  {
    heading: 'Интерфейс',
    items: [
      { id: 'theme', label: 'Палитра', icon: 'palette' },
      { id: 'terminal', label: 'Терминал', icon: 'terminal' },
    ],
  },
  {
    heading: 'Система',
    items: [
      { id: 'plugins', label: 'Плагины', icon: 'plug' },
      { id: 'sync', label: 'Export / Import', icon: 'database' },
    ],
  },
];

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const { settingsOpen, settingsTab, ensureSettingsTab, closeSettings } = workspace;

const pluginSections = computed(() =>
  [...pluginHost.settingsSections.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
const pluginSectionComponent = computed(
  () => pluginSections.value.find((section) => section.value.id === settingsTab.value)?.value.component,
);
</script>

<template>
  <CatModal
    :open="settingsOpen"
    title="Настройки"
    size="lg"
    class="settings-modal"
    body-class="settings-modal-body"
    @close="closeSettings"
  >
    <div class="settings-shell">
      <nav class="settings-nav" aria-label="Разделы настроек">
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
          <h3 class="snav-heading">Расширения</h3>
          <button
            v-for="section in pluginSections"
            :key="section.value.id"
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === section.value.id }"
            :aria-current="settingsTab === section.value.id ? 'page' : undefined"
            @click="ensureSettingsTab(section.value.id)"
          >
            <CatIcon name="layers" :size="14" class="snav-icon" />
            <span class="snav-label">{{ section.value.title }}</span>
          </button>
        </div>
      </nav>

      <div class="settings-content">
        <SettingsProvidersTab v-if="settingsTab === 'providers'" />
        <SettingsChatTab v-else-if="settingsTab === 'chat'" />
        <SettingsPolicyTab v-else-if="settingsTab === 'policy'" />
        <SettingsRolesTab v-else-if="settingsTab === 'roles'" />
        <SettingsContextTab v-else-if="settingsTab === 'context'" />
        <SettingsSyncTab v-else-if="settingsTab === 'sync'" />
        <SettingsHooksTab v-else-if="settingsTab === 'hooks'" />
        <SettingsSkillsTab v-else-if="settingsTab === 'skills'" />
        <SettingsThemeTab v-else-if="settingsTab === 'theme'" />
        <SettingsTerminalTab v-else-if="settingsTab === 'terminal'" />
        <SettingsPluginsTab v-else-if="settingsTab === 'plugins'" />
        <component :is="pluginSectionComponent" v-else />
      </div>
    </div>
  </CatModal>
</template>
