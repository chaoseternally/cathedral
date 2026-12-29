<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { useWorkspace } from '../../context';
import { mcpPluginEnabled } from '../../plugins/enabledFlags';
import { CatEmptyState } from '../../ui';

const workspace = useWorkspace();
const { skills, mcpServers } = workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Skills &amp; MCP</h3>
      <p class="settings-sub">
        {{ t('skillsAreLoadedFrom') }} <code>.cathedral/skills/*/SKILL.md</code>, <code>.agents/skills/*/SKILL.md</code> {{ t('and') }} <code>~/.agents/skills/</code>{{ t('globalSkillsOverride') }} <code>~/.agents</code>{{ t('whichOverrideProjectSkills') }}
      </p>
    </div>
  </div>
  <div class="sec-row"><span>{{ t('discoveredSKILLMdFiles') }}</span><span class="mono">{{ skills.length }}</span></div>
  <CatEmptyState
    v-if="!skills.length"
    icon="layers"
    :title="t('noSkillsFound')"
    :description="t('addInstructionsToCathedralSkillsSKILL')"
  />
  <div v-else class="skills-list">
    <div v-for="skill in skills" :key="skill.name" class="skills-row">
      <div class="skills-row-main">
        <strong class="skills-row-name mono">{{ skill.name }}</strong>
        <span v-if="skill.description" class="skills-row-desc">{{ skill.description }}</span>
      </div>
      <span class="skills-row-src mono">{{ skill.source }}</span>
    </div>
  </div>
  <template v-if="mcpPluginEnabled">
    <div class="sec-row"><span>{{ t('mcpServers') }}</span><span class="mono">{{ mcpServers.length }}</span></div>
    <CatEmptyState
      v-if="!mcpServers.length"
      icon="sliders"
      :title="t('noMCPServersYet')"
      :description="t('connectLocalOrRemoteMCPServers')"
    />
    <div v-else class="skills-list">
      <div v-for="server in mcpServers" :key="server.id" class="skills-row">
        <strong class="skills-row-name mono">{{ server.name }}</strong>
        <span class="skills-row-desc mono">{{ server.command || server.url }}</span>
      </div>
    </div>
  </template>
</template>

<style scoped>
.skills-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.skills-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 9px 12px;
  border-bottom: 1px solid var(--ds-border-subtle);
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.skills-row:hover {
  background: var(--ds-bg-elev);
}

.skills-row:last-child {
  border-bottom: 0;
}

.skills-row-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.skills-row-name {
  font-size: var(--ds-text-sm);
  color: var(--ds-text);
}

.skills-row-desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.skills-row-src {
  flex: none;
  padding: 2px 6px;
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg-elev);
  font-size: 11px;
  color: var(--ds-text-dim);
}
</style>
