import { useState, useEffect, useCallback, useRef } from 'react'
import {
  Activity, Brain, Bot, FileText, RefreshCw, Eye, ChevronRight, ChevronDown,
  MessageSquare, Clock, ArrowLeft, ArrowRight, AtSign, Image, Search, X,
  Loader2, Send, Sparkles, XCircle, Users, User,
} from 'lucide-react'
import { fetchChatRecent, createEventSource, createResilientEventSource } from '../lib/api'
import { hasActiveTextSelection } from '../lib/selection'
import type { ChatMessage, PipelineEvent } from '../types/api'
import { Dialog } from '../components/ui/dialog'

interface StageEvent {
  session_id: string
  session_name: string
  stage: string
  detail: string
  round_text: string
  agent_state: string
  timestamp: number
  msg_id?: string
  preview_uri?: string
  preview_category?: string
  preview_time?: string
  response_summary?: string
  preview_html_uri?: string
  preview_txt_uri?: string
  preview_json_uri?: string
  token_estimate?: {
    prompt_chars: number
    completion_chars: number
    total_chars: number
    estimated_tokens: number
  }
  planner_thought?: string
  context_summary?: string
}

interface PreviewItem {
  html_path: string
  txt_path: string
  json_path?: string
  category: string
  time: string
  uri: string
  msg_id?: string
  response_summary?: string
  preview_html_uri?: string
  preview_txt_uri?: string
  preview_json_uri?: string
  token_estimate?: {
    prompt_chars: number
    completion_chars: number
    total_chars: number
    estimated_tokens: number
  }
  planner_thought?: string
  context_summary?: string
}

function formatRelativeTime(ts: number): string {
  const diff = Date.now() - ts
  if (diff < 10_000) return '刚刚'
  if (diff < 60_000) return `${Math.round(diff / 1000)}秒前`
  if (diff < 3600_000) return `${Math.round(diff / 60_000)}分钟前`
  return `${Math.round(diff / 3600_000)}小时前`
}

function formatTimestamp(ts: number): string {
  return new Date(ts).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

function truncate(s: string, n: number): string {
  if (!s) return ''
  return s.length > n ? s.slice(0, n) + '...' : s
}

function getAuthHeaders(): Record<string, string> {
  try {
    const token = localStorage.getItem('yf_auth_token')
    return token ? { 'Authorization': `Bearer ${token}` } : {}
  } catch {
    return {}
  }
}

export function Chat() {
  const [messages, setMessages] = useState<ChatMessage[]>([])
  const [msgsLoading, setMsgsLoading] = useState(true)

  const [stages, setStages] = useState<Map<string, StageEvent>>(new Map())
  const [sseConnected, setSseConnected] = useState(false)
  const [selectedGroup, setSelectedGroup] = useState<string | null>(null)

  const [previews, setPreviews] = useState<PreviewItem[]>([])
  const [previewContent, setPreviewContent] = useState<string | null>(null)
  const [previewType, setPreviewType] = useState<'html' | 'txt' | 'json'>('html')
  const [showPreview, setShowPreview] = useState(false)
  const [previewLoading, setPreviewLoading] = useState(false)
  const [previewError, setPreviewError] = useState('')

  const [detailMessage, setDetailMessage] = useState<ChatMessage | null>(null)
  const [expandedDetails, setExpandedDetails] = useState<Set<string>>(new Set())

  const [searchQuery, setSearchQuery] = useState('')
  const [sidebarCollapsed, setSidebarCollapsed] = useState(() => localStorage.getItem('yara-monitor-sidebar') !== 'false')
  const [defaultGroupSet, setDefaultGroupSet] = useState(false)
  const [msgsError, setMsgsError] = useState('')
  const [narrowLayout, setNarrowLayout] = useState(false)
  const [sidebarOpen, setSidebarOpen] = useState(false)
  const timelineRef = useRef<HTMLDivElement>(null)
  const seenMsgEventIds = useRef<Set<string>>(new Set())
  const lastPipelineEndAt = useRef<Map<string, number>>(new Map())

  // md 以下把侧栏收进抽屉，避免 220px 固定宽度挤出横向滚动
  useEffect(() => {
    const mq = window.matchMedia('(min-width: 768px)')
    const apply = () => {
      const isNarrow = !mq.matches
      setNarrowLayout(isNarrow)
      if (isNarrow) {
        setSidebarCollapsed(false)
      } else {
        setSidebarOpen(false)
      }
    }
    apply()
    mq.addEventListener('change', apply)
    return () => mq.removeEventListener('change', apply)
  }, [])

  // 系统通知（扩展模块工具调用结果，纯内存不落盘）
  const [systemNotifications, setSystemNotifications] = useState<Array<{type: string; content: string; module_id: string; timestamp: string}>>([])

  const loadMessages = useCallback(async (silent = false) => {
    // 用户正在拖选或已选中文本时跳过轮询刷新，避免列表重建把选区清掉
    if (silent && hasActiveTextSelection()) return
    if (!silent) setMsgsLoading(true)
    try {
      const data = await fetchChatRecent(200)
      setMessages(data.messages || [])
      setMsgsError('')
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err)
      setMsgsError(silent ? `消息轮询失败：${msg}` : `消息历史加载失败：${msg}`)
    } finally { if (!silent) setMsgsLoading(false) }
  }, [])

  useEffect(() => { loadMessages() }, [loadMessages])

  // 定期轮询消息（3秒），实现实时更新（静默模式，不显示加载动画）
  useEffect(() => {
    const timer = setInterval(() => loadMessages(true), 3000)
    return () => clearInterval(timer)
  }, [loadMessages])

  useEffect(() => {
    const es = createResilientEventSource('/monitor/stages/stream', {
      onOpen: () => setSseConnected(true),
      onError: () => setSseConnected(false),
      onMessage: (event) => {
        try {
          const evt: StageEvent = JSON.parse(event.data)
          if (evt.stage === 'preview_saved' && evt.preview_uri) {
            // 有选区时先不追加预览，避免详情面板重渲染打断复制
            if (hasActiveTextSelection()) return
            const newItem: PreviewItem = {
              html_path: '', txt_path: '',
              category: evt.preview_category || '',
              time: evt.preview_time || '',
              uri: evt.preview_uri || '',
              msg_id: evt.msg_id,
              response_summary: evt.response_summary,
              preview_html_uri: evt.preview_html_uri,
              preview_txt_uri: evt.preview_txt_uri,
              preview_json_uri: evt.preview_json_uri,
              token_estimate: evt.token_estimate,
              planner_thought: evt.planner_thought,
              context_summary: evt.context_summary,
            }
            setPreviews(prev => {
              // 用 json_path 去重，因为 URI 可能因 URL 编码差异而不同
              const key = newItem.preview_json_uri || newItem.uri
              if (prev.some(p => (p.preview_json_uri || p.uri) === key)) return prev
              const next = [newItem, ...prev]
              next.sort((a, b) => new Date(b.time).getTime() - new Date(a.time).getTime())
              // 限制最多保留 500 条，避免内存无限增长但也不会太快挤掉旧预览
              if (next.length > 500) next.length = 500
              return next
            })
            return
          }
          setStages(prev => {
            const next = new Map(prev)
            evt.stage === 'removed' ? next.delete(evt.session_id) : next.set(evt.session_id, evt)
            return next
          })
        } catch {}
      },
    })
    return () => { es.close(); setSseConnected(false) }
  }, [])

	  // 订阅 /messages/stream 获取 pipeline_start / pipeline_end 事件
	  useEffect(() => {
	    const msgEs = createEventSource('/messages/stream')
	    msgEs.onmessage = (event) => {
	      try {
	        const evt: PipelineEvent = JSON.parse(event.data)
	        // 按 SSE 事件 id 去重，重连回放不会重复应用旧事件
	        const eventId = event.lastEventId
	        if (eventId) {
	          if (seenMsgEventIds.current.has(eventId)) return
	          seenMsgEventIds.current.add(eventId)
	          if (seenMsgEventIds.current.size > 1000) seenMsgEventIds.current.clear()
	        }
	        if (evt.type === 'pipeline_start' || evt.type === 'pipeline_end') {
	          const sessID = evt.group_id || evt.sender_id || ''
	          if (!sessID) return
	          setStages(prev => {
	            const next = new Map(prev)
	            if (evt.type === 'pipeline_start') {
	              // 已结束回合的旧 start 事件不能把阶段重新置为 processing
	              const endedAt = lastPipelineEndAt.current.get(sessID) || 0
	              if (endedAt && (evt.created_at || 0) <= endedAt) return next
	              next.set(sessID, {
                session_id: sessID,
                session_name: evt.content ? evt.content.slice(0, 20) : sessID,
                stage: 'processing',
                detail: evt.content ? `处理中: ${evt.content.slice(0, 30)}` : '处理中...',
                round_text: '',
                agent_state: 'processing',
                timestamp: evt.created_at || Date.now(),
              })
	            } else if (evt.type === 'pipeline_end') {
	              const existing = next.get(sessID)
	              if (existing) {
	                next.set(sessID, {
	                  ...existing,
	                  stage: evt.should_reply ? 'replied' : 'skipped',
	                  detail: evt.should_reply ? (evt.reply_content || '已回复') : '未触发回复',
	                  agent_state: evt.should_reply ? 'replied' : 'skipped',
	                  timestamp: evt.created_at || Date.now(),
	                })
	              }
	            }
	            return next
	          })
	          // 处理完成后延迟 30 秒清除状态，给用户足够时间查看详情
          if (evt.type === 'pipeline_end') {
            lastPipelineEndAt.current.set(sessID, evt.created_at || Date.now())
            setTimeout(() => {
              setStages(prev => {
                const next = new Map(prev)
                const existing = next.get(sessID)
                if (existing && (existing.stage === 'replied' || existing.stage === 'skipped')) {
                  next.delete(sessID)
                }
                return next
              })
            }, 30000)
	          }
	        }
	      } catch {}
	    }
	    return () => { msgEs.close() }
		  }, [])

		  // 订阅系统通知（扩展模块工具调用结果，纯内存不落盘）
		  useEffect(() => {
		    const notifEs = createEventSource('/extensions/notifications/stream')
		    notifEs.onmessage = (event) => {
		      try {
		        const notif = JSON.parse(event.data)
		        setSystemNotifications(prev => [...prev.slice(-19), notif]) // 最多保留20条
		      } catch {}
		    }
		    return () => { notifEs.close() }
		  }, [])

  const loadPreviews = useCallback(async () => {
    // 详情面板内容也可能被选中，有选区时跳过刷新
    if (hasActiveTextSelection()) return
    try {
      const resp = await fetch('/api/monitor/previews', { headers: getAuthHeaders() })
      const data = await resp.json()
      if (data.success) {
        setPreviews(prev => {
          // 用 json_path 作主键去重，比 uri 更可靠（不受 URL 编码差异影响）
          const seen = new Set<string>(prev.map(p => p.preview_json_uri || p.uri))
          const merged = [...prev]
          for (const p of (data.previews || [])) {
            const key = p.preview_json_uri || p.uri
            if (!seen.has(key)) {
              seen.add(key)
              merged.push(p)
            }
          }
          merged.sort((a, b) => new Date(b.time).getTime() - new Date(a.time).getTime())
          // 限制最多保留 500 条，与 SSE 处理器保持一致，避免轮询截断详情
          if (merged.length > 500) merged.length = 500
          return merged
        })
      }
    } catch {}
  }, [])

  useEffect(() => { loadPreviews() }, [loadPreviews])

  // 定期轮询预览列表（5秒），确保 SSE 遗漏时也能同步
  useEffect(() => {
    const timer = setInterval(() => loadPreviews(), 5000)
    return () => clearInterval(timer)
  }, [loadPreviews])

  const viewPreview = useCallback(async (uri: string, type: 'html' | 'txt' | 'json') => {
    if (!uri) return
    setPreviewLoading(true)
    setPreviewError('')
    try {
      const resp = await fetch(uri, { headers: getAuthHeaders() })
      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status}`)
      }
      const content = await resp.text()
      if (type === 'json') {
        try {
          setPreviewContent(JSON.stringify(JSON.parse(content), null, 2))
        } catch {
          setPreviewContent(content)
        }
      } else {
        setPreviewContent(content)
      }
      setPreviewType(type)
      setShowPreview(true)
    } catch (err: any) {
      setPreviewError(`加载失败: ${err.message || '未知错误'}`)
      setPreviewContent(null)
      setShowPreview(true)
    } finally {
      setPreviewLoading(false)
    }
  }, [])

  const toggleDetail = (key: string) => {
    setExpandedDetails(prev => { const next = new Set(prev); next.has(key) ? next.delete(key) : next.add(key); return next })
  }

  const groupMap = new Map<string, ChatMessage[]>()
  for (const msg of messages) {
    const gid = msg.group_id || 'private'
    if (!groupMap.has(gid)) groupMap.set(gid, [])
    groupMap.get(gid)!.push(msg)
  }

  // 群列表：按最新消息时间排序（API 返回 DESC，msgs[0] 即最新）
  const groupList = Array.from(groupMap.entries())
    .map(([gid, msgs]) => {
      const lastMsg = msgs[0]
      const groupName = msgs.find(m => m.group_name)?.group_name || ''
      const stage = stages.get(gid)
      return {
        id: gid,
        name: gid === 'private' ? '私聊' : (groupName || gid),
        msgCount: msgs.length,
        lastTime: lastMsg?.timestamp || 0,
        lastContent: lastMsg?.content || '',
        isActive: stage != null && stage.stage !== 'removed',
        stage,
      }
    })
    .sort((a, b) => b.lastTime - a.lastTime)

  // 默认选中最新聊天的群（API 返回 DESC，msgs[0] 即最新）
  useEffect(() => {
    // 仅在尚未设置默认群且消息已加载且有群列表时执行
    if (defaultGroupSet || messages.length === 0) return
    const groups = Array.from(groupMap.entries())
      .map(([gid, msgs]) => {
        const lastMsg = msgs[0]
        return { id: gid, lastTime: lastMsg?.timestamp || 0 }
      })
      .sort((a, b) => b.lastTime - a.lastTime)
    if (groups.length > 0) {
      setSelectedGroup(groups[0].id)
      setDefaultGroupSet(true)
    }
  }, [messages.length, defaultGroupSet, selectedGroup])

  const filteredMessages = selectedGroup
    ? messages.filter(m => (m.group_id || 'private') === selectedGroup)
    : messages
  const searchedMessages = searchQuery
    ? filteredMessages.filter(m => m.content.toLowerCase().includes(searchQuery.toLowerCase()) || m.sender.toLowerCase().includes(searchQuery.toLowerCase()))
    : filteredMessages

  // 精确匹配：消息是否有关联的预览（仅按 msg_id 精确匹配）
  // 用于「详情」徽章显示——只有真正触发了处理的消息才显示
  const hasExactPreview = (msg: ChatMessage): boolean => {
    const expectedCategory = msg.direction === 'in' ? 'planner' : 'replyer'
    // 出站消息：优先用 reply_to_msg_id 精确关联触发回复的入站消息
    // 入站消息：直接用自身 ID
    // 兼容旧出站数据（无 reply_to_msg_id）：退回到最近入站消息的 ID
    const matchMsgId = msg.direction === 'in'
      ? msg.id
      : (msg.reply_to_msg_id || (() => {
          const sessID = msg.group_id || msg.sender_id
          const msgTime = msg.timestamp
          const prevIn = messages
            .filter(m => m.direction === 'in' && (m.group_id || m.sender_id) === sessID && m.timestamp <= msgTime && m.id !== msg.id)
            .sort((a, b) => b.timestamp - a.timestamp)[0]
          return prevIn?.id
        })())

    // 仅按 msg_id 精确匹配，不进行时间窗口回退
    // 这确保只有真正触发了管线的消息才显示「详情」徽章
    // 同批次中较早的消息（如 👀）不会拿到后续消息的预览
    return !!(matchMsgId && previews.some(p => p.msg_id === matchMsgId && p.category === expectedCategory))
  }

  const getRelatedPreviews = (msg: ChatMessage): PreviewItem[] => {
    const expectedCategory = msg.direction === 'in' ? 'planner' : 'replyer'

    // 确定用于匹配预览的 ID
    const resolveMatchId = (): string | undefined => {
      if (msg.direction === 'in') return msg.id
      if (msg.reply_to_msg_id) return msg.reply_to_msg_id
      const sessID = msg.group_id || msg.sender_id
      const msgTime = msg.timestamp
      const prevIn = messages
        .filter(m => m.direction === 'in' && (m.group_id || m.sender_id) === sessID && m.timestamp <= msgTime && m.id !== msg.id)
        .sort((a, b) => b.timestamp - a.timestamp)[0]
      return prevIn?.id || msg.id
    }

    const matchMsgId = resolveMatchId()

    // 精确匹配：matchMsgId + category 同时匹配
    if (matchMsgId) {
      const byMsgID = previews.filter(p => p.msg_id === matchMsgId && p.category === expectedCategory)
      if (byMsgID.length > 0) {
        // 去重：同一 category 只保留最新一条（按时间排序），避免 Planner 堆叠
        const latest = byMsgID.sort((a, b) => new Date(b.time).getTime() - new Date(a.time).getTime())[0]
        return [latest]
      }
      if (msg.direction === 'in') {
        const sessID = msg.group_id || msg.sender_id
        const msgTime = msg.timestamp
        const hasLaterInBatch = messages.some(m =>
          m.direction === 'in' &&
          m.id !== msg.id &&
          (m.group_id || m.sender_id) === sessID &&
          m.timestamp > msgTime &&
          m.timestamp - msgTime < 30_000
        )
        if (hasLaterInBatch) return []
      }
    }

    // 退回到时间窗口匹配
    const sessID = msg.group_id || msg.sender_id
    const msgTime = msg.timestamp
    const matched = previews.filter(p => {
      if (p.category !== expectedCategory) return false
      const pTime = new Date(p.time).getTime()
      return Math.abs(pTime - msgTime) < 3_000 && p.uri.includes(sessID)
    })

    if (msg.direction === 'in' && matched.length > 0) {
      const hasLaterInBatch = messages.some(m =>
        m.direction === 'in' &&
        m.id !== msg.id &&
        (m.group_id || m.sender_id) === sessID &&
        m.timestamp > msgTime &&
        m.timestamp - msgTime < 30_000
      )
      if (hasLaterInBatch) return []
    }

    // 去重：同一 category 只保留最新一条
    if (matched.length > 1) {
      const latest = matched.sort((a, b) => new Date(b.time).getTime() - new Date(a.time).getTime())[0]
      return [latest]
    }
    return matched
  }

  const selectedStage = selectedGroup ? stages.get(selectedGroup) : undefined

  const stats = {
    messages: filteredMessages.length,
    inCount: filteredMessages.filter(m => m.direction === 'in').length,
    outCount: filteredMessages.filter(m => m.direction === 'out').length,
    previews: previews.length,
    plannerCount: previews.filter(p => p.category === 'planner').length,
    replyerCount: previews.filter(p => p.category === 'replyer').length,
    groups: groupList.length,
  }

  return (
    <div className="relative flex h-[calc(100vh-140px)] gap-4 p-4">
      {narrowLayout && sidebarOpen && (
        <div
          className="absolute inset-0 z-30 bg-black/40"
          onClick={() => setSidebarOpen(false)}
          aria-hidden="true"
        />
      )}
      <div className={`flex flex-col rounded-2xl card card-glow transition-all duration-200 overflow-hidden ${narrowLayout ? `absolute inset-y-0 left-0 z-40 w-[240px] ${sidebarOpen ? 'translate-x-0' : '-translate-x-full'}` : 'shrink-0'}`}
        style={narrowLayout ? undefined : { width: sidebarCollapsed ? '52px' : '220px', minWidth: sidebarCollapsed ? '52px' : '220px' }}>
        <div className="flex items-center gap-2 px-2 py-3 border-b shrink-0" style={{ borderColor: 'hsl(var(--border) / 0.3)' }}>
          {!sidebarCollapsed && <Users className="h-4 w-4 shrink-0" style={{ color: 'hsl(var(--primary))' }} />}
          {!sidebarCollapsed && <span className="text-sm font-semibold">群聊</span>}
          {sseConnected && !sidebarCollapsed && <span className="flex h-2 w-2 rounded-full bg-emerald-500 shrink-0 animate-pulse" />}
          {!narrowLayout && <button onClick={() => { setSidebarCollapsed(v => { localStorage.setItem('yara-monitor-sidebar', String(!v)); return !v }) }}
            className="shrink-0 rounded-lg p-1.5 flex items-center justify-center transition-colors hover:bg-accent/20"
            style={{ marginLeft: sidebarCollapsed ? 'auto' : 'auto', marginRight: sidebarCollapsed ? 'auto' : '0' }}
            title={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏'}>
            {sidebarCollapsed ? <ChevronRight className="h-3.5 w-3.5" style={{ color: 'hsl(var(--text-muted))' }} /> : <ChevronDown className="h-3.5 w-3.5" style={{ color: 'hsl(var(--text-muted))' }} />}
          </button>}
        </div>

        <div className="flex-1 overflow-auto p-1.5 space-y-0.5">
          {groupList.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-8 gap-2">
              <Users className="h-6 w-6 opacity-20" style={{ color: 'hsl(var(--text-muted))' }} />
              {!sidebarCollapsed && <p className="text-xs text-center" style={{ color: 'hsl(var(--text-muted))' }}>暂无会话</p>}
            </div>
          ) : (
            groupList.map(group => {
              const isSelected = selectedGroup === group.id
              return (
                <button key={group.id}
                  onClick={() => { setSelectedGroup(isSelected ? null : group.id); if (narrowLayout) setSidebarOpen(false) }}
                  title={group.name}
                  className="w-full rounded-lg text-left text-xs transition-colors hover:bg-accent/20"
                  style={{
                    background: isSelected ? 'hsl(var(--primary) / 0.1)' : 'transparent',
                    border: isSelected ? '1px solid hsl(var(--primary) / 0.25)' : '1px solid transparent',
                    padding: sidebarCollapsed ? '6px' : '6px 8px',
                  }}>
                  <div className="flex items-center gap-2" style={{ justifyContent: sidebarCollapsed ? 'center' : 'space-between' }}>
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="relative flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-xs font-semibold"
                        style={{ background: group.isActive ? 'hsl(var(--primary) / 0.12)' : 'hsl(var(--text-muted) / 0.08)', color: group.isActive ? 'hsl(var(--primary))' : 'hsl(var(--text-muted))' }}>
                        {group.id === 'private'
                          ? <User className="h-3.5 w-3.5" />
                          : <span>{group.name.slice(0, 1)}</span>}
                        {group.isActive && <span className="absolute -right-0.5 -top-0.5 h-2 w-2 rounded-full bg-emerald-500 ring-2 ring-background" />}
                      </span>
                      {!sidebarCollapsed && (
                        <div className="min-w-0">
                          <div className="truncate font-medium text-xs" style={{ color: isSelected ? 'hsl(var(--primary))' : 'hsl(var(--text-primary))' }}>
                            {group.name}
                          </div>
                          <div className="truncate text-[10px]" style={{ color: 'hsl(var(--text-muted))' }}>
                            {truncate(group.lastContent, 16)}
                          </div>
                        </div>
                      )}
                    </div>
                    {!sidebarCollapsed && (
                      <span className="badge text-[10px] shrink-0" style={{ background: 'hsl(var(--primary) / 0.08)', color: 'hsl(var(--primary))' }}>{group.msgCount}</span>
                    )}
                  </div>
                </button>
              )
            })
          )}
        </div>

        <div className="border-t px-2 py-2 shrink-0" style={{ borderColor: 'hsl(var(--border) / 0.3)' }}>
          {!sidebarCollapsed ? (
            <div className="flex items-center justify-between text-[10px]" style={{ color: 'hsl(var(--text-muted))' }}>
              <span>{stats.groups} 个群</span>
              <div className="flex gap-1">
                <span style={{ color: 'hsl(var(--primary))' }}>预览 {stats.previews}</span>
              </div>
            </div>
          ) : (
            <div className="flex justify-center">
              <span className="text-[10px]" style={{ color: 'hsl(var(--text-muted))' }}>{stats.groups}</span>
            </div>
          )}
        </div>
      </div>

      <div className="flex-1 flex flex-col min-w-0">
        <div className="flex items-center gap-3 mb-3 flex-wrap">
          {narrowLayout && (
            <button onClick={() => setSidebarOpen(v => !v)} className="btn btn-outline text-xs flex items-center gap-1" title="会话列表">
              <Users className="h-3.5 w-3.5" />会话
            </button>
          )}
          <div className="flex items-center gap-4 text-sm">
            <span className="flex items-center gap-1.5" style={{ color: 'hsl(var(--text-muted))' }}><MessageSquare className="h-3.5 w-3.5" />{stats.messages}</span>
            <span className="flex items-center gap-1.5" style={{ color: 'hsl(var(--primary))' }}><ArrowLeft className="h-3.5 w-3.5" />{stats.inCount}</span>
            <span className="flex items-center gap-1.5" style={{ color: 'hsl(var(--accent))' }}><ArrowRight className="h-3.5 w-3.5" />{stats.outCount}</span>
          </div>
          <div className="ml-auto flex items-center gap-2">
            <div className="relative">
              <Search className="absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5" style={{ color: 'hsl(var(--text-muted))' }} />
              <input value={searchQuery} onChange={e => setSearchQuery(e.target.value)}
                placeholder="搜索消息..." className="input text-xs pl-7 pr-6 w-48" />
              {searchQuery && <button onClick={() => setSearchQuery('')} className="absolute right-2 top-1/2 -translate-y-1/2"><X className="h-3 w-3" style={{ color: 'hsl(var(--text-muted))' }} /></button>}
            </div>
            <button onClick={() => loadMessages()} className="btn btn-outline text-xs flex items-center gap-1"><RefreshCw className="h-3.5 w-3.5" />刷新</button>
          </div>
        </div>

        {msgsError && (
          <div className="mb-3 rounded-xl px-4 py-2 text-xs break-words"
            style={{ background: 'hsl(0 84% 60% / 0.08)', border: '1px solid hsl(0 84% 60% / 0.2)', color: 'hsl(0 84% 60%)' }}>
            {msgsError}
          </div>
        )}

        {selectedGroup && selectedStage && (selectedStage.stage !== 'removed') && (
          <div className="mb-3 rounded-xl px-4 py-2.5 flex items-center gap-2 flex-wrap" style={{ background: selectedStage.stage === 'replied' ? 'hsl(var(--success) / 0.06)' : selectedStage.stage === 'skipped' ? 'hsl(var(--text-muted) / 0.06)' : 'hsl(var(--primary) / 0.06)', border: `1px solid ${selectedStage.stage === 'replied' ? 'hsl(var(--success) / 0.15)' : selectedStage.stage === 'skipped' ? 'hsl(var(--text-muted) / 0.15)' : 'hsl(var(--primary) / 0.15)'}` }}>
            <span className="badge text-[10px] flex items-center gap-1" style={{ background: selectedStage.stage === 'replied' ? 'hsl(var(--success) / 0.12)' : selectedStage.stage === 'skipped' ? 'hsl(var(--text-muted) / 0.12)' : 'hsl(var(--primary) / 0.12)', color: selectedStage.stage === 'replied' ? 'hsl(var(--success))' : selectedStage.stage === 'skipped' ? 'hsl(var(--text-muted))' : 'hsl(var(--primary))' }}>
              {selectedStage.stage === 'replied' ? <><Send className="h-3 w-3" />已回复</> : selectedStage.stage === 'skipped' ? <><XCircle className="h-3 w-3" />跳过</> : selectedStage.stage === 'planner' ? <><Brain className="h-3 w-3" />规划器</> : selectedStage.stage === 'replyer' ? <><Bot className="h-3 w-3" />回复器</> : <><Loader2 className="h-3 w-3 animate-spin" />处理中</>}
            </span>
            {selectedStage.agent_state && <span className="badge text-[10px]">{selectedStage.agent_state}</span>}
            {selectedStage.detail && <span className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>{selectedStage.detail}</span>}
            <span className="ml-auto text-[10px]" style={{ color: 'hsl(var(--text-muted))' }}>{formatRelativeTime(selectedStage.timestamp)}</span>
          </div>
        )}

        <div className="flex-1 rounded-2xl card card-glow overflow-auto" ref={timelineRef}>
          {msgsLoading ? (
            <div className="flex items-center justify-center py-20"><Loader2 className="h-6 w-6 animate-spin" style={{ color: 'hsl(var(--primary))' }} /><span className="ml-2" style={{ color: 'hsl(var(--text-muted))' }}>加载中...</span></div>
          ) : searchedMessages.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-20 gap-3">
              <Clock className="h-10 w-10 opacity-30" />
              <p className="text-sm" style={{ color: 'hsl(var(--text-muted))' }}>暂无聊天记录</p>
              <p className="text-xs opacity-60" style={{ color: 'hsl(var(--text-muted))' }}>当机器人处理新消息时，记录会实时展示在这里</p>
            </div>
          ) : (
            <div className="p-4 space-y-2">
              {/* 系统通知（扩展模块工具调用结果，纯内存不落盘） */}
              {systemNotifications.map((notif, ni) => (
                <div key={`sys-notif-${ni}`} className="flex items-center gap-2 rounded-lg px-4 py-2 text-xs animate-in fade-in"
                  style={{
                    background: notif.type === 'warning' ? 'hsl(48 96% 89% / 0.08)' : 'hsl(var(--primary) / 0.05)',
                    border: `1px solid ${notif.type === 'warning' ? 'hsl(48 96% 53% / 0.2)' : 'hsl(var(--primary) / 0.12)'}`,
                  }}>
                  <span className="text-sm shrink-0">{notif.type === 'warning' ? '⚠️' : '🔔'}</span>
                  <span className="flex-1" style={{ color: notif.type === 'warning' ? '#facc15' : 'hsl(var(--text-secondary))' }}>
                    {notif.content}
                  </span>
                  <span className="text-[10px] shrink-0" style={{ color: 'hsl(var(--text-muted))' }}>
                    {notif.module_id ? `[${notif.module_id.split('.').pop()}]` : ''} {notif.timestamp ? new Date(notif.timestamp).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : ''}
                  </span>
                </div>
              ))}
              {searchedMessages.map((msg, idx) => {
                const isDetailOpen = detailMessage?.id === msg.id
                const relatedPreviews = isDetailOpen ? getRelatedPreviews(msg) : []
                const hasExact = hasExactPreview(msg)

                return (
                  <div key={msg.id || `msg-${idx}`}>
                    <div className="flex items-start gap-3 rounded-xl px-4 py-2.5 cursor-pointer transition-colors hover:brightness-110"
                      onClick={() => setDetailMessage(isDetailOpen ? null : msg)}
                      style={{ background: msg.direction === 'in' ? 'hsl(var(--primary) / 0.03)' : 'hsl(var(--accent) / 0.03)', border: `1px solid ${isDetailOpen ? (msg.direction === 'in' ? 'hsl(var(--primary) / 0.2)' : 'hsl(var(--accent) / 0.2)') : (msg.direction === 'in' ? 'hsl(var(--primary) / 0.08)' : 'hsl(var(--accent) / 0.08)')}` }}>
                      <div className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full"
                        style={{ background: msg.direction === 'in' ? 'hsl(var(--primary) / 0.12)' : 'hsl(var(--accent) / 0.12)', color: msg.direction === 'in' ? 'hsl(var(--primary))' : 'hsl(var(--accent))' }}>
                        {msg.direction === 'in' ? <MessageSquare className="h-3 w-3" /> : <Send className="h-3 w-3" />}
                      </div>
                      <div className="flex-1 min-w-0">
                        <div className="flex items-center gap-2 mb-0.5 flex-wrap">
                          <span className="text-xs font-medium">{msg.sender || msg.sender_id}</span>
                          {msg.is_at_me && <span className="badge badge-pink text-[10px]"><AtSign className="h-2.5 w-2.5 inline mr-0.5" />@我</span>}
                          {msg.has_image && <span className="badge badge-blue text-[10px]"><Image className="h-2.5 w-2.5 inline mr-0.5" />图片</span>}
                          {hasExact && <span className="badge text-[10px]" style={{ background: 'hsl(var(--primary) / 0.08)', color: 'hsl(var(--primary))' }}><Eye className="h-2.5 w-2.5 inline mr-0.5" />详情</span>}
                          <span className="text-[10px] ml-auto" style={{ color: 'hsl(var(--text-muted))' }}>{formatTimestamp(msg.timestamp)}</span>
                        </div>
                        <p className="text-sm leading-relaxed whitespace-pre-wrap break-words">{msg.content}</p>
                      </div>
                    </div>

                    {isDetailOpen && relatedPreviews.length > 0 && (
                      <div className="ml-9 mt-1 mb-2 rounded-xl overflow-hidden"
                        style={{ background: 'hsl(var(--surface))', border: '1px solid hsl(var(--border) / 0.3)' }}>
                        <div className="flex items-center gap-2 px-4 py-2 border-b" style={{ borderColor: 'hsl(var(--border) / 0.2)' }}>
                          <Activity className="h-3.5 w-3.5" style={{ color: 'hsl(var(--primary))' }} />
                          <span className="text-xs font-semibold">处理过程</span>
                          <button onClick={() => setDetailMessage(null)} className="ml-auto"><XCircle className="h-3.5 w-3.5 hover:text-primary" style={{ color: 'hsl(var(--text-muted))' }} /></button>
                        </div>

                        <div className="p-3 space-y-1.5">
                            {relatedPreviews.map((p, pi) => {
                              const isPlanner = p.category === 'planner'
                              const detailKey = `detail-${msg.id}-${pi}`
                              const isExpanded = expandedDetails.has(detailKey)

                              return (
                                <div key={pi} className="rounded-lg overflow-hidden"
                                  style={{ borderLeft: `3px solid ${isPlanner ? 'hsl(var(--primary))' : 'hsl(var(--accent))'}`, background: isPlanner ? 'hsl(var(--primary) / 0.04)' : 'hsl(var(--accent) / 0.04)' }}>
                                  <div className="flex items-center gap-2 px-3 py-1.5 cursor-pointer"
                                    onClick={() => toggleDetail(detailKey)}>
                                    {isPlanner
                                      ? <Brain className="h-3.5 w-3.5 shrink-0" style={{ color: 'hsl(var(--primary))' }} />
                                      : <Sparkles className="h-3.5 w-3.5 shrink-0" style={{ color: 'hsl(var(--accent))' }} />}
                                    <span className="text-[11px] font-semibold" style={{ color: isPlanner ? 'hsl(var(--primary))' : 'hsl(var(--accent))' }}>
                                      {isPlanner ? '规划器' : '回复器'}
                                    </span>
                                    <span className="text-[10px]" style={{ color: 'hsl(var(--text-muted))' }}>{p.time}</span>
                                    <span className="ml-auto flex items-center gap-1">
                                      <button onClick={e => { e.stopPropagation(); viewPreview(p.preview_html_uri || p.uri, 'html') }} className="btn btn-outline text-[10px] px-2 py-0.5"><Eye className="h-3 w-3" />Prompt</button>
                                      <button onClick={e => { e.stopPropagation(); viewPreview(p.preview_txt_uri || p.uri.replace('.html', '.txt'), 'txt') }} className="btn btn-outline text-[10px] px-2 py-0.5"><FileText className="h-3 w-3" /></button>
                                      {p.preview_json_uri && (
                                        <button onClick={e => { e.stopPropagation(); viewPreview(p.preview_json_uri!, 'json') }} className="btn btn-outline text-[10px] px-2 py-0.5" title="JSON 结构">{'{ }'}</button>
                                      )}
                                      {isExpanded ? <ChevronDown className="h-3 w-3" style={{ color: 'hsl(var(--text-muted))' }} /> : <ChevronRight className="h-3 w-3" style={{ color: 'hsl(var(--text-muted))' }} />}
                                    </span>
                                  </div>
                                  {!isPlanner && p.context_summary && isExpanded && (
                                    <div className="mx-3 mb-2 p-2.5 rounded-lg" style={{ background: 'hsl(var(--accent) / 0.06)' }}>
                                      <div className="flex items-center gap-2 mb-1.5">
                                        <MessageSquare className="h-3.5 w-3.5" style={{ color: 'hsl(var(--accent))' }} />
                                        <span className="text-[11px] font-semibold" style={{ color: 'hsl(var(--accent))' }}>对话历史摘要</span>
                                      </div>
                                      <div className="text-[11px] leading-relaxed whitespace-pre-wrap" style={{ color: 'hsl(var(--text-secondary))', maxHeight: '200px', overflow: 'auto' }}>
                                        {p.context_summary}
                                      </div>
                                    </div>
                                  )}
                                  {p.response_summary && !isExpanded && (
                                    <div className="px-3 pb-1.5 text-[11px] leading-relaxed" style={{ color: 'hsl(var(--text-muted))', maxHeight: '2.5em', overflow: 'hidden' }}>
                                      {truncate(p.response_summary, 120)}
                                    </div>
                                  )}
                                  {isExpanded && p.response_summary && (
                                    <div className="mx-3 mb-2 p-2.5 rounded-lg text-[11px] leading-relaxed whitespace-pre-wrap"
                                      style={{ background: isPlanner ? 'hsl(var(--primary) / 0.06)' : 'hsl(var(--accent) / 0.06)', color: 'hsl(var(--text-secondary))' }}>
                                      {p.response_summary}
                                    </div>
                                  )}
                                  {isPlanner && p.planner_thought && isExpanded && (
                                    <div className="mx-3 mb-2 p-2.5 rounded-lg" style={{ background: 'hsl(var(--primary) / 0.06)' }}>
                                      <div className="flex items-center gap-2 mb-1.5">
                                        <Brain className="h-3.5 w-3.5" style={{ color: 'hsl(var(--primary))' }} />
                                        <span className="text-[11px] font-semibold" style={{ color: 'hsl(var(--primary))' }}>推理过程</span>
                                      </div>
                                      <div className="text-[11px] leading-relaxed whitespace-pre-wrap" style={{ color: 'hsl(var(--text-secondary))', maxHeight: '200px', overflow: 'auto' }}>
                                        {p.planner_thought}
                                      </div>
                                    </div>
                                  )}
                                </div>
                              )
                            })}
                          </div>
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          )}
        </div>

      </div>

      {showPreview && (
        <Dialog
          open={showPreview}
          onOpenChange={(v) => { if (!v) { setShowPreview(false); setPreviewError('') } }}
          contentClassName="max-w-4xl"
          overlayClassName="bg-black/40 backdrop-blur-sm animate-fade-in"
          scrollable={false}
          labelledBy="chat-preview-title"
        >
          <div className="rounded-xl shadow-lg w-full max-h-[85vh] flex flex-col"
            style={{ background: 'hsl(var(--surface))', border: '1px solid hsl(var(--border))' }}
          >
            <div className="flex items-center justify-between px-5 py-3 border-b shrink-0" style={{ borderColor: 'hsl(var(--border))' }}>
              <div className="flex items-center gap-2">
                <Eye className="h-4 w-4" style={{ color: 'hsl(var(--primary))' }} />
                <h3 id="chat-preview-title" className="text-sm font-semibold">Prompt 预览</h3>
                <span className="badge text-[10px]">{previewType.toUpperCase()}</span>
              </div>
              <div className="flex items-center gap-2">
                {previewContent && (
                  <button onClick={() => navigator.clipboard.writeText(previewContent)} className="text-xs px-3 py-1 rounded-lg" style={{ background: 'hsl(var(--surface-hover))', color: 'hsl(var(--text-secondary))' }}>
                    复制全部
                  </button>
                )}
                <button onClick={() => { setShowPreview(false); setPreviewError('') }} className="text-xs px-3 py-1 rounded-lg" style={{ background: 'hsl(var(--surface-hover))', color: 'hsl(var(--text-secondary))' }}>关闭</button>
              </div>
            </div>
            <div className="flex-1 overflow-auto p-5">
              {previewLoading ? (
                <div className="flex items-center justify-center py-20"><Loader2 className="h-6 w-6 animate-spin" style={{ color: 'hsl(var(--primary))' }} /></div>
              ) : previewError ? (
                <div className="flex flex-col items-center justify-center py-20 gap-3">
                  <XCircle className="h-10 w-10" style={{ color: 'hsl(var(--error))' }} />
                  <p className="text-sm" style={{ color: 'hsl(var(--error))' }}>{previewError}</p>
                </div>
              ) : previewContent ? (
                previewType === 'html' ? (
                  <iframe srcDoc={previewContent} className="w-full rounded-lg" style={{ border: '1px solid hsl(var(--border))', background: '#0f172a', height: '60vh', minHeight: '200px' }} sandbox="allow-same-origin allow-scripts" />
                ) : (
                  <pre className="text-xs whitespace-pre-wrap font-mono p-4 rounded-lg" style={{ background: '#0f172a', color: '#e2e8f0', maxHeight: '60vh', overflow: 'auto' }}>{previewContent}</pre>
                )
              ) : null}
            </div>
          </div>
        </Dialog>
      )}
    </div>
  )
}
