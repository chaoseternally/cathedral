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

export interface ToolCallLog {
  call_id?: string;
  tool: string;
  detail: string;
  arguments?: string;
  status: 'running' | 'ok' | 'error' | string;
  output?: string;
}

export interface MessageNode {
  id: string;
  session_id: string;
  parent_id: string;
  author: string;
  model: string;
  thinking?: string;
  content: string;
  tool_calls?: ToolCallLog[];
  created_at: string;
}

export interface StreamState {
  active: boolean;
  model: string;
  thinking: string;
  content: string;
  tools?: ToolCallLog[];
}

export interface ProviderStatus {
  id: string;
  name: string;
  subtitle?: string;
  configured: boolean;
  source?: 'env' | 'vault' | 'cli' | 'sandbox' | 'none';
  masked_hint?: string;
  base_url?: string;
}

export interface ModelInfo {
  id: string;
  name: string;
  provider: string;
}

export interface GitChange {
  status: string;
  path: string;
}

export interface PendingApproval {
  id: string;
  session_id: string;
  tool: string;
  effect: string;
  detail: string;
  created_at: string;
}

export interface ContextInfo {
  session_id: string;
  active_head_id: string;
  node_count: number;
  system_tokens: number;
  tools_tokens: number;
  history_tokens: number;
  total_tokens: number;
  limit_tokens: number;
}

export interface SkillMeta {
  name: string;
  description: string;
  path: string;
}

export interface McpServer {
  id: string;
  name: string;
  command: string;
  args: string[];
  url: string;
}

export interface CronJob {
  id: string;
  name: string;
  schedule: string;
  prompt: string;
  role_id: string;
  enabled: boolean;
  last_run_at: string;
  created_at: string;
}

export interface BackgroundJob {
  id: string;
  kind: string;
  title: string;
  status: string;
  session_id: string;
  output: string;
  created_at: string;
  updated_at: string;
}

export interface WsEvent {
  type: 'connected' | 'thinking_delta' | 'token_delta' | 'turn_done' | 'turn_cancelled' | 'approval_requested' | 'approval_resolved' | 'tool_started' | 'tool_finished' | 'job_updated';
  session_id?: string;
  message_id?: string;
  delta?: string;
  model?: string;
  message?: MessageNode;
  cancelled?: boolean;
  approval?: PendingApproval;
  id?: string;
  allow?: boolean;
  job?: BackgroundJob;
  call_id?: string;
  tool?: string;
  detail?: string;
  status?: string;
  output?: string;
}
