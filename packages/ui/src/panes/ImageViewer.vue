<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { onBeforeUnmount, onMounted, ref } from 'vue';

const props = defineProps<{ src: string; alt: string; name: string }>();
const emit = defineEmits<{ close: [] }>();
const closeButton = ref<HTMLButtonElement | null>(null);

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault();
    emit('close');
  }
}

let previousOverflow = '';

onMounted(() => {
  window.addEventListener('keydown', onKeydown);
  previousOverflow = document.body.style.overflow;
  document.body.style.overflow = 'hidden';
  closeButton.value?.focus();
});

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown);
  document.body.style.overflow = previousOverflow;
});
</script>

<template>
  <Teleport to="body">
    <div class="image-viewer" role="dialog" aria-modal="true" :aria-label="props.name" @click.self="emit('close')">
      <button ref="closeButton" type="button" class="image-viewer-close" :aria-label="t('closeImage')" @click="emit('close')">
        ×
      </button>
      <img class="image-viewer-img" :src="props.src" :alt="props.alt" @click.stop />
    </div>
  </Teleport>
</template>
