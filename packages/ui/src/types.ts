// Wire contract types mirroring packages/contract/src/Cathedral/Contract.fl

export type ProviderKind = 'opencode-go' | 'openai-codex' | 'agy-acp' | 'fake';

export interface Role {
  id: string;
  name: string;
  provider: string;
  model: string;
  system_prompt: string;
}

export interface Session {
  id: string;
  workspace: string;
  title: string;
  role_snapshot: Role | null;
  active_head_id: string;
  created_at: string;
}

export interface MessageNode {
  id: string;
  session_id: string;
  parent_id: string;
  author: string;
  model: string;
  content: string;
  created_at: string;
}

export interface ProviderStatus {
  id: string;
  name: string;
  configured: boolean;
}

export interface GitChange {
  status: string;
  path: string;
}

export interface WsEvent {
  type: 'connected' | 'token_delta' | 'turn_done';
  session_id?: string;
  message_id?: string;
  delta?: string;
  model?: string;
  message?: MessageNode;
}
