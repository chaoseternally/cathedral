# 1. Health & Fake LLM mode
GET {{host}}/api/health
HTTP 200
[Asserts]
jsonpath "$.status" == "ok"
jsonpath "$.version" == "0.1.0"
jsonpath "$.fake_llm" == true

# 2. All 3 v0.1 providers + fake listed, and live /api/models endpoint works
GET {{host}}/api/providers
HTTP 200
[Asserts]
jsonpath "$.providers" count == 4

GET {{host}}/api/models
HTTP 200
[Asserts]
jsonpath "$.models" count >= 1
jsonpath "$.models[0].provider" == "fake"

# 3. Roles are empty by default (no hardcoded roles invariant)
GET {{host}}/api/roles
HTTP 200
[Asserts]
jsonpath "$.roles" count == 0

# 4. Create a user-defined role
POST {{host}}/api/roles
{
  "name": "smol",
  "provider": "opencode-go",
  "model": "ds4.1-flash",
  "system_prompt": "Be concise."
}
HTTP 201
[Captures]
role_id: jsonpath "$.id"
[Asserts]
jsonpath "$.name" == "smol"

# 5. Create session capturing role snapshot
POST {{host}}/api/sessions
{
  "title": "Smoke Session",
  "role_id": "{{role_id}}"
}
HTTP 201
[Captures]
session_id: jsonpath "$.id"
[Asserts]
jsonpath "$.role_snapshot.name" == "smol"

# 6. Send message and verify deterministic fake reply
POST {{host}}/api/sessions/{{session_id}}/messages
{
  "content": "ping cathedral"
}
HTTP 201
[Asserts]
jsonpath "$.user_message.content" == "ping cathedral"
jsonpath "$.assistant_message.content" contains "[fake:ds4.1-flash]"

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

GET {{host}}/api/sessions/{{session_id}}/context
HTTP 200
[Asserts]
jsonpath "$.total_tokens" > 0

POST {{host}}/api/sessions/{{session_id}}/compact
HTTP 200
[Asserts]
jsonpath "$.compacted_count" == 2

# 12. v0.2 Skills, MCP, Crons & Subagents
GET {{host}}/api/skills
HTTP 200
[Asserts]
jsonpath "$.skills" isCollection

POST {{host}}/api/mcp
{
  "name": "local-mcp",
  "command": "echo",
  "args": ["hello"]
}
HTTP 201
[Captures]
mcp_id: jsonpath "$.id"

DELETE {{host}}/api/mcp/{{mcp_id}}
HTTP 200

POST {{host}}/api/crons
{
  "name": "nightly",
  "schedule": "0 3 * * *",
  "prompt": "check repo"
}
HTTP 201
[Captures]
cron_id: jsonpath "$.id"

DELETE {{host}}/api/crons/{{cron_id}}
HTTP 200

POST {{host}}/api/subagents
{
  "title": "bg-worker",
  "prompt": "audit flick modules"
}
HTTP 201
[Asserts]
jsonpath "$.kind" == "subagent"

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

DELETE {{host}}/api/providers/opencode-go/secret
HTTP 200
[Asserts]
jsonpath "$.cleared" == "opencode-go"
