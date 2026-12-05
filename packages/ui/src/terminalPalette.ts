import type { ITheme } from 'ghostty-web';

// Muted terminal palette, ported verbatim from foot.ini [colors-dark] with
// `muted-terminal-palette/scripts/port-theme --format ghostty`.
// It is the terminal's own default: the app theme does not recolor ANSI slots,
// and a pasted Ghostty profile may override any entry.
export const mutedTerminalTheme: ITheme = {
  background: '#0a0b0b',
  foreground: '#e8e6e3',
  cursor: '#95bcb6',
  cursorAccent: '#0a0b0b',
  selectionBackground: '#22282a',
  selectionForeground: '#e8e6e3',
  black: '#1d2023',
  red: '#d68c8c',
  green: '#9fc08b',
  yellow: '#b3a17c',
  blue: '#8ba3b8',
  magenta: '#a78fa5',
  cyan: '#82a8a3',
  white: '#a8adb3',
  brightBlack: '#6f757e',
  brightRed: '#e2a8a6',
  brightGreen: '#b6d3a3',
  brightYellow: '#c6b78e',
  brightBlue: '#9db9d1',
  brightMagenta: '#bca6bb',
  brightCyan: '#95bcb6',
  brightWhite: '#e8e6e3',
};
