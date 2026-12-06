# Spec: привязка тулов, `agy-acp`, сабагентов и скиллов к проекту сессии

## 1. Проблема и цель

Сейчас встроенные инструменты агента и провайдер `agy-acp` работают от глобальной директории запуска демона `d.workspaceDir`, а не от `root_path` проекта активной сессии:
- [ffi_daemon.go](../../packages/core/src/Cathedral/Core/ffi_daemon.go) (`read`, `write`, `edit`, `glob`, `grep`, `shell` / `bwrap`);
- [ffi_acp.go](../../packages/core/src/Cathedral/Core/ffi_acp.go) (`getOrCreateACPSession` и неперсистентные вызовы `streamAgyACP`);
- сабагенты в `runSubagentTask` передают `task.ID` (`sub_...`) вместо родительского `task.SessionID` (`ses_...`);
- [Skills.fl](../../packages/core/src/Cathedral/Core/Skills.fl) ищет `.cathedral/skills` только в `d.workspaceDir`;
- [HooksRuntime.fl](../../packages/core/src/Cathedral/Core/HooksRuntime.fl) и [PluginRuntime.fl](../../packages/core/src/Cathedral/Core/PluginRuntime.fl) дублируют расходящуюся логику резолва `session.workspace`.

В результате при открытии второго проекта в UI агент продолжает читать/править файлы первого проекта (`d.workspaceDir`), а проектные скиллы второго проекта не видны.

**Цель:** сделать `root_path` проекта сессии единым источником правды для встроенных тулов, `agy-acp`, сабагентов, хуков, плагинов и проектных скиллов — с безопасной поддержкой старых (legacy) сессий и жёсткой ошибкой при недоступной папке проекта.

---

## 2. Единый резолв рабочей директории сессии

Вводится единая функция резолва в Go-ядре `d.resolveSessionWorkspace(ctx, sessionID) (string, error)` и соответствующий FFI-примитив `Ffi.session_workspace_root : Daemon -> String -> Result String String` для Flick-модулей.

### Правила резолва

1. **Контекст сабагента:** если в `ctx` присутствует `subagentRuntime` с непустым `sessionID` (родительская сессия `ses_...`), резолв выполняется по `runtime.sessionID`, а не по `task.ID`.
2. **Пустой `sessionID`** (например, эфемерные фоновые вызовы без сессии вроде compaction): возвращается канонический `d.workspaceDir`.
3. **Загрузка сессии:** читается `session.workspace` из SQLite. Если сессия не найдена — возвращается ошибка (`"session not found: <id>"`).
4. **Интерпретация `hint = strings.TrimSpace(session.Workspace)`:**
   - **Legacy-значения:** если `hint == ""` или `hint == filepath.Base(d.workspaceDir)` (и `hint` не начинается с `/` и не является `id` в таблице `projects`) — возвращается `d.workspaceDir`.
   - **Явный `project_id`:** если в таблице `projects` есть запись с `id = hint` (или `hint` имеет префикс `prj_`):
     - если запись не найдена — **ошибка** (`"unknown project: <hint>"`);
     - проверяется существование и тип (директория) `root_path` на диске; если папка недоступна — **ошибка** (`"project folder is unavailable: <root>"`);
     - возвращается канонический `root_path`.
   - **Явный абсолютный путь** (`filepath.IsAbs(hint)`):
     - путь канонизируется (`filepath.Clean` + `filepath.EvalSymlinks`);
     - проверяется `os.Stat` + `info.IsDir()`; если папки нет или это не директория — **ошибка** (`"workspace folder is unavailable: <hint>"`);
     - возвращается канонический путь.
   - **Любое другое непустое значение** — **ошибка** (`"invalid session workspace: <hint>"`).

> **Инвариант безопасности:** если у сессии явно задан путь или `project_id`, но папка удалена/отмонтирована, система **никогда** не откатывается молча на `d.workspaceDir`, чтобы агент случайно не начал править другой репозиторий.

### Унификация с хуками и плагинами

- [HooksRuntime.fl](../../packages/core/src/Cathedral/Core/HooksRuntime.fl): `session_workspace` делегирует в `Ffi.session_workspace_root` (с сохранением fallback на `workspace_root daemon` только для несессионных вызовов).
- [PluginRuntime.fl](../../packages/core/src/Cathedral/Core/PluginRuntime.fl): `session_project` опирается на канонический путь из `Ffi.session_workspace_root` для сопоставления с `projects`.

---

## 3. Нормализация и валидация при создании сессии (`POST /api/sessions`)

В [Api/Sessions.fl](../../packages/core/src/Cathedral/Core/Api/Sessions.fl):
- Если поле `workspace` пустое или не передано — сохраняется канонический полный путь `d.workspaceDir` (вместо прежнего `Ffi.workspace_name daemon`, который сохранял только basename).
- Если передан `project_id` — резолвится в канонический `root_path` этого проекта.
- Если передан абсолютный путь — канонизируется (`Abs` + `EvalSymlinks`) и проверяется, что это существующая директория.
- Если `workspace` невалиден (неизвестный `project_id`, несуществующая папка, файл вместо директории или относительный путь) — `POST /api/sessions` возвращает `400 Bad Request` с понятным текстом ошибки.
- [SessionFork.fl](../../packages/core/src/Cathedral/Core/Api/SessionFork.fl) продолжает копировать `session.workspace` родительской сессии.

---

## 4. Встроенные тулы (`ffi_daemon.go`)

В начале `executeToolRaw` (для файловых и shell-тулов: `read`, `write`, `edit`, `glob`, `grep`, `shell`) вызывается `root, err := d.resolveSessionWorkspace(ctx, sessionID)`:
- При ошибке резолва тул немедленно завершается с ошибкой и отправляет `tool_finished` со `status: "error"`.

### Безопасное разрешение путей (`resolveSafePathIn(root, rawPath)`)

Используется в `read`, `write`, `edit`:
1. Пустая строка `rawPath` отклоняется (`"path escapes workspace"`).
2. Поддерживаются **оба** формата путей:
   - **относительный путь** — джойнится к `root`;
   - **абсолютный путь** — допускается только если после нормализации лежит строго внутри `root` (или равен `root`).
3. **Защита от выхода через симлинки (`EvalSymlinks`):**
   - `root` приводится к каноническому виду через `filepath.EvalSymlinks`.
   - Если целевой путь существует — проверяется `filepath.EvalSymlinks(target)`.
   - Если целевой путь ещё не существует (например, `write` нового файла во вложенной папке) — поднимаемся к ближайшему существующему родительскому каталогу, делаем `filepath.EvalSymlinks` для него и проверяем, что он находится внутри канонического `root` (и что хвост пути не содержит `..`).
   - Проверка принадлежности строго по границе каталога (`rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))`).
   - При любом выходе за пределы `root` возвращается `"path escapes workspace"`.

### Поведение остальных тулов

- `glob`: `filepath.WalkDir(root, ...)` и `filepath.Rel(root, path)`.
- `grep`: `filepath.WalkDir(root, ...)` и `filepath.Rel(root, path)`.
- `shell`:
  - при наличии `bwrap` и `args["no_bwrap"] != "1"`:
    ```
    bwrap --ro-bind / / --bind <root> <root> --dev /dev --tmpfs /tmp --chdir <root> bash -c <cmd>
    ```
    На запись монтируется именно `<root>` сессии, а не `d.workspaceDir`.
  - без `bwrap`: `cmd.Dir = root`.

---

## 5. Провайдер `agy-acp` (`ffi_acp.go`)

- Структура `agyACPSession` сохраняет поле `workspaceDir string` (канонический `root`, с которым был запущен процесс).
- `getOrCreateACPSession(ctx, sessionID, forceNew)`:
  1. Резолвит `root, err := d.resolveSessionWorkspace(ctx, sessionID)`. При ошибке возвращает её без запуска `agy acp`.
  2. Переиспользует живой процесс из `d.acpSessions[sessionID]` только если `!forceNew && existing.isAlive() && existing.workspaceDir == root`. При несовпадении `workspaceDir` старый процесс закрывается и вытесняется из кэша.
  3. Вызывает `startAgyACPSession(ctx, root, savedACPID)` — `cmd.Dir`, `session/load.params.cwd` и `session/new.params.cwd` получают `root`.
- Неперсистентные вызовы `streamAgyACP` (ветка `!persistent`, например запуск сабагента через `agy-acp`): также резолвят `root, err := d.resolveSessionWorkspace(ctx, sessionID)` и передают `root` в `startAgyACPSession(ctx, root, "")`.
- `fetchAgyACPModels` ([ffi_llm.go](../../packages/core/src/Cathedral/Core/ffi_llm.go)) запрашивает только глобальный каталог доступных моделей и остаётся на `d.workspaceDir`.

---

## 6. Сабагенты (`ffi_subagents.go`, `ffi_daemon.go`)

- `subagentRuntime` в `ctx` дополняется полем `sessionID string`, которое заполняется из `task.SessionID` при запуске в `launchSubagent`.
- За счёт правила №1 из раздела 2 все встроенные тулы и `agy-acp`, вызываемые сабагентом, автоматически работают в `root_path` родительской сессии.

---

## 7. Проектные скиллы (`Skills.fl`, `Api/Skills.fl`, UI)

- **Backend:**
  - `Skills.discover_in : String -> List SkillData` (или `Skills.discover daemon root`) сканирует `<root>/.cathedral/skills` и `~/.agents/skills` с сохранением правила first-name-wins (проектные скиллы имеют приоритет над глобальными).
  - `GET /api/skills?project=<id>` и `GET /api/skills/:name?project=<id>` резолвят корень через `Ffi.workspace_root daemon project_id` (пустой `project` -> `d.workspaceDir`; неизвестный или недоступный `project` -> ошибка `400`/`404`, аналогично `Api/Workspace.fl`).
- **UI:**
  - `api.listSkills(projectId?: string)` в [api.ts](../../packages/ui/src/api.ts) передаёт `?project=<id>` при наличии активного проекта.
  - [useSettings.ts](../../packages/ui/src/composables/useSettings.ts) передаёт текущий `activeProject.id` при загрузке скиллов и обновляет их при переключении активного проекта.

---

## 8. Критерии приёмки и верификация

1. **Статика и юнит-тесты (`just check`):**
   - Go-тесты `resolveSessionWorkspace`: legacy (`""`, basename), `project_id`, абсолютный путь, удалённая папка -> ошибка, сабагент с `subagentRuntime` -> `root_path` родительской сессии.
   - Go-тесты `resolveSafePathIn`: относительный путь, абсолютный внутри `root`, абсолютный снаружи `root` -> ошибка, `..` traversal -> ошибка, симлинк наружу (существующий файл и `write` нового файла через симлинк-директорию) -> ошибка.
   - Flick-тесты `Skills`: чтение проектного скилла из `<project_root>/.cathedral/skills` и приоритет проектного скилла над `~/.agents/skills`.
2. **Сквозная проверка (`just smoke`):**
   - Два временных проекта `A` и `B` с разными файлами: сессия, созданная для проекта `B`, через `read` / `write` / `edit` / `glob` / `grep` / `shell` работает только с `B` и не видит/не изменяет `A`.
   - `POST /api/sessions` с пустым `workspace` возвращает полный канонический `d.workspaceDir`; с `project_id` — `root_path` проекта; с несуществующим путём — `400`.
   - `GET /api/skills?project=<B>` возвращает скилл из `<B>/.cathedral/skills` и не возвращает скилл из `<A>/.cathedral/skills`.
   - Проверка `agy-acp`: процесс запускается с `cmd.Dir == root` и передаёт `cwd == root` в `session/new` / `session/load`; кэшированный процесс пересоздаётся при несовпадении `workspaceDir`.
3. **UI-проверка (если менялся `packages/ui`):**
   - Переключение проекта в UI обновляет список проектных скиллов в настройках без ошибок в консоли.
