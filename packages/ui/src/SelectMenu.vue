<script setup lang="ts">
import CatSelect, { type CatSelectOption } from './ui/CatSelect.vue';

export type SelectOption = CatSelectOption;

withDefaults(
  defineProps<{
    options: SelectOption[];
    placeholder?: string;
    disabled?: boolean;
    title?: string;
    searchPlaceholder?: string;
    searchable?: boolean;
    compact?: boolean;
  }>(),
  {
    placeholder: 'Выберите',
    disabled: false,
    title: '',
    searchPlaceholder: 'Поиск…',
    searchable: false,
    compact: false,
  },
);

const model = defineModel<string>({ required: true });
</script>

<template>
  <CatSelect
    v-model="model"
    size="sm"
    :options="options"
    :placeholder="placeholder"
    :disabled="disabled"
    :title="title"
    :search-placeholder="searchPlaceholder"
    :searchable="searchable"
    :compact="compact"
  />
</template>
