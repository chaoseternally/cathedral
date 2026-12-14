# 1. Health & Fake LLM mode
GET {{host}}/api/health
HTTP 200
[Asserts]
jsonpath "$.status" == "ok"
jsonpath "$.version" == "0.1.0"
jsonpath "$.fake_llm" == true

# 2. All providers (OpenCode Go, Codex OAuth, agy/codex/opencode ACP) + fake listed, and live /api/models endpoint works
GET {{host}}/api/providers
HTTP 200
[Asserts]
jsonpath "$.providers" count == 6

GET {{host}}/api/models
HTTP 200
[Asserts]
jsonpath "$.models" count >= 3
jsonpath "$.models[0].provider" == "fake"
jsonpath "$.models[0].context_limit" == 128000
jsonpath "$.models[0].output_limit" == 8192
jsonpath "$.models[0].thinking_modes" count == 2
jsonpath "$.models[0].default_thinking" == "low"
jsonpath "$.models[?(@.id == 'fake-no-window')].context_limit" == 0

# 3. Roles are empty by default (no hardcoded roles invariant)
GET {{host}}/api/plugins/cathedral-subagents/api/roles
HTTP 200
[Asserts]
jsonpath "$.roles" count == 0

# 4. Create a user-defined role
POST {{host}}/api/plugins/cathedral-subagents/api/roles
{
  "name": "smol",
  "provider": "fake",
  "model": "fake-default",
  "thinking": "high",
  "policy_overrides": [{ "effect": "shell", "level": "deny" }]
}
HTTP 201
[Captures]
role_id: jsonpath "$.id"
[Asserts]
jsonpath "$.name" == "smol"
jsonpath "$.thinking" == "high"
jsonpath "$.policy_overrides[0].effect" == "shell"
jsonpath "$.policy_overrides[0].level" == "deny"

# 5. A chat starts without a model when no default is configured
POST {{host}}/api/sessions
{
  "title": "Smoke Session"
}
HTTP 201
[Captures]
session_id: jsonpath "$.id"
[Asserts]
jsonpath "$.provider" == ""
jsonpath "$.model" == ""
jsonpath "$.thinking_by_model" count == 0

# 5a. Sending before choosing a model is refused and persists nothing
POST {{host}}/api/sessions/{{session_id}}/messages
{
  "content": "ping cathedral"
}
HTTP 400
[Asserts]
jsonpath "$.error" contains "выберите модель"

GET {{host}}/api/sessions/{{session_id}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 0

# 5b. A model with no known context window is rejected; no auto-substitution
PATCH {{host}}/api/sessions/{{session_id}}
{
  "provider": "fake",
  "model": "fake-no-window"
}
HTTP 400
[Asserts]
jsonpath "$.error" contains "context window"

PATCH {{host}}/api/sessions/{{session_id}}
{
  "provider": "fake",
  "model": "missing-model"
}
HTTP 400

# 5c. Choose a valid model and remember a thinking mode for it
PATCH {{host}}/api/sessions/{{session_id}}
{
  "provider": "fake",
  "model": "fake-default",
  "thinking": "high"
}
HTTP 200
[Asserts]
jsonpath "$.provider" == "fake"
jsonpath "$.model" == "fake-default"
jsonpath "$.thinking_by_model[?(@.model == 'fake-default')].mode" == "high"

# 5d. Default model for NEW chats only (existing session keeps its model)
POST {{host}}/api/settings/default-model
{
  "provider": "fake",
  "model": "fake-alt"
}
HTTP 200

POST {{host}}/api/sessions
{
  "title": "Default Model Session"
}
HTTP 201
[Captures]
default_session: jsonpath "$.id"
[Asserts]
jsonpath "$.provider" == "fake"
jsonpath "$.model" == "fake-alt"

GET {{host}}/api/sessions/{{session_id}}
HTTP 200
[Asserts]
jsonpath "$.model" == "fake-default"

DELETE {{host}}/api/sessions/{{default_session}}
HTTP 200

# Restore fake-default as the default for the sessions created below.
POST {{host}}/api/settings/default-model
{
  "provider": "fake",
  "model": "fake-default"
}
HTTP 200

# 5e. Switching back to a model restores its remembered thinking mode
PATCH {{host}}/api/sessions/{{session_id}}
{
  "provider": "fake",
  "model": "fake-alt",
  "thinking": "medium"
}
HTTP 200
PATCH {{host}}/api/sessions/{{session_id}}
{
  "provider": "fake",
  "model": "fake-default"
}
HTTP 200
[Asserts]
jsonpath "$.thinking_by_model[?(@.model == 'fake-default')].mode" == "high"
jsonpath "$.thinking_by_model[?(@.model == 'fake-alt')].mode" == "medium"

# 6. Send message and verify deterministic fake reply uses the session model/thinking
POST {{host}}/api/sessions/{{session_id}}/messages
{
  "content": "ping cathedral"
}
HTTP 201
[Captures]
regen_user: jsonpath "$.user_message.id"
regen_assistant: jsonpath "$.assistant_message.id"
[Asserts]
jsonpath "$.user_message.content" == "ping cathedral"
jsonpath "$.assistant_message.model" == "fake-default"
jsonpath "$.assistant_message.content" contains "[fake:fake-default]"
jsonpath "$.assistant_message.thinking" contains "thinking=high"

# 7. Persisted in SQLite
GET {{host}}/api/sessions/{{session_id}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 2

# 8. Export & Import config roundtrip
GET {{host}}/api/config/export?include_secrets=0
HTTP 200
[Captures]
bundle: jsonpath "$.bundle"
[Asserts]
jsonpath "$.bundle" startsWith "cath1_"
jsonpath "$.roles_count" == 1

POST {{host}}/api/config/import
{
  "bundle": "{{bundle}}"
}
HTTP 200
[Asserts]
jsonpath "$.imported_roles" == 1

# 9. Workspace files & built Vue SPA served
GET {{host}}/api/workspace/files
HTTP 200
[Asserts]
jsonpath "$.files" count > 0

GET {{host}}/
HTTP 200
[Asserts]
body contains "<!doctype html>"

# 10. v0.2 Built-in tools: FsRead allowed (read & glob), Net denied by policy
POST {{host}}/api/tools/run
{
  "session_id": "{{session_id}}",
  "tool": "glob",
  "args": { "pattern": "packages/**/*.fl" }
}
HTTP 200
[Asserts]
jsonpath "$.output" contains "Policy.fl"

POST {{host}}/api/tools/run
{
  "session_id": "{{session_id}}",
  "tool": "read",
  "args": { "path": "justfile", "offset": "2", "limit": "3" }
}
HTTP 200
[Asserts]
jsonpath "$.output" contains "2: "
jsonpath "$.output" contains "4: "
jsonpath "$.output" contains "[showing lines 2-4 of"

POST {{host}}/api/tools/run
{
  "session_id": "{{session_id}}",
  "tool": "web_fetch",
  "args": { "url": "https://example.com" }
}
HTTP 403
[Asserts]
jsonpath "$.error" contains "denied by policy"

# 11. v0.2 Branching, Context Inspector & Compaction
GET {{host}}/api/sessions/{{session_id}}/branches
HTTP 200
[Asserts]
jsonpath "$.nodes" count == 2

# Regenerate by assistant id replays the same user row (no duplicate) and
# lands the new reply as a sibling; by user id it does the same again.
POST {{host}}/api/sessions/{{session_id}}/regenerate
{
  "message_id": "{{regen_assistant}}"
}
HTTP 201
[Asserts]
jsonpath "$.user_message.id" == "{{regen_user}}"
jsonpath "$.assistant_message.parent_id" == "{{regen_user}}"
jsonpath "$.assistant_message.model" == "fake-default"

POST {{host}}/api/sessions/{{session_id}}/regenerate
{
  "user_message_id": "{{regen_user}}"
}
HTTP 201
[Asserts]
jsonpath "$.user_message.id" == "{{regen_user}}"

GET {{host}}/api/sessions/{{session_id}}/branches
HTTP 200
[Asserts]
jsonpath "$.nodes" count == 4
jsonpath "$.nodes[0].id" == "{{regen_user}}"
jsonpath "$.nodes[0].author" == "user"

GET {{host}}/api/sessions/{{session_id}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 2
jsonpath "$.messages[0].id" == "{{regen_user}}"

GET {{host}}/api/sessions/{{session_id}}/context
HTTP 200
[Asserts]
jsonpath "$.total_tokens" > 0
jsonpath "$.reserve_tokens" == 1024
jsonpath "$.available_tokens" >= 0
jsonpath "$.model_limit_tokens" == 128000
jsonpath "$.limit_source" == "model"
jsonpath "$.provider" == "fake"
jsonpath "$.is_acp" == false
jsonpath "$.forecast_tokens" > 0

POST {{host}}/api/sessions/{{session_id}}/compact
HTTP 202
[Asserts]
jsonpath "$.status" == "started"

# Compaction runs on a goroutine; poll the inspector until it lands.
GET {{host}}/api/sessions/{{session_id}}/context
[Options]
retry: 100
retry-interval: 50
HTTP 200
[Asserts]
jsonpath "$.compacted_count" == 2
jsonpath "$.summary" contains "Сжатие"

GET {{host}}/api/sessions/{{session_id}}/context?draft=1234567890
HTTP 200
[Asserts]
jsonpath "$.node_count" == 1
jsonpath "$.compacted_count" == 2
jsonpath "$.summary_tokens" > 0
jsonpath "$.limit_tokens" == 128000
jsonpath "$.draft_tokens" == 3
jsonpath "$.forecast_tokens" > 0
jsonpath "$.over_limit" == false

# 12. v0.2 Skills, MCP, Crons & Subagents
GET {{host}}/api/plugins/cathedral-skills/api/skills
HTTP 200
[Asserts]
jsonpath "$.skills" isCollection

POST {{host}}/api/plugins/cathedral-mcp/api/servers
{
  "name": "local-mcp",
  "command": "echo",
  "args": ["hello"]
}
HTTP 201
[Captures]
mcp_id: jsonpath "$.id"

DELETE {{host}}/api/plugins/cathedral-mcp/api/servers/{{mcp_id}}
HTTP 200

POST {{host}}/api/crons
{
  "name": "nightly",
  "schedule": "0 3 * * *",
  "prompt": "check repo",
  "provider": "fake",
  "model": "fake-default",
  "permission_mode": "read_only"
}
HTTP 201
[Asserts]
jsonpath "$.permission_mode" == "read_only"
jsonpath "$.workspace" == ""
jsonpath "$.last_run_status" == ""
jsonpath "$.running_run_id" == ""
jsonpath "$.next_run_at" isString
[Captures]
cron_id: jsonpath "$.id"

PATCH {{host}}/api/crons/{{cron_id}}
{
  "enabled": false,
  "permission_mode": "workspace_auto"
}
HTTP 200
[Asserts]
jsonpath "$.enabled" == false
jsonpath "$.permission_mode" == "workspace_auto"
jsonpath "$.next_run_at" == ""

PATCH {{host}}/api/crons/{{cron_id}}
{
  "enabled": true,
  "permission_mode": "bogus"
}
HTTP 400

POST {{host}}/api/crons/{{cron_id}}/run
HTTP 201
[Asserts]
jsonpath "$.run.status" == "running"
jsonpath "$.run.trigger" == "manual"
jsonpath "$.run.prompt" == "check repo"
jsonpath "$.run.parts" isCollection
jsonpath "$.run.tool_calls" isCollection
[Captures]
cron_run_id: jsonpath "$.run.id"

GET {{host}}/api/crons/{{cron_id}}/runs/{{cron_run_id}}
HTTP 200
[Asserts]
jsonpath "$.run.id" == "{{cron_run_id}}"
jsonpath "$.run.cron_id" == "{{cron_id}}"

GET {{host}}/api/crons/{{cron_id}}/runs
HTTP 200
[Asserts]
jsonpath "$.runs" isCollection

DELETE {{host}}/api/crons/{{cron_id}}
HTTP 200

POST {{host}}/api/plugins/cathedral-subagents/api/subagents
{
  "session_id": "{{session_id}}",
  "role_id": "{{role_id}}",
  "prompt": "audit flick modules"
}
HTTP 201
[Asserts]
jsonpath "$.session_id" == "{{session_id}}"
jsonpath "$.role_snapshot.name" == "smol"
jsonpath "$.role_snapshot.thinking" == "high"

# 13. Secret vault security: save encrypted key, verify masked hint only, then clear
POST {{host}}/api/settings
{
  "key": "opencode_go_api_key",
  "value": "ocg_secret_test_key_9999"
}
HTTP 200

GET {{host}}/api/providers
HTTP 200
[Asserts]
jsonpath "$.encrypted" == true
jsonpath "$.providers[0].configured" == true
jsonpath "$.providers[0].source" == "vault"
jsonpath "$.providers[0].masked_hint" == "••••9999"
body not contains "ocg_secret_test_key_9999"

# A default export must not leak vault values.
GET {{host}}/api/config/export?include_secrets=0
HTTP 200
[Asserts]
body not contains "ocg_secret_test_key_9999"

DELETE {{host}}/api/providers/opencode-go/secret
HTTP 200
[Asserts]
jsonpath "$.cleared" == "opencode-go"

# 14. v0.3 Session rename (PATCH) and delete (DELETE + 404 afterwards)
PATCH {{host}}/api/sessions/{{session_id}}
{
  "title": "Renamed Smoke Session"
}
HTTP 200
[Asserts]
jsonpath "$.id" == "{{session_id}}"
jsonpath "$.title" == "Renamed Smoke Session"

GET {{host}}/api/sessions
HTTP 200
[Asserts]
body contains "Renamed Smoke Session"

PATCH {{host}}/api/sessions/{{session_id}}
{
  "title": "   "
}
HTTP 400

DELETE {{host}}/api/sessions/{{session_id}}
HTTP 200
[Asserts]
jsonpath "$.deleted" == "{{session_id}}"

GET {{host}}/api/sessions/{{session_id}}/messages
HTTP 404

# 15. Branch switching: active-branch feed isolation
POST {{host}}/api/sessions
{
  "title": "Fork Test"
}
HTTP 201
[Captures]
fork_session: jsonpath "$.id"

POST {{host}}/api/sessions/{{fork_session}}/messages
{
  "content": "root question"
}
HTTP 201
[Captures]
fork_root_user: jsonpath "$.user_message.id"
fork_root_assistant: jsonpath "$.assistant_message.id"

POST {{host}}/api/sessions/{{fork_session}}/messages
{
  "content": "branch A answer"
}
HTTP 201

GET {{host}}/api/sessions/{{fork_session}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 4
body contains "branch A answer"

POST {{host}}/api/sessions/{{fork_session}}/branch
{
  "head_id": "{{fork_root_user}}"
}
HTTP 200
[Asserts]
jsonpath "$.active_head_id" == "{{fork_root_user}}"

GET {{host}}/api/sessions/{{fork_session}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 1
jsonpath "$.messages[0].content" == "root question"

POST {{host}}/api/sessions/{{fork_session}}/messages
{
  "content": "branch B answer",
  "parent_id": "{{fork_root_user}}"
}
HTTP 201
[Asserts]
jsonpath "$.user_message.parent_id" == "{{fork_root_user}}"

GET {{host}}/api/sessions/{{fork_session}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 3
jsonpath "$.messages[1].content" == "branch B answer"
body not contains "branch A answer"

GET {{host}}/api/sessions/{{fork_session}}/messages?all=1
HTTP 200
[Asserts]
jsonpath "$.messages" count == 6

GET {{host}}/api/sessions/{{fork_session}}/branches
HTTP 200
[Asserts]
jsonpath "$.nodes" count == 6

# 16. Fork creates a NEW session containing root..selected message inclusive
POST {{host}}/api/sessions/{{fork_session}}/fork
{
  "message_id": "{{fork_root_user}}"
}
HTTP 201
[Captures]
forked_session: jsonpath "$.session.id"
[Asserts]
jsonpath "$.session.title" contains "fork"
jsonpath "$.messages" count == 1
jsonpath "$.messages[0].content" == "root question"
jsonpath "$.session.active_head_id" != ""

GET {{host}}/api/sessions/{{forked_session}}/messages
HTTP 200
[Asserts]
jsonpath "$.messages" count == 1
jsonpath "$.messages[0].content" == "root question"

POST {{host}}/api/sessions/{{fork_session}}/fork
{
  "message_id": "{{fork_root_assistant}}"
}
HTTP 201
[Asserts]
jsonpath "$.messages" count == 2
jsonpath "$.messages[1].author" == "assistant"

GET {{host}}/api/sessions/{{fork_session}}/branches
HTTP 200
[Asserts]
jsonpath "$.nodes" count == 6

POST {{host}}/api/sessions/{{fork_session}}/fork
{
  "message_id": "msg_does_not_exist"
}
HTTP 400

# 17. Compaction settings API: defaults, validation and live effect
GET {{host}}/api/context/config
HTTP 200
[Asserts]
jsonpath "$.limit_tokens" == 128000
jsonpath "$.autocompact_ratio" == 0.8
jsonpath "$.autocompact_enabled" == true
jsonpath "$.project_instructions" == true
jsonpath "$.env_override" == false

POST {{host}}/api/context/config
{
  "limit_tokens": 128000,
  "autocompact_ratio": 0.8,
  "autocompact_enabled": true,
  "project_instructions": false
}
HTTP 200
[Asserts]
jsonpath "$.project_instructions" == false

POST {{host}}/api/context/config
{
  "limit_tokens": 128000,
  "autocompact_ratio": 0.8,
  "autocompact_enabled": true,
  "project_instructions": true
}
HTTP 200
[Asserts]
jsonpath "$.project_instructions" == true

POST {{host}}/api/context/config
{
  "limit_tokens": 64000,
  "autocompact_ratio": 0.65,
  "autocompact_enabled": false
}
HTTP 200
[Asserts]
jsonpath "$.limit_tokens" == 64000
jsonpath "$.autocompact_ratio" == 0.65
jsonpath "$.autocompact_enabled" == false

GET {{host}}/api/sessions/{{fork_session}}/context
HTTP 200
[Asserts]
jsonpath "$.limit_tokens" == 128000
jsonpath "$.limit_source" == "model"

GET {{host}}/api/sessions/{{fork_session}}/context?provider=none&model=none
HTTP 200
[Asserts]
jsonpath "$.limit_tokens" == 64000
jsonpath "$.limit_source" == "settings"

POST {{host}}/api/context/config
{
  "limit_tokens": 64000,
  "autocompact_ratio": 1.5,
  "autocompact_enabled": true
}
HTTP 400

# 18. Default chat model settings endpoint (set -> read -> reset)
GET {{host}}/api/settings/default-model
HTTP 200
[Asserts]
jsonpath "$.provider" == "fake"
jsonpath "$.model" == "fake-default"

POST {{host}}/api/settings/default-model
{
  "model": "test-model"
}
HTTP 400

POST {{host}}/api/settings/default-model
{
  "provider": "fake",
  "model": "fake-small"
}
HTTP 200
[Asserts]
jsonpath "$.provider" == "fake"
jsonpath "$.model" == "fake-small"

GET {{host}}/api/settings/default-model
HTTP 200
[Asserts]
jsonpath "$.provider" == "fake"
jsonpath "$.model" == "fake-small"

POST {{host}}/api/settings/default-model
{
  "provider": "",
  "model": ""
}
HTTP 200
[Asserts]
jsonpath "$.provider" == ""
jsonpath "$.model" == ""

GET {{host}}/api/settings/default-model
HTTP 200
[Asserts]
jsonpath "$.provider" == ""
jsonpath "$.model" == ""

# Restore the deterministic fake model for the remaining smoke flows.
POST {{host}}/api/settings/default-model
{
  "provider": "fake",
  "model": "fake-default"
}
HTTP 200

# 18b. Policy profile settings: default, YOLO (shell runs without approval), Read-only (shell denied), restore default
GET {{host}}/api/settings/policy
HTTP 200
[Asserts]
jsonpath "$.fs_read" == "allow"
jsonpath "$.fs_write" == "ask"
jsonpath "$.shell" == "ask"
jsonpath "$.net" == "deny"
jsonpath "$.use_bwrap" == true

POST {{host}}/api/settings/policy
{
  "fs_read": "allow",
  "fs_write": "allow",
  "shell": "allow",
  "net": "allow",
  "mcp": "allow",
  "subagent": "allow",
  "use_bwrap": true
}
HTTP 200
[Asserts]
jsonpath "$.shell" == "allow"

POST {{host}}/api/tools/run
{
  "session_id": "{{session_id}}",
  "tool": "shell",
  "args": { "command": "echo yolo-policy-ok" }
}
HTTP 200
[Asserts]
jsonpath "$.output" contains "yolo-policy-ok"

POST {{host}}/api/settings/policy
{
  "fs_read": "allow",
  "fs_write": "deny",
  "shell": "deny",
  "net": "deny",
  "mcp": "deny",
  "subagent": "allow",
  "use_bwrap": true
}
HTTP 200
[Asserts]
jsonpath "$.shell" == "deny"

POST {{host}}/api/tools/run
{
  "session_id": "{{session_id}}",
  "tool": "shell",
  "args": { "command": "echo should-be-denied" }
}
HTTP 403

# Restore default safe policy for the remaining smoke flows.
POST {{host}}/api/settings/policy
{
  "fs_read": "allow",
  "fs_write": "ask",
  "shell": "ask",
  "net": "deny",
  "mcp": "ask",
  "subagent": "allow",
  "use_bwrap": true
}
HTTP 200

# 19. Workspace file tree: lazy directory listing, dirs-first sort, ignored flag, traversal guard
GET {{host}}/api/workspace/tree
HTTP 200
[Asserts]
jsonpath "$.nodes" count > 0
jsonpath "$.nodes[0].kind" == "dir"
jsonpath "$.nodes[0].name" == ".cathedral"
jsonpath "$.nodes[0].has_children" == true
jsonpath "$.nodes[0].ignored" == true

GET {{host}}/api/workspace/tree?path=packages/ui
HTTP 200
[Asserts]
jsonpath "$.nodes" count > 0
jsonpath "$.nodes[?(@.name == 'node_modules')].kind" == "dir"
jsonpath "$.nodes[?(@.name == 'node_modules')].ignored" == true
jsonpath "$.nodes[?(@.name == 'node_modules')].has_children" == true

GET {{host}}/api/workspace/tree?path=packages/core
HTTP 200
[Asserts]
jsonpath "$.nodes" count > 0
jsonpath "$.nodes[?(@.name == 'src')].kind" == "dir"
jsonpath "$.nodes[?(@.name == 'src')].ignored" == false
jsonpath "$.nodes[?(@.name == 'src')].has_children" == true

GET {{host}}/api/workspace/tree?path=packages/core/src
HTTP 200
[Asserts]
jsonpath "$.nodes[?(@.name == 'Cathedral')].kind" == "dir"

GET {{host}}/api/workspace/tree?path=../
HTTP 400
[Asserts]
jsonpath "$.error" == "path escapes workspace"

GET {{host}}/api/workspace/tree?path=%2Fetc
HTTP 400
[Asserts]
jsonpath "$.error" == "path escapes workspace"

GET {{host}}/api/workspace/tree?path=flick.toml
HTTP 400
[Asserts]
jsonpath "$.error" == "not a directory"

# 20. Material icon assets: static manifest + individual SVGs, not part of the JS bundle
GET {{host}}/material-icons/manifest.json
HTTP 200
[Asserts]
header "Content-Type" contains "application/json"
jsonpath "$.file" == "file.svg"
jsonpath "$.folder" == "folder.svg"
jsonpath "$.folderExpanded" == "folder-open.svg"
jsonpath "$.fileNames.justfile" == "just.svg"
jsonpath "$.fileNames[\"go.mod\"]" == "go-mod.svg"
jsonpath "$.fileNames[\"package.json\"]" == "nodejs.svg"
jsonpath "$.fileNames[\".gitignore\"]" == "git.svg"
jsonpath "$.fileNames.dockerfile" == "docker.svg"
jsonpath "$.fileExtensions.nix" == "nix.svg"
jsonpath "$.fileExtensions.ts" == "typescript.svg"
jsonpath "$.folderNames.src" == "folder-src.svg"
jsonpath "$.folderNamesExpanded.src" == "folder-src-open.svg"
jsonpath "$.folderNames.node_modules" == "folder-node.svg"

GET {{host}}/material-icons/typescript.svg
HTTP 200
[Asserts]
header "Content-Type" contains "image/svg+xml"
body contains "<svg"

GET {{host}}/material-icons/folder-open.svg
HTTP 200
[Asserts]
header "Content-Type" contains "image/svg+xml"

# 21. Project registry is empty on a fresh database
GET {{host}}/api/projects
HTTP 200
[Asserts]
jsonpath "$.projects" count == 0

# 22. Terminal profile: empty by default, stored verbatim, generic settings write refused
GET {{host}}/api/plugins/cathedral-terminal/api/config
HTTP 200
[Asserts]
header "Cache-Control" == "no-store"
jsonpath "$.config" == ""

POST {{host}}/api/plugins/cathedral-terminal/api/config
{
  "config": "  font-size   =   13  "
}
HTTP 200
[Asserts]
jsonpath "$.config" == "  font-size   =   13  "

GET {{host}}/api/plugins/cathedral-terminal/api/config
HTTP 200
[Asserts]
jsonpath "$.config" == "  font-size   =   13  "

POST {{host}}/api/plugins/cathedral-terminal/api/config
{
  "config": 42
}
HTTP 400

POST {{host}}/api/settings
{
  "key": "terminal_config",
  "value": "font-size = 99"
}
HTTP 400
