set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Форматирование Flick и Nix
fmt:
    @if [ -f flick.toml ]; then flick fmt; fi
    @if command -v nixfmt >/dev/null 2>&1; then nixfmt flake.nix nix/flick.nix; fi

# Слой 1: вся детерминированная валидация (Flick + контракт + Go + Vue UI + инварианты)
check: check-flick check-go check-ui check-invariants

check-invariants:
    node --test tests/invariants.test.mjs

check-flick:
    @if [ -f flick.toml ]; then \
        flick fmt --check && \
        flick check --warnings-as-errors --diagnostics json && \
        flick prove -p core && \
        flick test; \
    else \
        echo "flick.toml not yet scaffolded (skipping check-flick)"; \
    fi

# Go-юниттесты FFI-примитивов: flick build не копирует *_test.go в dist, поэтому
# тесты кладутся рядом со сгенерированным модулем и запускаются через go test.
check-go: build-core
    @cp packages/core/src/Cathedral/Core/*_test.go packages/core/dist/go/main/
    @cd packages/core/dist/go/main && GOFLAGS=-mod=mod go test -count=1 .

check-ui:
    @if [ -f packages/ui/package.json ]; then \
        pnpm --dir packages/ui check; \
    else \
        echo "packages/ui not yet scaffolded (skipping check-ui)"; \
    fi

build-core:
    @node packages/ui/scripts/ui-guide.mjs
    @flick build --package core
    @node packages/ui/scripts/ui-guide.mjs --binary

# Сборка ядра (Flick -> Go) и Vue SPA
build: build-core
    @if [ -f packages/ui/package.json ]; then pnpm --dir packages/ui build; fi

# Обычный запуск Cathedral с реальными провайдерами (agy acp, OpenCode Go, Codex OAuth)
run port="8787":
    @if [ ! -x packages/core/dist/flick-main ]; then \
        echo "Build core first: just build"; exit 1; \
    fi
    @node packages/ui/scripts/ui-guide.mjs --binary
    CATHEDRAL_PORT="{{port}}" \
    CATHEDRAL_FAKE_LLM=0 \
    CATHEDRAL_STATIC_DIR="packages/ui/dist" \
    CATHEDRAL_WORKSPACE="." \
    packages/core/dist/flick-main

# Слой 2: изолированный стенд с временной SQLite БД и fake-провайдером (для агента и ручной проверки)
sandbox port="0":
    @if [ ! -x packages/core/dist/flick-main ]; then \
        echo "Build core first: just build"; exit 1; \
    fi
    @node packages/ui/scripts/ui-guide.mjs --binary
    @tmpdb="$(mktemp -t cathedral-sandbox-XXXXXX.db)"; \
    trap 'rm -f "$tmpdb" "$tmpdb-wal" "$tmpdb-shm"' EXIT; \
    echo "Starting Cathedral sandbox (db=$tmpdb, fake LLM enabled)..."; \
    CATHEDRAL_DB="$tmpdb" \
    CATHEDRAL_PORT="{{port}}" \
    CATHEDRAL_FAKE_LLM=1 \
    CATHEDRAL_STATIC_DIR="packages/ui/dist" \
    packages/core/dist/flick-main

# Слой 2: сквозные HTTP/WS smoke-тесты против изолированного демона
smoke:
    @if [ ! -d tests/smoke ]; then \
        echo "tests/smoke not yet created (will be added in v0.1)"; \
    else \
        bash tests/smoke/run.sh; \
    fi
