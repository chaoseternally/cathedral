import { readonly, ref, shallowRef, watchEffect } from 'vue';
import { messages } from './messages.ts';

export type Locale = 'en' | 'ru';
const storageKey = 'cathedral.locale';

export function detectLocale(preference: string | null, languages: readonly string[]): Locale {
  if (preference === 'en' || preference === 'ru') return preference;
  for (const language of languages) {
    const base = language.split('-')[0].toLowerCase();
    if (base === 'ru' || base === 'en') return base;
  }
  return 'en';
}

function initialLocale(): Locale {
  if (typeof window === 'undefined') return 'ru';
  let preference = null;
  try {
    preference = window.localStorage.getItem(storageKey);
  } catch {
    // Storage may be disabled.
  }
  return detectLocale(preference, window.navigator.languages);
}

const current = ref<Locale>(initialLocale());
export const locale = readonly(current);

export function setLocale(value: string) {
  if (value !== 'ru' && value !== 'en') return;
  current.value = value;
  try {
    window.localStorage.setItem(storageKey, value);
  } catch {
    // Keep the selection for this session.
  }
}

export function bindDocumentLanguage() {
  return watchEffect(() => { document.documentElement.lang = locale.value; });
}

export function t(key: keyof typeof messages): string {
  return messages[key][locale.value];
}

type Catalog = Record<Locale, Readonly<Record<string, string>>>;

export function createPluginI18n() {
  const catalog = shallowRef<Catalog>();
  return {
    locale,
    register<K extends string>(messages: Record<Locale, Record<K, string>>) {
      catalog.value = messages;
    },
    t(key: string): string {
      const strings = catalog.value?.[locale.value];
      return strings && Object.hasOwn(strings, key) ? strings[key] : key;
    },
  };
}

const rules = { en: new Intl.PluralRules('en'), ru: new Intl.PluralRules('ru') };
const nouns = {
  file: ['file', 'files', 'файл', 'файла', 'файлов'],
  commit: ['commit', 'commits', 'коммит', 'коммита', 'коммитов'],
  tool: ['tool', 'tools', 'инструмент', 'инструмента', 'инструментов'],
  operation: ['operation', 'operations', 'операция', 'операции', 'операций'],
  branch: ['branch', 'branches', 'ветка', 'ветки', 'веток'],
  message: ['message', 'messages', 'сообщение', 'сообщения', 'сообщений'],
  line: ['line', 'lines', 'строка', 'строки', 'строк'],
  minute: ['minute', 'minutes', 'минуту', 'минуты', 'минут'],
  hour: ['hour', 'hours', 'час', 'часа', 'часов'],
  day: ['day', 'days', 'день', 'дня', 'дней'],
} satisfies Record<string, [string, string, string, string, string]>;

export function counted(count: number, noun: keyof typeof nouns, display = String(count)) {
  const form = rules[locale.value].select(count);
  const [singular, plural, one, few, many] = nouns[noun];
  const word = locale.value === 'en'
    ? form === 'one' ? singular : plural
    : form === 'one' ? one : form === 'few' ? few : many;
  return display + ' ' + word;
}

export {
  localizeAssistantMarkers,
  localizeServerMessage,
  localizeSessionTitle,
  localizeUsageShortLabel,
  localizeUsageWindowLabel,
} from './serverMessages.ts';
