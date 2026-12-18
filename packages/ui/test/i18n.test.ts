import { register } from 'node:module';
import assert from 'node:assert/strict';
import test from 'node:test';
import { computed, createSSRApp } from 'vue';
import { renderToString } from 'vue/server-renderer';
import { loadSfc } from './sfc.ts';
import {
  counted,
  detectLocale,
  locale,
  localizeAssistantMarkers,
  localizeServerMessage,
  localizeSessionTitle,
  localizeUsageShortLabel,
  localizeUsageWindowLabel,
  setLocale,
  t,
} from '../src/i18n/index.ts';
import { messages } from '../src/i18n/messages.ts';
import { designSystemMessages, ds } from '../src/design-system/messages.ts';
import { errorMessage } from '../src/lib/errors.ts';
import { createPluginHost } from '../src/plugins/pluginHost.ts';
import type { WorkspaceContext } from '../src/context.ts';
import { approvalTitle } from '../src/approvals.ts';
register('./ts-extension-hooks.mjs', import.meta.url);
const { relativeTime } = await import('../src/crons.ts');

test('explicit choice wins, otherwise use the first supported browser locale', () => {
  assert.equal(detectLocale('ru', ['en-US']), 'ru');
  assert.equal(detectLocale('unknown', ['fr', 'RU-ru', 'en']), 'ru');
  assert.equal(detectLocale(null, ['en-GB', 'ru']), 'en');
  assert.equal(detectLocale(null, []), 'en');
});

test('both catalogs contain nonempty text for every key', () => {
  for (const [key, pair] of Object.entries(messages)) {
    assert.ok(pair.en.trim() && pair.ru.trim(), key);
    assert.doesNotMatch(pair.en, /[А-Яа-яЁё]/, key);
  }
});

test('existing labels, time and plural forms follow language changes', (ctx) => {
  ctx.after(() => setLocale('ru'));
  const label = computed(() => t('newChat'));
  const title = computed(() => approvalTitle({
    id: 'a', session_id: 's', effect: 'shell', tool: 'shell', detail: 'ls', created_at: '', phase: 'pending',
  }));
  const now = Date.parse('2026-01-02T12:00:00Z');
  const ago = computed(() => relativeTime('2026-01-02T11:39:00Z', now));
  assert.equal(label.value, 'Новый чат');
  assert.equal(title.value, 'Подтверждение команды');
  assert.equal(ago.value, '21 минуту назад');
  assert.equal(counted(2, 'file'), '2 файла');
  assert.equal(counted(11, 'file'), '11 файлов');
  setLocale('en');
  assert.equal(label.value, 'New chat');
  assert.equal(title.value, 'Command approval');
  assert.equal(ago.value, '21 minutes ago');
  assert.equal(counted(1, 'file'), '1 file');
  assert.equal(counted(21, 'file'), '21 files');
  setLocale('unsupported');
  assert.equal(locale.value, 'en');
});

test('plugin catalogs are isolated, reactive and scoped to activation', (ctx) => {
  const host = createPluginHost({} as WorkspaceContext);
  ctx.after(() => { host.dispose(); setLocale('ru'); });
  const a = host.createApi('a').i18n;
  const b = host.createApi('b').i18n;
  const label = computed(() => a.t('save'));
  assert.equal(label.value, 'save');
  a.register({ en: { save: 'Keep' }, ru: { save: 'Оставить' } });
  b.register({ en: { save: 'Write' }, ru: { save: 'Записать' } });
  assert.equal(label.value, 'Оставить');
  setLocale('en');
  assert.equal(label.value, 'Keep');
  assert.equal(b.t('save'), 'Write');
  assert.equal(t('save'), 'Save');
  assert.equal(a.t('toString'), 'toString');
  host.deactivatePlugin('a');
  assert.equal(host.createApi('a').i18n.t('save'), 'save');
});

test('appearance settings render the active language and both language choices', async (ctx) => {
  const { component, cleanup } = await loadSfc('../src/components/settings/SettingsThemeTab.vue', {
    specifiers: { '../../context': 'stub:context.ts', '../../ui': 'stub:ui.ts' },
    stubs: {
      'context.ts': "export const useWorkspace = () => ({ themes: [], density: 'compact' });",
      'ui.ts': `
        import { h } from 'vue';
        export const CatButton = () => h('button');
        export const CatIcon = () => h('span');
        export const CatTabs = ({ modelValue, items }) =>
          h('div', { 'data-selected': modelValue }, items.map(item => item.label).join(' / '));
        CatTabs.props = ['modelValue', 'items'];
      `,
    },
  });
  ctx.after(() => { cleanup(); setLocale('ru'); });
  const render = () => renderToString(createSSRApp(component));
  assert.match(await render(), /data-selected="ru"[^>]*>English \/ Русский/);
  setLocale('en');
  const html = await render();
  assert.match(html, /data-selected="en"[^>]*>English \/ Русский/);
  assert.match(html, /Interface density/);
  assert.match(html, /Default \/ Compact/);
});

test('design system catalog is complete and reactive', (ctx) => {
  ctx.after(() => setLocale('ru'));
  for (const [key, pair] of Object.entries(designSystemMessages)) {
    assert.ok(pair.en.trim() && pair.ru.trim(), key);
    assert.doesNotMatch(pair.en, /[А-Яа-яЁё]/, key);
  }
  const heading = computed(() => ds('overviewAndThemes'));
  assert.equal(heading.value, 'Обзор и темы');
  setLocale('en');
  assert.equal(heading.value, 'Overview and themes');
});

test('server messages, usage labels, session defaults and assistant markers localize reactively', (ctx) => {
  ctx.after(() => setLocale('ru'));
  setLocale('en');

  assert.equal(
    localizeServerMessage('Gemini / Claude через локальный agy acp'),
    'Gemini / Claude via local agy acp',
  );
  setLocale('ru');
  assert.equal(
    localizeServerMessage('Gemini / Claude via local agy acp'),
    'Gemini / Claude через локальный agy acp',
  );
  setLocale('en');
  assert.equal(
    localizeServerMessage('Окна лимитов Antigravity не найдены'),
    'No Antigravity usage limit windows found',
  );
  assert.equal(
    localizeServerMessage('Сначала выберите модель для этого чата.'),
    'Select a model for this chat first.',
  );
  assert.equal(
    localizeServerMessage(
      'Ошибка провайдера (agy-acp): auth failed. Подсказка: Войдите в Antigravity/agy в терминале (браузерный логин: agy acp) — через ACP вход не пройти',
    ),
    'Provider error (agy-acp): auth failed. Hint: Sign in to Antigravity/agy in the terminal (browser login: agy acp) — sign-in is not supported over ACP',
  );
  assert.equal(
    localizeServerMessage(
      'Нативная модель для /btw недоступна: no key. Для /btw нужна доступная нативная модель: настройте btw_provider/btw_model или выберите нативную модель чата по умолчанию в Settings.',
    ),
    'Native model for /btw is unavailable: no key. A native model is required for /btw: configure btw_provider/btw_model or choose a default native chat model in Settings.',
  );
  assert.equal(
    localizeServerMessage('Провайдер opencode-go не поддерживает изображения: уберите вложения или выберите другую модель'),
    'Provider opencode-go does not support images: remove attachments or choose another model',
  );
  assert.equal(
    localizeServerMessage('Агент завершился с ошибкой (timeout)'),
    'Agent exited with an error (timeout)',
  );
  assert.equal(
    localizeServerMessage('Запрос от агента'),
    'Agent request',
  );
  assert.equal(
    errorMessage(new Error('400 {"error":"Модель не поддерживает изображения."}')),
    'Model does not support images.',
  );

  assert.equal(localizeUsageWindowLabel('5 часов'), '5 hours');
  assert.equal(localizeUsageWindowLabel('Gemini · Неделя'), 'Gemini · Week');
  assert.equal(localizeUsageShortLabel('5ч'), '5h');
  assert.equal(localizeUsageShortLabel('Gemini нед'), 'Gemini wk');

  assert.equal(localizeSessionTitle('Новая сессия'), 'New session');
  assert.equal(localizeSessionTitle('Custom chat'), 'Custom chat');

  assert.equal(localizeAssistantMarkers('[остановлено пользователем]'), '[stopped by user]');
  assert.equal(localizeAssistantMarkers('Partial reply\n\n[остановлено]'), 'Partial reply\n\n[stopped]');
  assert.equal(localizeAssistantMarkers('Ошибка инструмента: bad arg'), 'Tool error: bad arg');
  assert.equal(localizeAssistantMarkers('Обычный ответ модели'), 'Обычный ответ модели');

  setLocale('ru');
  assert.equal(localizeServerMessage('plugin not found'), 'Плагин не найден');
  assert.equal(
    localizeServerMessage('missing/disabled dependencies: core, git'),
    'Отсутствуют или отключены зависимости: core, git',
  );
  assert.equal(
    localizeServerMessage('role "scout" has an invalid model: unknown provider'),
    'У роли «scout» указана недоступная модель: Неизвестный провайдер',
  );
  assert.equal(localizeSessionTitle('Новая сессия'), 'Новая сессия');
  assert.equal(localizeUsageWindowLabel('Gemini · Неделя'), 'Gemini · Неделя');
});
