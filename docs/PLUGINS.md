# Cathedral — Архитектура системы плагинов и хуков

Документ описывает архитектуру расширяемости Cathedral: как устроены **порты и адаптеры** в ядре (Flick/Go) и интерфейсе (Vue 3), какие возможности это даёт, **почему** выбрана именно такая модель и какие у неё есть **честные ограничения**.

Референс по возможностям и UX-паттернам — [`earendil-works/pi` (`packages/coding-agent`)](https://github.com/earendil-works/pi/tree/main/packages/coding-agent), адаптированный под архитектуру Cathedral (нативный бинарник `flick/go`, без Node.js в рантайме).

---

## 1. Главная идея и философия Flick

Вся система строится на одном принципе:

> **Встроенное поведение Cathedral — это просто дефолтные реализации портов.**
> Любой значимый узел ядра и интерфейса можно не только дополнить (`hook` / `wrap`), но и **полностью заменить (`override` / `replace`)**.

Философия **Flick** делает эту модель естественной без искусственных фреймворков:

1. **`service` = Порт (Port)** — строгий типизированный контракт узла (как `PolicyPrompt` в `Cathedral.Core.Policy`).
2. **`Layer` = Адаптер / Плагин / Middleware** — конкретная реализация порта, которую можно композировать, оборачивать поверх другой или подменять целиком. В тестах любой порт проверяется детерминированно через `Layer.succeed` без сети и реальных процессов.
3. **Effect rows = Capability-безопасность** — если у функции/порта в сигнатуре нет `FsWrite` или `Shell`, компилятор и `PolicyLayer` гарантируют, что она не получит эти права незаметно.
4. **Единый `packages/contract`** — типы событий хуков, манифеста, RPC-сообщений и UI-слотов описываются один раз на Flick (`deriving Schema`) и компилятся сразу в **Go** (для `core`) и **JS + `.d.ts`** (для `ui` и внешних плагинов).

---

## 2. Возможности системы

### В ядре (Core)
- **Lifecycle Hooks (цепочки перехватчиков):**
  - `before_agent_start` — изменить или дополнить системный промпт / пользовательский ввод перед стартом хода;
  - `context` — отфильтровать, пересортировать или дополнить список сообщений перед отправкой в LLM (не ломая историю в SQLite);
  - `tool_call` — провалидировать/изменить аргументы тула или заблокировать выполнение (`{ block: true, reason }`);
  - `tool_result` — замаскировать секреты, обрезать вывод, запустить авто-проверку (`flick fmt`, линтер, тесты) после `edit`/`write`;
  - `session_before_compact` — подсунуть свои инструкции компактинга или полностью заменить стратегию сжатия;
  - `turn_start` / `turn_end` / `session_start` / `session_shutdown` — метрики, логи, системные уведомления, синхронизация.
- **Кастомные тулы и переопределение встроенных:** регистрация новых тулов или замена встроенных (`edit`, `shell`, `read`, `grep`) с сохранением контроля через `PolicyLayer`.
- **Кастомные `/команды` и Prompt Templates:** декларативные шаблоны (`.cathedral/prompts/*.md` с `$1`, `$@`) и программные команды.
- **Полная замена стратегий ядра (`override`):** можно подменить `Compactor`, `ContextBuilder`, `PolicyEngine`, `ProviderRouter` и даже шаги `AgentLoop`.
- **Изолированное состояние и API плагина:** таблица `plugin_kv` в SQLite, собственные HTTP-роуты `/api/plugins/<id>/*` и WS-события `plugin:<id>:<event>`.

### В интерфейсе (Vue 3 ADE)
- **Слоты расширения:** новые иконки в Activity Bar, панели сайдбара, новые типы табов в `SplitPane` (не только `chat`/`file`/`diff`/`terminal`/`context`), виджеты в Topbar и инспекторе `Контекст`, секции в `SettingsModal`, хоткеи и темы (`--ds-*`).
- **Кастомные рендереры:** свой Vue/DOM-рендер для вывода конкретного тула или кастомного блока сообщения в ленте чата.
- **Component Shadowing (точечная замена встроенного UI):** любой базовый компонент (`builtin:composer`, `builtin:chat-pane`, `builtin:message-item`, `builtin:diff-view`, `builtin:sidebar`, `builtin:topbar`) регистрируется в `PluginHost` и может быть полностью заменён плагином.
- **Full Shell Override (полная замена всего UI):**
  - *Вариант А:* плагин заменяет корневой слот `cathedral:shell` — рисует полностью свой интерфейс, но переиспользует готовый `workspace` (WS, сессии, проекты, терминалы, API).
  - *Вариант Б:* плагин поставляет собственный `index.html` / SPA (на любом стеке) — демон отдаёт его вместо встроенного `packages/ui/dist` поверх того же HTTP/WS API.

---

## 3. Почему выбрана именно такая модель

Cathedral должен оставаться лёгким нативным бинарником, без Node.js/Electron в рантайме, при этом давая полную свободу кастомизации. Из этого следуют архитектурные решения:

| Решение | Почему так | Почему не альтернативы |
|---|---|---|
| **Ядро: микроядро + Flick `service`/`Layer`** | Вся доменная логика разделена на явные порты, тестируема через `Layer.succeed` и не завязана на транспорт плагина. | Жёстко зашитый монолит не даёт делать `override` без форка. |
| **Runtime Core-плагины: stdio JSON-RPC (как `agy acp` / MCP)** | Любой язык (Go, Python, Rust, Bash, **Flick → Go**), изоляция падений (упавший плагин не роняет демон), переиспользование уже существующего опыта с ACP/MCP, нулевой оверхед на старте для неактивных плагинов. | **Node.js/V8 внутри демона** — +80–150 MB RAM и тяжёлый рантайм; **Go `plugin` (`.so`)** — хрупко, требует точного совпадения версии компилятора и флагов сборки; **WASM** — сложнее отладка, FFI и доступ к локальным инструментам ОС (git, bwrap, линтеры). |
| **Простые хуки: command + JSON по stdin/stdout** | Нулевой порог входа: однострочник на bash/python/jq для авто-форматтера или запрета записи в `.env` пишется за минуту. | Заставлять поднимать полноценный RPC-сервер ради простого `tool_call`-гварда — переусложнение. |
| **Runtime UI-плагины: нативный Browser ESM** | Демон раздаёт `/api/plugins/<id>/ui/entry.js`, браузер грузит через нативный `import()`. **Ноль бандлеров и Node.js в рантайме.** Плагин можно писать на JS/TS, Vue (собранном в 1 ESM) или **Flick → JS**. | Пересборка `packages/ui` на каждый плагин убивает UX и требует Node.js на машине пользователя. |
| **Встроенное = дефолтный плагин** | Один механизм для своих фич и внешних плагинов: нет «второсортного» Plugin API. | Если API делается сбоку, плагины всегда ограничены заранее угаданными точками. |

---

## 4. Три уровня плагинов и формат пакета

Плагины живут глобально (`~/.cathedral/plugins/<id>/`) и на уровне проекта (`.cathedral/plugins/<id>/`, проектные имеют приоритет).

Один плагин описывается манифестом `plugin.json` и может использовать **любую комбинацию из 3 уровней**:

```json
{
  "id": "my-fmt-and-review",
  "version": "0.1.0",
  "api_version": 1,
  "capabilities": ["fs_read", "shell", "ui_slot"],
  "contributes": {
    "hooks": [
      {
        "event": "tool_result",
        "match_tool": ["write", "edit"],
        "mode": "wrap",
        "command": ["./hooks/auto-fmt.sh"],
        "timeout_ms": 5000
      }
    ],
    "prompts_dir": "./prompts",
    "skills_dir": "./skills",
    "themes": ["./themes/paper.css"],
    "core": {
      "transport": "stdio-jsonrpc",
      "command": ["./bin/plugin-core"],
      "ports": [
        { "port": "compactor", "mode": "override", "priority": 100 }
      ]
    },
    "ui": {
      "entry": "./ui/entry.js",
      "styles": ["./ui/style.css"],
      "shell_override": false
    }
  }
}
```

### Уровень 1 — Декларативный (без демона плагина)
- `hooks` (команда, получающая JSON-событие в `stdin` и возвращающая JSON-решение в `stdout`);
- `prompts/` (Markdown-шаблоны `/команд` с аргументами);
- `skills/` (`SKILL.md`);
- `themes/` (CSS-переменные поверх `--ds-*`).

### Уровень 2 — Core-рантайм (`stdio-jsonrpc`)
- Долгоживущий (или лениво запускаемый) процесс, общающийся с демоном по JSON-RPC (JSONL over stdio).
- Внутри Flick-ядра оборачивается в стандартный `Layer`, реализующий один или несколько портов.
- Может работать в режиме **`wrap`** (цепочка) или **`override`** (полная замена порта).

### Уровень 3 — UI-рантайм (Browser ESM)
- Модуль `entry.js` экспортирует `activate(api: CathedralUiApi)` и опционально `deactivate()`.
- Грузится браузером с `/api/plugins/<id>/ui/entry.js` для workspace по умолчанию и с `/api/projects/<project_id>/plugins/<id>/ui/entry.js` для остальных проектов. `project_id` стоит в пути, а не в query, чтобы относительные `import './x.js'` сохраняли область проекта.
- Получает доступ к реестру слотов/компонентов, подписке на WS-события, вызову RPC своего backend-плагина и реактивному чтению состояния workspace.

### Escape hatch — Compile-time Flick `Layer`
Для самых низкоуровневых замен (например, другой движок хранения вместо SQLite или кастомный транспорт) сохраняется нативный путь Flick: сборка кастомного бинарника с подменой нужного `Layer` в `Main.fl` без правки бизнес-логики ядра.

---

## 5. Карта портов

### 5.1. Core Ports (в `packages/contract` и `packages/core`)

Режимы разрешения конфликтов:
- **`wrap`** — выполняется цепочка по убыванию `priority` (каждый может модифицировать payload или прервать цепочку).
- **`override`** — побеждает один активный адаптер с наивысшим `priority` (дефолтный встроенный слой имеет `priority = 0`).

| Порт | Режимы | Что делает |
|---|---|---|
| `hooks` | `wrap` | События жизненного цикла (`before_agent_start`, `context`, `tool_call`, `tool_result`, `session_before_compact`, `turn_start`, `turn_end`, `session_start`, `session_shutdown`). |
| `tools` | `wrap`, `override` | Добавление новых тулов или замена встроенного тула по имени (`tool:edit`, `tool:shell`, ...). |
| `commands` | `wrap`, `override` | `/команды` и prompt templates. |
| `context_builder` | `wrap`, `override` | Сборка системного промпта, истории ветки, summary и инъекция блоков (видимых в инспекторе `Контекст`). |
| `compactor` | `override` | Логика сжатия ветки (ручного и автоматического). |
| `policy` | `wrap`, `override` | Дополнительные проверки (`allow`/`ask`/`deny`) или полная замена движка прав. |
| `providers` | `wrap`, `override` | Подключение новых LLM-провайдеров или перехват роутинга. |
| `agent_loop` | `override` | Полная замена оркестрации хода (стратегия ретраев, tool-loop, steer/follow-up). |

Пример контракта хуков в стиле `Cathedral.Contract` (Flick):

```flick
untagged type HookEventKind =
  | BeforeAgentStart = "before_agent_start"
  | Context = "context"
  | ToolCall = "tool_call"
  | ToolResult = "tool_result"
  | SessionBeforeCompact = "session_before_compact"
  | TurnEnd = "turn_end"
  deriving Eq, Ord, Show, Schema

untagged type HookAction =
  | Continue = "continue"
  | Mutate = "mutate"
  | Block = "block"
  deriving Eq, Ord, Show, Schema

type alias HookDecision = {
  action : HookAction
  reason : Option String
  patch_json : Option String
} deriving Schema

service LifecycleHooks =
  run : HookEventKind -> String ->{} HookDecision
```

### 5.2. UI Ports (`PluginHost` в `packages/ui`)

Все точки расширения регистрируются в едином `PluginHost` (предоставляется через `provide/inject` рядом с `workspace`):

- **Слоты добавления (`register*`):**
  - `registerActivityItem` / `registerSidebarPanel` — иконка в Activity Bar и панель сайдбара;
  - `registerTabType` — новый тип таба для `SplitPane`;
  - `registerToolRenderer(toolName, component)` — кастомный рендер вызова/результата тула;
  - `registerMessageRenderer(kind, component)` — кастомный блок в ленте сообщений;
  - `registerComposerAction` / `registerSlashCommand` / `registerInputPrefix` — кнопки, `/команды`, префиксы (`@`, `!`);
  - `registerSettingsSection` / `registerTopbarWidget` / `registerKeybinding`.
- **Точки полной замены (`override*`):**
  - `overrideComponent(id, component)` — замена любого встроенного компонента (`builtin:composer`, `builtin:chat-pane`, `builtin:message-item`, `builtin:diff-view`, `builtin:sidebar`, `builtin:topbar`, `builtin:split-pane`);
  - `overrideComponent('cathedral:shell', component)` — полная замена корневого UI с сохранением `workspace`.
- **Замена SPA целиком:**
  - Если у активного UI-плагина указан `shell_spa_dir`, демон раздаёт статику из него вместо `packages/ui/dist`.

---

## 6. Безопасность и `PolicyLayer`

1. **Явные capabilities:** плагин декларирует требуемые права в `plugin.json` (`fs_read`, `fs_write`, `shell`, `net`, `mcp`, `subagent`, `ui_slot`, `core_override`). При первом включении плагина пользователь видит список запрошенных прав.
2. **Никакой эскалации прав:** любой тул, зарегистрированный плагином, обязан указать свой `EffectKind` и проходит через `PolicyLayer` наравне со встроенными тулами.
3. **Изоляция процессов:** командные хуки и `stdio-jsonrpc` плагины поддерживают запуск в `bubblewrap` (`bwrap`) и жёсткие таймауты (`timeout_ms`).
4. **Fail-safe поведение:** при падении или таймауте плагина демон не падает — для `tool_call`-гвардов срабатывает политика `fail-closed` (блокировка с понятной ошибкой), для наблюдательных хуков (`turn_end`) — логирование и уведомление в UI.
5. **Export / Import:** список включённых плагинов, их настройки и проектные хуки включаются в существующий механизм Export/Import конфигурации.

---

## 7. Честные ограничения и компромиссы

Эта архитектура даёт максимальную гибкость без тяжёлого рантайма, но важно заранее знать её реальные границы:

1. **Нельзя monkey-patch'ить приватный код вне портов.**
   В отличие от Emacs/Neovim/JS-приложений, ядро Cathedral — нативный Go-бинарник. В рантайме можно переопределить только то, что вынесено в Порт. Если нужного порта нет, его нужно добавить в ядро (либо использовать compile-time `Layer`).
2. **IPC-латентность на «горячих» путях.**
   Вызов внешнего процесса по `stdio-jsonrpc` занимает ~0.1–1 мс. Для `tool_call`, `context`, `compactor`, `policy` и шагов `agent_loop` это незаметно. Но гонять через IPC каждый отдельный токен/SSE-чанк стрима или подсчёт токенов на каждый символ — плохая идея (для стриминга допустима только батчевая или UI-сторонняя обработка).
3. **Конфликты при нескольких `override` одного порта.**
   Хуки (`wrap`) композируются свободно, но два плагина с `mode: "override"` на один и тот же порт (например, два разных `Compactor` или два `builtin:composer`) не могут работать одновременно — побеждает один по `priority` / выбору пользователя в Настройках, а в UI показывается явное предупреждение о конфликте.
4. **Версионирование контракта (`api_version`).**
   Так как плагины внешние, ломающие изменения в `packages/contract` требуют явного `api_version` и проверки совместимости при загрузке плагина.
5. **UI-плагины работают в одном DOM/JS-контексте (trust model).**
   Нативный Browser ESM даёт нулевой оверхед и позволяет свободно менять любой компонент Vue, но у UI-плагина нет жёсткой песочницы уровня iframe: он разделяет DOM и сессию браузера. Поэтому установка/включение UI-плагина — это осознанное доверенное действие пользователя (как в VS Code / Obsidian / Neovim).
6. **Холодный старт командных хуков (Уровень 1).**
   Запуск отдельного shell-процесса на каждый `tool_call` добавляет десятки миллисекунд. Для частых событий предпочтительнее долгоживущий `stdio-jsonrpc` (Уровень 2) или фильтрация через `match_tool` в манифесте.

---

## 8. Поэтапный план внедрения

Чтобы не строить абстрактный фреймворк в отрыве от реальных задач, внедрение идёт от немедленной пользы к полной расширяемости:

1. **Этап 1 — Порты ядра + Lifecycle Hooks (Уровень 1)**
   - Добавить контракты `HookEventKind`, `HookDecision` и настройки хуков в `packages/contract`.
   - Выделить Flick-порт `LifecycleHooks` (`service` + `Layer`) и встроить точки вызова в агентный цикл (`before_agent_start`, `context`, `tool_call`, `tool_result`, `session_before_compact`, `turn_end`).
   - Реализовать адаптер командных хуков (JSON по stdin/stdout) с поддержкой глобальных и проектных `.cathedral/hooks` + таймауты + юнит-тесты через `Layer.succeed`.
   - Добавить управление и лог срабатываний хуков в Настройках UI.

2. **Этап 2 — UI `PluginHost` + Component Shadowing + Prompt Templates**
   - Ввести `PluginHost` в `packages/ui`, зарегистрировать встроенные компоненты (`builtin:composer`, `builtin:chat-pane`, `cathedral:shell` и др.) через реестр.
   - Добавить загрузчик нативных ESM-плагинов с `/api/plugins/<id>/ui/entry.js`.
   - Реализовать Prompt Templates (`/команды`) как первый встроенный потребитель портов.

3. **Этап 3 — Полноценные Runtime-плагины (`plugin.json` + `stdio-jsonrpc`)**
   - Манифест `plugin.json`, менеджер жизненного цикла процессов, таблица `plugin_kv`, проксирование `/api/plugins/<id>/*` и WS-событий.
   - Поддержка `mode: "override"` для `compactor`, `context_builder`, `policy`, `tools`, `agent_loop`.
   - Проверка capabilities через `PolicyLayer` и поддержка в Export/Import.
