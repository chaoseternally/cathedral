# Home Layout

Status: implemented.

## Purpose

Cathedral owns application data in a single global home, `~/.cathedral`, while
every project keeps its own `.cathedral` configuration directory. The global
home holds the SQLite database, the master key and the global resource roots;
project roots keep working exactly as before.

## Resolution

The Go FFI boundary resolves the application home once, without a shell:

- `~/.cathedral` is the default application home.
- `Ffi.app_home` returns the absolute home path and creates it with mode `0700`.
- `Ffi.resolve_home_path` expands a leading `~` (and `~/...`) and normalizes the
  path. No shell, globbing or environment expansion is involved.
- `CATHEDRAL_DB` still overrides the database path completely. An explicit
  override is expanded through the same primitive and takes precedence over the
  default.
- The default database is `~/.cathedral/cathedral.db`; the master key stays next
  to the database file (`~/.cathedral/master.key` by default), preserving the
  existing encrypted-settings format.

Flick owns startup order in `Cathedral.Core.Main`; Go owns only the path
primitives. No package hardcodes a user home path.

## Directory layout

```text
~/.cathedral/
├── cathedral.db
├── master.key
├── attachments/      # created lazily by the image attachment feature
├── plugins/
├── prompts/
└── skills/

~/.agents/
└── skills/           # compatibility root

<workspace>/
└── .cathedral/
    ├── hooks/
    ├── hooks.json
    ├── plugins/
    ├── prompts/
    └── skills/
```

The database parent is created by the store. Global resource directories are
not pre-created; discovery tolerates missing directories, and attachments are
created when the first file is written.

## Resource precedence

Resolution is first-name-wins over an ordered root list.

Skills, highest first:

1. `~/.cathedral/skills`
2. `~/.agents/skills`
3. `<workspace>/.cathedral/skills`

Plugins, highest first:

1. `~/.cathedral/plugins`
2. `<workspace>/.cathedral/plugins`

Prompts, highest first:

1. `~/.cathedral/prompts`
2. `<workspace>/.cathedral/prompts`
3. enabled plugin `prompts_dir`

Hooks are project-only: `<workspace>/.cathedral/hooks.json` continues to load
through `Cathedral.Core.Storage.Hooks`. No global hooks directory is introduced
because the architecture has no global hook discovery mechanism.

## Database compatibility

Existing databases are never moved, copied or merged automatically. When
`CATHEDRAL_DB` is unset and `<cwd>/.cathedral/cathedral.db` exists, startup logs
a warning that:

- the legacy database was detected;
- Cathedral now defaults to `~/.cathedral/cathedral.db`;
- no automatic migration or relocation happens;
- the user can move the file manually or set `CATHEDRAL_DB`.

The legacy file is left untouched. Manual migration:

```sh
mkdir -p ~/.cathedral
mv .cathedral/cathedral.db .cathedral/master.key ~/.cathedral/
```

or, to keep using it in place:

```sh
CATHEDRAL_DB="$PWD/.cathedral/cathedral.db" cathedral
```

Normal SQLite schema migrations are unrelated to this file relocation and still
run on whichever database is opened.

## Verification

- Flick unit tests pin the skill root order and plugin/prompt first-wins rules.
- `tests/smoke/home-layout.mjs` starts an isolated daemon with a temporary
  `HOME` and verifies the default database path, `CATHEDRAL_DB` precedence,
  global skill/plugin/prompt precedence against project roots, the legacy
  warning, and the absence of automatic file relocation.
