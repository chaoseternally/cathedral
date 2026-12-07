<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import { CatModal } from '../ui';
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
          <button
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === 'providers' }"
            @click="ensureSettingsTab('providers')"
          >
            Провайдеры
          </button>
          <button type="button" class="snav-btn" :class="{ active: settingsTab === 'chat' }" @click="ensureSettingsTab('chat')">
            Чат
          </button>
          <button
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === 'policy' }"
            @click="ensureSettingsTab('policy')"
          >
            Права
          </button>
          <button type="button" class="snav-btn" :class="{ active: settingsTab === 'roles' }" @click="ensureSettingsTab('roles')">
            Роли сабагентов
          </button>
          <button
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === 'context' }"
            @click="ensureSettingsTab('context')"
          >
            Контекст
          </button>
          <button type="button" class="snav-btn" :class="{ active: settingsTab === 'sync' }" @click="ensureSettingsTab('sync')">
            Export / Import
          </button>
          <button type="button" class="snav-btn" :class="{ active: settingsTab === 'hooks' }" @click="ensureSettingsTab('hooks')">
            Хуки
          </button>
          <button type="button" class="snav-btn" :class="{ active: settingsTab === 'skills' }" @click="ensureSettingsTab('skills')">
            Skills &amp; MCP
          </button>
          <button type="button" class="snav-btn" :class="{ active: settingsTab === 'theme' }" @click="ensureSettingsTab('theme')">
            Палитра
          </button>
          <button
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === 'terminal' }"
            @click="ensureSettingsTab('terminal')"
          >
            Терминал
          </button>
          <button
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === 'plugins' }"
            @click="ensureSettingsTab('plugins')"
          >
            Плагины
          </button>
          <button
            v-for="section in pluginSections"
            :key="section.value.id"
            type="button"
            class="snav-btn"
            :class="{ active: settingsTab === section.value.id }"
            @click="ensureSettingsTab(section.value.id)"
          >
            {{ section.value.title }}
          </button>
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
