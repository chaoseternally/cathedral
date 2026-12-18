import { locale, type Locale } from './index.ts';

/**
 * Translates server-originated UI strings (provider metadata, usage limits,
 * session defaults, HTTP/WS errors, ACP hints, and turn status markers)
 * reactively based on the active UI locale.
 *
 * Unknown strings and user/model content are returned untouched.
 */

const ruToEnExact: Readonly<Record<string, string>> = {
  // Provider subtitles (Api/Providers.fl)
  'Gemini / Claude через локальный agy acp': 'Gemini / Claude via local agy acp',
  'OpenAI Codex через codex-acp / npx': 'OpenAI Codex via codex-acp / npx',
  'Модели через локальный opencode acp': 'Models via local opencode acp',
  'OpenAI-compatible API (ключ)': 'OpenAI-compatible API (key)',
  'OAuth 2.0 / PKCE подписка': 'OAuth 2.0 / PKCE subscription',
  'Локальный sandbox-провайдер': 'Local sandbox provider',

  // Usage probe messages (ProvidersUsage.fl, acp_dialect.go)
  'Некорректный ответ OpenCode Go': 'Invalid OpenCode Go response',
  'Окна лимитов не найдены': 'No usage limit windows found',
  'API ключ не настроен': 'API key is not configured',
  'Не удалось подключиться к OpenCode Go': 'Could not connect to OpenCode Go',
  'Лимиты Codex недоступны': 'Codex limits are unavailable',
  'Окна лимитов Codex не найдены': 'No Codex usage limit windows found',
  'Некорректный ответ Codex CLI': 'Invalid Codex CLI response',
  'codex CLI не найден в PATH': 'codex CLI not found in PATH',
  'Таймаут ответа Codex CLI': 'Codex CLI response timed out',
  'Не удалось запустить codex app-server': 'Could not start codex app-server',
  'Codex CLI завершился до ответа': 'Codex CLI exited before responding',
  'Войдите в Antigravity через agy, чтобы видеть лимиты': 'Sign in to Antigravity via agy to view limits',
  'Обновите Antigravity до 1.5.22+, чтобы видеть лимиты': 'Update Antigravity to 1.5.22+ to view limits',
  'Таймаут ответа agy CLI': 'agy CLI response timed out',
  'Окна лимитов Antigravity не найдены': 'No Antigravity usage limit windows found',
  'agy CLI не найден в PATH': 'agy CLI not found in PATH',

  // Turn, /btw, ACP, and daemon errors
  'Сначала выберите модель для этого чата.': 'Select a model for this chat first.',
  'Модель не поддерживает изображения.': 'Model does not support images.',
  'Для /btw нужна доступная нативная модель: настройте btw_provider/btw_model или выберите нативную модель чата по умолчанию в Settings.':
    'A native model is required for /btw: configure btw_provider/btw_model or choose a default native chat model in Settings.',
  'Достигнут лимит ответа агента (max_tokens)': 'Agent response limit reached (max_tokens)',
  'Достигнут лимит шагов агента (max_turn_requests)': 'Agent step limit reached (max_turn_requests)',
  'Агент отказался выполнять запрос (refusal)': 'Agent refused the request (refusal)',
  'Войдите в Antigravity/agy в терминале (браузерный логин: agy acp) — через ACP вход не пройти':
    'Sign in to Antigravity/agy in the terminal (browser login: agy acp) — sign-in is not supported over ACP',
  'Войдите в Codex в терминале (codex login) и повторите':
    'Sign in to Codex in the terminal (codex login) and retry',
  'Войдите в OpenCode в терминале (opencode auth login) и повторите':
    'Sign in to OpenCode in the terminal (opencode auth login) and retry',
  'команда запуска должна быть одним путём без пробелов':
    'Launch command must be a single path without spaces',
  'Запрос от агента': 'Agent request',
};

const enToRuExact: Readonly<Record<string, string>> = {
  // Provider subtitles (ProviderPlugins.fl)
  'Gemini / Claude via local agy acp': 'Gemini / Claude через локальный agy acp',
  'OpenAI Codex via codex-acp / npx': 'OpenAI Codex через codex-acp / npx',
  'Models via local opencode acp': 'Модели через локальный opencode acp',
  'OpenAI-compatible API (key)': 'OpenAI-compatible API (ключ)',
  'OAuth 2.0 / PKCE subscription': 'OAuth 2.0 / PKCE подписка',

  'unknown provider': 'Неизвестный провайдер',
  'unknown ACP provider': 'Неизвестный ACP-провайдер',
  'invalid json': 'Некорректный JSON',
  'plugin not found': 'Плагин не найден',
  'plugin is disabled': 'Плагин отключён',
  'plugin is invalid': 'Плагин неисправен',
  'plugin has no core runtime': 'У плагина нет серверного рантайма',
  'plugin has no http handler': 'У плагина нет HTTP-обработчика',
  'plugin route not found': 'Маршрут плагина не найден',
  'enabled is required': 'Поле enabled обязательно',
  'prompt is required': 'Промпт обязателен',
  'session_id is required': 'Поле session_id обязательно',
  'name is required': 'Имя обязательно',
  'task not found': 'Задача не найдена',
  'mcp server not found': 'MCP-сервер не найден',
  'cannot resolve the Cathedral home': 'Не удалось определить каталог данных Cathedral',
};

const usagePeriodEn: Readonly<Record<string, string>> = {
  '5 часов': '5 hours',
  'Неделя': 'Week',
  'Месяц': 'Month',
  'День': 'Day',
};

const usageShortEn: Readonly<Record<string, string>> = {
  '5ч': '5h',
  'нед': 'wk',
  'мес': 'mo',
  'дн': 'd',
};

const assistantMarkersEn: ReadonlyArray<readonly [string, string]> = [
  ['[остановлено пользователем]', '[stopped by user]'],
  ['[остановлено]', '[stopped]'],
  ['[фоновые задачи не завершились за 20 минут]', '[background tasks did not finish within 20 minutes]'],
  ['[синтетический ход прерван по таймауту]', '[synthetic turn timed out]'],
  ['[фоновая shell-команда продолжается вне хода]', '[background shell command continues outside the turn]'],
  ['(сабагент завершился без текстового ответа)', '(subagent finished without a text response)'],
];

function translateServerText(text: string, lang: Locale): string {
  if (!text) return text;

  if (lang === 'en') {
    const exact = ruToEnExact[text];
    if (exact) return exact;

    const hintIdx = text.indexOf('. Подсказка: ');
    if (hintIdx > 0) {
      const head = text.slice(0, hintIdx);
      const hint = text.slice(hintIdx + '. Подсказка: '.length);
      return `${translateServerText(head, lang)}. Hint: ${translateServerText(hint, lang)}`;
    }

    if (text.startsWith('Модель недоступна: ')) {
      const rest = text.slice('Модель недоступна: '.length);
      return `Model unavailable: ${translateServerText(rest, lang)}`;
    }

    if (text.startsWith('Нативная модель для /btw недоступна: ')) {
      const rest = text.slice('Нативная модель для /btw недоступна: '.length);
      const splitIdx = rest.indexOf('. Для /btw ');
      if (splitIdx >= 0) {
        const problem = rest.slice(0, splitIdx);
        const tail = rest.slice(splitIdx + 2);
        return `Native model for /btw is unavailable: ${translateServerText(problem, lang)}. ${translateServerText(tail, lang)}`;
      }
      return `Native model for /btw is unavailable: ${translateServerText(rest, lang)}`;
    }

    if (text.startsWith('Ошибка инструмента: ')) {
      return `Tool error: ${text.slice('Ошибка инструмента: '.length)}`;
    }

    const providerErr = /^Ошибка провайдера \(([^)]+)\): ([\s\S]*)$/.exec(text);
    if (providerErr) {
      return `Provider error (${providerErr[1]}): ${translateServerText(providerErr[2], lang)}`;
    }

    const noImages = /^Провайдер (.+) не поддерживает изображения: уберите вложения или выберите другую модель$/.exec(text);
    if (noImages) {
      return `Provider ${noImages[1]} does not support images: remove attachments or choose another model`;
    }

    const agentErr = /^Агент завершился с ошибкой \((.+)\)$/.exec(text);
    if (agentErr) {
      return `Agent exited with an error (${agentErr[1]})`;
    }

    if (text.startsWith('Не удалось доставить результаты сабагентов: ')) {
      const rest = text.slice('Не удалось доставить результаты сабагентов: '.length);
      return `Could not deliver subagent results: ${translateServerText(rest, lang)}`;
    }

    if (text.startsWith('Ошибка доставки результатов сабагентов: ')) {
      const rest = text.slice('Ошибка доставки результатов сабагентов: '.length);
      return `Error delivering subagent results: ${translateServerText(rest, lang)}`;
    }

    if (text.startsWith('строка env должна быть KEY=VALUE: ')) {
      return `env line must be KEY=VALUE: ${text.slice('строка env должна быть KEY=VALUE: '.length)}`;
    }

    return text;
  }

  // Russian locale: translate known technical English API errors when shown to the user.
  const exactRu = enToRuExact[text];
  if (exactRu) return exactRu;

  if (text.startsWith('missing/disabled dependencies: ')) {
    return `Отсутствуют или отключены зависимости: ${text.slice('missing/disabled dependencies: '.length)}`;
  }

  const invalidRoleModel = /^role "([^"]+)" has an invalid model: ([\s\S]*)$/.exec(text);
  if (invalidRoleModel) {
    return `У роли «${invalidRoleModel[1]}» указана недоступная модель: ${translateServerText(invalidRoleModel[2], lang)}`;
  }

  return text;
}

export function localizeServerMessage(text: string | null | undefined, lang: Locale = locale.value): string {
  if (!text) return '';
  return translateServerText(text, lang);
}

export function localizeUsageWindowLabel(label: string, lang: Locale = locale.value): string {
  if (!label || lang === 'ru') return label;
  const exact = usagePeriodEn[label];
  if (exact) return exact;
  const sep = label.lastIndexOf(' · ');
  if (sep > 0) {
    const period = label.slice(sep + 3);
    const mapped = usagePeriodEn[period];
    if (mapped) return `${label.slice(0, sep)} · ${mapped}`;
  }
  return label;
}

export function localizeUsageShortLabel(shortLabel: string, lang: Locale = locale.value): string {
  if (!shortLabel || lang === 'ru') return shortLabel;
  const exact = usageShortEn[shortLabel];
  if (exact) return exact;
  const sep = shortLabel.lastIndexOf(' ');
  if (sep > 0) {
    const suffix = shortLabel.slice(sep + 1);
    const mapped = usageShortEn[suffix];
    if (mapped) return `${shortLabel.slice(0, sep)} ${mapped}`;
  }
  return shortLabel;
}

export function localizeSessionTitle(title: string, lang: Locale = locale.value): string {
  if (title === 'Новая сессия' && lang === 'en') return 'New session';
  return title;
}

export function localizeAssistantMarkers(text: string, lang: Locale = locale.value): string {
  if (!text || lang === 'ru') return text;
  if (text.startsWith('Ошибка инструмента: ')) {
    return `Tool error: ${text.slice('Ошибка инструмента: '.length)}`;
  }
  let result = text;
  for (const [ru, en] of assistantMarkersEn) {
    if (result === ru) return en;
    if (result.endsWith(`\n\n${ru}`)) {
      result = `${result.slice(0, -ru.length)}${en}`;
    } else if (result.includes(ru)) {
      result = result.replaceAll(ru, en);
    }
  }
  return result;
}
