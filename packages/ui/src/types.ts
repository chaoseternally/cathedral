// Wire contract types mirroring packages/contract/src/Cathedral/Contract.fl

import type {
  Approval,
  AttachmentKind,
  ContextRefKind,
  ContextRefStatus,
  EffectKind,
  MessageContextSnapshot,
  PermissionLevel,
  PolicyProfile,
  ReferenceSnapshot,
  SkillDetail,
  SkillSnapshot,
  SkillSource,
  SkillSummary,
} from '../.flick/contract/Cathedral/Contract.js';
export type {
  AttachmentKind,
  ContextRefKind,
  ContextRefStatus,
  EffectKind,
  MessageContextSnapshot,
  PermissionLevel,
  PolicyProfile,
  ReferenceSnapshot,
  SkillDetail,
  SkillSnapshot,
  SkillSource,
};

/**
 * One `@` reference as the composer sends it. The daemon resolves the target
 * server-side, so the UI never sends file or session content itself.
 */
export interface ContextRefPayload {
  kind: ContextRefKind;
  target: string;
}

export type ProviderKind = 'opencode-go' | 'openai-codex' | 'agy-acp' | 'codex-acp' | 'opencode-acp' | 'fake' | (string & {});

export interface RoleOverride {
  effect: string;
  level: string;
}

export interface Role {
  id: string;
  name: string;
  provider: string;
  model: string;
  thinking?: string;
  policy_overrides: RoleOverride[];
  /** Role specialization text (layer 2 of the assembled prompt, after the Cathedral base prompt). */
  prompt?: string;
}

export type SubagentStatus = 'queued' | 'running' | 'done' | 'failed' | 'cancelled';

export interface SubagentTask {
  id: string;
  session_id: string;
  role_snapshot: Role;
  prompt: string;
  status: SubagentStatus;
  result_text: string;
  error_text: string;
  created_at: string;
  started_at: string;
  finished_at: string;
}

/** One tool call of an ACP child session, as reported in its snapshots. */
export interface AcpChildTool {
  call_id: string;
  title: string;
  status: string;
}

/** One capped event-log entry of an ACP child session (tool/status/error). */
export interface AcpChildEvent {
  kind: string;
  /** Reloaded snapshots spell the Flick schema field `event_kind` (`kind` is a Flick keyword). */
  event_kind?: string;
  title: string;
  status: string;
  at: string;
}

/**
 * Live snapshot of one ACP child session. The daemon pushes upserts by `id`
 * within the parent session; ended snapshots keep `ended_at` set.
 */
export interface AcpChildSnapshot {
  id: string;
  parent_session_id: string;
  call_id: string;
  title: string;
  agent: string;
  prompt: string;
  status: 'running' | 'completed' | 'failed' | 'cancelled' | 'interrupted';
  text: string;
  thinking: string;
  tools: AcpChildTool[];
  /** Capped child event log; absent on legacy snapshots (synthesized from tools). */
  events?: AcpChildEvent[];
  used_tokens: number;
  context_size: number;
  started_at: string;
  ended_at: string;
}

/** One slash command the ACP agent itself advertised for a session. */
export interface AcpAvailableCommand {
  name: string;
  description: string;
  input_hint?: string;
}

export interface AcpModeInfo {
  id: string;
  name: string;
  description?: string;
}

export interface AcpConfigEntry {
  value: string;
  name: string;
  group?: string;
  options?: AcpConfigEntry[];
}

export interface AcpConfigOption {
  id: string;
  name: string;
  category?: string;
  type?: string;
  currentValue?: unknown;
  options?: AcpConfigEntry[];
}

export interface AcpPlanEntry {
  content: string;
  priority?: string;
  status: 'pending' | 'in_progress' | 'completed' | string;
}

export interface AcpElicitation {
  id: string;
  session_id: string;
  message: string;
  mode?: 'form' | 'url' | string;
  url?: string;
  requested_schema?: Record<string, unknown>;
  created_at: string;
}

export interface AcpControlsSnapshot {
  modes: AcpModeInfo[];
  current_mode_id: string;
  config_options: AcpConfigOption[];
  commands: AcpAvailableCommand[];
  plan: AcpPlanEntry[];
  elicitations: AcpElicitation[];
}

export interface ThinkingChoice {
  model: string;
  mode: string;
}

export interface Session {
  id: string;
  workspace: string;
  title: string;
  provider: string;
  model: string;
  thinking_by_model: ThinkingChoice[];
  active_head_id: string;
  created_at: string;
  /** Git worktree isolation; empty strings for ordinary chats. When set, `workspace` is the worktree dir. */
  worktree_path?: string;
  worktree_branch?: string;
  base_branch?: string;
  source_workspace?: string;
  role_snapshot?: Role | null;
}

/** GET /api/sessions/:id/worktree/status */
export interface WorktreeStatus {
  enabled: boolean;
  worktree_path: string;
  worktree_branch: string;
  base_branch: string;
  source_workspace: string;
  dirty_files: number;
  dirty_file_paths: string[];
  ahead_commits: number;
  conflicts_hint?: string | null;
}

/** Result (also the structured 409 body) of worktree merge/discard. */
export interface WorktreeActionResult {
  ok: boolean;
  message: string;
  dirty: boolean;
  dirty_files: number;
  ahead_commits: number;
  source_dirty_files: number;
  conflict_files: string[];
  conflicts_hint?: string | null;
  requires_force: boolean;
}

/** GET /api/projects/:id/plugins/cathedral-git/api/git/branches */
export interface WorktreeBranches {
  branches: string[];
  current: string;
}

export interface ToolCallLog {
  call_id?: string;
  tool: string;
  detail: string;
  arguments?: string;
  status: 'queued' | 'running' | 'ok' | 'error' | 'denied' | 'cancelled' | string;
  output?: string;
  duration_ms?: number;
  /**
   * Persisted snapshot of the ACP child session this call launched
   * (subagent calls only). Reloading the chat rebuilds child cards from
   * these; absent/null on every other call.
   */
  child?: AcpChildSnapshot | null;
}

export interface Attachment {
  id: string;
  session_id: string;
  name: string;
  mime: string;
  size: number;
  width: number;
  height: number;
  has_thumbnail: boolean;
  created_at: string;
  /** `image` for vision parts, `text` for a large paste stored as a file. */
  attachment_kind?: AttachmentKind;
  /** Lines of stored text; 0 for images. */
  line_count?: number;
}

export interface MessagePart {
  part_type: 'thinking' | 'text' | 'tools' | string;
  text: string;
  tool_calls: ToolCallLog[];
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
  attachments?: Attachment[];
  /** Snapshotted skills of a user turn; absent on plain, assistant and error rows. */
  context?: MessageContextSnapshot | null;
  parts?: MessagePart[];
  created_at: string;
  /** Time from request start to the first streamed token, when the daemon measured it. */
  ttft_ms?: number;
  /** Total provider-step time of the turn (tool execution excluded); TPS divides output_tokens by this. */
  duration_ms?: number;
  /** Tokens the provider reported generating for this turn (0 when unreported). */
  output_tokens?: number;
  /**
   * Turn lifecycle: `done` for settled messages, `interrupted` when crash
   * recovery settled a checkpointed draft after a restart, plus `cancelled`
   * and `error`. Absent on rows written before the field existed.
   */
  status?: 'streaming' | 'done' | 'interrupted' | 'cancelled' | 'error' | string;
}

/**
 * One file checkpoint of a session (wire shape of `GET .../checkpoints`):
 * a hidden git tree taken before a user turn (`pre_turn`) or right before a
 * file rewind (`safety`). `git_available` is false outside a git workspace,
 * where the UI hides every rewind affordance.
 */
export interface SessionCheckpoint {
  id: string;
  session_id: string;
  message_id: string;
  tree_sha: string;
  ref_name: string;
  kind: 'pre_turn' | 'safety' | string;
  created_at: string;
  git_available: boolean;
}

/** One file a file-rewind would touch, seen from the rewind's side. */
export interface CheckpointPreviewFile {
  path: string;
  status: 'modified' | 'added' | 'deleted' | string;
  additions: number;
  deletions: number;
}

/** What a rewind preview computed, without touching disk or the chat head. */
export interface CheckpointPreview {
  checkpoint_id: string;
  message_id: string;
  git_available: boolean;
  files: CheckpointPreviewFile[];
  additions: number;
  deletions: number;
}

export type RewindMode = 'both' | 'chat' | 'files';

/** The answer of `POST .../rewind`; absent optionals ride as null. */
export interface CheckpointRewindResult {
  safety_checkpoint_id?: string | null;
  restored_prompt?: string | null;
  active_head_id: string;
  files_changed: number;
}

/** One browser-side image draft; bytes stay local until the user sends. */
export interface ImageDraft {
  key: string;
  file: File;
  previewUrl: string;
  name: string;
  mime: string;
  size: number;
  width: number;
  height: number;
  attachmentId?: string;
  error?: string;
}

/**
 * One browser-side text attachment (a converted large paste). The text stays in
 * memory until the user sends; `attachmentId` appears after the upload.
 */
export interface TextDraft {
  key: string;
  name: string;
  mime: string;
  content: string;
  bytes: number;
  lines: number;
  attachmentId?: string;
  error?: string;
}

export interface UploadProgress {
  done: number;
  total: number;
  failed: number;
}

export interface StreamState {
  active: boolean;
  model: string;
  thinking: string;
  content: string;
  tools?: ToolCallLog[];
  parts?: MessagePart[];
  /** Epoch ms when the UI dispatched the turn; the floor for live TTFT. */
  started_at?: number;
  /** Epoch ms of the first streamed delta of this turn. */
  first_token_at?: number;
  /** Provider-measured TTFT of the current step, once a delta carried it. */
  ttft_ms?: number;
  /** Characters of tool-call arguments generated so far; feeds the live TPS estimate, never rendered. */
  tool_args_chars?: number;
}

export type AcpAuthState = 'unknown' | 'ok' | 'auth_required' | 'unavailable';

export interface AcpAuthInfo {
  provider: string;
  auth_state: AcpAuthState;
  auth_hint: string;
  checked_at: number;
}

export interface AcpLaunchData {
  provider: string;
  command: string;
  args_text: string;
  env_text: string;
}

export interface AcpLaunchRequest {
  provider: string;
  command: string;
  args_text: string;
  env_text: string;
}

export interface ProviderStatus {
  id: string;
  name: string;
  subtitle?: string;
  configured: boolean;
  source?: 'env' | 'vault' | 'cli' | 'sandbox' | 'plugin' | 'none';
  masked_hint?: string;
  base_url?: string;
  /** ACP auth probe state (ACP rows only; other providers report 'unknown'). */
  auth_state?: AcpAuthState;
  auth_hint?: string;
  /** ACP launch overrides (ACP rows only; empty means provider default). */
  launch_command?: string;
  launch_args_text?: string;
  launch_env_text?: string;
  /** True for built-in and plugin-registered ACP providers. */
  is_acp?: boolean;
  /** Owning global or built-in plugin ID. */
  plugin_id?: string;
  /** Optional install hint supplied by an `acp_provider` plugin. */
  install_hint?: string;
}

export interface ProviderUsageWindow {
  id: string;
  label: string;
  short_label: string;
  used_percent: number;
  remaining_percent: number;
  period_seconds: number;
  resets_at: number;
  limited: boolean;
}

export interface ProviderUsageStatus {
  provider: string;
  name: string;
  status: 'ready' | 'unavailable' | 'unconfigured';
  message: string;
  checked_at: number;
  windows: ProviderUsageWindow[];
}

export interface ProvidersUsageResponse {
  providers: ProviderUsageStatus[];
}

export interface ModelInfo {
  id: string;
  name: string;
  provider: string;
  context_limit: number;
  output_limit: number;
  thinking_modes: string[];
  default_thinking?: string;
  /** true/false when the provider declares vision, absent when unknown. */
  supports_images?: boolean | null;
}

export interface GitChange {
  status: string;
  path: string;
  old_path?: string;
  untracked?: boolean;
}

export interface GitStatus {
  root: string;
  is_git: boolean;
  head: string;
  branch?: string;
  ahead?: number;
  behind?: number;
  staged: GitFileChange[];
  unstaged: GitFileChange[];
}

export interface GitBranchesResponse {
  branches: string[];
  current: string;
}

export interface GitBranchActionResponse {
  branch: string;
  current: string;
  branches: string[];
}

export interface GitCommit {
  sha: string;
  short_sha: string;
  subject: string;
  body: string;
  author: string;
  date: string;
  refs: string[];
}

export interface GitCommitsResponse {
  root: string;
  is_git: boolean;
  commits: GitCommit[];
  has_more: boolean;
}

export interface GitCommitDiffResponse {
  root: string;
  is_git: boolean;
  commit: GitCommit;
  truncated: boolean;
  files: DiffFile[];
}

export interface DiffViewState {
  collapsedFiles: Record<string, boolean>;
  viewedFiles: Record<string, boolean>;
  scrollTop: number;
  scopeFilter: 'all' | 'staged' | 'unstaged';
}

export interface DiffJumpRequest {
  path: string;
  scope: string;
  seq: number;
}

export type GitFileChange = GitChange;

export interface FileView {
  path: string;
  content: string;
  is_binary: boolean;
  size: number;
  truncated: boolean;
}

export interface DiffHunk {
  index: number;
  header: string;
  hunk_hash: string;
  lines: string[];
}

export interface DiffFile {
  path: string;
  old_path?: string;
  diff_scope: 'staged' | 'unstaged' | string;
  is_binary: boolean;
  size: number;
  truncated: boolean;
  preamble: string[];
  hunks: DiffHunk[];
}

export interface GitDiffResponse {
  root: string;
  is_git: boolean;
  diff_scope: string;
  truncated: boolean;
  files: DiffFile[];
}

export interface DiffComment {
  id: string;
  path: string;
  old_path?: string;
  scope: string;
  hunk_index: number;
  hunk_hash: string;
  hunk_header: string;
  snippet: string;
  text: string;
  created_at: number;
}

export interface TreeNode {
  name: string;
  path: string;
  kind: 'dir' | 'file' | 'symlink';
  ignored: boolean;
  has_children: boolean;
}

export type PendingApproval = Approval;

export interface ContextInfo {
  session_id: string;
  active_head_id: string;
  system_prompt: string;
  node_count: number;
  branch_messages: number;
  system_tokens: number;
  tools_tokens: number;
  summary_tokens: number;
  history_tokens: number;
  estimated_tokens: number;
  measured_tokens: number;
  measured_input_tokens: number;
  measured_output_tokens: number;
  measured_cache_read_tokens?: number;
  measured_at?: string;
  compacted_count: number;
  summary?: string;
  reserve_tokens: number;
  total_tokens: number;
  limit_tokens: number;
  limit_source: 'model' | 'settings' | 'env' | string;
  model_limit_tokens: number;
  model: string;
  provider: string;
  is_acp: boolean;
  draft_tokens: number;
  forecast_tokens: number;
  over_limit: boolean;
  available_tokens: number;
  /** Injected by the context_builder ports; absent on older daemons. */
  extra_blocks?: PluginContextBlock[];
  extra_blocks_tokens?: number;
  /** Tokens of the skills attached to the pending turn (full `SKILL.md`). */
  skills_tokens?: number;
  /** Tokens of the resolved `@` references attached to the pending turn. */
  references_tokens?: number;
  /** Tokens of the text attachments attached to the pending turn. */
  text_attachments_tokens?: number;
}

/**
 * The pending turn as the composer forecasts it before sending. Every field
 * is optional: an absent one forecasts as empty. Uploaded text attachments
 * travel by id; drafts that were never uploaded travel by byte length, so
 * forecasting a large paste never re-sends its body.
 */
export interface ContextEstimateRequest {
  provider?: string;
  model?: string;
  draft?: string;
  skills?: string[];
  references?: ContextRefPayload[];
  text_attachment_ids?: string[];
  text_attachments?: { bytes: number }[];
}

export interface CompactionConfig {
  limit_tokens: number;
  autocompact_ratio: number;
  autocompact_enabled: boolean;
  keep_recent_messages: number;
  reserve_tokens: number;
  project_instructions: boolean;
  system_prompt?: string;
  compaction_provider?: string;
  compaction_model?: string;
  compaction_thinking?: string;
  env_override: boolean;
}

/** One discovered skill; the shape is the shared contract's `SkillSummary`. */
export type SkillMeta = SkillSummary;

export type {
  HookExecutionLog,
  HookRule,
  PluginContextBlock,
  PluginInfo,
  PluginManifestUi,
  PluginPortBinding,
  PluginPortConflict,
  PluginSettingField,
  PluginSettingKind,
  PluginSettingValue,
  PluginSettingsResponse,
  PromptTemplate,
} from '../.flick/contract/Cathedral/Contract.js';
import type { PluginContextBlock, PluginInfo as ContractPluginInfo } from '../.flick/contract/Cathedral/Contract.js';

/**
 * `PluginInfo` plus the Wave-0 built-in plugin graph fields. Older
 * daemons (and the contract build before the Wave-0 contract lands) omit
 * `default_enabled` / `requires` / `dependents`; the loader normalizes
 * them defensively (see `plugins/loader.ts`). Once the contract gains
 * the fields as required, this intersection simply keeps them required.
 */
export type ExtendedPluginInfo = ContractPluginInfo & {
  default_enabled?: boolean;
  requires?: string[];
  dependents?: string[];
};

export interface McpServer {
  id: string;
  name: string;
  command: string;
  args: string[];
  url: string;
}

export type CronPermissionMode = 'read_only' | 'workspace_auto';

export interface CronJob {
  id: string;
  name: string;
  schedule: string;
  prompt: string;
  role_id: string;
  workspace: string;
  provider: string;
  model: string;
  thinking: string;
  permission_mode: CronPermissionMode;
  enabled: boolean;
  last_run_at: string;
  created_at: string;
  /** RFC3339 or "" when disabled. */
  next_run_at: string;
  last_run_status: '' | 'running' | 'done' | 'failed' | 'cancelled';
  running_run_id: string;
}

export interface CronRun {
  id: string;
  cron_id: string;
  status: 'running' | 'done' | 'failed' | 'cancelled';
  trigger: 'schedule' | 'manual';
  workspace: string;
  provider: string;
  model: string;
  thinking: string;
  permission_mode: CronPermissionMode;
  prompt: string;
  thinking_text: string;
  content: string;
  tool_calls: ToolCallLog[];
  parts: MessagePart[];
  error_text: string;
  duration_ms: number;
  input_tokens: number;
  output_tokens: number;
  started_at: string;
  finished_at: string;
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

/** One host-tracked plugin background job (`jobs/*` callbacks). */
export interface PluginJob {
  id: string;
  job_id: string;
  plugin_id: string;
  project_id: string;
  title: string;
  detail?: string;
  error?: string;
  status: 'running' | 'queued' | 'done' | 'failed' | 'cancelled' | string;
  progress: number;
  created_at: string;
  updated_at: string;
  started_at: string;
  finished_at?: string;
  duration_ms: number;
}

export type PluginAskKind = 'confirm' | 'text' | 'select';

/** One pending `ui/ask` request from a plugin, shown as a modal. */
export interface PluginAskRequest {
  ask_id: string;
  plugin_id: string;
  project_id?: string;
  title: string;
  message?: string;
  kind: PluginAskKind;
  options: string[];
  default_value?: string;
  timeout_ms?: number;
}

export interface PluginAskAnswer {
  answered: boolean;
  cancelled: boolean;
  value: string;
}

export interface PluginScopeGrant {
  id: string;
  scope_id: string;
  kind:
    | 'private_fs'
    | 'project_fs'
    | 'shell'
    | 'net'
    | 'mcp'
    | 'skills'
    | 'sessions'
    | 'subagent'
    | 'cron'
    | string;
  target: string;
  mode: string;
  config: Record<string, unknown>;
  granted_by: string;
  created_at: string;
  revoked_at?: string;
}

export interface PluginScope {
  scope_id: string;
  owner_plugin_id: string;
  label: string;
  private_root: string;
  grants_version: number;
  created_at: string;
  updated_at: string;
  revoked_at?: string;
  grants: PluginScopeGrant[];
}

export interface PluginScopeGrantInput {
  kind: string;
  target?: string;
  mode?: string;
  config?: Record<string, unknown>;
  revoke?: boolean;
}

export interface ScopeGrantRequest {
  req_id: string;
  plugin_id: string;
  scope_id: string;
  scope_label: string;
  grants: PluginScopeGrantInput[];
  reason: string;
  timeout_ms?: number;
}

export interface ScopeGrantAnswer {
  answered: boolean;
  approved: boolean;
  cancelled: boolean;
  reason?: string;
  scope?: PluginScope | null;
}

/**
 * One item of the persistent server-side queue (`session_queue`). References
 * arrive with the Flick schema spelling (`ref_kind`); `kind` is accepted for
 * items built by older daemons.
 */
export interface QueueItem {
  id: string;
  session_id: string;
  position: number;
  content: string;
  attachment_ids: string[];
  skills: string[];
  references: Array<{ kind?: string; ref_kind?: string; target: string }>;
  created_at: string;
}

export interface WsEvent {
  type:
    | 'connected'
    | 'thinking_delta'
    | 'token_delta'
    | 'tool_args_delta'
    | 'message_created'
    | 'turn_done'
    | 'turn_cancelled'
    | 'btw_started'
    | 'btw_delta'
    | 'btw_tool'
    | 'btw_done'
    | 'btw_error'
    | 'approval_requested'
    | 'approval_resolved'
    | 'tool_started'
    | 'tool_output'
    | 'tool_finished'
    | 'usage_updated'
    | 'context_updated'
    | 'job_updated'
    | 'context_compact_started'
    | 'context_compacted'
    | 'context_compact_failed'
    | 'subagent_started'
    | 'subagent_updated'
    | 'subagent_finished'
    | 'acp_child_started'
    | 'acp_child_updated'
    | 'acp_child_finished'
    | 'acp_commands_updated'
    | 'acp_controls_updated'
    | 'acp_mode_updated'
    | 'acp_plan_updated'
    | 'acp_elicitation_created'
    | 'acp_elicitation_resolved'
    | 'acp_compaction'
    | 'acp_retry'
    | 'acp_context'
    | 'queue_updated'
    | 'cron_run_updated'
    | 'plugin_job_updated'
    | 'plugin_ask_requested'
    | 'plugin_ask_resolved'
    | 'scope_grant_requested'
    | 'scope_grant_resolved'
    | 'workspace_changed'
    | `plugin:${string}`;
  session_id?: string;
  message_id?: string;
  /** Side chat (`/btw`) frames: the run id, its question and final text. */
  btw_id?: string;
  question?: string;
  text?: string;
  thinking?: boolean;
  /** Hub sequence number; a jump means frames were dropped for a slow client. */
  seq?: number;
  delta?: string;
  model?: string;
  ttft_ms?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  model_limit_tokens?: number;
  message?: MessageNode;
  summary?: string;
  covered_through_id?: string;
  compacted_count?: number;
  auto?: boolean;
  error?: string;
  cancelled?: boolean;
  approval?: PendingApproval;
  id?: string;
  allow?: boolean;
  /** Why the daemon closed a request: user, timeout or cancelled. */
  reason?: string;
  job?: BackgroundJob;
  task?: SubagentTask;
  child?: AcpChildSnapshot;
  commands?: AcpAvailableCommand[];
  modes?: AcpModeInfo[];
  current_mode_id?: string;
  mode_id?: string;
  config_options?: AcpConfigOption[];
  entries?: AcpPlanEntry[];
  elicitation?: AcpElicitation;
  action?: string;
  compaction_id?: string;
  child_session_id?: string;
  call_id?: string;
  tool?: string;
  detail?: string;
  status?: string;
  output?: string;
  chunk?: string;
  arguments?: string;
  duration_ms?: number;
  plugin_id?: string;
  /** queue_updated: the session's full persistent queue, server order. */
  items?: QueueItem[];
  /** acp_retry: retry attempt number / backoff delay / cleared flag. */
  attempt?: number;
  delay_ms?: number;
  cleared?: boolean;
  /** acp_context: agent-reported context usage and cost. */
  used_tokens?: number;
  context_size?: number;
  cost_amount?: number;
  cost_currency?: string;
  provider?: string;
  project_id?: string;
  /** plugin_job_updated: the full host-tracked job snapshot. */
  plugin_job?: PluginJob;
  job_id?: string;
  /** plugin_ask_requested: the pending ask awaiting the user's answer. */
  ask_id?: string;
  title?: string;
  /** plugin_ask_requested / plugin_ask_resolved discriminator fields. */
  kind?: string;
  options?: string[];
  default_value?: string;
  timeout_ms?: number;
  /** scope_grant_requested / scope_grant_resolved fields. */
  req_id?: string;
  scope_id?: string;
  scope_label?: string;
  grants?: PluginScopeGrantInput[];
  /** cron_run_updated: the full run snapshot (tool_calls/parts are [] when empty). */
  run?: CronRun;
  git_changed?: boolean;
  dirs?: string[];
  files?: string[];
  data?: unknown;
}

export interface Project {
  id: string;
  name: string;
  root_path: string;
  layout_json: string;
  last_opened_at: string;
  system_prompt?: string;
  exists: boolean;
  is_git: boolean;
}

export interface FsDir {
  name: string;
  path: string;
  is_git: boolean;
}

export interface FsDirListing {
  path: string;
  parent: string;
  home: string;
  dirs: FsDir[];
}

import type {
  TerminalExit as ExitPayload, TerminalExitTag,
  TerminalSize, TerminalReadyTag, TerminalResizeTag,
} from '../.flick/contract/Cathedral/Contract.js';

export type { TerminalInfo, TerminalList } from '../.flick/contract/Cathedral/Contract.js';
export type TerminalReady = TerminalSize & { type: TerminalReadyTag };
export type TerminalResize = TerminalSize & { type: TerminalResizeTag };
export type TerminalExit = ExitPayload & { type: TerminalExitTag };
