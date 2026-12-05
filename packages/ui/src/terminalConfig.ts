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
    addError(1, `конфиг больше ${terminalConfigLimit} байт`);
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
      addError(line, 'ожидается запись вида «ключ = значение»');
      continue;
    }

    const key = trimmed.slice(0, equals).trim();
    const rawValue = trimmed.slice(equals + 1).trim();
    if (key === '') {
      addError(line, 'пустое имя ключа');
      continue;
    }

    if (!SUPPORTED_KEYS[key]) {
      addWarning(line, `неизвестный ключ «${key}», не применяется`);
      continue;
    }

    let value = rawValue;
    if (rawValue.startsWith('"') || rawValue.endsWith('"')) {
      if (rawValue.length < 2 || !rawValue.startsWith('"') || !rawValue.endsWith('"')) {
        addError(line, `ключ «${key}»: незакрытая кавычка`);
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
        addError(line, `ключ «${key}»: некорректные кавычки`);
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
          addError(line, 'размер шрифта должен быть числом от 6 до 72');
        } else {
          const size = Number(value);
          if (!Number.isFinite(size) || size < 6 || size > 72) {
            addError(line, 'размер шрифта должен быть числом от 6 до 72');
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
          addWarning(line, 'стиль курсора «block_hollow» не поддерживается веб-терминалом и не применяется');
        } else {
          addError(line, 'стиль курсора должен быть block, bar или underline');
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
          addError(line, 'мигание курсора должно быть true или false');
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
          addWarning(line, `значение «${value}» для «${key}» не поддерживается веб-терминалом и не применяется`);
        } else {
          const color = normalizeColor(value);
          if (!color) {
            addError(line, `цвет должен быть в формате #RRGGBB (${key})`);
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
          addError(line, 'палитра ожидает «номер = RRGGBB»');
          break;
        }
        const paletteIndex = Number(match[1]);
        if (!Number.isInteger(paletteIndex) || paletteIndex > 255) {
          addError(line, 'номер палитры должен быть от 0 до 255');
          break;
        }
        const color = normalizeColor(match[2].trim());
        if (!color) {
          addError(line, 'цвет палитры должен быть в формате #RRGGBB');
          break;
        }
        if (paletteIndex >= 16) {
          addWarning(line, `цвет палитры ${paletteIndex} не поддерживается (доступны 0–15)`);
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
