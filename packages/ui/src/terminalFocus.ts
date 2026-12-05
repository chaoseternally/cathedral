import type { InjectionKey, ShallowRef } from 'vue';

export type TerminalFocusRequest = {
  terminalId: string;
  origin: Element | null;
};

export const terminalFocusKey: InjectionKey<ShallowRef<TerminalFocusRequest | undefined>> = Symbol('terminal focus');
