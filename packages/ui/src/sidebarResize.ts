import type { InjectionKey, Ref } from 'vue';

export const sidebarResizingKey: InjectionKey<Readonly<Ref<boolean>>> = Symbol('sidebar resizing');
