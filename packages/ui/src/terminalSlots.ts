import type { InjectionKey } from 'vue';

export type TerminalSlotRegistry = {
  register(tabId: string, el: HTMLElement): void;
  unregister(tabId: string, el: HTMLElement): void;
};

export const terminalSlotsKey: InjectionKey<TerminalSlotRegistry> = Symbol('terminal slots');
