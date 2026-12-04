# 1. Health & Fake LLM mode
GET {{host}}/api/health
HTTP 200
[Asserts]
jsonpath "$.status" == "ok"
jsonpath "$.version" == "0.1.0"
jsonpath "$.fake_llm" == true

# 2. All 3 v0.1 providers + fake listed
GET {{host}}/api/providers
HTTP 200
[Asserts]
jsonpath "$.providers" count == 4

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
