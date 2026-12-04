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

cleanup() {
  if [ -n "$SERVER_PID" ]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  rm -f "$TMPDB" "$TMPDB-wal" "$TMPDB-shm" "$LOGFILE"
}
trap cleanup EXIT

CATHEDRAL_DB="$TMPDB" \
CATHEDRAL_PORT="0" \
CATHEDRAL_FAKE_LLM="1" \
CATHEDRAL_STATIC_DIR="packages/ui/dist" \
CATHEDRAL_WORKSPACE="." \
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

function writeSSE(res, obj) {
  res.write("data: " + JSON.stringify(obj) + "\n\n");
}

const mockServer = http.createServer((req, res) => {
  if (req.method === "POST" && req.url === "/v1/chat/completions") {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const payload = JSON.parse(body);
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
      const assistantWithTools = msgs.find((m) => m.role === "assistant" && Array.isArray(m.tool_calls) && m.tool_calls.length === 2);
      const readRes = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_read_1");
      const shRes = msgs.find((m) => m.role === "tool" && m.tool_call_id === "call_sh_2");
      if (!assistantWithTools || !readRes?.content?.includes("check-flick") || !shRes?.content?.includes("agent-loop-ok")) {
        writeSSE(res, { choices: [{ delta: { content: "BAD_TOOL_RESULTS:" + JSON.stringify(msgs) } }] });
        res.end("data: [DONE]\n\n");
        return;
      }
      writeSSE(res, { choices: [{ delta: { content: "Verified justfile " } }] });
      writeSSE(res, { choices: [{ delta: { content: "and shell: agent-loop-ok" } }] });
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
      let approved = false;

      ws.onmessage = async (ev) => {
        const msg = JSON.parse(ev.data);
        if (msg.type === "tool_started") {
          started.push(msg.call_id || msg.tool);
        } else if (msg.type === "tool_finished") {
          finished.push(msg.call_id || msg.tool);
        } else if (msg.type === "approval_requested" && msg.approval) {
          approved = true;
          await fetch(host + "/api/approvals/" + msg.approval.id, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ allow: true }),
          });
        } else if (msg.type === "connected") {
          const sRes = await fetch(host + "/api/sessions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: "OpenAI Tool Loop" }),
          });
          const sess = await sRes.json();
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

          clearTimeout(timer);
          ws.close();

          const ok =
            stepCount === 2 &&
            approved &&
            started.includes("call_read_1") &&
            started.includes("call_sh_2") &&
            finished.includes("call_read_1") &&
            finished.includes("call_sh_2") &&
            turn.assistant_message.content.includes("Verified justfile and shell: agent-loop-ok") &&
            turn.assistant_message.thinking.includes("Inspecting workspace via tools.") &&
            Array.isArray(savedAssistant?.tool_calls) &&
            savedAssistant.tool_calls.length === 2 &&
            savedAssistant.tool_calls.every((t) => t.status === "ok");

          if (!ok) {
            console.error("OpenAI-compat tool loop assertions failed", { stepCount, approved, started, finished, turn, savedAssistant });
            cleanup();
            process.exit(1);
          }
          console.log("OpenAI-compat SSE tool_call <-> tool_result loop ok (2 steps, 2 tools, approval gate, persisted tool_calls)");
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
    clearTimeout(timer);
    ws.close();
    if (!res2.cancelled || res3.cancelled || !res3.assistant_message.content.includes("steer now")) {
      console.error("Steering assertions failed", { res2, res3 });
      process.exit(1);
    }
    console.log("Turn cancel + on-the-fly steering ok");
    process.exit(0);
  }
};
' "$HOST" "$WS_URL"
