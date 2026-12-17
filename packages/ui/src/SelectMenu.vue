<script setup lang="ts">
import { t } from './i18n/index.ts';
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
    disabled: false,
    title: '',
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
    :placeholder="placeholder ?? t('select')"
    :disabled="disabled"
    :title="title"
    :search-placeholder="searchPlaceholder ?? t('search')"
    :searchable="searchable"
    :compact="compact"
  />
</template>
