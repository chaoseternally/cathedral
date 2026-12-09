<script setup lang="ts">
import { useWorkspace } from '../../context';
import { CatEmptyState } from '../../ui';

const workspace = useWorkspace();
const { skills, mcpServers } = workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Skills &amp; MCP</h3>
      <p class="settings-sub">
        Скиллы читаются из <code>.cathedral/skills/*/SKILL.md</code> и <code>~/.agents/skills/</code>.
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
  <div v-else class="provider-card">
    <table class="kv mono">
      <tr v-for="skill in skills" :key="skill.name">
        <td>{{ skill.name }}</td>
        <td>{{ skill.description.slice(0, 46) }}</td>
        <td>{{ skill.source }}</td>
      </tr>
    </table>
  </div>
  <div class="sec-row"><span>MCP-серверы</span><span class="mono">{{ mcpServers.length }}</span></div>
  <CatEmptyState
    v-if="!mcpServers.length"
    icon="sliders"
    title="MCP-серверы пока не добавлены"
    description="Подключите локальные или удалённые MCP-серверы для расширения инструментов агента."
  />
  <div v-else class="provider-card">
    <table class="kv mono">
      <tr v-for="server in mcpServers" :key="server.id">
        <td>{{ server.name }}</td>
        <td>{{ server.command || server.url }}</td>
      </tr>
    </table>
  </div>
</template>
