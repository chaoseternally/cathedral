<script setup lang="ts">
import { onBeforeUnmount, onMounted, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';

const props = defineProps<{ tabId: string }>();
const { terminalSlots } = useWorkspace();
const host = useTemplateRef<HTMLElement>('host');

let registered: { tabId: string; el: HTMLElement } | null = null;

function unbind() {
  if (!registered) return;
  terminalSlots.unregister(registered.tabId, registered.el);
  registered = null;
}

function bind() {
  unbind();
  if (!host.value) return;
  registered = { tabId: props.tabId, el: host.value };
  terminalSlots.register(props.tabId, host.value);
}

onMounted(bind);
watch(() => props.tabId, bind, { flush: 'post' });
onBeforeUnmount(unbind);
</script>

<template>
  <div ref="host" class="terminal-slot" />
</template>
