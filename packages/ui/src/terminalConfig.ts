import { t } from './i18n/index.ts';
import type { InjectionKey, Ref } from 'vue';
import type { ITerminalOptions, ITheme } from 'ghostty-web';

/** Максимальный размер пользовательского конфига терминала в байтах UTF-8. */
export const terminalConfigLimit = 64 * 1024;

/** Цвета ANSI-палитры Ghostty Web в порядке индексов 0–15. */
export const terminalPaletteKeys = [
  'black',
  'red',
  'green',
  'yellow',
  'blue',
  'magenta',
  'cyan',
  'white',
  'brightBlack',
  'brightRed',
  'brightGreen',
  'brightYellow',
  'brightBlue',
  'brightMagenta',
  'brightCyan',
  'brightWhite',
] as const;

/** Appearance overrides, общие для всех терминальных панелей. */
export const terminalAppearanceKey: InjectionKey<Readonly<Ref<ITerminalOptions>>> = Symbol('terminal appearance');

export type TerminalConfigIssue = {
  line: number;
  severity: 'error' | 'warning';
  message: string;
};

export type TerminalConfigParseResult = {
  options: ITerminalOptions;
  issues: TerminalConfigIssue[];
};

const COLOR_TARGET: Record<string, keyof ITheme> = {
  'background': 'background',
  'foreground': 'foreground',
  'cursor-color': 'cursor',
  'cursor-text': 'cursorAccent',
  'selection-background': 'selectionBackground',
  'selection-foreground': 'selectionForeground',
};

const CELL_VALUE_KEYS: Record<string, true> = {
  'cursor-color': true,
  'cursor-text': true,
  'selection-background': true,
  'selection-foreground': true,
};

const SUPPORTED_KEYS: Record<string, true> = {
  'font-family': true,
  'font-size': true,
  'cursor-style': true,
  'cursor-style-blink': true,
  'background': true,
  'foreground': true,
  'cursor-color': true,
  'cursor-text': true,
  'selection-background': true,
  'selection-foreground': true,
  'palette': true,
};

const COLOR_RE = /^#?[0-9a-fA-F]{6}$/;
const SIZE_RE = /^(?:\d+(?:\.\d+)?|\.\d+)$/;
const PALETTE_RE = /^(\d{1,3})\s*=\s*(.*)$/;

function normalizeColor(raw: string): string | undefined {
  if (!COLOR_RE.test(raw)) return undefined;
  return `#${raw.replace(/^#/, '').toLowerCase()}`;
}

function cssFontFamily(name: string): string {
  let escaped = '';
  for (const ch of name) {
    const code = ch.codePointAt(0) ?? 0;
    if (ch === '\\' || ch === '"') {
      escaped += `\\${ch}`;
    } else if (code < 0x20 || code === 0x7f) {
      escaped += `\\${code.toString(16)} `;
    } else {
      escaped += ch;
    }
  }
  return `"${escaped}"`;
}

/**
 * Разбирает конфиг в формате Ghostty (`key = value`).
 * Не читает файлы и не выполняет побочных эффектов; возвращает только
 * валидные переопределения и диагностику.
 */
export function parseTerminalConfig(source: string): TerminalConfigParseResult {
  const issues: TerminalConfigIssue[] = [];
  const options: ITerminalOptions = {};
  const theme: ITheme = {};
  const fontFamilies: string[] = [];

  const addError = (line: number, message: string) => {
    issues.push({ line, severity: 'error', message });
  };
  const addWarning = (line: number, message: string) => {
    issues.push({ line, severity: 'warning', message });
  };

  // source.length — число UTF-16 code units; для любого непустого символа
  // UTF-8 занимает не меньше байта, поэтому это безопасный (и дешёвый)
  // предварительный порог. Точная проверка ниже считает байты.
  if (
    source.length > terminalConfigLimit ||
    new TextEncoder().encode(source).byteLength > terminalConfigLimit
  ) {
    addError(1, `${t('configOver')} ${terminalConfigLimit} ${t('bytes')}`);
    return { options, issues };
  }

  const text = source.startsWith('\uFEFF') ? source.slice(1) : source;
  const lines = text.split(/\r?\n/);

  for (let index = 0; index < lines.length; index += 1) {
    const line = index + 1;
    const trimmed = lines[index].trim();
    if (trimmed === '' || trimmed.startsWith('#')) continue;

    const equals = trimmed.indexOf('=');
    if (equals === -1) {
      addError(line, t('expectedKeyValue'));
      continue;
    }

    const key = trimmed.slice(0, equals).trim();
    const rawValue = trimmed.slice(equals + 1).trim();
    if (key === '') {
      addError(line, t('emptyKeyName'));
      continue;
    }

    if (!SUPPORTED_KEYS[key]) {
      addWarning(line, `${t('unknownKey')} «${key}», ${t('ignored')}`);
      continue;
    }

    let value = rawValue;
    if (rawValue.startsWith('"') || rawValue.endsWith('"')) {
      if (rawValue.length < 2 || !rawValue.startsWith('"') || !rawValue.endsWith('"')) {
        addError(line, `${t('key')} «${key}»: ${t('unclosedQuote')}`);
        continue;
      }
      let unescaped = '';
      let malformed = false;
      const body = rawValue.slice(1, -1);
      for (let pos = 0; pos < body.length; pos += 1) {
        const ch = body[pos];
        if (ch === '\\') {
          const next = body[pos + 1];
          if (next === undefined) {
            malformed = true;
            break;
          }
          unescaped += next;
          pos += 1;
        } else if (ch === '"') {
          malformed = true;
          break;
        } else {
          unescaped += ch;
        }
      }
      if (malformed) {
        addError(line, `${t('key')} «${key}»: ${t('badQuotes')}`);
        continue;
      }
      value = unescaped;
    }

    const reset = value === '';

    switch (key) {
      case 'font-family': {
        if (reset) {
          fontFamilies.length = 0;
        } else {
          fontFamilies.push(value);
        }
        break;
      }
      case 'font-size': {
        if (reset) {
          delete options.fontSize;
        } else if (!SIZE_RE.test(value)) {
          addError(line, t('fontSizeMustBeANumber'));
        } else {
          const size = Number(value);
          if (!Number.isFinite(size) || size < 6 || size > 72) {
            addError(line, t('fontSizeMustBeANumber'));
          } else {
            options.fontSize = size;
          }
        }
        break;
      }
      case 'cursor-style': {
        if (reset) {
          delete options.cursorStyle;
        } else if (value === 'block' || value === 'bar' || value === 'underline') {
          options.cursorStyle = value;
        } else if (value === 'block_hollow') {
          addWarning(line, t('webTerminalDoesNotSupportBlock'));
        } else {
          addError(line, t('cursorStyleMustBeBlockBar'));
        }
        break;
      }
      case 'cursor-style-blink': {
        if (reset) {
          delete options.cursorBlink;
        } else if (value === 'true') {
          options.cursorBlink = true;
        } else if (value === 'false') {
          options.cursorBlink = false;
        } else {
          addError(line, t('cursorBlinkMustBeTrueOr'));
        }
        break;
      }
      case 'background':
      case 'foreground':
      case 'cursor-color':
      case 'cursor-text':
      case 'selection-background':
      case 'selection-foreground': {
        const target = COLOR_TARGET[key];
        if (reset) {
          delete theme[target];
        } else if (CELL_VALUE_KEYS[key] && (value === 'cell-foreground' || value === 'cell-background')) {
          addWarning(line, `${t('value')} «${value}» ${t('forKey')} «${key}» ${t('unsupportedWeb')}`);
        } else {
          const color = normalizeColor(value);
          if (!color) {
            addError(line, `${t('colorFormat')} #RRGGBB (${key})`);
          } else {
            theme[target] = color;
          }
        }
        break;
      }
      case 'palette': {
        if (reset) {
          for (const paletteKey of terminalPaletteKeys) delete theme[paletteKey];
          break;
        }
        const match = PALETTE_RE.exec(value);
        if (!match) {
          addError(line, t('expectedPaletteEntryNumberRRGGBB'));
          break;
        }
        const paletteIndex = Number(match[1]);
        if (!Number.isInteger(paletteIndex) || paletteIndex > 255) {
          addError(line, t('paletteIndexMustBeBetween0'));
          break;
        }
        const color = normalizeColor(match[2].trim());
        if (!color) {
          addError(line, t('paletteColorMustUseRRGGBB'));
          break;
        }
        if (paletteIndex >= 16) {
          addWarning(line, `${t('paletteColor')} ${paletteIndex} ${t('unsupportedPalette')}`);
          break;
        }
        theme[terminalPaletteKeys[paletteIndex]] = color;
        break;
      }
    }
  }

  if (fontFamilies.length > 0) {
    options.fontFamily = `${fontFamilies.map(cssFontFamily).join(', ')}, monospace`;
  }
  if (Object.keys(theme).length > 0) options.theme = theme;

  return { options, issues };
}
