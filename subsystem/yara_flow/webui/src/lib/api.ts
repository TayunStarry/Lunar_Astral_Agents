export const API_BASE = '/api'

import { heartbeatManager } from './heartbeat'
import type { MemoryHitDetail, MemoryStats, ModelUsageData } from '../types/api'

function getAuthToken(): string {
  try {
    return localStorage.getItem('yf_auth_token') || ''
  } catch {
    return ''
  }
}

async function request<T>(path: string, options?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {}
  // FormData 上传时不设置 Content-Type，让浏览器自动生成 boundary
  if (!(options?.body instanceof FormData)) {
    headers['Content-Type'] = 'application/json'
  }
  const token = getAuthToken()
  if (token) {
    headers['Authorization'] = `Bearer ${token}`
  }
  const resp = await fetch(`${API_BASE}${path}`, {
    ...options,
    headers,
  })
  if (!resp.ok) {
    // 后端出错时会给 {error:true, message:"..."}，直接把这句话显示出来，
    // 否则"还在失败冷却"这类可操作的提示会变成无意义的 HTTP 409。
    let detail = ''
    try {
      const body = await resp.json()
      if (body && typeof body.message === 'string') detail = body.message
    } catch {
      // 非 JSON 响应（网关错误页等）：退回状态码。
    }
    throw new Error(detail || `HTTP ${resp.status}: ${resp.statusText}`)
  }
  return resp.json()
}

export { request }

// ── 仪表盘 ──
export async function fetchStatus() { return request<{ running: boolean; uptime: number; start_time: string; version: string; go_version: string; goroutines: number; memory_mb: number; num_cpu: number }>('/status') }
export async function fetchDashboard() { return request<{ status: { running: boolean; uptime: number; memory_mb: number }; plugins: { count: number; list: Array<{ id: string; status: string }> }; llm: { providers: number; models: number }; messages: { recent: Array<{ id: string; content: string; sender: string; direction: string; group_id: string; timestamp: number }>; by_group: Record<string, Array<{ id: string; content: string; sender: string; direction: string; group_id: string; timestamp: number }>> }; config: { nickname: string; auto_reply: boolean }; timestamp: number }>('/dashboard') }

// ── 插件 ──
export async function fetchPlugins() { return request<{ plugins: Array<{ id: string; name: string; version: string; description: string; type: string; status: string; author?: string; tags?: string[]; url?: string; icon?: string; ipc_mode?: boolean }>; count: number }>('/plugins') }
export async function togglePlugin(pluginId: string) { return request<{ success: boolean; enabled: boolean; message: string }>(`/plugins/${pluginId}/toggle`, { method: 'POST' }) }
export async function reloadPlugin(pluginId: string) { return request<{ success: boolean; message: string }>(`/plugins/${pluginId}/reload`, { method: 'POST' }) }
export async function fetchPluginConfig(pluginId: string) { return request<{ success: boolean; plugin_id: string; config: { raw?: string; path?: string; note?: string; parsed?: Record<string, unknown>; format?: string } }>(`/plugins/${pluginId}/config`) }
export async function savePluginConfig(pluginId: string, payload: { raw?: string; parsed?: Record<string, unknown> }) { return request<{ success: boolean; message: string }>(`/plugins/${pluginId}/config`, { method: 'PUT', body: JSON.stringify(payload) }) }
export async function fetchPluginSchema(pluginId: string) { return request<{ success: boolean; schema: { plugin_id: string; plugin_info?: { name: string; version: string; description: string; author: string }; sections: Record<string, { name: string; label: string; description?: string; fields: Array<{ name: string; type: string; description?: string; default?: unknown; required?: boolean; placeholder?: string }> }> } }>(`/plugins/${pluginId}/schema`) }
export async function fetchLTPXIcons() { return request<{ icons: string[]; count: number }>('/icon/ltpx/') }

// ── 配置 ──
export async function fetchBotConfig() { return request<{ success: boolean; config: unknown }>('/config/bot') }
export async function fetchLLMConfig() { return request<{ success: boolean; config: { api_providers: unknown[]; models: unknown[]; model_task_config: unknown; local_models?: unknown; last_model_selection: Record<string, { task_type: string; model_name: string; identifier: string; provider: string; time: number }> } }>('/config/llm') }
export async function saveLLMConfig(config: unknown) { return request<{ success: boolean; message: string }>('/config/llm', { method: 'PUT', body: JSON.stringify(config) }) }
export async function testConnection(provider: { name: string; base_url: string; api_key: string }) { return request<{ success: boolean; result?: { network_ok: boolean; api_key_valid: boolean; latency_ms: number; error: string }; error?: string }>('/config/llm/test-connection', { method: 'POST', body: JSON.stringify(provider) }) }
export async function fetchProviderModels(providerName: string) { return request<{ success: boolean; provider: string; models: Array<{ id: string; name: string; owned_by?: string }>; count: number }>(`/config/llm/models?provider=${encodeURIComponent(providerName)}`) }

// ── 本地模型 ──
export interface LocalRouterModel { id: string; status: string; args?: string[]; failed?: boolean; exit_code?: number; message?: string }
export interface LocalModelFile { name: string; path: string; size_mb: number; model_type: string; registered: boolean; model_name?: string }
export interface LocalDevice { id: string; name: string; vram_mib: number }
export interface LocalModelsSnapshot {
  success: boolean
  config: import('../types/api').LocalModelsConfig
  engine: { path: string; version: string; devices: LocalDevice[]; auto_device: string }
  server: { running: boolean; base_url: string; port: number; last_error?: string; vram_free_mib?: number }
  models: LocalRouterModel[]
  files: LocalModelFile[]
  registered: string[]
  draft_models: string[]
}
export async function fetchLocalModels() { return request<LocalModelsSnapshot>('/local-models') }
export async function saveLocalModelsConfig(config: import('../types/api').LocalModelsConfig) { return request<LocalModelsSnapshot>('/local-models/config', { method: 'PUT', body: JSON.stringify(config) }) }
export async function startLocalServer() { return request<LocalModelsSnapshot>('/local-models/start', { method: 'POST' }) }
export async function stopLocalServer() { return request<LocalModelsSnapshot>('/local-models/stop', { method: 'POST' }) }
export async function unloadLocalModel(model?: string) { return request<{ success: boolean; unloaded: boolean | string[]; model?: string; snapshot: LocalModelsSnapshot }>('/local-models/unload', { method: 'POST', body: JSON.stringify({ model: model ?? '' }) }) }
export async function loadLocalModel(model: string) { return request<{ success: boolean; model: string; snapshot: LocalModelsSnapshot }>('/local-models/load', { method: 'POST', body: JSON.stringify({ model }) }) }
export async function uploadLocalEngine(file: File) {
  const formData = new FormData()
  formData.append('file', file)
  return request<{ success: boolean; message: string; snapshot: LocalModelsSnapshot }>('/local-models/engine/upload', { method: 'POST', body: formData })
}
export async function registerLocalModel(file: string) { return request<{ success: boolean; name: string; message: string; snapshot: LocalModelsSnapshot }>('/local-models/register', { method: 'POST', body: JSON.stringify({ file }) }) }
export async function removeLocalModel(name: string) { return request<{ success: boolean; message: string; snapshot: LocalModelsSnapshot }>('/local-models/remove', { method: 'POST', body: JSON.stringify({ name }) }) }

// ── 知识库 ──
export async function fetchKnowledgeList(offset?: number, limit?: number) { return request<{ success: boolean; entries: Array<{ id: number; content: string; tags: string[]; source: string; created_at: string; updated_at: string }>; total: number; offset: number; limit: number }>(`/knowledge?offset=${offset ?? 0}&limit=${limit ?? 50}`) }
export async function addKnowledge(content: string, tags: string[]) { return request<{ success: boolean; entry: { id: number; content: string; tags: string[]; source: string; created_at: string; updated_at: string }; message: string }>('/knowledge', { method: 'POST', body: JSON.stringify({ content, tags }) }) }
export async function updateKnowledge(id: number, content: string, tags: string[]) { return request<{ success: boolean; entry: { id: number; content: string; tags: string[]; source: string; created_at: string; updated_at: string }; message: string }>(`/knowledge/${id}`, { method: 'PUT', body: JSON.stringify({ content, tags }) }) }
export async function deleteKnowledge(id: number) { return request<{ success: boolean; message: string }>(`/knowledge/${id}`, { method: 'DELETE' }) }
export async function searchKnowledge(q: string, mode?: 'keyword' | 'semantic') { return request<{ success: boolean; query: string; results: Array<{ id: number; content: string; tags: string[]; source: string; created_at: string; updated_at: string }>; count: number }>(`/knowledge/search?q=${encodeURIComponent(q)}${mode ? `&mode=${mode}` : ''}`) }
export async function importKnowledgeFile(file: File) {
  const formData = new FormData()
  formData.append('file', file)
  return request<{ success: boolean; filename: string; imported: number; message: string }>('/knowledge/import', { method: 'POST', body: formData })
}

// ── 日志流 ──
export function subscribeLogs(
  onMessage: (line: string) => void,
  callbacks?: { onOpen?: () => void; onError?: () => void },
): EventStreamController {
  return createResilientEventSource('/logs/stream', {
    onMessage: (e) => onMessage(e.data),
    onOpen: callbacks?.onOpen,
    onError: callbacks?.onError,
  })
}

// ── SSE 连接工具 ──
// EventSource 不支持自定义请求头，需要通过 URL 参数传递 token
export function createEventSource(path: string): EventSource {
  const token = getAuthToken()
  if (!token) return new EventSource(`${API_BASE}${path}`)
  const sep = path.includes('?') ? '&' : '?'
  return new EventSource(`${API_BASE}${path}${sep}token=${encodeURIComponent(token)}`)
}

// ── 认证过期回调 ──
let authExpiredHandler: (() => void) | null = null
export function onAuthExpired(handler: () => void) {
  authExpiredHandler = handler
}

// 检查当前 token 是否有效，无效时触发重新认证
async function checkAndHandleAuthError() {
  try {
    const token = getAuthToken()
    if (!token) return
    const resp = await fetch(`${API_BASE}/auth/status`, {
      headers: { 'Authorization': `Bearer ${token}` }
    })
    if (resp.ok) {
      const data = await resp.json()
      if (!data.token_valid && authExpiredHandler) {
        authExpiredHandler()
      }
    }
  } catch {
    // 网络错误，忽略（可能是服务器暂时不可达）
  }
}

// ── 心跳检测集成 ──
// 当心跳检测到连接断开时，强制所有 SSE 连接重连
type HeartbeatDisconnectHandler = () => void
const heartbeatDisconnectHandlers: HeartbeatDisconnectHandler[] = []

/** 启动心跳检测（应在用户认证成功后调用） */
export function startHeartbeat() {
  heartbeatManager.restart({
    onConnected: () => {},
    onDisconnected: () => {
      // 心跳断开时同时检查 token 是否失效（token 被自动轮换时，前端会收到 401）
      checkAndHandleAuthError()
      // 触发所有 SSE 重连
      for (const handler of heartbeatDisconnectHandlers) {
        handler()
      }
    },
  })
}

// 创建带自动重连和认证检测的 SSE 连接
// 浏览器内置 EventSource 重连不够可靠，这里实现指数退避重连。
// 返回稳定 controller：重连会替换内部 current，调用方只需 close()，不会误关旧连接或泄漏新连接。
export interface EventStreamController {
  close: () => void
  readonly readyState: number
}

export function createResilientEventSource(
  path: string,
  callbacks: {
    onOpen?: () => void
    onMessage?: (event: MessageEvent) => void
    onError?: () => void
  }
): EventStreamController {
  let current: EventSource | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  let reconnectDelay = 1000 // 初始 1 秒
  const maxDelay = 30000 // 最大 30 秒
  let closed = false
  // 手动重连会新建 EventSource，Last-Event-ID 不会自动携带，需要显式带上，服务端才能增量补发
  let lastEventId = ''

  const clearReconnectTimer = () => {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
  }

  const scheduleReconnect = (delay: number) => {
    if (closed) return
    clearReconnectTimer()
    reconnectTimer = setTimeout(() => {
      if (!closed) connect()
    }, delay)
  }

  const connect = () => {
    if (closed) return
    const connectPath = lastEventId
      ? `${path}${path.includes('?') ? '&' : '?'}last_event_id=${encodeURIComponent(lastEventId)}`
      : path
    const source = createEventSource(connectPath)
    current = source
    source.onopen = () => {
      reconnectDelay = 1000 // 连接成功后重置延迟
      callbacks.onOpen?.()
    }
    source.onmessage = (event) => {
      if (event.lastEventId) lastEventId = event.lastEventId
      callbacks.onMessage?.(event)
    }
    source.onerror = () => {
      // 检查是否因 token 过期导致连接失败
      checkAndHandleAuthError()
      callbacks.onError?.()
      if (closed) return
      // 浏览器 EventSource 会自动重连，但间隔固定且不靠谱；这里手动重建。
      EventSource.prototype.close.call(source)
      if (current === source) current = null
      scheduleReconnect(reconnectDelay)
      reconnectDelay = Math.min(reconnectDelay * 2, maxDelay)
    }
  }

  connect()

  // 注册心跳断开处理器：当心跳检测到连接断开时，主动触发 SSE 重连
  const heartbeatHandler = () => {
    if (closed) return
    if (current) {
      EventSource.prototype.close.call(current)
      current = null
    }
    // 心跳断开后立即重连（无需指数退避）
    scheduleReconnect(1000)
  }
  heartbeatDisconnectHandlers.push(heartbeatHandler)

  const controller: EventStreamController = {
    close: () => {
      closed = true
      clearReconnectTimer()
      const idx = heartbeatDisconnectHandlers.indexOf(heartbeatHandler)
      if (idx >= 0) heartbeatDisconnectHandlers.splice(idx, 1)
      if (current) {
        EventSource.prototype.close.call(current)
        current = null
      }
    },
    get readyState() {
      return current ? current.readyState : EventSource.CLOSED
    },
  }
  return controller
}

// ── 聊天记录 ──
export async function fetchChatRecent(limit?: number) { return request<{ success: boolean; messages: Array<{ id: string; platform: string; sender_id: string; sender: string; group_id: string; group_name: string; content: string; direction: string; is_at_me: boolean; has_image: boolean; reply_to_msg_id?: string; timestamp: number }>; count: number }>(`/chat/recent?limit=${limit ?? 50}`) }

// ── 系统 ──
export async function restartSystem() { return request<{ success: boolean; message: string }>('/system/restart', { method: 'POST' }) }

// ── 统计数据 ──
export async function fetchStats() { return request<{ success: boolean; call_trend: Array<{ time: string; calls: number }>; token_usage: Array<{ date: string; prompt_tokens: number; completion_tokens: number; cached_tokens?: number; total_tokens: number }>; cost_trend: Array<{ time: string; cost: number }>; total_calls: number; total_cost: number }>('/stats') }
export async function fetchModelUsage(hours: number) { return request<ModelUsageData>(`/stats/models?hours=${hours}`) }

// ── 运行时指标 ──
export async function fetchMetrics() { return request<{ success: boolean; llm: { calls_total: number; calls_success: number; calls_error: number; tokens_in: number; tokens_out: number }; messages: { received: number; processed: number; deduped: number; replied: number }; pipeline: { latency_p50: number; latency_p95: number; latency_p99: number }; memory: { queries: number; deduped: number; hits: number }; plugins: { loaded: number; total: number; commands: number }; circuit_breaker: string }>('/metrics') }

// ── YAML 配置 ──
export async function fetchYAMLConfig() { return request<{ success: boolean; raw: string; path: string }>('/config/yaml') }
export async function saveYAMLConfig(raw: string) { return request<{ success: boolean; message: string }>('/config/yaml', { method: 'PUT', body: JSON.stringify({ raw }) }) }

// ── 健康检查（非 /api 前缀，直接挂载在根路径） ──
export async function fetchHealth() {
  const resp = await fetch('/health')
  if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
  return resp.json() as Promise<{ status: string; version: string; uptime: string; components: Record<string, { status: string; message: string; latency?: string }>; timestamp: number }>
}

// ── 适配器配置 ──
export async function fetchAdapterConfig() { return request<{ success: boolean; config: AdapterConfig; path: string }>('/config/adapter') }
export async function saveAdapterConfig(config: AdapterConfig) { return request<{ success: boolean; message: string }>('/config/adapter', { method: 'PUT', body: JSON.stringify(config) }) }

// ── 适配器配置类型 ──
export interface AdapterConfig {
  napcat_ws_server?: string | null
  napcat_ws_token?: string | null
  lunar_core_url?: string | null
  lunar_ws_server?: string | null
  poll_interval?: number
  log_level?: string           // "debug" | "info" | "warn" | "error"，默认 info
  ban_qq_bot?: boolean
  blocked_user_ids?: string[]       // 全局封禁用户
  group_list_type?: string           // "whitelist" | "blacklist"，默认 whitelist
  group_list?: string[]               // 群聊名单
  private_list_type?: string         // "whitelist" | "blacklist"，默认 whitelist
  private_list?: string[]             // 私聊名单
}
export async function fetchMemoryStats() { return request<{ stats: MemoryStats }>('/memory/stats') }
export async function searchMemory(req: { query: string; session_id?: string; group_id?: string; limit?: number; search_mode?: string; source_kinds?: string[] }) { return request<{ success: boolean; query: string; search_mode?: string; hits: MemoryHitDetail[]; total_hits: number; processing_ms?: number }>('/memory/debug', { method: 'POST', body: JSON.stringify(req) }) }
export async function ingestMemory(req: { content: string; session_id?: string; group_id?: string; user_id?: string; source_kind?: string }) { return request<{ success: boolean; message: string }>('/memory/ingest', { method: 'POST', body: JSON.stringify(req) }) }
export async function deleteMemory(id: string) { return request<{ success: boolean; message: string }>(`/memory/delete?id=${encodeURIComponent(id)}`, { method: 'DELETE' }) }
export async function updateMemoryFact(data: { id: number; value: string; section?: string }) { return request<{ success: boolean; message: string }>('/memory/fact', { method: 'PUT', body: JSON.stringify(data) }) }
export interface MemoryListFilter {
  limit?: number
  offset?: number
  status?: string
  q?: string
  groupId?: string
  from?: string
  to?: string
  sort?: string
  source?: string
}
export async function fetchMemoryList(filters: MemoryListFilter = {}) {
  const params = new URLSearchParams({
    limit: String(filters.limit ?? 50),
    offset: String(filters.offset ?? 0),
  })
  if (filters.status) params.set('status', filters.status)
  if (filters.q) params.set('q', filters.q)
  if (filters.groupId) params.set('group_id', filters.groupId)
  if (filters.from) params.set('from', filters.from)
  if (filters.to) params.set('to', filters.to)
  if (filters.sort) params.set('sort', filters.sort)
  if (filters.source && filters.source !== 'all') params.set('source', filters.source)
  return request<{ success: boolean; data: MemoryHitDetail[]; total: number }>(`/memory/list?${params.toString()}`)
}
export interface EpisodeItem {
  id: string
  group_id?: string
  kind?: string
  summary: string
  topic?: string
  event_time?: string
  strength?: number
  users?: string[]
  ref?: string
}
export interface MemoryEpisodeFilter {
  limit?: number
  offset?: number
  kind?: string
  groupId?: string
  q?: string
  from?: string
  to?: string
  sort?: string
}
export async function fetchMemoryEpisodes(filters: MemoryEpisodeFilter = {}) {
  const params = new URLSearchParams({
    limit: String(filters.limit ?? 100),
    offset: String(filters.offset ?? 0),
  })
  if (filters.kind && filters.kind !== 'all') params.set('kind', filters.kind)
  if (filters.groupId) params.set('group_id', filters.groupId)
  if (filters.q) params.set('q', filters.q)
  if (filters.from) params.set('from', filters.from)
  if (filters.to) params.set('to', filters.to)
  if (filters.sort) params.set('sort', filters.sort)
  return request<{ success: boolean; data: EpisodeItem[]; total: number }>(`/memory/episodes?${params.toString()}`)
}

// ── 人物画像 ──
export interface PersonProfile {
  person_id: string
  name: string
  profile_text?: string
  fact_count?: number
  conflicts?: number
  memories: MemoryHitDetail[]
}
export async function fetchProfileList(limit?: number) { return request<{ success: boolean; data: PersonProfile[]; total: number }>(`/profile/list?limit=${limit ?? 100}`) }
export async function fetchProfileDetail(personId: string) { return request<{ success: boolean; data: PersonProfile }>(`/profile/detail?person_id=${encodeURIComponent(personId)}`) }
export async function updateProfile(data: PersonProfile) { return request<{ success: boolean; message: string }>('/profile/update', { method: 'PUT', body: JSON.stringify(data) }) }
export async function deleteProfile(personId: string) { return request<{ success: boolean; message: string }>(`/profile/delete?person_id=${encodeURIComponent(personId)}`, { method: 'DELETE' }) }
export async function consolidateProfile(personId: string, dryRun = false) { return request<{ success: boolean; message: string; data: { person_id: string; facts: number; groups: number; merged: number; dropped: number; note?: string; proposed?: Array<{ action: string; ids: number[]; value?: string; before?: string[] }> } }>('/profile/consolidate', { method: 'POST', body: JSON.stringify({ person_id: personId, dry_run: dryRun }) }) }
// 冲突裁定：同一槽位多个候选值，保留选定的一条，其余标记为已被取代。
export async function resolveProfileConflict(data: { person_id: string; claim_id: string; reason?: string }) { return request<{ success: boolean; message: string }>('/profile/conflict/resolve', { method: 'PUT', body: JSON.stringify(data) }) }
export function exportProfileUrl(personId: string) {
  const token = getAuthToken()
  const base = `${API_BASE}/profile/export?person_id=${encodeURIComponent(personId)}`
  return token ? `${base}&token=${encodeURIComponent(token)}` : base
}

// ── MCP 服务器 ──
export interface McpServerItem {
  id: string
  name: string
  enabled: boolean
  transport: string          // stdio | sse | http
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  headers?: Record<string, string>
  allowed_groups?: string[]
  environments?: string[]   // group（群环境）/ office（办公环境）；空 = 仅群聊
  tool_environments?: Record<string, string[]> // 按工具覆盖环境；空数组 = 两边都不投放
  agent?: string            // 交给哪个 B 级域代理：info/do_task/social/self/create
  visible?: boolean
  status?: string            // connected | connecting | error | disabled
  error?: string
  tool_count?: number
  visible_tool_count?: number
}
export interface McpToolInfo {
  name: string
  description: string
  parameters: Array<{ name: string; type: string; description: string; required: boolean }>
  visibility?: string
  group?: string
}
export async function fetchMcpServers() { return request<{ servers: McpServerItem[]; count: number }>('/mcp/servers') }
export async function createMcpServer(server: Partial<McpServerItem>) { return request<{ success: boolean; server: McpServerItem }>('/mcp/servers', { method: 'POST', body: JSON.stringify(server) }) }
export async function updateMcpServer(id: string, server: Partial<McpServerItem>) { return request<{ success: boolean; server: McpServerItem }>(`/mcp/servers/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(server) }) }
export async function deleteMcpServer(id: string) { return request<{ success: boolean }>(`/mcp/servers/${encodeURIComponent(id)}`, { method: 'DELETE' }) }
export async function fetchMcpServerTools(id: string) { return request<{ server: string; tools: McpToolInfo[]; count: number }>(`/mcp/servers/${encodeURIComponent(id)}/tools`) }
export async function callMcpServerTool(id: string, toolName: string, args: Record<string, unknown>) { return request<{ success: boolean; result: string }>(`/mcp/servers/${encodeURIComponent(id)}/call`, { method: 'POST', body: JSON.stringify({ tool_name: toolName, args }) }) }

// ── 工具目录 ──
export interface ToolParamInfo {
  name: string
  type: string
  description: string
  required: boolean
  enum?: string[]
}
export interface ToolInfo {
  source: 'builtin' | 'plugin' | 'extension' | 'mcp' | 'office'
  scope?: 'chat' | 'work'
  owner?: 'planner' | 'office'
  access?: string[]
  name: string
  description: string
  parameters: ToolParamInfo[]
  visibility?: string
  tool_type?: string
  timeout_sec?: number
  async?: boolean
  group?: string
  guide?: string
}
export type ToolCounts = Record<string, number>
export async function fetchTools() {
  return request<{ success: boolean; tools: ToolInfo[]; counts: ToolCounts }>('/tools')
}

// ── 黑话/新词 ──
export async function fetchJargonList(limit?: number) { return request<{ success: boolean; entries: Array<{ id: number; word: string; meaning: string; frequency: number; source: string; created_at: string; updated_at: string }>; count: number }>(`/jargon/list?limit=${limit ?? 200}`) }
export async function fetchJargonStats() { return request<{ success: boolean; stats: { total: number; recent_7d?: number } }>('/jargon/stats') }
export async function updateJargon(id: number, meaning: string, frequency?: number) { return request<{ success: boolean; message: string }>('/jargon/update', { method: 'PUT', body: JSON.stringify({ id, meaning, frequency }) }) }
export async function deleteJargon(id: number) { return request<{ success: boolean; message: string }>(`/jargon/delete?id=${id}`, { method: 'DELETE' }) }

// ── 背景管理 ──
export interface BackgroundItem {
  id: string
  name: string
  url: string
  created_at: number
}
export async function fetchBackgrounds() { return request<{ success: boolean; backgrounds: BackgroundItem[]; selected: string }>('/backgrounds') }
export async function uploadBackground(file: File, name?: string) {
  const fd = new FormData()
  fd.append('file', file)
  if (name) fd.append('name', name)
  return request<{ success: boolean; background?: BackgroundItem; error?: string }>('/backgrounds', { method: 'POST', body: fd })
}
export async function deleteBackground(id: string) { return request<{ success: boolean }>(`/backgrounds/${encodeURIComponent(id)}`, { method: 'DELETE' }) }
export async function selectBackground(id: string) { return request<{ success: boolean; selected: string }>('/backgrounds/select', { method: 'POST', body: JSON.stringify({ id }) }) }

// ── 表情包管理 ──
export interface EmojiItem {
  hash: string
  file_name: string
  emotions: string[]
  query_count: number
  is_registered: boolean
}
export async function fetchEmojiList() { return request<{ success: boolean; count: number; emojis: EmojiItem[] }>('/emoji/list') }
export interface EmojiAddItem { hash: string; emotions: string[]; message?: string; success: boolean }
export async function addEmojis(images: string[]) { return request<{ success: boolean; count: number; added: EmojiAddItem[] }>('/emoji/add', { method: 'POST', body: JSON.stringify({ images }) }) }
export async function deleteEmoji(hash: string) { return request<{ success: boolean; message: string }>('/emoji/delete', { method: 'POST', body: JSON.stringify({ hash }) }) }
export async function batchDeleteEmojis(hashes: string[]) { return request<{ success: boolean; message: string; deleted: number }>('/emoji/batch-delete', { method: 'POST', body: JSON.stringify({ hashes }) }) }
export async function cleanupEmojis() { return request<{ success: boolean; message: string; before_count: number; after_count: number; removed: number }>('/emoji/cleanup', { method: 'POST' }) }

// ── 瞳影 (TongShadow) ──
export async function fetchTongShadows() { return request<{ success: boolean; items: Array<{ id: string; image_hash: string; mime_type: string; description: string; created_at: string }>; count: number }>('/tong-shadow') }
export async function uploadTongShadow(file: File) {
  const fd = new FormData()
  fd.append('file', file)
  return request<{ success: boolean; item: { id: string; image_hash: string; mime_type: string; description: string; created_at: string }; message: string }>('/tong-shadow', { method: 'POST', body: fd })
}
export async function deleteTongShadow(id: string) { return request<{ success: boolean; message: string }>(`/tong-shadow/${id}`, { method: 'DELETE' }) }
export function getTongShadowImageUrl(id: string) { return `/api/tong-shadow/${id}/image` }

// ── 本地聊天 ──
export async function sendLocalChat(
  content: string,
  clientMsgId?: string,
  attachments?: import('../types/api').LocalChatAttachment[],
  callerContext?: Record<string, unknown>,
  actionHint?: string,
) {
  return request<import('../types/api').LocalChatResponse>('/local-chat', {
    method: 'POST',
    body: JSON.stringify({
      content,
      client_msg_id: clientMsgId,
      source: 'webui',
      attachments: attachments && attachments.length > 0 ? attachments : undefined,
      caller_context: callerContext,
      action_hint: actionHint,
    }),
  })
}

export async function getLocalChatHistory(limit = 60) {
  return request<{ success: boolean; items: import('../types/api').LocalChatHistoryItem[] }>(`/local-chat/history?limit=${limit}`)
}

export async function clearLocalChatHistory() {
  return request<{ success: boolean }>('/local-chat/history', { method: 'DELETE' })
}

export async function getLocalChatStatus() {
  return request<{ success: boolean; status: import('../types/api').LocalChatStatus }>('/local-chat/status')
}

export async function cancelLocalChat() {
  return request<{ success: boolean }>('/local-chat/cancel', { method: 'POST' })
}

export async function getLocalChatMCP() {
  return request<{ success: boolean; state: import('../types/api').LocalChatMCPState }>('/local-chat/mcp')
}

export async function setLocalChatMCPEnabled(enabled: boolean) {
  return request<{ success: boolean; message: string }>('/local-chat/mcp', {
    method: 'PUT',
    body: JSON.stringify({ allow_mcp_tools: enabled }),
  })
}

export async function setLocalChatMCPServerEnabled(serverId: string, enabled: boolean) {
  return request<{ success: boolean }>(`/local-chat/mcp/servers/${encodeURIComponent(serverId)}`, {
    method: 'PUT',
    body: JSON.stringify({ local_enabled: enabled }),
  })
}

export async function getLocalChatIdentity() {
  return request<{ success: boolean; identity: import('../types/api').LocalChatIdentity }>('/local-chat/identity')
}

export async function setLocalChatIdentity(identity: Pick<import('../types/api').LocalChatIdentity, 'user_nickname' | 'user_address'>) {
  return request<{ success: boolean; identity: import('../types/api').LocalChatIdentity }>('/local-chat/identity', {
    method: 'PUT',
    body: JSON.stringify(identity),
  })
}

export async function getLocalChatOffice() {
  return request<{ success: boolean; office: import('../types/api').LocalChatOffice }>('/local-chat/office')
}

export async function setLocalChatOffice(office: { workspace: string }) {
  return request<{ success: boolean; office: import('../types/api').LocalChatOffice }>('/local-chat/office', {
    method: 'PUT',
    body: JSON.stringify(office),
  })
}

// ── 语音配置 / 翻译模型 ──
export interface TTSVoiceSummary {
  name: string
  display_name: string
  language: string
  description: string
  tags?: string[]
}

export interface TTSVoiceBinding {
  voice: string
  enabled: boolean
}

export interface TTSEngineStatus {
  id: string
  display_name: string
  type: string
  port: number
  state: 'running' | 'idle' | 'cooling' | 'stopped'
  managed: boolean
  unload_mode: 'process' | 'weights'
  weights_loaded: boolean
  vram_mb: number
  rss_mb: number
  load_sec: number
  idle_timeout_sec: number
  prewarm: boolean
  prewarm_text: string
  health_path: string
  capabilities: string[]
  languages: string[]
  priority: number
}

export interface TTSCloudField {
  key: string
  label: string
  placeholder?: string
  secret?: boolean
  default?: string
}

export interface TTSCloudVendor {
  id: string
  label: string
  help: string
  adapter: 'openai' | 'azure' | 'unsupported'
  base_url?: string
  model?: string
  voice_id?: string
  fields: TTSCloudField[]
}

export interface TTSCloudConfig {
  vendor: string
  provider: string
  base_url: string
  model: string
  voice_id: string
  api_key_set: boolean
  extra: Record<string, string>
  secrets_set: string[]
}

export interface TTSVoiceConfig {
  success: boolean
  enabled: boolean
  provider: string
  base_url: string
  engine_id: string
  engine_dir: string
  voices_dir: string
  translate_dir: string
  default_language: string
  speed: number
  voice_map: Record<string, TTSVoiceBinding>
  enabled_languages: string[]
  voices: TTSVoiceSummary[]
  cloud: TTSCloudConfig
  cloud_vendors: TTSCloudVendor[]
  engines: TTSEngineStatus[]
  vram_free_mib: number
  translate: TTSTranslateAsset[]
}

export interface TTSTranslateAsset {
  name: string
  display_name: string
  engine_id: string
  model_path: string
  engine_path: string
  port: number
  languages: Array<{ source: string; target: string }>
  idle_timeout_sec: number
  priority: number
  vram_mb: number
  state: 'running' | 'idle' | 'cooling' | 'stopped'
  warning?: string
}

export interface TTSTranslateConfig {
  success: boolean
  translate_dir: string
  assets: TTSTranslateAsset[]
  available: boolean
}

export async function fetchTTSVoiceConfig() {
  return request<TTSVoiceConfig>('/tts/voice-config')
}

export async function saveTTSVoiceConfig(payload: {
  enabled?: boolean
  provider?: string
  base_url?: string
  voice_map?: Record<string, TTSVoiceBinding>
  default_language?: string
  speed?: number
  cloud?: { vendor: string; provider?: string; base_url: string; api_key: string; model: string; voice_id: string; extra: Record<string, string> }
}) {
  return request<{ success: boolean; message: string }>('/tts/voice-config', {
    method: 'PUT',
    body: JSON.stringify(payload),
  })
}

export async function fetchTTSEngines() {
  return request<{ success: boolean; engines: TTSEngineStatus[]; vram_free_mib: number; engine_id: string }>('/tts/engines')
}

export async function controlTTSEngine(payload: { id: string; action: 'start' | 'stop' | 'unload' | 'update'; idle_timeout_sec?: number; prewarm?: boolean; unload_mode?: 'process' | 'weights' }) {
  return request<{ success: boolean; engines: TTSEngineStatus[] }>('/tts/engines', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function previewTTS(payload: {
  text: string
  language: string
  provider?: 'local' | 'cloud'
  voice?: string
  vendor?: string
  base_url?: string
  api_key?: string
  model?: string
  voice_id?: string
  extra?: Record<string, string>
}) {
  return request<{ success: boolean; provider: string; language: string; voice: string; format: string; chars: number; duration_ms: number; audio_base64: string }>('/tts/preview', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function fetchTTSTranslateConfig() {
  return request<TTSTranslateConfig>('/tts/translate')
}

export async function testTTSTranslate(payload: { text?: string; source?: string; target?: string }) {
  return request<{ success: boolean; translated: string; source: string; target: string; duration_ms: number }>('/tts/translate', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function uploadLocalChatMedia(file: File) {
  const fd = new FormData()
  fd.append('file', file)
  return request<{ success: boolean; item: import('../types/api').LocalChatAttachment }>('/local-chat/upload', {
    method: 'POST',
    body: fd,
  })
}

// 图片/音频等媒体 URL 需要带上 token（EventSource 与 <img> 都不能自定义请求头）
export function withAuthToken(url: string): string {
  if (!url || !url.startsWith('/api/')) return url
  const token = getAuthToken()
  if (!token) return url
  const sep = url.includes('?') ? '&' : '?'
  return `${url}${sep}token=${encodeURIComponent(token)}`
}

// ── 扩展模块 ──
export async function fetchExtensions() {
  return request<{ modules: Array<{ id: string; name: string; description: string; version: string; port: number; status: string; last_seen: string }>; total: number }>('/extensions/list')
}

// 已安装的扩展模块（含未启动的），供扩展模块开关使用
export interface DiscoveredExtension {
  id: string
  name: string
  description: string
  version: string
  auto_start: boolean
  running: boolean
  port: number
}

export async function fetchDiscoveredExtensions() {
  return request<{ modules: DiscoveredExtension[]; total: number }>('/extensions/discovered')
}

export async function startExtension(moduleId: string) {
  return request<{ success: boolean }>(`/extensions/${moduleId}/start`, { method: 'POST' })
}

export async function stopExtension(moduleId: string) {
  return request<{ success: boolean }>(`/extensions/${moduleId}/stop`, { method: 'POST' })
}

export async function fetchExtensionManifest(moduleId: string) {
  return request<{ module_id: string; button_icon: string; button_label: string; panel_title: string; panel_url: string; has_config: boolean }>(`/extensions/${moduleId}/frontend`)
}

// ── 浏览器代理（可视化） ──
export interface BrowserAgentStep {
  ts: number                     // 步骤时间戳（ms）
  type: string                   // thought | action | wait | navigate | click | type | select | scroll | key | new_tab | close_tab | list_tabs | screenshot | finish | error
  detail: string                 // 步骤描述，如「导航到 http://localhost:8088/」
  url?: string                   // 动作涉及的 URL（navigate / 新标签页）
  ref?: number                   // 点击/输入的元素序号
  tab?: string                   // 标签页标题
  thumb?: string                 // 该步骤截图的小缩略图（base64 data URL，可选）
}
export interface BrowserAgentState {
  enabled: boolean               // 功能是否启用（配置开关）
  status: 'idle' | 'running' | 'done' | 'error'
  task: string                   // 当前任务描述（无任务时为空）
  current_url: string            // 当前页面 URL
  tab_title: string              // 当前标签页标题
  tab_count: number              // 标签页数量
  started_at: string             // 任务开始时间
  updated_at: string             // 状态最近更新时间
  model: string                  // 使用的决策模型（工具模型池）
  steps: BrowserAgentStep[]      // 执行步骤日志
  real_browser?: boolean        // 是否处于双面板真浏览器模式（右面板已是真浏览器，画面由右侧浮层接管）
}
export async function fetchBrowserAgentState() {
  return request<{ success: boolean; state: BrowserAgentState }>('/browser-agent/state')
}
// 订阅浏览器代理实时状态（SSE 推送完整状态快照）
export function subscribeBrowserAgent(onState: (state: BrowserAgentState) => void): EventStreamController {
  return createResilientEventSource('/browser-agent/stream', {
    onMessage: (e) => {
      try {
        const data = JSON.parse(e.data)
        if (data.state) onState(data.state)
      } catch {
        // 忽略解析错误
      }
    },
  })
}
// 进/出浏览器代理页时，显式控制双面板真浏览器面板的显示与隐藏
export async function setBrowserAgentView(visible: boolean) {
  return request<{ success: boolean; visible: boolean }>(`/browser-agent/view?visible=${visible ? 1 : 0}`)
}
// ── 心灵（MVP：看 B 站）──
export interface PsycheState {
  enabled: boolean
  activity_kind: string
  activity_title: string
  activity_started_at: number
  activity_until: number
  activity_note: string
  recent_kind: string
  recent_title: string
  recent_summary: string
  recent_note: string
  recent_target?: string
  recent_at: number
  energy: number
  boredom: number
  curiosity: number
  social: number
  expression: number
  last_tick: number
  last_think_at: number
  sleeping: boolean
  auto_watch: boolean
  next_autowatch_at: number
  last_error: string
  updated_at: number
}
export interface PsycheAct {
  id: number
  ts: number
  activity: string
  target: string
  title: string
  result: string
  note: string
  ok: boolean
  tokens: number
  duration_ms: number
  error: string
}
export interface PsycheSpeakQuota {
  enabled: boolean
  today: number
  global_daily: number
  per_group_daily: number
  min_interval: number
}
export interface PsycheBudget {
  used: number
  limit: number
  ratio: number
  warn: boolean
  dormant: boolean
  reset_at: number
  checked_at: number
}
export interface PsycheStatusResponse {
  success: boolean
  message?: string
  enabled?: boolean
  state?: PsycheState
  recent_details?: unknown[]
  bili_events?: PsycheBiliEvent[]
  speak?: PsycheSpeakQuota
  budget?: PsycheBudget
  now_unix?: number
}
export async function fetchPsycheState() {
  return request<PsycheStatusResponse>('/psyche/state')
}
export interface PsycheWebResult {
  title: string
  url: string
  summary: string
  feeling: string
  tags: string[]
  key_points: string[]
  tokens: number
  duration_ms: number
  finished_at: number
}
export async function triggerPsycheWeb(url: string) {
  return request<{ success: boolean; result: PsycheWebResult }>('/psyche/web', { method: 'POST', body: JSON.stringify({ url }) })
}
export interface PsycheSearchResult {
  query: string
  summary: string
  feeling: string
  tags: string[]
  key_points: string[]
  tokens: number
  duration_ms: number
  finished_at: number
}
export async function triggerPsycheSearch(query: string) {
  return request<{ success: boolean; result: PsycheSearchResult }>('/psyche/web', { method: 'POST', body: JSON.stringify({ query }) })
}
export async function triggerPsycheWatch(payload: { bvid?: string; url?: string; random?: boolean }) {
  return request<{ success: boolean; result: { video: unknown; title?: string; url?: string; summary: { summary: string; feeling: string; tags: string[]; key_points?: string[] }; note_path?: string; subtitle_lines?: number; tokens: number; duration_ms: number } }>('/psyche/watch', { method: 'POST', body: JSON.stringify(payload) })
}
export interface PsycheSong {
  id: number
  name: string
  artist: string
  album?: string
  duration?: number
  url: string
}
export interface PsycheMusicResult {
  song: PsycheSong
  sites: string[]
  lyrics?: string[]
  comments?: { author: string; text: string; like: number }[]
  bili_video?: { title: string; owner_name: string; url: string }
  bili_comments?: { author: string; text: string; like: number }[]
  summary: { summary: string; feeling: string; tags: string[]; key_points?: string[] }
  tokens: number
  duration_ms: number
  finished_at: number
}
export async function triggerPsycheListen(payload: { query?: string; random?: boolean }) {
  return request<{ success: boolean; result: PsycheMusicResult }>('/psyche/listen', { method: 'POST', body: JSON.stringify(payload) })
}
export async function fetchPsycheActs(limit = 20, before?: number) {
  const cursor = before && before > 0 ? `&before=${before}` : ''
  return request<{ success: boolean; acts: PsycheAct[]; has_more?: boolean }>(`/psyche/acts?limit=${limit}${cursor}`)
}
export async function setPsycheEnabled(enabled: boolean) {
  return request<{ success: boolean; enabled: boolean }>('/psyche/enabled', { method: 'PUT', body: JSON.stringify({ enabled }) })
}
export interface PsycheStimulus {
  id: number
  kind: string
  ref_id: string
  url: string
  context: string
  group_id: string
  person_id: string
  sender_name: string
  interest: number
  status: string
  source?: string
  created_at: number
  opened_at: number
}
export async function fetchPsycheStimuli(status = 'pending', limit = 20) {
  return request<{ success: boolean; stimuli: PsycheStimulus[] }>(`/psyche/stimuli?status=${encodeURIComponent(status)}&limit=${limit}`)
}
export async function actPsycheStimulus(id: number, action: 'open' | 'ignore') {
  return request<{ success: boolean; result?: unknown }>(`/psyche/stimuli/${id}`, { method: 'POST', body: JSON.stringify({ action }) })
}
export interface PsychePendingOp {
  id: number
  ts: number
  op: string
  detail: string
  payload: string
  status: string
  resolved_at: number
}
export async function fetchPsychePending(status = 'pending') {
  return request<{ success: boolean; items: PsychePendingOp[] }>(`/psyche/pending?status=${encodeURIComponent(status)}`)
}
export async function actPsychePending(id: number, action: 'approve' | 'reject') {
  return request<{ success: boolean; message?: string }>(`/psyche/pending/${id}`, { method: 'POST', body: JSON.stringify({ action }) })
}
export interface PsycheBiliEvent {
  id: number
  kind: 'at' | 'reply'
  source_id: number
  rpid: number
  root_rpid: number
  aid: number
  bvid: string
  video_title: string
  actor_mid: number
  actor_name: string
  content: string
  my_comment?: string
  thread_text?: string
  watched?: boolean
  watch_summary?: string
  event_time: number
  status: string
  created_at: number
}
export interface PsycheBiliOutbox {
  id: number
  event_id: number
  kind: 'reply' | 'comment'
  aid: number
  bvid: string
  video_title: string
  root_rpid: number
  parent_rpid: number
  rpid: number
  content: string
  status: string
  test: boolean
  error?: string
  created_at: number
}
export interface PsycheBiliAccount {
  is_login: boolean
  mid: number
  name: string
}
export interface PsycheBiliMentionTarget {
  mid: string
  name: string
  relation: string
}
export async function fetchPsycheBiliWhitelist() {
  return request<{ success: boolean; items: PsycheBiliMentionTarget[] }>(`/psyche/bili/whitelist`)
}
export async function savePsycheBiliWhitelist(items: PsycheBiliMentionTarget[]) {
  return request<{ success: boolean; items?: PsycheBiliMentionTarget[]; message?: string }>(`/psyche/bili/whitelist`, {
    method: 'POST',
    body: JSON.stringify({ items }),
  })
}
export async function fetchPsycheBiliEvents(status = '') {
  return request<{ success: boolean; items: PsycheBiliEvent[] }>(`/psyche/bili/events?status=${encodeURIComponent(status)}`)
}
export async function fetchPsycheBiliOutbox(status = '') {
  return request<{ success: boolean; items: PsycheBiliOutbox[] }>(`/psyche/bili/outbox?status=${encodeURIComponent(status)}`)
}
export async function fetchPsycheBiliAccount() {
  return request<{ success: boolean; account: PsycheBiliAccount }>(`/psyche/bili/account`)
}
export interface PsycheBiliQRStart {
  success: boolean
  key?: string
  image?: string
  message?: string
}
export interface PsycheBiliQRPoll {
  success: boolean
  status?: 'waiting' | 'scanned' | 'expired' | 'success' | string
  account?: PsycheBiliAccount
  message?: string
}
export async function startPsycheBiliQRLogin() {
  return request<PsycheBiliQRStart>(`/psyche/bili/qr/start`, { method: 'POST' })
}
export async function pollPsycheBiliQRLogin(key: string) {
  return request<PsycheBiliQRPoll>(`/psyche/bili/qr/poll?key=${encodeURIComponent(key)}`)
}
export async function cleanupPsycheBiliTest() {
  return request<{ success: boolean; deleted?: number; message?: string }>(`/psyche/bili/cleanup`, { method: 'POST' })
}
export async function deletePsycheBiliOutbox(id: number) {
  return request<{ success: boolean; message?: string }>(`/psyche/bili/outbox/${id}`, { method: 'DELETE' })
}
export interface PsycheWish {
  id: number
  title: string
  detail?: string
  source: 'self' | 'user' | 'group' | 'private' | string
  status: string
  progress?: string
  direction?: string
  rounds_started?: number
  max_rounds?: number
  blocked_reason?: string
  blocker_rounds?: number
  last_round_at?: number
  created_at: number
  updated_at: number
}
export async function fetchPsycheWishes(status = '') {
  // 后端 /psyche/wishes 只接受 status，条数固定上限 50
  const q = status ? `?status=${encodeURIComponent(status)}` : ''
  return request<{ success: boolean; items: PsycheWish[] }>(`/psyche/wishes${q}`)
}
export async function actPsycheWish(action: 'add' | 'pause' | 'resume' | 'done' | 'drop' | 'delete', opts: { id?: number; title?: string } = {}) {
  return request<{ success: boolean; message?: string }>('/psyche/wishes', {
    method: 'POST',
    body: JSON.stringify({ action, ...opts }),
  })
}
export interface PsycheTaskBrief {
  objective: string
  why?: string
  project_dir?: string
  deliverable?: string
  inputs?: string[]
  reference_url?: string
  non_goals?: string[]
  done_when?: string[]
  wish_id?: number
  mode?: string
}

export interface PsycheResultCard {
  task_id: number
  verdict: string
  deliverable?: string
  title?: string
  summary?: string
  artifacts?: string[]
  missing?: string[]
  failure_code?: string
  next_hint?: string
  checks?: string[]
  changes?: string[]
}

export interface PsycheTask {
  id: number
  origin: string
  source_group: string
  requester: string
  goal: string
  target: string
  brief?: string
  title: string
  status: string
  step_no: number
  tokens_used: number
  // prompt_tokens 是累计发送的 prompt，cache_hit_tokens 是其中命中前缀缓存的部分。
  prompt_tokens?: number
  cache_hit_tokens?: number
  budget_tokens: number
  attempts: number
  last_error: string
  verdict?: string
  failure_code?: string
  wish_id?: number
  result: string
  created_at: number
  started_at: number
  updated_at: number
  finished_at: number
}

export interface PsycheTaskStep {
  i: number
  tool: string
  args?: string
  ok: boolean
  new?: boolean
  out?: string
  obs?: string
  ms?: number
}

export interface PsychePlanItem {
  text: string
  status: string
  note?: string
}

export interface PsycheTaskPlan {
  deliverables?: string[]
  inputs?: string[]
  steps?: string[]
  items?: PsychePlanItem[]
  done_when?: string[]
  reference_url?: string
}

export interface PsycheTaskDetail {
  task: PsycheTask
  brief?: PsycheTaskBrief
  plan?: PsycheTaskPlan
  verdict?: PsycheResultCard
  steps: PsycheTaskStep[]
  artifacts: string[]
  key_points: string[]
  feeling: string
  draft: string
  workspace: string
}

export async function fetchPsycheTasks(status = '', limit = 20) {
  const q = status ? `?status=${encodeURIComponent(status)}&limit=${limit}` : `?limit=${limit}`
  return request<{ success: boolean; tasks: PsycheTask[]; total: number }>(`/psyche/tasks${q}`)
}

export async function fetchPsycheTaskDetail(id: number) {
  return request<{ success: boolean } & PsycheTaskDetail>(`/psyche/tasks/${id}`)
}

export async function actPsycheTask(id: number, action: 'resume' | 'abandon') {
  return request<{ success: boolean; message?: string }>(`/psyche/tasks/${id}`, {
    method: 'POST',
    body: JSON.stringify({ action }),
  })
}

export async function deletePsycheTask(id: number) {
  return request<{ success: boolean; message?: string }>(`/psyche/tasks/${id}`, {
    method: 'DELETE',
  })
}

export async function createPsycheTask(goal: string, groupID = '') {
  return request<{ success: boolean; id: number }>('/psyche/tasks', {
    method: 'POST',
    body: JSON.stringify({ goal, group_id: groupID }),
  })
}

export interface PsycheThought {
  id: number
  ts: number
  kind: string
  content: string
  importance: number
  source: string
}
export async function fetchPsycheThoughts(limit = 20, before?: number) {
  const q = before ? `?limit=${limit}&before=${before}` : `?limit=${limit}`
  return request<{ success: boolean; thoughts: PsycheThought[]; has_more?: boolean }>(`/psyche/thoughts${q}`)
}
export interface PsycheThinkResult {
  thoughts: string[]
  intent: string
  tokens: number
}
export async function triggerPsycheThink() {
  return request<{ success: boolean; result?: PsycheThinkResult }>('/psyche/think', { method: 'POST' })
}
export interface PsycheDiary {
  id: number
  day: string
  content: string
  mood_summary: string
  thought_count: number
  created_at: number
}
export interface PsycheDiaryResult {
  diary: PsycheDiary
  reflections: string[]
  tokens: number
}
export async function fetchPsycheDiaries(limit = 10) {
  return request<{ success: boolean; diaries: PsycheDiary[] }>(`/psyche/diaries?limit=${limit}`)
}
export async function triggerPsycheDiary() {
  return request<{ success: boolean; result?: PsycheDiaryResult }>('/psyche/diary', { method: 'POST' })
}
export interface PsycheSelfCard {
  tastes: string[]
  doing: string[]
  caring: string[]
  narrative: string
  updated_at: number
}
export async function fetchPsycheSelf() {
  return request<{ success: boolean; self: PsycheSelfCard }>('/psyche/self')
}
export async function refreshPsycheSelf() {
  return request<{ success: boolean; self?: PsycheSelfCard }>('/psyche/self', { method: 'POST' })
}
export interface PsycheSpeakResult {
  text: string
  group_id: string
  group_name: string
  tokens: number
}
export async function triggerPsycheSpeak(groupID?: string) {
  return request<{ success: boolean; message?: string; result?: PsycheSpeakResult }>('/psyche/speak', {
    method: 'POST',
    body: JSON.stringify(groupID ? { group_id: groupID } : {}),
  })
}
