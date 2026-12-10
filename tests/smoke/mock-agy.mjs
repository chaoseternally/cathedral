#!/usr/bin/env node
// Minimal ACP agent used by smoke tests. It records every prompt and answers
// enough of the protocol for Cathedral's ACP providers (agy-acp, codex-acp, opencode-acp).
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';

const rawAgentName = path.basename(process.argv[1] || 'agy');
const agentName = rawAgentName === 'opencode2' ? 'opencode' : rawAgentName;
const usesConfigModel = agentName === 'codex-acp' || agentName === 'opencode';
const logPath = process.env.MOCK_ACP_LOG || '';
let counter = 0;
let currentSession = '';
let sessionCwd = '';
let currentModel = usesConfigModel ? `${agentName}-default` : 'test-model';
let currentThought = 'high';

function send(payload) {
  process.stdout.write(JSON.stringify(payload) + '\n');
}

function respond(id, result) {
  send({ jsonrpc: '2.0', id, result });
}

function notify(sessionId, update) {
  send({ jsonrpc: '2.0', method: 'session/update', params: { sessionId, update } });
}

// Agents like agy acp announce the model window with a usage_update right
// after session/new or a model/thinking config switch, before any prompt.
function announceUsage(size) {
  send({
    jsonrpc: '2.0',
    method: 'session/update',
    params: { sessionId: currentSession, update: { sessionUpdate: 'usage_update', used: 0, size } },
  });
}

function modelWindow() {
  return usesConfigModel ? 1000000 : 100000;
}

function logPrompt(blocks) {
  if (!logPath) return;
  const prompt = blocks?.[0]?.text || '';
  fs.appendFileSync(
    logPath,
    JSON.stringify({
      agent: agentName,
      pid: process.pid,
      cwd: process.cwd(),
      sessionCwd,
      sessionId: currentSession,
      model: currentModel,
      thought: currentThought,
      prompt,
      blocks,
    }) + '\n',
  );
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
for await (const raw of rl) {
  const line = raw.trim();
  if (!line) continue;
  let msg;
  try {
    msg = JSON.parse(line);
  } catch {
    continue;
  }
  const method = msg.method || '';
  if (method === 'initialize') {
    respond(msg.id, {
      protocolVersion: 1,
      agentCapabilities: { loadSession: false, promptCapabilities: { image: true } },
      authMethods: [],
    });
  } else if (method === 'session/new') {
    currentSession = `${agentName}-${process.pid}-${++counter}`;
    sessionCwd = msg.params?.cwd || '';
    currentModel = usesConfigModel ? `${agentName}-default` : 'test-model';
    if (usesConfigModel) {
      respond(msg.id, {
        sessionId: currentSession,
        configOptions: [
          {
            id: 'model',
            name: 'Model',
            category: 'model',
            type: 'select',
            currentValue: currentModel,
            options: [
              { value: `${agentName}-default`, name: `${agentName} Default` },
              { value: `${agentName}-pro`, name: `${agentName} Pro` },
            ],
          },
          {
            id: 'effort',
            name: 'Effort',
            category: 'thought_level',
            type: 'select',
            currentValue: currentThought,
            options: [
              { value: 'low', name: 'Low' },
              { value: 'high', name: 'High' },
            ],
          },
        ],
      });
    } else {
      respond(msg.id, {
        sessionId: currentSession,
        models: {
          currentModelId: currentModel,
          availableModels: [
            {
              modelId: 'test-model',
              name: 'Test ACP',
              contextWindow: 100000,
              thinkingModes: ['low', 'high'],
              defaultThinking: 'high',
            },
          ],
        },
        configOptions: [
          {
            id: 'thought_level',
            name: 'Thinking Level',
            category: 'thought_level',
            type: 'select',
            currentValue: currentThought,
            options: [
              { value: 'low', name: 'Low' },
              { value: 'high', name: 'High' },
            ],
          },
        ],
      });
    }
    announceUsage(modelWindow());
  } else if (method === 'session/set_model') {
    currentModel = msg.params?.modelId || currentModel;
    respond(msg.id, { models: { currentModelId: currentModel } });
    announceUsage(modelWindow());
  } else if (method === 'session/set_config_option') {
    if (msg.params?.configId === 'model') currentModel = msg.params?.value || currentModel;
    if (msg.params?.configId === 'thought_level' || msg.params?.configId === 'effort') {
      currentThought = msg.params?.value || currentThought;
    }
    respond(msg.id, { configOptions: [] });
    announceUsage(modelWindow());
  } else if (method === 'session/prompt') {
    const blocks = msg.params?.prompt || [];
    const prompt = blocks[0]?.text || '';
    logPrompt(blocks);
    if (prompt.trimEnd().endsWith('background subagent run')) {
      // A background subagent: the tool call answers with a running receipt,
      // the parent ends its step, then the child reports and the parent
      // continues without a new session/prompt.
      const child = `ses_child_${process.pid}`;
      notify(currentSession, {
        sessionUpdate: 'tool_call',
        toolCallId: 'bg_1',
        kind: 'agent',
        title: 'bg scout',
        status: 'in_progress',
        rawInput: { agent: 'explore', description: 'bg scout', prompt: 'look around', background: true },
      });
      notify(currentSession, {
        sessionUpdate: 'tool_call_update',
        toolCallId: 'bg_1',
        status: 'completed',
        content: [
          { type: 'content', content: { type: 'text', text: JSON.stringify({ sessionID: child, status: 'running' }) } },
        ],
      });
      notify(currentSession, {
        sessionUpdate: 'agent_message_chunk',
        content: { type: 'text', text: 'holding for background' },
      });
      respond(msg.id, { stopReason: 'end_turn', usage: { inputTokens: 5, outputTokens: 2 } });
      setTimeout(
        () =>
          notify(child, {
            sessionUpdate: 'agent_message_chunk',
            _meta: { 'opencode/child-session': { id: child, title: 'bg scout' } },
            content: { type: 'text', text: ' child says hi' },
          }),
        100,
      );
      setTimeout(
        () =>
          notify(currentSession, {
            sessionUpdate: 'agent_message_chunk',
            content: { type: 'text', text: `<subagent sessionID="${child}" state="completed">` },
          }),
        250,
      );
      setTimeout(
        () =>
          notify(currentSession, {
            sessionUpdate: 'agent_message_chunk',
            content: { type: 'text', text: ' parent continuation' },
          }),
        350,
      );
      continue;
    }
    if (prompt.includes('with-tools')) {
      send({
        jsonrpc: '2.0',
        method: 'session/update',
        params: {
          sessionId: currentSession,
          update: {
            sessionUpdate: 'agent_thought_chunk',
            content: { type: 'text', text: 'checking workspace' },
          },
        },
      });
      send({
        jsonrpc: '2.0',
        method: 'session/update',
        params: {
          sessionId: currentSession,
          update: {
            sessionUpdate: 'tool_call',
            toolCallId: 'tc_1',
            kind: 'read',
            title: 'Read README.md',
            status: 'in_progress',
            rawInput: { path: 'README.md' },
          },
        },
      });
      send({
        jsonrpc: '2.0',
        method: 'session/update',
        params: {
          sessionId: currentSession,
          update: {
            sessionUpdate: 'tool_call_update',
            toolCallId: 'tc_1',
            status: 'completed',
            content: [{ type: 'content', content: { type: 'text', text: 'hello from readme' } }],
          },
        },
      });
      send({
        jsonrpc: '2.0',
        method: 'session/update',
        params: {
          sessionId: currentSession,
          update: {
            sessionUpdate: 'usage_update',
            used: 4200,
            size: 1000000,
          },
        },
      });
    }
    send({
      jsonrpc: '2.0',
      method: 'session/update',
      params: {
        sessionId: currentSession,
        update: {
          sessionUpdate: 'agent_message_chunk',
          content: { type: 'text', text: `${agentName} ACP response` },
        },
      },
    });
    respond(msg.id, {
      stopReason: 'end_turn',
      usage: { inputTokens: Math.max(1, Math.ceil(prompt.length / 4)), outputTokens: 3 },
    });
  } else if (method === 'session/cancel') {
    respond(msg.id, {});
  } else if (msg.id !== undefined && msg.id !== null) {
    send({ jsonrpc: '2.0', id: msg.id, error: { code: -32601, message: 'method not supported: ' + method } });
  }
}
