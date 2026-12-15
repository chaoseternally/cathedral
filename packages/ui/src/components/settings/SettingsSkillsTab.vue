<script setup lang="ts">
import { useWorkspace } from '../../context';
import { mcpPluginEnabled } from '../../plugins/builtins/mcpPlugin';
import { CatEmptyState } from '../../ui';

const workspace = useWorkspace();
const { skills, mcpServers } = workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Skills &amp; MCP</h3>
      <p class="settings-sub">
        Скиллы читаются из <code>.cathedral/skills/*/SKILL.md</code>, <code>.agents/skills/*/SKILL.md</code> и <code>~/.agents/skills/</code>.
        Глобальные перекрывают <code>~/.agents</code>, а те — проектные.
      </p>
    </div>
  </div>
  <div class="sec-row"><span>Найденные SKILL.md</span><span class="mono">{{ skills.length }}</span></div>
  <CatEmptyState
    v-if="!skills.length"
    icon="layers"
    title="Скиллы не найдены"
    description="Поместите инструкции в .cathedral/skills/*/SKILL.md или ~/.agents/skills/, чтобы они появились здесь."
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
    <div class="sec-row"><span>MCP-серверы</span><span class="mono">{{ mcpServers.length }}</span></div>
    <CatEmptyState
      v-if="!mcpServers.length"
      icon="sliders"
      title="MCP-серверы пока не добавлены"
      description="Подключите локальные или удалённые MCP-серверы для расширения инструментов агента."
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
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.skills-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--ds-border-subtle);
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
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
}
</style>
