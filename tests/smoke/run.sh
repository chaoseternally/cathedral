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
