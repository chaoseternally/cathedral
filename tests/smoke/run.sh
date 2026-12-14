#!/usr/bin/env bash
set -euo pipefail

BIN="packages/core/dist/flick-main"
if [ ! -x "$BIN" ]; then
  echo "Core binary not found at $BIN. Run: just build" >&2
  exit 1
fi

TMPDB="$(mktemp -t cathedral-smoke-XXXXXX.db)"
LOGFILE="$(mktemp -t cathedral-smoke-XXXXXX.log)"
SERVER_PID=""
AUTO_PID=""
AUTO_TMPDB=""
AUTO_LOGFILE=""

cleanup() {
  for pid in "$SERVER_PID" "$AUTO_PID"; do
    if [ -n "$pid" ]; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -f -- "$TMPDB" "$TMPDB-wal" "$TMPDB-shm" "$LOGFILE"
  rm -f -- "$AUTO_TMPDB" "$AUTO_TMPDB-wal" "$AUTO_TMPDB-shm" "$AUTO_LOGFILE"
}
trap cleanup EXIT

CATHEDRAL_DB="$TMPDB" \
CATHEDRAL_PORT="0" \
CATHEDRAL_FAKE_LLM="1" \
CATHEDRAL_STATIC_DIR="packages/ui/dist" \
CATHEDRAL_WORKSPACE="." \
SHELL="/bin/sh" \
  "$BIN" >"$LOGFILE" 2>&1 &
SERVER_PID=$!

HOST=""
for _ in $(seq 1 50); do
  if grep -q "^CATHEDRAL_LISTEN=" "$LOGFILE" 2>/dev/null; then
    HOST="$(grep "^CATHEDRAL_LISTEN=" "$LOGFILE" | head -n1 | cut -d= -f2)"
    break
  fi
  sleep 0.1
done

if [ -z "$HOST" ]; then
  echo "Cathedral daemon failed to start:" >&2
  cat "$LOGFILE" >&2
  exit 1
fi

echo "Smoke testing Cathedral at $HOST..."
hurl --test --variable host="$HOST" tests/smoke/api.hurl

echo "Verifying global home directory, database compatibility and resource precedence..."
node tests/smoke/home-layout.mjs "$BIN"

echo "Verifying image attachments end-to-end..."
node tests/smoke/attachments.mjs "$BIN"

echo "Verifying OpenAI vision metadata and image serialization..."
node tests/smoke/vision.mjs "$BIN"

echo "Verifying text attachments (large pastes) end-to-end..."
node tests/smoke/text-attachment.mjs "$BIN"

echo "Verifying skill discovery, delivery and snapshots..."
node tests/smoke/skills.mjs "$BIN"

echo "Verifying @ file/dir/session references, provider delivery and security..."
node tests/smoke/references.mjs "$BIN"

echo "Verifying unified context forecast (pending skills, @ refs, text attachments, over-limit, auto-compact)..."
node tests/smoke/context-forecast.mjs "$BIN"

echo "Verifying chat model selection, thinking and context forecast..."
node tests/smoke/chat-model.mjs "$HOST" "$BIN"

echo "Verifying detached turn execution (async 202, active_turn hydration, abort survival)..."
node tests/smoke/detached-turn.mjs "$HOST"

echo "Verifying side chat /btw (202, btw_* streaming, no persistence, cancel, parallelism)..."
node tests/smoke/btw.mjs "$HOST"

echo "Verifying ACP context switching, compaction and forks..."
node tests/smoke/acp.mjs "$BIN"

echo "Verifying ACP probes stay off the read path..."
node tests/smoke/acp-probe.mjs "$BIN"

echo "Verifying subagent delegation lifecycle..."
node tests/smoke/subagents.mjs "$BIN"

echo "Verifying project registry and project-scoped workspace..."
node -e '
const host = process.argv[1];
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { execFileSync } = require("node:child_process");

async function j(url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}
const post = (url, payload) => j(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(payload) });
const put = (url, payload) => j(url, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(payload) });
function fail(msg, extra) {
  console.error("PROJECTS FAIL:", msg, extra === undefined ? "" : JSON.stringify(extra));
  process.exit(1);
}

(async () => {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), "cath-projects-"));
  const repo = path.join(base, "repo");
  const plain = path.join(base, "plain");
  fs.mkdirSync(path.join(repo, "src"), { recursive: true });
  fs.writeFileSync(path.join(repo, "a.txt"), "a");
  execFileSync("git", ["init", "-q", repo]);
  fs.mkdirSync(path.join(plain, "nested"), { recursive: true });

  const empty = await j("/api/projects");
  if (empty.status !== 200 || empty.body.projects.length !== 0) fail("expected empty project list", empty);

  const opened = await post("/api/projects/open", { path: repo + "/" });
  if (opened.status !== 200 || !opened.body.is_git || opened.body.root_path !== fs.realpathSync(repo)) fail("open git repo", opened);
  const plainOpened = await post("/api/projects/open", { path: plain });
  if (plainOpened.status !== 200 || plainOpened.body.is_git !== false) fail("open non-git folder", plainOpened);

  const dup = await post("/api/projects/open", { path: repo + "/./src/.." });
  if (dup.body.id !== opened.body.id) fail("non-canonical path created a new project", dup);
  const list = await j("/api/projects");
  if (list.body.projects.length !== 2) fail("duplicate project stored", list.body);
  if (list.body.projects[0].id !== dup.body.id) fail("re-opened project was not lifted to the top", list.body.projects);
  const rePlain = await post("/api/projects/open", { path: plain });
  const listAfter = await j("/api/projects");
  if (listAfter.body.projects[0].id !== rePlain.body.id || listAfter.body.projects.length !== 2) fail("recent order not refreshed", listAfter.body.projects);

  const missing = await post("/api/projects/open", { path: path.join(base, "nope") });
  if (missing.status !== 400 || !/directory not found/.test(missing.body.error || "")) fail("missing path accepted", missing);
  const notDir = await post("/api/projects/open", { path: path.join(repo, "a.txt") });
  if (notDir.status !== 400 || !/not a directory/.test(notDir.body.error || "")) fail("file path accepted", notDir);

  const dirs = await j("/api/fs/dirs?path=" + encodeURIComponent(base));
  const names = dirs.body.dirs || [];
  if (dirs.status !== 200 || !names.some((d) => d.name === "repo" && d.is_git) || !names.some((d) => d.name === "plain" && !d.is_git)) fail("folder browser listing", dirs);
  const noDir = await j("/api/fs/dirs?path=" + encodeURIComponent(path.join(base, "nope")));
  if (noDir.status !== 400) fail("folder browser accepted a missing path", noDir);

  const layout = JSON.stringify({ type: "leaf", id: "p1", tabs: [], activeTabId: null });
  const saved = await put("/api/projects/" + plainOpened.body.id + "/layout", { layout_json: layout });
  if (saved.status !== 200) fail("save layout", saved);
  const afterSave = await j("/api/projects");
  const plainRec = afterSave.body.projects.find((p) => p.id === plainOpened.body.id);
  if (!plainRec || plainRec.layout_json !== layout) fail("layout round-trip", plainRec);
  const badLayout = await put("/api/projects/" + plainOpened.body.id + "/layout", { layout_json: "{oops" });
  if (badLayout.status !== 400) fail("invalid layout accepted", badLayout);
  const missingProjectLayout = await put("/api/projects/prj_missing/layout", { layout_json: "{}" });
  if (missingProjectLayout.status !== 404) fail("layout saved for unknown project", missingProjectLayout);

  const repoTpl = await j("/api/workspace/tree?project=" + opened.body.id);
  if (!(repoTpl.body.nodes || []).some((n) => n.name === "src")) fail("project tree not scoped", repoTpl);
  const plainTpl = await j("/api/workspace/tree?project=" + plainOpened.body.id);
  if (!(plainTpl.body.nodes || []).some((n) => n.name === "nested") || (plainTpl.body.nodes || []).some((n) => n.name === "src")) fail("plain tree not scoped", plainTpl);
  const plainGit = await j("/api/plugins/cathedral-git/api/workspace/git?project=" + plainOpened.body.id);
  if (plainGit.status !== 200 || plainGit.body.is_git !== false || plainGit.body.changes.length !== 0) fail("non-git workspace reports changes", plainGit);
  const repoGit = await j("/api/plugins/cathedral-git/api/workspace/git?project=" + opened.body.id);
  if (repoGit.body.is_git !== true) fail("git workspace not detected", repoGit);
  const unknown = await j("/api/workspace/tree?project=prj_missing");
  if (unknown.status !== 404) fail("unknown project tree", unknown);

  fs.rmSync(repo, { recursive: true, force: true });
  const gone = await j("/api/projects");
  const goneRec = gone.body.projects.find((p) => p.id === opened.body.id);
  if (!goneRec || goneRec.exists !== false || goneRec.is_git !== false) fail("removed folder must be unavailable", goneRec);
  const goneTree = await j("/api/workspace/tree?project=" + opened.body.id);
  if (goneTree.status !== 404) fail("unavailable project tree", goneTree);

  const deleted = await j("/api/projects/" + opened.body.id, { method: "DELETE" });
  if (deleted.status !== 200) fail("delete project", deleted);
  const after = await j("/api/projects");
  if (after.body.projects.some((p) => p.id === opened.body.id)) fail("deleted project still listed", after.body);
  if (!fs.existsSync(plain)) fail("delete removed the project folder from disk");
  fs.rmSync(base, { recursive: true, force: true });
  console.log("Project registry ok: git/non-git open, canonical dedupe + recency, unavailable after rm, layout round-trip, workspace scoping, delete keeps disk");
})().catch((err) => {
  console.error("PROJECTS FAIL:", err);
  process.exit(1);
});
' "$HOST"

echo "Verifying project file and Git endpoints..."
node tests/smoke/git.mjs "$HOST"

echo "Verifying lifecycle hooks (CRUD, tool_call block, journal, export/import)..."
node tests/smoke/hooks.mjs "$HOST"

echo "Verifying UI plugins and prompt templates..."
node tests/smoke/plugins.mjs "$BIN"

echo "Verifying core plugin runtime (stdio-jsonrpc, ports, kv, export)..."
node tests/smoke/plugins-core.mjs "$BIN"

echo "Verifying PTY terminal lifecycle..."
node tests/smoke/terminal.mjs "$HOST"

echo "Verifying WebSocket token streaming..."
WS_URL="${HOST/http:/ws:}/ws"
node -e '
const host = process.argv[1];
const wsUrl = process.argv[2];
const ws = new WebSocket(wsUrl);
let gotConnected = false;
let thinkingDeltas = 0;
let deltas = 0;
let gotDone = false;

const timer = setTimeout(() => {
  console.error("WS smoke timeout", { gotConnected, thinkingDeltas, deltas, gotDone });
  process.exit(1);
}, 5000);

ws.onmessage = async (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.type === "connected") {
    gotConnected = true;
    const sRes = await fetch(host + "/api/sessions", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ title: "WS Test" }),
    });
    const sess = await sRes.json();
    await fetch(host + "/api/sessions/" + sess.id + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content: "stream check", model: "fake-default" }),
    });
  } else if (msg.type === "thinking_delta") {
    thinkingDeltas++;
  } else if (msg.type === "token_delta") {
    deltas++;
  } else if (msg.type === "turn_done") {
    gotDone = true;
    clearTimeout(timer);
    if (!gotConnected || thinkingDeltas < 2 || deltas < 2 || !msg.message?.thinking) {
      console.error("Expected thinking + token streaming deltas", { gotConnected, thinkingDeltas, deltas, msg });
      process.exit(1);
    }
    console.log("WS streaming ok: received " + thinkingDeltas + " thinking_delta + " + deltas + " token_delta frames + persisted thinking");
    ws.close();
    process.exit(0);
  }
};
' "$HOST" "$WS_URL"

echo "Verifying v0.2 interactive WebSocket Approval Gate (shell + bwrap)..."
node -e '
const host = process.argv[1];
const wsUrl = process.argv[2];
const ws = new WebSocket(wsUrl);
let approvedId = null;

const timer = setTimeout(() => {
  console.error("Approval gate smoke timeout");
  process.exit(1);
}, 8000);

ws.onmessage = async (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.type === "connected") {
    const sRes = await fetch(host + "/api/sessions", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ title: "Approval Test" }),
    });
    const sess = await sRes.json();
    // Trigger /tool shell which hits policy=ask and pauses for approval
    const turnPromise = fetch(host + "/api/sessions/" + sess.id + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content: "/tool shell echo hello-cathedral-v02", model: "codex-5.3" }),
    }).then((r) => r.json());

    const result = await turnPromise;
    clearTimeout(timer);
    if (!approvedId || !result.assistant_message.content.includes("hello-cathedral-v02")) {
      console.error("Unexpected shell tool result", { approvedId, result });
      process.exit(1);
    }
    console.log("Approval gate + shell/bwrap ok: approved " + approvedId + " -> " + result.assistant_message.content.trim());
    ws.close();
    process.exit(0);
  } else if (msg.type === "approval_requested" && msg.approval) {
    approvedId = msg.approval.id;
    await fetch(host + "/api/approvals/" + msg.approval.id, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ allow: true }),
    });
  }
};
' "$HOST" "$WS_URL"

echo "Verifying OpenAI-compat SSE agentic tool_call <-> tool_result loop..."
node -e '
const http = require("http");
const { spawn } = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");

const bin = process.argv[1];
let stepCount = 0;
let responsesStepCount = 0;
let lastPayload = null;
let lastResponsesPayload = null;
let lastDeepseekPayload = null;
let plainStepCount = 0;

function writeSSE(res, obj) {
  res.write("data: " + JSON.stringify(obj) + "\n\n");
}

const mockServer = http.createServer((req, res) => {
  if (req.method === "GET" && req.url === "/v1/models") {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({
      object: "list",
      data: [{
        id: "test-model",
        object: "model",
        limit: { context: 9000, output: 2000 },
        capabilities: { reasoning: { supported: true, effort: ["low", "high"] } },
        api: { "chat-completions": { compatibility: { reasoning_field: "reasoning" } } },
      }, {
        id: "deepseek-test",
        object: "model",
        limit: { context: 9000, output: 2000 },
        capabilities: { reasoning: { supported: true, effort: ["low", "high"] } },
        api: { "chat-completions": { compatibility: { reasoning_field: "reasoning_content" } } },
      }, {
        id: "plain-test",
        object: "model",
        limit: { context: 9000, output: 2000 },
        capabilities: { reasoning: { supported: true, effort: ["low", "high"] } },
      }, {
        id: "test-responses-model",
        object: "model",
        recommended_api: "responses",
        api: { responses: { base_url: "https://opencode.ai/inference/go/openai/v1" } },
        limit: { context: 9000, output: 2000 },
        capabilities: { reasoning: { supported: true, effort: ["low", "high"] } },
      }],
    }));
    return;
  }
  if (req.method === "POST" && req.url === "/v1/responses") {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const payload = JSON.parse(body);
      lastResponsesPayload = payload;
      responsesStepCount++;

      if (responsesStepCount === 1) {
        res.writeHead(200, { "Content-Type": "text/event-stream" });
        const toolNames = (payload.tools || []).map((t) => t.name);
        if (!payload.stream || !toolNames.includes("shell") || payload.reasoning?.effort !== "high") {
          writeSSE(res, { type: "response.output_text.delta", delta: "BAD_RESPONSES_STEP1" });
          writeSSE(res, { type: "response.completed", response: { usage: { input_tokens: 10, output_tokens: 5 } } });
          res.end();
          return;
        }
        writeSSE(res, { type: "response.reasoning_summary_text.delta", delta: "Running shell via Responses API." });
        writeSSE(res, {
          type: "response.output_item.added",
          output_index: 0,
          item: { type: "function_call", id: "fc_1", call_id: "call_resp_sh_1", name: "shell", arguments: "{\"command\":" },
        });
        writeSSE(res, {
          type: "response.function_call_arguments.delta",
          output_index: 0,
          delta: "\"echo responses-loop-ok\"}",
        });
        writeSSE(res, {
          type: "response.output_item.done",
          output_index: 0,
          item: { type: "function_call", id: "fc_1", call_id: "call_resp_sh_1", name: "shell", arguments: "{\"command\":\"echo responses-loop-ok\"}" },
        });
        writeSSE(res, { type: "response.completed", response: { usage: { input_tokens: 100, output_tokens: 20 } } });
        res.end();
        return;
      }

      const items = payload.input || [];
      const fnCall = items.find((i) => i.type === "function_call" && i.call_id === "call_resp_sh_1");
      const fnOut = items.find((i) => i.type === "function_call_output" && i.call_id === "call_resp_sh_1");
      if (!fnCall || !fnOut || typeof fnOut.output !== "string" || !fnOut.output.includes("responses-loop-ok")) {
        res.writeHead(400, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: { message: "Validation failed: input/3/output: must be string" } }));
        return;
      }
      res.writeHead(200, { "Content-Type": "text/event-stream" });
      writeSSE(res, { type: "response.output_text.delta", delta: "Verified Responses shell: responses-loop-ok" });
      writeSSE(res, { type: "response.completed", response: { usage: { input_tokens: 200, output_tokens: 30 } } });
      res.end();
    });
    return;
  }
  if (req.method === "POST" && req.url === "/v1/chat/completions") {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const payload = JSON.parse(body);
      if (payload.model === "plain-test") {
        plainStepCount++;
        const msgs = payload.messages || [];
        res.writeHead(200, { "Content-Type": "text/event-stream" });
        if (plainStepCount === 1) {
          writeSSE(res, { choices: [{ delta: { reasoning_content: "Plain reasoning." } }] });
          writeSSE(res, {
            choices: [{
              delta: {
                tool_calls: [{ index: 0, id: "call_plain_1", type: "function", function: { name: "read", arguments: "{\"path\":\"justfile\"}" } }],
              },
            }],
          });
          res.end("data: [DONE]\n\n");
          return;
        }
        const assistant = msgs.find((m) => m.role === "assistant" && Array.isArray(m.tool_calls) && m.tool_calls.some((t) => t.id === "call_plain_1"));
        const toolRes = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_plain_1");
        const replayed =
          assistant?.reasoning_content === "Plain reasoning." &&
          assistant?.reasoning === undefined &&
          payload.reasoning_effort === "high";
        if (!replayed || !toolRes || !String(toolRes.content || "").includes("check-flick")) {
          writeSSE(res, { choices: [{ delta: { content: "BAD_PLAIN_REPLAY:" + JSON.stringify(msgs) } }] });
          res.end("data: [DONE]\n\n");
          return;
        }
        writeSSE(res, { choices: [{ delta: { content: "plain loop ok" } }] });
        res.end("data: [DONE]\n\n");
        return;
      }
      if (payload.model === "deepseek-test") {
        lastDeepseekPayload = payload;
        res.writeHead(200, { "Content-Type": "text/event-stream" });
        writeSSE(res, { choices: [{ delta: { content: "deepseek ok" } }] });
        res.end("data: [DONE]\n\n");
        return;
      }
      lastPayload = payload;
      stepCount++;
      res.writeHead(200, { "Content-Type": "text/event-stream" });

      if (stepCount === 1) {
        const toolNames = (payload.tools || []).map((t) => t.function?.name);
        if (!payload.stream || !toolNames.includes("read") || !toolNames.includes("shell")) {
          res.end("data: " + JSON.stringify({ choices: [{ delta: { content: "MISSING_TOOLS" } }] }) + "\n\ndata: [DONE]\n\n");
          return;
        }
        writeSSE(res, { choices: [{ delta: { reasoning_content: "Inspecting workspace via tools." } }] });
        writeSSE(res, {
          choices: [{
            delta: {
              tool_calls: [{ index: 0, id: "call_read_1", type: "function", function: { name: "read", arguments: "{\"pa" } }],
            },
          }],
        });
        writeSSE(res, {
          choices: [{
            delta: {
              tool_calls: [{ index: 0, function: { arguments: "th\":\"justfile\"}" } }],
            },
          }],
        });
        writeSSE(res, {
          choices: [{
            delta: {
              tool_calls: [{ index: 1, id: "call_sh_2", type: "function", function: { name: "shell", arguments: "{\"command\":" } }],
            },
          }],
        });
        writeSSE(res, {
          choices: [{
            delta: {
              tool_calls: [{ index: 1, function: { arguments: "\"echo agent-loop-ok\"}" } }],
            },
          }],
        });
        res.end("data: [DONE]\n\n");
        return;
      }

      const msgs = payload.messages || [];
      const lastMessage = msgs[msgs.length - 1];
      if (lastMessage?.role === "user" && String(lastMessage.content || "").includes("second turn")) {
        const priorAssistant = msgs.find((m) => m.role === "assistant" && Array.isArray(m.tool_calls) && m.tool_calls.length === 2);
        const priorRead = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_read_1" && String(m.content || "").includes("check-flick"));
        const priorShell = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_sh_2" && String(m.content || "").includes("agent-loop-ok"));
        const leakedReasoning = priorAssistant && (
          "reasoning" in priorAssistant || "reasoning_content" in priorAssistant || "reasoning_text" in priorAssistant
        );
        if (!priorAssistant || !priorRead || !priorShell || leakedReasoning) {
          writeSSE(res, { choices: [{ delta: { content: "BAD_PRIOR_TOOL_PAIRS:" + JSON.stringify(msgs) } }] });
          res.end("data: [DONE]\n\n");
          return;
        }
        writeSSE(res, { choices: [{ delta: { content: "History tool pairs ok" } }] });
        writeSSE(res, { choices: [], usage: { prompt_tokens: 1300, completion_tokens: 60 } });
        res.end("data: [DONE]\n\n");
        return;
      }
      const hasToolHistory = msgs.some((m) => m.role === "tool");
      if (!hasToolHistory) {
        writeSSE(res, { choices: [{ delta: { content: "ok" } }], usage: { prompt_tokens: 40, completion_tokens: 2 } });
        res.end("data: [DONE]\n\n");
        return;
      }
      const assistantWithTools = msgs.find((m) => m.role === "assistant" && Array.isArray(m.tool_calls) && m.tool_calls.length === 2);
      const readRes = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_read_1");
      const shRes = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_sh_2");
      const replayedReasoning =
        assistantWithTools?.reasoning === "Inspecting workspace via tools." &&
        assistantWithTools?.reasoning_content === undefined;
      if (!assistantWithTools || !readRes?.content?.includes("check-flick") || !shRes?.content?.includes("agent-loop-ok") || !replayedReasoning) {
        writeSSE(res, { choices: [{ delta: { content: "BAD_TOOL_RESULTS:" + JSON.stringify(msgs) } }] });
        res.end("data: [DONE]\n\n");
        return;
      }
      writeSSE(res, { choices: [{ delta: { content: "Verified justfile " } }] });
      writeSSE(res, { choices: [{ delta: { content: "and shell: agent-loop-ok" } }] });
      writeSSE(res, { choices: [], usage: { prompt_tokens: 1234, completion_tokens: 56 } });
      res.end("data: [DONE]\n\n");
    });
    return;
  }
  res.writeHead(404);
  res.end();
});

mockServer.listen(0, "127.0.0.1", async () => {
  const mockPort = mockServer.address().port;
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "cathedral-oai-smoke-"));
  const dbPath = path.join(tmpDir, "test.db");
  const child = spawn(bin, [], {
    env: {
      ...process.env,
      CATHEDRAL_DB: dbPath,
      CATHEDRAL_PORT: "0",
      CATHEDRAL_FAKE_LLM: "0",
      CATHEDRAL_STATIC_DIR: "packages/ui/dist",
      CATHEDRAL_WORKSPACE: ".",
      OPENCODE_GO_BASE_URL: `http://127.0.0.1:${mockPort}/v1`,
      OPENCODE_GO_API_KEY: "smoke-test-key",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });

  const cleanup = () => {
    try { child.kill("SIGTERM"); } catch {}
    try { mockServer.close(); } catch {}
    try { fs.rmSync(tmpDir, { recursive: true, force: true }); } catch {}
  };

  const timer = setTimeout(() => {
    console.error("OpenAI-compat tool loop smoke timeout");
    cleanup();
    process.exit(1);
  }, 10000);

  let host = "";
  let buf = "";
  child.stdout.on("data", async (chunk) => {
    buf += chunk.toString();
    const m = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
    if (!m || host) return;
    host = m[1];
    try {
      const ws = new WebSocket(host.replace("http:", "ws:") + "/ws");
      const started = [];
      const finished = [];
      const argsSeen = new Set();
      const durations = [];
      let approved = false;

      ws.onmessage = async (ev) => {
        const msg = JSON.parse(ev.data);
        if (msg.type === "tool_started") {
          started.push(msg.call_id || msg.tool);
          if (msg.arguments) argsSeen.add(msg.call_id || msg.tool);
        } else if (msg.type === "tool_finished") {
          finished.push(msg.call_id || msg.tool);
          if (typeof msg.duration_ms === "number") durations.push(msg.duration_ms);
        } else if (msg.type === "approval_requested" && msg.approval) {
          approved = true;
          await fetch(host + "/api/approvals/" + msg.approval.id, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ allow: true }),
          });
        } else if (msg.type === "connected") {
          // This scenario is about the OpenAI-compat loop: park every ACP
          // provider on a nonexistent binary so a machine with real agents
          // installed does not spend its time on unrelated probe handshakes.
          for (const provider of ["agy-acp", "codex-acp", "opencode-acp"]) {
            await fetch(host + "/api/providers/acp-launch", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ provider, command: "/nonexistent/cathedral-smoke", args_text: "", env_text: "" }),
            });
          }
          const sRes = await fetch(host + "/api/sessions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: "OpenAI Tool Loop" }),
          });
          const sess = await sRes.json();
          await fetch(host + "/api/sessions/" + sess.id, {
            method: "PATCH",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ provider: "opencode-go", model: "test-model", thinking: "high" }),
          });
          const catalog = await (await fetch(host + "/api/models?refresh=1")).json();
          const catalogModel = (catalog.models || []).find((m) => m.id === "test-model");
          const emptySess = await (await fetch(host + "/api/sessions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: "Window Target" }),
          })).json();
          const emptyCtx = await (await fetch(
            host + "/api/sessions/" + emptySess.id + "/context?provider=opencode-go&model=test-model",
          )).json();
          const tRes = await fetch(host + "/api/sessions/" + sess.id + "/messages", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              content: "Read justfile and echo agent-loop-ok",
              provider: "opencode-go",
              model: "test-model",
            }),
          });
          const turn = await tRes.json();
          const listRes = await fetch(host + "/api/sessions/" + sess.id + "/messages");
          const list = await listRes.json();
          const savedAssistant = (list.messages || []).find((x) => x.id === turn.assistant_message.id);
          const context = await (await fetch(host + "/api/sessions/" + sess.id + "/context")).json();

          const ok =
            stepCount === 2 &&
            approved &&
            started.includes("call_read_1") &&
            started.includes("call_sh_2") &&
            finished.includes("call_read_1") &&
            finished.includes("call_sh_2") &&
            argsSeen.has("call_read_1") &&
            argsSeen.has("call_sh_2") &&
            durations.length === 2 &&
            durations.every((ms) => ms >= 0) &&
            turn.assistant_message.content.includes("Verified justfile and shell: agent-loop-ok") &&
            turn.assistant_message.thinking.includes("Inspecting workspace via tools.") &&
            Array.isArray(savedAssistant?.tool_calls) &&
            savedAssistant.tool_calls.length === 2 &&
            savedAssistant.tool_calls.every((t) => t.status === "ok") &&
            context.measured_tokens === 1290 &&
            context.measured_input_tokens === 1234 &&
            context.measured_output_tokens === 56 &&
            context.total_tokens === 1290 &&
            catalogModel?.context_limit === 9000 &&
            catalogModel?.output_limit === 2000 &&
            Array.isArray(catalogModel?.thinking_modes) && catalogModel.thinking_modes.join(",") === "low,high" &&
            catalogModel?.default_thinking === "low" &&
            lastPayload?.reasoning_effort === "high" &&
            context.limit_tokens === 9000 &&
            context.limit_source === "model" &&
            context.model_limit_tokens === 9000 &&
            context.model === "test-model" &&
            emptyCtx.limit_tokens === 9000 &&
            emptyCtx.model_limit_tokens === 9000 &&
            emptyCtx.limit_source === "model" &&
            emptyCtx.model === "test-model" &&
            context.available_tokens === 9000 - context.forecast_tokens;

          if (!ok) {
            clearTimeout(timer);
            ws.close();
            console.error("OpenAI-compat tool loop assertions failed", { stepCount, approved, started, finished, turn, savedAssistant, context });
            cleanup();
            process.exit(1);
          }

          const respSess = await (await fetch(host + "/api/sessions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: "Responses API Tool Loop" }),
          })).json();
          await fetch(host + "/api/sessions/" + respSess.id, {
            method: "PATCH",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ provider: "opencode-go", model: "test-responses-model", thinking: "high" }),
          });
          const respTurn = await (await fetch(host + "/api/sessions/" + respSess.id + "/messages", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              content: "Run echo responses-loop-ok",
              provider: "opencode-go",
              model: "test-responses-model",
            }),
          })).json();

          clearTimeout(timer);
          ws.close();

          const responsesOk =
            responsesStepCount === 2 &&
            respTurn.assistant_message?.content?.includes("Verified Responses shell: responses-loop-ok") &&
            respTurn.assistant_message?.thinking?.includes("Running shell via Responses API.") &&
            Array.isArray(respTurn.assistant_message?.tool_calls) &&
            respTurn.assistant_message.tool_calls.length === 1 &&
            respTurn.assistant_message.tool_calls[0].status === "ok" &&
            lastResponsesPayload?.input?.some((i) => i.type === "function_call_output" && typeof i.output === "string");
          if (!responsesOk) {
            console.error("OpenAI Responses API tool loop assertions failed", { responsesStepCount, respTurn, lastResponsesPayload });
            cleanup();
            process.exit(1);
          }
          const secondRes = await fetch(host + "/api/sessions/" + sess.id + "/messages", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              content: "second turn: confirm previous tool pairs",
              provider: "opencode-go",
              model: "test-model",
            }),
          });
          const secondTurn = await secondRes.json();
          if (!secondRes.ok || !secondTurn.assistant_message?.content?.includes("History tool pairs ok")) {
            console.error("Second-turn tool-pair history failed", secondTurn);
            cleanup();
            process.exit(1);
          }
          const deepSess = await (await fetch(host + "/api/sessions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: "DeepSeek Thinking" }),
          })).json();
          await fetch(host + "/api/sessions/" + deepSess.id, {
            method: "PATCH",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ provider: "opencode-go", model: "deepseek-test" }),
          });
          const deepCatalog = await (await fetch(host + "/api/models?refresh=1")).json();
          const deepModel = (deepCatalog.models || []).find((m) => m.id === "deepseek-test");
          const setThinking = async (mode) => {
            const r = await fetch(host + "/api/sessions/" + deepSess.id, {
              method: "PATCH",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ thinking: mode }),
            });
            if (!r.ok) {
              console.error("DeepSeek thinking patch failed", mode, await r.text());
              cleanup();
              process.exit(1);
            }
          };
          const deepTurn = async (text) => {
            const r = await fetch(host + "/api/sessions/" + deepSess.id + "/messages", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ content: text, provider: "opencode-go", model: "deepseek-test" }),
            });
            return r.json();
          };
          await setThinking("high");
          const enabledTurn = await deepTurn("think enabled");
          const enabledBody =
            lastDeepseekPayload?.thinking?.type === "enabled" &&
            lastDeepseekPayload?.reasoning_effort === "high";
          await setThinking("off");
          const disabledTurn = await deepTurn("think disabled");
          const disabledBody =
            lastDeepseekPayload?.thinking?.type === "disabled" &&
            lastDeepseekPayload?.reasoning_effort === undefined;
          const deepOk =
            enabledBody &&
            disabledBody &&
            Array.isArray(deepModel?.thinking_modes) &&
            deepModel.thinking_modes.join(",") === "low,high,off" &&
            enabledTurn.assistant_message?.content?.includes("deepseek ok") &&
            disabledTurn.assistant_message?.content?.includes("deepseek ok");
          if (!deepOk) {
            console.error("DeepSeek thinking dialect assertions failed", {
              deepModel, enabledBody, disabledBody, lastDeepseekPayload, enabledTurn, disabledTurn,
            });
            cleanup();
            process.exit(1);
          }
          const plainSess = await (await fetch(host + "/api/sessions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: "Plain Reasoning Replay" }),
          })).json();
          await fetch(host + "/api/sessions/" + plainSess.id, {
            method: "PATCH",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ provider: "opencode-go", model: "plain-test", thinking: "high" }),
          });
          const plainTurn = await (await fetch(host + "/api/sessions/" + plainSess.id + "/messages", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ content: "run plain loop", provider: "opencode-go", model: "plain-test" }),
          })).json();
          if (plainStepCount !== 2 || !plainTurn.assistant_message?.content?.includes("plain loop ok")) {
            console.error("Default reasoning-field replay assertions failed", { plainStepCount, plainTurn });
            cleanup();
            process.exit(1);
          }
          const cfg = await (await fetch(host + "/api/context/config", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              limit_tokens: 128000,
              autocompact_ratio: 0.01,
              autocompact_enabled: true,
              keep_recent_messages: 2,
              reserve_tokens: 0,
            }),
          })).json();
          for (const text of ["one", "two", "three", "four", "five"]) {
            const r = await fetch(host + "/api/sessions/" + sess.id + "/messages", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ content: text, provider: "opencode-go", model: "test-model" }),
            });
            if (!r.ok) {
              console.error("Model-limited turn failed", text, await r.text());
              cleanup();
              process.exit(1);
            }
          }
          let compactCtx = null;
          for (let i = 0; i < 40; i++) {
            compactCtx = await (await fetch(host + "/api/sessions/" + sess.id + "/context")).json();
            if (compactCtx.compacted_count > 0) break;
            await new Promise((r) => setTimeout(r, 50));
          }
          if (!(cfg.limit_tokens === 128000) || compactCtx?.compacted_count <= 0 ||
              compactCtx.limit_tokens !== 9000 || compactCtx.limit_source !== "model" ||
              compactCtx.model_limit_tokens !== 9000) {
            console.error("Model context limit assertions failed", { cfg, compactCtx, context });
            cleanup();
            process.exit(1);
          }
          console.log("OpenAI-compat SSE tool_call <-> tool_result loop ok (2 steps, 2 tools, approval gate, persisted tool_calls, history pairs across turns)");
          console.log("Model catalog limit ok: window 9000 from /v1/models fills /context and drives auto-compaction, settings stay a fallback");
          console.log("Reasoning replay ok: default reasoning_content equals step-1 thinking, catalog field name honored, past turns omit it; deepseek thinking enabled/disabled dialect ok");
          cleanup();
          process.exit(0);
        }
      };
    } catch (err) {
      console.error("OpenAI-compat smoke error", err);
      clearTimeout(timer);
      cleanup();
      process.exit(1);
    }
  });
});
' "$BIN"

echo "Verifying on-the-fly turn cancel and steering..."
node -e '
const host = process.argv[1];
const wsUrl = process.argv[2];
const ws = new WebSocket(wsUrl);
let phase = 0;
let sessId = "";
let gotTurnCancelled = false;
let gotSteerCreated = false;
let turn1Promise = null;
let turn2Promise = null;
let turn3Promise = null;

const longPrompt = Array.from({ length: 40 }, (_, i) => "word" + i).join(" ");

const timer = setTimeout(() => {
  console.error("Cancel/steering smoke timeout", { phase, gotTurnCancelled });
  process.exit(1);
}, 8000);

ws.onmessage = async (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.type === "connected" && phase === 0) {
    phase = 1;
    const sRes = await fetch(host + "/api/sessions", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ title: "Cancel & Steer Test" }),
    });
    const sess = await sRes.json();
    sessId = sess.id;
    turn1Promise = fetch(host + "/api/sessions/" + sessId + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content: longPrompt, model: "fake-default" }),
    }).then((r) => r.json());
  } else if (msg.type === "turn_cancelled" && msg.session_id === sessId) {
    gotTurnCancelled = true;
  } else if (msg.type === "message_created" && msg.session_id === sessId) {
    // The steered message must reach the history the moment it is persisted,
    // not only when its turn returns.
    if (msg.message && msg.message.content === "steer now") gotSteerCreated = true;
  } else if (msg.type === "thinking_delta" && msg.session_id === sessId && phase === 1) {
    phase = 2;
    const cRes = await fetch(host + "/api/sessions/" + sessId + "/cancel", { method: "POST" });
    const cJson = await cRes.json();
    const res1 = await turn1Promise;
    if (!cJson.cancelled || !gotTurnCancelled || !res1.cancelled || !res1.assistant_message.content.includes("[остановлено")) {
      console.error("Cancel assertions failed", { cJson, gotTurnCancelled, res1 });
      process.exit(1);
    }
    // Phase 3: test steering (start slow turn2, then interrupt with turn3)
    phase = 3;
    turn2Promise = fetch(host + "/api/sessions/" + sessId + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content: longPrompt, model: "fake-default" }),
    }).then((r) => r.json());
  } else if (msg.type === "thinking_delta" && msg.session_id === sessId && phase === 3) {
    phase = 4;
    turn3Promise = fetch(host + "/api/sessions/" + sessId + "/messages", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ content: "steer now", model: "fake-default" }),
    }).then((r) => r.json());
    const [res2, res3] = await Promise.all([turn2Promise, turn3Promise]);
    const listed = await (await fetch(host + "/api/sessions/" + sessId + "/messages")).json();
    clearTimeout(timer);
    ws.close();
    if (!res2.cancelled || res3.cancelled || !res3.assistant_message.content.includes("steer now")) {
      console.error("Steering assertions failed", { res2, res3 });
      process.exit(1);
    }
    // Steering must extend the branch of the turn it interrupted, not fork it:
    // the agent turns would otherwise drop out of the active history.
    if (res3.user_message.parent_id !== res2.assistant_message.id) {
      console.error("Steer forked the branch", {
        userParent: res3.user_message.parent_id,
        assistant: res2.assistant_message.id,
      });
      process.exit(1);
    }
    const contents = listed.messages.map((m) => m.content).join("\n");
    if (!gotSteerCreated || !contents.includes("steer now")) {
      console.error("Steer message missing from history", { gotSteerCreated, contents });
      process.exit(1);
    }
    // A steered-away reply stops at its partial output: the steering message
    // right after it already says why, so it carries no "[остановлено]" marker.
    if (res2.assistant_message.content.includes("[остановлено")) {
      console.error("Steer left a cancel marker", res2.assistant_message.content);
      process.exit(1);
    }
    // The interrupted reply stays above the steering message in the branch, so
    // its thinking block renders before the message that interrupted it.
    const order = listed.messages.map((m) => m.id);
    if (order.indexOf(res2.assistant_message.id) > order.indexOf(res3.user_message.id)) {
      console.error("Steer message came before the reply it interrupted", order);
      process.exit(1);
    }
    console.log("Turn cancel + on-the-fly steering ok");
    process.exit(0);
  }
};
' "$HOST" "$WS_URL"

echo "Verifying auto-compaction threshold + context_compacted WS event..."
AUTO_TMPDB="$(mktemp -t cathedral-autocompact-XXXXXX.db)"
AUTO_LOGFILE="$(mktemp -t cathedral-autocompact-XXXXXX.log)"
AUTO_TMPHOME="$(mktemp -d -t cathedral-autocompact-home-XXXXXX)"
HOME="$AUTO_TMPHOME" \
CATHEDRAL_DB="$AUTO_TMPDB" \
CATHEDRAL_PORT="0" \
CATHEDRAL_FAKE_LLM="1" \
CATHEDRAL_CONTEXT_LIMIT="2200" \
CATHEDRAL_AUTOCOMPACT_RATIO="0.5" \
CATHEDRAL_COMPACT_KEEP_MESSAGES="2" \
CATHEDRAL_COMPACTION_RESERVE="256" \
CATHEDRAL_PROJECT_INSTRUCTIONS="0" \
CATHEDRAL_STATIC_DIR="packages/ui/dist" \
CATHEDRAL_WORKSPACE="." \
  "$BIN" >"$AUTO_LOGFILE" 2>&1 &
AUTO_PID=$!

AUTO_HOST=""
for _ in $(seq 1 50); do
  if grep -q "^CATHEDRAL_LISTEN=" "$AUTO_LOGFILE" 2>/dev/null; then
    AUTO_HOST="$(grep "^CATHEDRAL_LISTEN=" "$AUTO_LOGFILE" | head -n1 | cut -d= -f2)"
    break
  fi
  sleep 0.1
done

if [ -z "$AUTO_HOST" ]; then
  echo "Auto-compaction daemon failed to start:" >&2
  cat "$AUTO_LOGFILE" >&2
  exit 1
fi

node -e '
const host = process.argv[1];
const ws = new WebSocket(host.replace("http:", "ws:") + "/ws");
let compacted = null;
let started = false;

const timer = setTimeout(() => {
  console.error("Auto-compaction smoke timeout", { compacted, started });
  process.exit(1);
}, 8000);

async function post(path, body) {
  const res = await fetch(host + path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(path + " -> " + res.status + " " + (await res.text()));
  return res.json();
}

ws.onmessage = async (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.type === "context_compacted") {
    compacted = msg;
    return;
  }
  if (msg.type !== "connected" || started) return;
  started = true;
  try {
    await post("/api/settings/default-model", { provider: "fake", model: "fake-default" });
    const sess = await post("/api/sessions", { title: "Auto Compact" });
    for (let i = 1; i <= 3; i++) {
      await post("/api/sessions/" + sess.id + "/messages", {
        content: "auto compact message number " + i,
        model: "fake-default",
      });
    }
    await new Promise((resolve) => setTimeout(resolve, 150));
    const ctx = await (await fetch(host + "/api/sessions/" + sess.id + "/context")).json();
    const list = await (await fetch(host + "/api/sessions/" + sess.id + "/messages")).json();
    const summaryInFeed = (list.messages || []).find((m) => (m.model || "").startsWith("compactor"));
    const ok =
      compacted &&
      compacted.auto === true &&
      compacted.compacted_count === 2 &&
      (compacted.summary || "").includes("Сжатие") &&
      !summaryInFeed &&
      (list.messages || []).length === 6 &&
      ctx.node_count === 5 &&
      ctx.branch_messages === 6 &&
      ctx.compacted_count === 2 &&
      ctx.summary_tokens > 0 &&
      ctx.measured_tokens > 0 &&
      ctx.limit_tokens === 2200;
    if (!ok) {
      console.error("Auto-compaction assertions failed", { compacted, ctx, messages: list.messages });
      process.exit(1);
    }
    clearTimeout(timer);
    ws.close();
    console.log("Auto-compaction ok: compacted " + compacted.compacted_count + " prefix messages, feed intact, context nodes=" + ctx.node_count + ", measured=" + ctx.measured_tokens);
    process.exit(0);
  } catch (err) {
    console.error("Auto-compaction smoke error", err);
    process.exit(1);
  }
};
' "$AUTO_HOST"

kill "$AUTO_PID" 2>/dev/null || true
wait "$AUTO_PID" 2>/dev/null || true
AUTO_PID=""
rm -rf "$AUTO_TMPHOME"

echo "Verifying incremental compaction continuation and feed preservation..."
node -e '
const { spawn } = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");

const bin = process.argv[1];
const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cathedral-continuation-"));

function start() {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, [], {
      env: {
        ...process.env,
        CATHEDRAL_DB: path.join(dir, "test.db"),
        CATHEDRAL_PORT: "0",
        CATHEDRAL_FAKE_LLM: "1",
        CATHEDRAL_AUTOCOMPACT_ENABLED: "0",
        CATHEDRAL_COMPACT_KEEP_MESSAGES: "2",
        CATHEDRAL_STATIC_DIR: "packages/ui/dist",
        CATHEDRAL_WORKSPACE: ".",
      },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let buf = "";
    const timer = setTimeout(() => {
      child.kill("SIGTERM");
      reject(new Error("daemon start timeout: " + buf));
    }, 8000);
    child.stdout.on("data", (chunk) => {
      buf += chunk.toString();
      const m = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (m) {
        clearTimeout(timer);
        resolve({ child, host: m[1] });
      }
    });
    child.stderr.on("data", (chunk) => { buf += chunk.toString(); });
  });
}

function stop(child) {
  return new Promise((resolve) => {
    let done = false;
    const finish = () => { if (!done) { done = true; resolve(); } };
    child.on("exit", finish);
    child.kill("SIGTERM");
    setTimeout(() => { try { child.kill("SIGKILL"); } catch {} finish(); }, 3000);
  });
}

(async () => {
  let daemon = null;
  try {
    daemon = await start();
    const post = async (p, body) => {
      const res = await fetch(daemon.host + p, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!res.ok) throw new Error(p + " -> " + res.status + " " + (await res.text()));
      return res.json();
    };
    const get = async (p) => {
      const res = await fetch(daemon.host + p);
      if (!res.ok) throw new Error(p + " -> " + res.status);
      return res.json();
    };
    const waitCtx = async (sessionId, done) => {
      for (let i = 0; i < 100; i++) {
        const ctx = await get("/api/sessions/" + sessionId + "/context");
        if (done(ctx)) return ctx;
        await new Promise((resolve) => setTimeout(resolve, 50));
      }
      throw new Error("compaction did not finish in time");
    };
    await post("/api/settings/default-model", { provider: "fake", model: "fake-default" });
    const sess = await post("/api/sessions", { title: "Incremental Compaction" });
    const events = [];
    const ws = new WebSocket(daemon.host.replace("http:", "ws:") + "/ws");
    ws.onmessage = (event) => {
      try { events.push(JSON.parse(event.data)); } catch {}
    };
    await new Promise((resolve) => { ws.onopen = resolve; });
    const waitEvent = async (type, sessionId) => {
      for (let i = 0; i < 100; i++) {
        if (events.some((event) => event.type === type && event.session_id === sessionId)) return;
        await new Promise((resolve) => setTimeout(resolve, 50));
      }
      throw new Error("missing WS event " + type);
    };
    const longText = (i) => "turn " + i + " " + "длинный текст для сжатия ".repeat(12);
    for (let i = 1; i <= 4; i++) {
      await post("/api/sessions/" + sess.id + "/messages", { content: longText(i), model: "fake-default" });
    }
    const first = await post("/api/sessions/" + sess.id + "/compact", {});
    const ctx1 = await waitCtx(sess.id, (ctx) => ctx.compacted_count === 6);
    await waitEvent("context_compact_started", sess.id);
    await waitEvent("context_compacted", sess.id);
    if (first.status !== "started" || ctx1.branch_messages !== 8 || ctx1.compacted_count !== 6 || ctx1.node_count !== 3) {
      throw new Error("first compaction failed: " + JSON.stringify({ first, ctx1 }));
    }
    for (let i = 5; i <= 6; i++) {
      await post("/api/sessions/" + sess.id + "/messages", { content: longText(i), model: "fake-default" });
    }
    const second = await post("/api/sessions/" + sess.id + "/compact", {});
    const list = await get("/api/sessions/" + sess.id + "/messages");
    const ctx2 = await waitCtx(
      sess.id,
      (ctx) => ctx.compacted_count === 10 && (ctx.summary || "").includes("Прежняя сводка"),
    );
    const ok =
      second.status === "started" &&
      list.messages.length === 12 &&
      !list.messages.some((m) => (m.model || "").startsWith("compactor")) &&
      ctx2.branch_messages === 12 &&
      ctx2.compacted_count === 10 &&
      ctx2.node_count === 3 &&
      ctx2.summary_tokens > 0;
    if (!ok) {
      throw new Error("continuation failed: " + JSON.stringify({ second, count: list.messages.length, ctx2 }));
    }
    ws.close();
    console.log("Incremental compaction ok: first covers 6, second continues to 10, 12 feed messages intact, WS started/compacted events seen");
    await stop(daemon.child);
    daemon = null;
    process.exit(0);
  } catch (err) {
    if (daemon) await stop(daemon.child);
    console.error("Incremental compaction error", err);
    process.exit(1);
  } finally {
    try { fs.rmSync(dir, { recursive: true, force: true }); } catch {}
  }
})();
' "$BIN"

echo "Verifying compaction settings persist across daemon restart..."
node -e '
const { spawn } = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");

const bin = process.argv[1];
const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cathedral-persist-"));
const db = path.join(dir, "test.db");

function start() {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, [], {
      env: {
        ...process.env,
        CATHEDRAL_DB: db,
        CATHEDRAL_PORT: "0",
        CATHEDRAL_FAKE_LLM: "1",
        CATHEDRAL_STATIC_DIR: "packages/ui/dist",
        CATHEDRAL_WORKSPACE: ".",
      },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let buf = "";
    const timer = setTimeout(() => {
      child.kill("SIGTERM");
      reject(new Error("daemon start timeout: " + buf));
    }, 8000);
    child.stdout.on("data", (chunk) => {
      buf += chunk.toString();
      const m = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (m) {
        clearTimeout(timer);
        resolve({ child, host: m[1] });
      }
    });
    child.stderr.on("data", (chunk) => { buf += chunk.toString(); });
  });
}

function stop(child) {
  return new Promise((resolve) => {
    let done = false;
    const finish = () => { if (!done) { done = true; resolve(); } };
    child.on("exit", finish);
    child.kill("SIGTERM");
    setTimeout(() => {
      try { child.kill("SIGKILL"); } catch {}
      finish();
    }, 3000);
  });
}

(async () => {
  try {
    const a = await start();
    const saved = await (await fetch(a.host + "/api/context/config", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ limit_tokens: 32000, autocompact_ratio: 0.55, autocompact_enabled: false, keep_recent_messages: 4, reserve_tokens: 512 }),
    })).json();
    if (saved.limit_tokens !== 32000 || Math.abs(saved.autocompact_ratio - 0.55) > 1e-9 || saved.autocompact_enabled !== false || saved.keep_recent_messages !== 4 || saved.reserve_tokens !== 512) {
      throw new Error("save failed: " + JSON.stringify(saved));
    }
    await stop(a.child);

    const b = await start();
    const got = await (await fetch(b.host + "/api/context/config")).json();
    await stop(b.child);
    if (got.limit_tokens !== 32000 || Math.abs(got.autocompact_ratio - 0.55) > 1e-9 || got.autocompact_enabled !== false || got.keep_recent_messages !== 4 || got.reserve_tokens !== 512) {
      throw new Error("persistence failed: " + JSON.stringify(got));
    }
    console.log("Compaction settings persisted across restart ok:", JSON.stringify(got));
    process.exit(0);
  } catch (err) {
    console.error("Compaction settings persistence error", err);
    process.exit(1);
  } finally {
    try { fs.rmSync(dir, { recursive: true, force: true }); } catch {}
  }
})();
' "$BIN"
