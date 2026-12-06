# Cathedral — Спецификация Lifecycle Hooks (Этап 1)

Спецификация системы хуков жизненного цикла агента. Реализует Уровень 1 архитектуры расширяемости из [PLUGINS.md](./PLUGINS.md) поверх Flick-порта `HookRunner`.

Инварианты из [AGENTS.md](../AGENTS.md):
- доменная логика, валидация, матчинг и цепочка хуков пишутся на **Flick**;
- **Go** выполняет только примитивы (SQLite, чтение файла проекта, запуск процесса с таймаутом);
- все DTO и enum-ы живут в `packages/contract/src/Cathedral/Contract.fl`.

---

## 1. Обзор и источники хуков

Хук — это правило, привязанное к событию жизненного цикла агента, которое запускает внешнюю команду с JSON-событием в `stdin` и интерпретирует её решение по коду возврата и `stdout`.

Два источника правил:
1. **Глобальные (`source = "global"`)** — хранятся в SQLite (`hooks`), управляются через HTTP API и Настройки UI, участвуют в Export / Import.
2. **Проектные (`source = "project"`)** — читаются из `<workspace>/.cathedral/hooks.json` (если файл есть). В UI отображаются read-only с бейджем `project`, не попадают в глобальный Export/Import.

### Формат `<workspace>/.cathedral/hooks.json`

```json
{
  "hooks": [
    {
      "name": "block-env",
      "event": "tool_call",
      "match_tool": ["write", "edit"],
      "command": ["sh", "-c", "jq -e '.args.path | test(\"\\\\.env$\") | not' >/dev/null || (echo 'Нельзя править .env' >&2; exit 2)"],
      "timeout_ms": 3000,
      "fail_policy": "closed",
      "enabled": true,
      "priority": 10
    }
  ]
}
```

- Если `id` не указан, генерируется детерминированно: `"proj:" + name`.
- Если `enabled` не указан, по умолчанию `true`.
- Если `timeout_ms` не указан, по умолчанию `5000`.
- Если `fail_policy` не указан: `"closed"` для `tool_call`, `"open"` для остальных событий.

---

## 2. Контракт (`packages/contract/src/Cathedral/Contract.fl`)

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

untagged type HookFailPolicy =
  | FailOpen = "open"
  | FailClosed = "closed"
  deriving Eq, Ord, Show, Schema

type alias HookRule = {
  id : String
  name : String
  event : String
  match_tool : List String
  command : List String
  timeout_ms : Int
  fail_policy : String
  enabled : Bool
  priority : Int
  source : String
} deriving Schema

type alias HookDecision = {
  action : HookAction
  reason : Option String
  patch_json : Option String
} deriving Schema

type alias HookExecutionLog = {
  id : String
  hook_id : String
  hook_name : String
  event : String
  tool : String
  action : String
  duration_ms : Int
  exit_code : Int
  error_text : String
  created_at : String
} deriving Schema
```

### Правила валидации (`Cathedral.Core.Hooks.validate_rule`)
- `name`: непустая строка после `String.trim`.
- `event`: валидное значение `HookEventKind.parse`.
- `command`: непустой список, первый элемент непустой.
- `timeout_ms`: `100 <= timeout_ms <= 60000` (если `0` — подставить `5000`).
- `fail_policy`: `""` (дефолт по событию) или валидное значение `HookFailPolicy.parse`.

---

## 3. Протокол исполнения командного хука

### Окружение процесса (`ffi_hooks.go`)
- Рабочая директория (`cmd.Dir`): корень воркспейса (`workspace`).
- Таймаут: `exec.CommandContext` с `timeout_ms`.
- Переменные окружения (добавляются к текущему `os.Environ()`):
  - `CATHEDRAL_EVENT` — имя события (`tool_call`, `turn_end`, ...);
  - `CATHEDRAL_TOOL` — имя тула (или `""`, если событие не про тул);
  - `CATHEDRAL_WORKSPACE` — путь к воркспейсу;
  - `CATHEDRAL_SESSION_ID` — ID сессии (или `""`).
- `stdin`: JSON-объект события (см. раздел 4).
- Ограничение захвата `stdout` и `stderr`: не более **64 KiB** на каждый поток.

### Интерпретация результата (`Cathedral.Core.Hooks.interpret_result`)

| Условие | Решение (`HookDecision`) |
|---|---|
| `timed_out == true` | Ошибка `"hook timed out"` → `FailClosed`: `Block`, `FailOpen`: `Continue` |
| `exit_code == 2` | `Block`, `reason = trim(stderr)` (если пуст — `"blocked by hook <name>"`) |
| `exit_code == 0` и `trim(stdout) == ""` | `Continue` |
| `exit_code == 0` и `stdout` — валидный JSON | Разобрать `{"action": "continue"\|"mutate"\|"block", "reason"?: string, "patch"?: object}` |
| `exit_code == 0` и `stdout` — невалидный JSON | Ошибка парсинга → `FailClosed`: `Block`, `FailOpen`: `Continue` |
| Любой другой `exit_code != 0` | Ошибка `trim(stderr)` → `FailClosed`: `Block`, `FailOpen`: `Continue` |

### Порядок и цепочка (`select_hooks`, `run_chain`)
1. Отбираются только хуки с `enabled == true` и совпадением `event`.
2. Если `match_tool` не пуст — хук запускается только если `tool` входит в `match_tool`.
3. Порядок сортировки:
   1. `source == "project"` раньше `source == "global"`;
   2. по убыванию `priority`;
   3. по возрастанию `name`.
4. Цепочка выполняется последовательно:
   - `Continue` → следующий хук получает прежний payload;
   - `Mutate` → `patch` применяется к payload, следующий хук видит уже обновлённый payload;
   - `Block` → цепочка немедленно прерывается, возвращается `Block`.

---

## 4. События, схемы `stdin` и `patch`

| Событие | Точка вызова в коде | `stdin` JSON | Поддерживаемые поля `patch` при `mutate` | Эффект `block` |
|---|---|---|---|---|
| `before_agent_start` | `Api/SessionTurn.fl` (до `AgentRun.run`) | `{ "session_id", "workspace", "provider", "model", "system_prompt", "content" }` | `{ "system_prompt"?, "content"? }` | Прервать ход, вернуть `403` с `reason` |
| `context` | `AgentRun.fl` (до `Ffi.llm_step`) | `{ "session_id", "provider", "model", "system_prompt", "messages": [...] }` | `{ "system_prompt"?, "messages"? }` (только для LLM-запроса, без правки SQLite) | Завершить ход как `Failed` с `reason` |
| `tool_call` | `AgentRun.fl` (`run_one`, **до** `request_approval` и `execute_tool`) и `Api/Tools.fl` | `{ "session_id", "tool", "effect", "detail", "args": {...} }` | `{ "args" }` (пересчитать `detail` через `Policy.tool_detail`) | Не запускать тул и не спрашивать approval; вернуть `ToolError` + `broadcast_tool_error` (`403` в `Api/Tools.fl`) |
| `tool_result` | `AgentRun.fl` (`run_one`, сразу **после** `execute_tool`) и `Api/Tools.fl` | `{ "session_id", "tool", "effect", "detail", "args": {...}, "ok": bool, "output": string }` | `{ "output" }` | Заменить результат тула на `ToolError` с `reason` |
| `session_before_compact` | `Api/SessionTurn.fl` (до `compact_once`) и `Api/SessionContext.fl` (до `start_compaction`) | `{ "session_id", "provider", "model", "auto": bool }` | `{ "custom_instructions"? }` | Пропустить / отменить компактинг |
| `turn_end` | `Api/SessionTurn.fl` (после `broadcast_turn_done`) | `{ "session_id", "workspace", "provider", "model", "cancelled": bool, "assistant_content": string, "tool_calls_count": int }` | Игнорируется (наблюдательное) | Игнорируется (ошибка только в лог) |

---

## 5. Архитектура модулей

### Flick Core
- `packages/core/src/Cathedral/Core/Hooks.fl`:
  - `service HookRunner = exec : Contract.HookRule -> String ->{} CommandExecResult`
  - `validate_rule`, `select_hooks`, `interpret_result`, `run_chain`
- `packages/core/src/Cathedral/Core/Api/Hooks.fl`:
  - HTTP-обработчики CRUD и логов (по образцу `Api/Crons.fl`).
- `packages/core/src/Cathedral/Core/Server.fl`:
  - Роуты `/api/hooks`, `/api/hooks/logs`, `/api/hooks/:id`.
- `packages/core/src/Cathedral/Core/Api/Config.fl`:
  - Добавить глобальные `hooks` в `ExportPayload` / `ImportedConfig` (обратная совместимость со старыми бандлами без поля `hooks`).

### Go FFI
- `packages/core/src/Cathedral/Core/ffi_sqlite.go`:
  - Миграция таблиц `hooks` и `hook_logs` (с авто-подрезкой `hook_logs` до последних 200 записей).
- `packages/core/src/Cathedral/Core/ffi_hooks.go`:
  - `ffiListHooks`, `ffiUpsertHook`, `ffiDeleteHook`, `ffiReadProjectHooks`, `ffiListHookLogs`, `ffiInsertHookLog`, `ffiRunHookCommand`.
- `packages/core/src/Cathedral/Core/Ffi.fl`:
  - `foreign effect` привязки к `./ffi_hooks.go`.

### SQLite схема

```sql
CREATE TABLE IF NOT EXISTS hooks (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  event TEXT NOT NULL,
  match_tool_json TEXT NOT NULL DEFAULT '[]',
  command_json TEXT NOT NULL,
  timeout_ms INTEGER NOT NULL DEFAULT 5000,
  fail_policy TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  priority INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS hook_logs (
  id TEXT PRIMARY KEY,
  hook_id TEXT NOT NULL,
  hook_name TEXT NOT NULL,
  event TEXT NOT NULL,
  tool TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  exit_code INTEGER NOT NULL DEFAULT 0,
  error_text TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
```

---

## 6. HTTP API

| Метод и путь | Запрос | Ответ |
|---|---|---|
| `GET /api/hooks` | — | `200 { "hooks": HookRule[] }` (объединённый список: глобальные + проектные) |
| `POST /api/hooks` | `HookRule` (без `source`, `id` опционален) | `201 HookRule` или `400 { "error": ... }` |
| `DELETE /api/hooks/:id` | — | `200 { "deleted": id }` (`400`, если попытка удалить проектный `proj:*`) |
| `GET /api/hooks/logs` | `?limit=50` | `200 { "logs": HookExecutionLog[] }` (новые сверху) |

---

## 7. UI (`packages/ui/`)

- `packages/ui/src/api.ts` & `packages/ui/src/types.ts`: методы `listHooks`, `saveHook`, `deleteHook`, `listHookLogs`.
- `packages/ui/src/components/settings/SettingsHooksTab.vue`:
  - Список хуков с бейджем `global` / `project`, переключателем `enabled` (только для `global`) и удалением (только для `global`).
  - Форма создания/редактирования глобального хука (`name`, `event`, `match_tool`, `command`, `timeout_ms`, `fail_policy`, `priority`).
  - Секция «Журнал срабатываний» с кнопкой обновления (событие, имя хука, тул, действие, длительность, ошибка).
- `packages/ui/src/components/SettingsModal.vue` и `useSettings.ts`: добавить вкладку `'hooks'` («Хуки»).

---

## 8. Критерии приёмки (Definition of Done)

1. **Юнит-тесты Flick (`packages/core/test/HooksTest.fl`) через `Layer.succeed` на `HookRunner`:**
   - фильтрация по `event`, `enabled`, `match_tool`;
   - порядок выполнения (`project` > `global`, затем `priority` desc);
   - протокол: `exit 0` + пустой stdout (`Continue`), `exit 0` + JSON `mutate` (передача патча следующему хуку), `exit 2` (`Block` с остановкой цепочки);
   - `FailClosed` vs `FailOpen` при таймауте, `exit 1` и битом JSON;
   - валидация некорректных правил.
2. **Слой 1:** `flick run fix`, `just check`, `just build` — без ошибок и предупреждений.
3. **Слой 2 (smoke против `just sandbox` с `CATHEDRAL_FAKE_LLM=1`):**
   - создание `tool_call`-хука через `POST /api/hooks`, блокирующего запись в `.env` (`exit 2`);
   - `POST /api/tools/run` (`write` в `.env`) возвращает `403` с причиной из `stderr`;
   - `GET /api/hooks/logs` содержит запись о срабатывании;
   - Export / Import сохраняет и восстанавливает глобальные хуки (и не ломает импорт старых бандлов без `hooks`).
4. **UI:** вкладка Настройки → Хуки открывается без ошибок в консоли, позволяет создать/выключить/удалить хук и показывает журнал срабатываний.
