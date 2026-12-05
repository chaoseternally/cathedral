<script setup lang="ts">
import { useWorkspace } from '../../context';
import { TerminalConfigSettings } from '../../lazy';

const workspace = useWorkspace();
const {
  terminalConfigRaw,
  terminalConfigLoading,
  terminalConfigError,
  loadTerminalConfig,
  onTerminalConfigApplied,
} = workspace;
</script>

<template>
  <TerminalConfigSettings
    :saved="terminalConfigRaw"
    :loading="terminalConfigLoading"
    :load-error="terminalConfigError"
    @applied="onTerminalConfigApplied"
    @retry="loadTerminalConfig(true)"
  />
</template>
