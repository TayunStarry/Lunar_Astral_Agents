export interface ApiResponse<T = unknown> {
  success: boolean
  error?: boolean
  message?: string
  data?: T
  [key: string]: unknown
}

export interface DashboardData {
  status: {
    running: boolean
    uptime: number
    memory_mb: number
  }
  plugins: {
    count: number
    list: Array<{ id: string; status: string }>
  }
  llm: {
    providers: number
    models: number
  }
  messages: {
    recent: Array<{
      id: string
      content: string
      sender: string
      direction: string
      group_id: string
      timestamp: number
    }>
    by_group: Record<string, Array<{
      id: string
      content: string
      sender: string
      direction: string
      group_id: string
      timestamp: number
    }>>
  }
  config: {
    nickname: string
    auto_reply: boolean
  }
  timestamp: number
}

export interface StatusData {
  running: boolean
  uptime: number
  start_time: string
  version: string
  go_version: string
  goroutines: number
  memory_mb: number
  num_cpu: number
  emotion?: {
    mood: string
    direction: string
    happiness: number
    energy: number
    calmness: number
    excitement: number
    curiosity: number
    boredom: number
    reason?: string
    confidence?: number
    updated_at?: string
    minor?: boolean
    since_inject?: number
    recent?: Array<{
      time: string
      mood: number
      delta: number
      reason: string
      initiator: string
      kind: 'judge' | 'decay'
      minor: boolean
    }>
  }
}

export interface PluginInfo {
  id: string
  name: string
  version: string
  description: string
  author?: string
  type: string
  status: string
  tags?: string[]
  url?: string
  ipc_mode?: boolean
  icon?: string
}

export interface LLMConfig {
  api_providers: APIProvider[]
  models: ModelEntry[]
  model_task_config: ModelTaskConfig
  local_models?: LocalModelsConfig
  last_model_selection: Record<string, LastModelSelection>
}

export interface LocalModelsConfig {
  enabled: boolean
  engine_path: string
  models_dir: string
  preset_file: string
  port: number
  max_loaded: number
  idle_unload_sec: number
  start_timeout_sec: number
  ctx_size: number
  n_gpu_layers: number
  cache_type_k: string
  cache_type_v: string
  spec_draft_n_max: number
  device: string
  extra_args: string[]
}

export interface LastModelSelection {
  task_type: string
  model_name: string
  identifier: string
  provider: string
  time: number
}

export interface APIProvider {
  name: string
  base_url: string
  api_key: string
  client_type: string
  max_retry: number
  timeout: number
  retry_interval: number
}

export interface ModelEntry {
  name: string
  model_identifier: string
  api_provider: string
  price_in?: number
  price_out?: number
  price_cache?: number
  force_stream_mode?: boolean
  temperature?: number
  max_tokens?: number
  timeout?: number
  thinking?: string
  context_window?: number
  extra_params?: Record<string, unknown>
  [key: string]: unknown
}

export interface ModelTaskConfig {
  replyer: TaskConfig
  planner: TaskConfig
  tool_use: TaskConfig
  omni: TaskConfig
  office: TaskConfig
  vlm: TaskConfig
  voice: TaskConfig
  translate: TaskConfig
  embedding: TaskConfig
  rerank: TaskConfig
}

export interface TaskConfig {
  model_list: string[]
  selection_strategy: string
  [key: string]: unknown
}

export interface TestConnectionResult {
  network_ok?: boolean
  api_key_valid?: boolean
  latency_ms?: number
  error?: string
  http_status?: number
}

export interface KnowledgeEntry {
  id: number
  content: string
  tags: string[]
  source: string
  created_at: string
  updated_at: string
}

export interface ChatMessage {
  id: string
  platform: string
  sender_id: string
  sender: string
  group_id: string
  group_name: string
  content: string
  direction: string
  is_at_me: boolean
  has_image: boolean
  reply_to_msg_id?: string
  timestamp: number
}

export interface RuleInfo {
  id: string
  name: string
  description: string
  enabled: boolean
  priority: number
  builtin?: boolean
  condition?: RuleCondition
  action?: RuleAction
}

export interface RuleCondition {
  keywords?: string[]
  sender_ids?: string[]
  time_range?: string
  is_at_me?: boolean
  has_image?: boolean
  regex?: string
}

export interface RuleAction {
  set_mood?: string
  set_reply_style?: string
  set_persona?: string
  trigger_plugin?: string
  send_reply?: string
}

export interface RuleCreateRequest {
  name: string
  description: string
  enabled: boolean
  priority: number
  condition: RuleCondition
  action: RuleAction
}

export interface MemoryHitDetail {
  id: string
  layer: string
  content: string
  group_id: string
  user_id: string
  source: string
  source_text?: string        // 来源中文文案（账本事实）
  confidence: number
  access_count: number
  distilled: boolean
  fact_key?: string
  created_at: string
  updated_at: string
  // 账本事实专用（人物画像）
  section?: string            // 栏目中文名
  section_key?: string        // 栏目英文 key
  status?: string             // active | conflicted | superseded | expired
  conflict_group?: string     // 同组即同一槽位的互斥候选
  valid_to?: string
  stability?: string          // stable | recent | uncertain
  counterparty?: string       // 约定/关系涉及的对象
  subject_role?: string       // human | bot
  cardinality?: string        // single | set
}

export interface MemoryDebugRequest {
  query: string
  session_id?: string
  group_id?: string
  limit?: number
  search_mode?: string
  source_kinds?: string[]
}

export interface MemoryDebugResult {
  success: boolean
  query: string
  search_mode?: string
  hits: MemoryHitDetail[]
  total_hits: number
  processing_ms?: number
}

export interface MemoryStats {
  success: boolean
  active: number
  closed?: number
  bot_facts?: number
  conflicted: number
  superseded: number
  expired: number
  episodes?: number
  chat_episodes?: number
  psyche_episodes?: number
  profiles?: number
  total: number
}

export interface MemoryIngestRequest {
  content: string
  session_id?: string
  group_id?: string
  user_id?: string
  source_kind?: string
}

export interface MemoryListResult {
  success: boolean
  data: MemoryHitDetail[]
  total: number
}

// ── 黑话/新词 ──
export interface JargonEntry {
  id: number
  word: string
  meaning: string
  frequency: number
  source: string
  created_at: string
  updated_at: string
}

// ── 瞳影 (TongShadow) ──
export interface TongShadowItem {
  id: string
  image_hash: string
  mime_type: string
  description: string
  created_at: string
}

// ── 本地聊天 ──
export interface LocalChatAttachment {
  kind: 'emoji' | 'image' | 'audio' | string
  url: string
  description?: string
  tag?: string
  media_id?: string
}

export interface LocalChatToolTrace {
  name: string
  arguments?: string
  result?: string
  duration_ms: number
  success: boolean
}

export interface LocalChatHistoryItem {
  role: 'user' | 'assistant'
  content: string
  timestamp?: number
  attachments?: LocalChatAttachment[]
}

export interface LocalChatRequest {
  content: string
  client_msg_id?: string
  source?: string
  caller_context?: Record<string, unknown>
  action_hint?: string
  attachments?: LocalChatAttachment[]
  history?: LocalChatHistoryItem[]
}

export interface LocalChatResponse {
  success: boolean
  reply: string
  session_id: string
  turn_id: string
  status: string
  source?: string
  caller_context?: Record<string, unknown>
  action_hint?: string
  attachments?: LocalChatAttachment[]
  tool_trace?: LocalChatToolTrace[]
  created_at?: number
}

export interface LocalChatStatus {
  state: string
  turn_id: string
  wait_reason?: string
  wait_remaining?: number
  wait_until?: number
  wait_count?: number
}

export interface LocalChatMCPServerInfo {
  id: string
  name: string
  enabled: boolean
  local_enabled: boolean
  status?: string
  tool_count: number
}

export interface LocalChatMCPState {
  allow_mcp_tools: boolean
  servers: LocalChatMCPServerInfo[]
}

export interface LocalChatOffice {
  workspace: string
  default: string
  allowed: string[]
}

export interface LocalChatIdentity {
  user_nickname: string
  user_address: string
  stored_user_nickname?: string
  stored_user_address?: string
  default_user_nickname: string
  default_user_address: string
}

export interface LocalChatEvent {
  type: string
  id?: number
  session_id?: string
  turn_id?: string
  state?: string
  wait_reason?: string
  wait_remaining?: number
  wait_until?: number
  reply?: string
  attachments?: LocalChatAttachment[]
  tool_trace?: LocalChatToolTrace[]
  source?: string
  caller_context?: Record<string, unknown>
  action_hint?: string
  error?: string
  replayed?: boolean
  created_at?: number
  // 语音渐进下发：每段落盘后推一条 voice_chunk。
  voice_index?: number
  voice_total?: number
  voice_media_id?: string
  voice_duration_ms?: number
}

// ── 仪表盘统计 ──
export interface StatsData {
  success: boolean
  call_trend: Array<{ time: string; calls: number }>
  token_usage: Array<{ date: string; prompt_tokens: number; completion_tokens: number; cached_tokens?: number; total_tokens: number }>
  cost_trend: Array<{ time: string; cost: number }>
  total_calls: number
  total_cost: number
}

// ── 按模型调用量 ──
export interface ModelUsageItem {
  model: string
  provider: string
  model_type?: string
  requests: number
  success: number
  failure: number
  failure_rate: number
  prompt_tokens: number
  completion_tokens: number
  cached_tokens: number
  cache_hit_rate: number
  cache_tracked_tokens: number
  total_tokens: number
  cost: number
  cache_saved_cost: number
  avg_latency_ms: number
  tokens_per_second: number
  last_call: string
  task_types?: Record<string, number>
}

export interface ModelUsageData {
  success: boolean
  hours: number
  models: ModelUsageItem[]
}

// ── 运行时指标 ──
export interface MetricsData {
  success: boolean
  llm: {
    calls_total: number
    calls_success: number
    calls_error: number
    tokens_in: number
    tokens_out: number
  }
  messages: {
    received: number
    processed: number
    deduped: number
    replied: number
  }
  pipeline: {
    latency_p50: number
    latency_p95: number
    latency_p99: number
  }
  memory: {
    queries: number
    deduped: number
    hits: number
  }
  plugins: {
    loaded: number
    total: number
    commands: number
  }
  circuit_breaker: string
}

// ── 健康检查 ──
export interface HealthComponent {
  status: string
  message: string
  latency?: string
}

export interface HealthData {
  status: string
  version: string
  uptime: string
  components: Record<string, HealthComponent>
  timestamp: number
}

// ── 管线事件（SSE 消息流） ──
export interface PipelineEvent {
  trace_id?: string
  type?: string
  stage?: string
  sender_id?: string
  content?: string
  group_id?: string
  should_reply?: boolean
  reply_content?: string
  total_ms?: number
  duration_ms?: number
  created_at?: number
  [key: string]: unknown
}

// ── 扩展模块 ──
export interface ExtensionModule {
  id: string
  name: string
  description: string
  version: string
  port: number
  status: 'online' | 'offline' | 'generating' | 'unknown'
  registered_at?: string
  last_seen?: string
}

export interface ExtensionManifest {
  module_id: string
  button_icon: string
  button_label: string
  panel_title: string
  panel_url: string
  has_config: boolean
}