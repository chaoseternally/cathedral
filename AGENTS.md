# Cathedral — Инструкции для агентов

Архитектура и дорожная карта зафиксированы в `docs/ARCHITECTURE.md`.

## Окружение

Все инструменты (включая локальный `flick`, `go`, `node` 24, `pnpm`, `sqlite`, `bubblewrap`, `just`, `hurl` и `FLICK_STD_PATH`) поставляются через `flake.nix`:

```sh
nix develop
```

При работе с `flick` обращаться к [flick-llms-txt](https://flick-lang.dev/llms.txt)

## Инварианты проекта

1. **Ядро на Flick (`flick/go`)** — бизнес-логика, эффекты, политики прав и контракты пишутся на Flick; Go используется только как таргет компиляции и тонкий FFI-слой (SQLite, HTTP/WS, PTY, OAuth/HTTP-клиент, `agy acp`).
2. **Общий контракт** — типы запросов, ответов и WS-событий живут в `packages/contract` и не дублируются вручную в `packages/ui`.
3. **Никаких захардкоженных ролей** — список пользовательских ролей по умолчанию пуст. При старте сессии в SQLite сохраняется снимок роли.
4. **Лёгкость для ThinkPad T440** — в `packages/ui` не тянуть тяжёлые зависимости (без Electron, без Monaco, без тяжёлых CSS-blur/анимаций); тяжёлые операции (поиск, git diff, индексация) выполняются в Go-демоне.
5. **Чистые тесты через Flick Layers** — агентный цикл, роутинг ролей и `PolicyLayer` должны тестироваться детерминированно через `Layer.succeed` без реальной сети.

## Определение «готово» (Verification Loop)

Любое изменение считается завершённым только после прохождения проверки:

1. **Слой 1 (статика и юнит-тесты):**
   ```sh
   just check
   ```
   При ошибках компилятора Flick используй `flick check --diagnostics json` и `flick explain <code>`.

2. **Слой 2 (живой стенд и сквозная проверка):**
   ```sh
   just smoke
   ```
   Чтобы вручную потыкать API/WS/UI на изолированной временной БД с детерминированным `fake`-провайдером (без траты реальных токенов):
   ```sh
   just sandbox
   ```
   Если правился `packages/ui` — дополнительно проверь живую страницу в headless-браузере / Playwright (отсутствие ошибок в консоли + визуальная проверка ключевого сценария).

# Notes for coding agents

This project is written in Flick, a statically typed functional language
with effects that compiles to JavaScript or Go. It is young and changes
between releases, so your training data likely gets its syntax and APIs
wrong. Look them up for the compiler this project uses instead of
borrowing them from Elm, OCaml or F#.

## Look things up

- `flick doc --std --out-dir .flick/std-docs` writes the standard library
  of this compiler as one Markdown file per module, such as `List.md`;
  search it before using a function.
- `flick explain <CODE>` explains a diagnostic, such as `FLICK-E001`.
- The [documentation](https://bondiano.github.io/flick-lang/) has the
  language tour, the handbook, the CLI reference and the standard library
  API. It follows the latest release.

## Workflow

`flick.toml` names the steps as scripts, the same for you, hooks and CI:

```sh
flick run fix    # after editing .fl files: flick fmt
flick run lint   # before you finish: flick fmt --check, flick check --warnings-as-errors
flick run test   # before accepting a change: flick test
flick run ci     # what CI runs: lint, then test
```

Fix everything they report; a warning counts as a failure. `flick check
--fix` applies the fixes that keep the program's meaning.

## Function forms

`[lint] short-functions = "require"` asks for the shortest form of each
function: `flick check` reports a longer one (`FLICK-T097`) and `flick run
fix` rewrites it.

- `.name` reads a field: `List.map .name users`; `.address.?city` reads
  through an `Option`.
- `(+)`, `(* 2)` and `(10 /)` are operators as functions: `(* 2)` is
  `fun x -> x * 2`, `(10 /)` is `fun x -> 10 / x`.
- `(_.price * 0.9)` has one parameter, `_`, used once.
- `(_2 - _1)` numbers its parameters, `fun a b -> b - a`; a parameter used
  twice is one numbered placeholder, `(_1 * _1)`.
- A `_` outside parentheses and two `_` in one pair of parentheses are
  errors: number the parameters instead.
- A short form is the function it stands for: it runs nothing until called,
  each argument runs once, in call order, and it captures and owns what the
  `fun` would. Where a shorter form would change the order of evaluation, a
  capture or ownership, the check keeps the long one.

## Conventions

- `src/A/B.fl` holds `module A.B`; tests live under `test/`.
- A function's type lists the effects it performs, `->{Host.Console} Unit`.
  When the checker reports a missing effect, add it to the signature and
  provide it where the program starts, such as `main`.
- This project targets Go (`[build] target = "go"`), with `go` granted under
  `[tools]` (`"flick/go" = ["go"]`); `go` must be on `PATH` for `flick build`,
  `flick run` and `flick test`.
- `dist/` is build output; change the sources and rebuild.
