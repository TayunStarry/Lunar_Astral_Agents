import { useState, useRef, useEffect, useCallback, useMemo } from 'react'
import { useNavigate } from 'react-router-dom'
import { Send, Trash2, User, Bot, Sparkles, X, ArrowLeft, Paperclip, Loader2, Plug, Wrench, Mic } from 'lucide-react'
import {
  sendLocalChat, getLocalChatHistory, clearLocalChatHistory, cancelLocalChat,
  uploadLocalChatMedia, withAuthToken, createEventSource,
  getLocalChatMCP, setLocalChatMCPEnabled, setLocalChatMCPServerEnabled,
  getLocalChatIdentity, setLocalChatIdentity,
  getLocalChatOffice, setLocalChatOffice,
  fetchBotConfig,
} from '../lib/api'
import type { LocalChatAttachment, LocalChatEvent, LocalChatIdentity, LocalChatMCPState, LocalChatOffice, LocalChatToolTrace } from '../types/api'
import { Dialog } from '../components/ui/dialog'

interface Message {
  id: string
  role: 'user' | 'assistant'
  content: string
  // 历史回退路径可能没有时间戳，缺省时展示“时间未知”，不伪造当前时间
  timestamp?: number
  turnId?: string
  attachments?: LocalChatAttachment[]
  toolTrace?: LocalChatToolTrace[]
  source?: string
}

interface PendingAttachment extends LocalChatAttachment {
  name?: string
}

function mergeAttachments(existing?: LocalChatAttachment[], incoming?: LocalChatAttachment[]) {
  const merged = [...(existing || [])]
  for (const att of incoming || []) {
    if (merged.some(item => (item.media_id && att.media_id && item.media_id === att.media_id) || item.url === att.url)) continue
    merged.push(att)
  }
  return merged
}

function MessageAttachments({ attachments, isUser }: { attachments?: LocalChatAttachment[]; isUser: boolean }) {
  if (!attachments || attachments.length === 0) return null
  return (
    <div className={`flex flex-col gap-2 mt-1.5 ${isUser ? 'items-end' : 'items-start'}`}>
      {attachments.map((att, index) => {
        const src = withAuthToken(att.url)
        if (att.kind === 'audio') {
          return (
            <audio
              key={`${att.url}_${index}`}
              controls
              preload="metadata"
              src={src}
              className="max-w-[260px] rounded-xl"
            />
          )
        }
        return (
          <img
            key={`${att.url}_${index}`}
            src={src}
            alt={att.tag || att.description || '图片'}
            className="max-h-48 max-w-[240px] rounded-xl object-cover"
            style={{ border: '1px solid hsl(var(--border) / 0.5)' }}
          />
        )
      })}
    </div>
  )
}

function ToolTraceBlock({ traces, isUser }: { traces?: LocalChatToolTrace[]; isUser: boolean }) {
  if (!traces || traces.length === 0) return null
  const totalMs = traces.reduce((sum, item) => sum + (item.duration_ms || 0), 0)
  return (
    <details
      className={`mt-1.5 w-full rounded-xl px-3 py-2 text-[11px] ${isUser ? 'self-end' : 'self-start'}`}
      style={{
        background: 'hsl(var(--surface-elevated) / 0.55)',
        border: '1px solid hsl(var(--border) / 0.5)',
        maxWidth: '100%',
      }}
    >
      <summary className="flex items-center gap-1.5 cursor-pointer select-none"
        style={{ color: 'hsl(var(--text-muted))' }}>
        <Wrench className="h-3 w-3" />
        工具过程 · {traces.length} 步 · {totalMs} ms
      </summary>
      <div className="mt-2 space-y-1.5 max-h-64 overflow-y-auto pr-1">
        {traces.map((trace, index) => (
          <div
            key={`${trace.name}_${index}`}
            className="rounded-lg px-2 py-1.5"
            style={{ background: 'hsl(var(--surface))', border: '1px solid hsl(var(--border) / 0.4)' }}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium" style={{ color: 'hsl(var(--text-primary))' }}>{trace.name}</span>
              <span style={{ color: trace.success ? 'hsl(142, 76%, 45%)' : 'hsl(0, 84%, 60%)' }}>
                {trace.duration_ms} ms · {trace.success ? '成功' : '失败'}
              </span>
            </div>
            {trace.arguments && (
              <div className="mt-1 break-all" style={{ color: 'hsl(var(--text-muted))' }}>
                参数：{trace.arguments}
              </div>
            )}
            {trace.result && (
              <div className="mt-1 whitespace-pre-wrap break-words" style={{ color: 'hsl(var(--text-secondary))' }}>
                结果：{trace.result}
              </div>
            )}
          </div>
        ))}
      </div>
    </details>
  )
}

export function LocalChat() {
  const [messages, setMessages] = useState<Message[]>([])
  const [input, setInput] = useState('')
  const [pending, setPending] = useState(0)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [pendingAttachments, setPendingAttachments] = useState<PendingAttachment[]>([])
  const [uploading, setUploading] = useState(false)
  const [sseConnected, setSseConnected] = useState(false)
  const [nowTick, setNowTick] = useState(Date.now())
  const [mcpOpen, setMcpOpen] = useState(false)
  const [mcpBusy, setMcpBusy] = useState(false)
  const [mcpState, setMcpState] = useState<LocalChatMCPState | null>(null)
  const [identityOpen, setIdentityOpen] = useState(false)
  const [identityBusy, setIdentityBusy] = useState(false)
  const [identityState, setIdentityState] = useState<LocalChatIdentity | null>(null)
  const [identityDraft, setIdentityDraft] = useState<LocalChatIdentity | null>(null)
  const [botName, setBotName] = useState('助手')
  const [officeOpen, setOfficeOpen] = useState(false)
  const [officeBusy, setOfficeBusy] = useState(false)
  const [officeState, setOfficeState] = useState<LocalChatOffice | null>(null)
  const [officeDraft, setOfficeDraft] = useState('')
  const [runStatus, setRunStatus] = useState<{ state: string; turn_id: string; wait_reason?: string; wait_remaining?: number; wait_until?: number } | null>(null)
  const loading = pending > 0 || runStatus?.state === 'running' || runStatus?.state === 'waiting'
  const messagesEndRef = useRef<HTMLDivElement>(null)
  const scrollContainerRef = useRef<HTMLDivElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const navigate = useNavigate()

  const scrollToBottom = useCallback(() => {
    messagesEndRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [])

  useEffect(() => {
    scrollToBottom()
  }, [messages, scrollToBottom])

  useEffect(() => {
    let cancelled = false
    getLocalChatHistory().then(res => {
      if (cancelled) return
      if (!res.success) {
        setError('历史记录加载失败：服务端返回失败')
        return
      }
      const historyMessages: Message[] = res.items.map((item, index) => ({
        id: `history_${index}`,
        role: item.role,
        content: item.content,
        timestamp: item.timestamp || undefined,
        attachments: item.attachments,
      }))
      setMessages(prev => {
        // 历史为基底；已通过 SSE 收到的同角色同内容项覆盖同键，避免历史整体覆盖丢掉实时消息
        const merged = [...historyMessages]
        for (const m of prev) {
          const dup = merged.findIndex(h => h.role === m.role && h.content === m.content)
          if (dup >= 0) merged[dup] = { ...m, id: merged[dup].id }
          else merged.push(m)
        }
        return merged
      })
    }).catch(err => {
      if (!cancelled) setError(`历史记录加载失败：${err instanceof Error ? err.message : String(err)}`)
    })
    return () => { cancelled = true }
  }, [])

  // 助手名称来自配置（bot.nickname）；没有配置时用通用占位，不在界面写死个人名。
  useEffect(() => {
    let cancelled = false
    fetchBotConfig()
      .then(res => {
        if (cancelled || !res.success) return
        const nickname = (res.config as { bot?: { nickname?: string } } | null)?.bot?.nickname
        if (nickname && nickname.trim()) setBotName(nickname.trim())
      })
      .catch(() => {})
    return () => { cancelled = true }
  }, [])

  // SSE 实时推送：状态、等待倒计时、任务回投与助手回复；断线由浏览器自动重连并按 Last-Event-ID 补发，
  // 首连时服务端补发快照和最近一条助手回复。
  useEffect(() => {
    const es = createEventSource('/local-chat/events')
    es.onopen = () => setSseConnected(true)
    es.onerror = () => setSseConnected(false)
    es.onmessage = (raw) => {
      let event: LocalChatEvent
      try {
        event = JSON.parse(raw.data) as LocalChatEvent
      } catch {
        return
      }
      switch (event.type) {
        case 'status':
          setRunStatus({
            state: event.state || 'idle',
            turn_id: event.turn_id || '',
            wait_reason: event.wait_reason,
            wait_remaining: event.wait_remaining,
            wait_until: event.wait_until,
          })
          break
        case 'turn_started':
          setRunStatus(prev => ({ state: 'running', turn_id: event.turn_id || prev?.turn_id || '' }))
          break
        case 'voice_chunk': {
          const chunkAttachments = event.attachments || []
          if (chunkAttachments.length === 0) break
          // 服务端语音消息文本：整轮只记一条，如 [语音：こんにちは]。
          const voiceText = event.reply?.trim() ? event.reply : ''
          setMessages(prev => {
            const index = event.turn_id
              ? prev.findIndex(m => m.role === 'assistant' && m.turnId === event.turn_id)
              : -1
            if (index >= 0) {
              const current = prev[index]
              const next = [...prev]
              next[index] = {
                ...current,
                content: current.content || voiceText,
                // 语音消息时间以服务端音频落盘完成时刻为准。
                timestamp: event.created_at || current.timestamp,
                attachments: mergeAttachments(current.attachments, chunkAttachments),
              }
              return next
            }
            return [...prev, {
              id: `b_${event.turn_id || event.id || Date.now()}`,
              role: 'assistant',
              content: voiceText,
              timestamp: event.created_at || Date.now(),
              turnId: event.turn_id,
              attachments: chunkAttachments,
            }]
          })
          break
        }
        case 'waiting':
          setRunStatus({
            state: 'waiting',
            turn_id: event.turn_id || '',
            wait_reason: event.wait_reason,
            wait_remaining: event.wait_remaining,
            wait_until: event.wait_until,
          })
          setError('')
          break
        case 'wait_wake':
          setRunStatus(prev => ({ state: 'running', turn_id: event.turn_id || prev?.turn_id || '' }))
          break
        case 'reply':
          if (event.reply?.trim() || (event.attachments && event.attachments.length > 0)) {
            setMessages(prev => {
              const index = event.turn_id
                ? prev.findIndex(m => m.role === 'assistant' && m.turnId === event.turn_id)
                : -1
              if (index >= 0) {
                const current = prev[index]
                const next = [...prev]
                next[index] = {
                  ...current,
                  content: event.reply?.trim() ? event.reply : current.content,
                  timestamp: event.created_at || Date.now(),
                  attachments: mergeAttachments(current.attachments, event.attachments),
                  toolTrace: event.tool_trace || current.toolTrace,
                  source: event.source || current.source,
                }
                return next
              }
              if (!event.reply?.trim()) return prev
              return [...prev, {
                id: `b_${event.turn_id || event.id || Date.now()}`,
                role: 'assistant',
                content: event.reply || '',
                timestamp: event.created_at || Date.now(),
                turnId: event.turn_id,
                attachments: event.attachments,
                toolTrace: event.tool_trace,
                source: event.source,
              }]
            })
          }
          break
        case 'turn_cancelled':
          setError(event.error?.trim() || '本轮已取消')
          setRunStatus({ state: 'idle', turn_id: '' })
          break
        case 'turn_completed':
          setRunStatus({ state: 'idle', turn_id: '' })
          break
        case 'error':
          if (event.error) setError(event.error)
          break
      }
    }
    return () => es.close()
  }, [])

  useEffect(() => {
    if (runStatus?.state !== 'waiting') return
    setNowTick(Date.now())
    const timer = setInterval(() => setNowTick(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [runStatus?.state])

  const handleSend = useCallback(async () => {
    const content = input.trim()
    if (!content && pendingAttachments.length === 0) return
    if (uploading) return

    setInput('')
    setError('')

    const clientMsgId = `c_${Date.now()}_${Math.random().toString(36).slice(2)}`
    const attachments = pendingAttachments.map(({ name: _name, ...item }) => item)
    const userMsg: Message = {
      id: `u_${clientMsgId}`,
      role: 'user',
      content,
      timestamp: Date.now(),
      attachments,
    }
    setMessages(prev => [...prev, userMsg])
    setPendingAttachments([])
    setPending(p => p + 1)

    try {
      const res = await sendLocalChat(content, clientMsgId, attachments)
      if (!res.success) throw new Error('回复失败')
      if (res.reply?.trim() || (res.attachments && res.attachments.length > 0)) {
        setMessages(prev => {
          const index = res.turn_id
            ? prev.findIndex(m => m.role === 'assistant' && m.turnId === res.turn_id)
            : -1
          if (index >= 0) {
            const current = prev[index]
            const next = [...prev]
            next[index] = {
              ...current,
              content: res.reply?.trim() ? res.reply : current.content,
              attachments: mergeAttachments(current.attachments, res.attachments),
              toolTrace: res.tool_trace || current.toolTrace,
              source: res.source || current.source,
            }
            return next
          }
          if (!res.reply?.trim()) return prev
          const botMsg: Message = {
            id: `b_${res.turn_id || Date.now()}`,
            role: 'assistant',
            content: res.reply,
            timestamp: Date.now(),
            turnId: res.turn_id,
            attachments: res.attachments,
            toolTrace: res.tool_trace,
            source: res.source,
          }
          return [...prev, botMsg]
        })
      } else if (res.status === 'cancelled') {
        setError('本轮已取消')
      }
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : '发送失败'
      setError(errMsg)
    } finally {
      setPending(p => Math.max(0, p - 1))
    }
  }, [input, pendingAttachments, uploading])

  const handleFiles = useCallback(async (files: FileList | null) => {
    if (!files || files.length === 0) return
    setUploading(true)
    setError('')
    try {
      for (const file of Array.from(files)) {
        const res = await uploadLocalChatMedia(file)
        if (!res.success || !res.item) throw new Error('上传失败')
        setPendingAttachments(prev => [...prev, { ...res.item, name: file.name }])
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '上传失败')
    } finally {
      setUploading(false)
      if (fileInputRef.current) fileInputRef.current.value = ''
    }
  }, [])

  const handleKeyDown = useCallback((e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      handleSend()
    }
  }, [handleSend])

  const handleClear = useCallback(async () => {
    if (!window.confirm('清空当前对话上下文？长期记忆会保留。')) return
    try {
      await clearLocalChatHistory()
      setMessages([])
      setError('')
    } catch (err) {
      setError(err instanceof Error ? err.message : '清空失败')
    }
  }, [])

  const handleCancelWait = useCallback(async () => {
    try {
      await cancelLocalChat()
      setError('')
      setNotice('已取消等待')
    } catch (err) {
      setError(err instanceof Error ? err.message : '取消失败')
    }
  }, [])

  const openMCPPanel = useCallback(async () => {
    setMcpOpen(true)
    setMcpBusy(true)
    try {
      const res = await getLocalChatMCP()
      if (res.success) setMcpState(res.state)
    } catch (err) {
      setError(err instanceof Error ? err.message : '读取 MCP 状态失败')
    } finally {
      setMcpBusy(false)
    }
  }, [])

  const toggleMCPMaster = useCallback(async () => {
    if (!mcpState || mcpBusy) return
    const next = !mcpState.allow_mcp_tools
    setMcpBusy(true)
    try {
      await setLocalChatMCPEnabled(next)
      setMcpState({ ...mcpState, allow_mcp_tools: next })
    } catch (err) {
      setError(err instanceof Error ? err.message : '切换 MCP 开关失败')
    } finally {
      setMcpBusy(false)
    }
  }, [mcpState, mcpBusy])

  const toggleMCPServer = useCallback(async (serverId: string, enabled: boolean) => {
    if (mcpBusy) return
    setMcpBusy(true)
    try {
      await setLocalChatMCPServerEnabled(serverId, enabled)
      setMcpState(prev => prev ? {
        ...prev,
        servers: prev.servers.map(server => server.id === serverId ? { ...server, local_enabled: enabled } : server),
      } : prev)
    } catch (err) {
      setError(err instanceof Error ? err.message : '切换服务器失败')
    } finally {
      setMcpBusy(false)
    }
  }, [mcpBusy])

  const openIdentityPanel = useCallback(async () => {
    setIdentityOpen(true)
    setIdentityBusy(true)
    try {
      const res = await getLocalChatIdentity()
      if (res.success) {
        setIdentityState(res.identity)
        setIdentityDraft(res.identity)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '读取身份配置失败')
    } finally {
      setIdentityBusy(false)
    }
  }, [])

  useEffect(() => {
    getLocalChatIdentity()
      .then(res => {
        if (res.success) {
          setIdentityState(res.identity)
          setIdentityDraft(res.identity)
        }
      })
      .catch(() => {})
  }, [])

  const updateIdentityDraft = useCallback((key: 'user_nickname' | 'user_address', value: string) => {
    setIdentityDraft(prev => prev ? { ...prev, [key]: value } : prev)
  }, [])

  const resetIdentity = useCallback(() => {
    if (!identityState) return
    setIdentityDraft({
      ...identityState,
      user_nickname: identityState.default_user_nickname,
      user_address: identityState.default_user_address,
    })
  }, [identityState])

  const saveIdentity = useCallback(async () => {
    if (!identityDraft || identityBusy) return
    setIdentityBusy(true)
    try {
      const res = await setLocalChatIdentity({
        user_nickname: identityDraft.user_nickname,
        user_address: identityDraft.user_address,
      })
      if (res.success) {
        setIdentityState(res.identity)
        setIdentityDraft(res.identity)
        setIdentityOpen(false)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存身份配置失败')
    } finally {
      setIdentityBusy(false)
    }
  }, [identityDraft, identityBusy])

  const openOfficePanel = useCallback(async () => {
    setOfficeOpen(true)
    setOfficeBusy(true)
    try {
      const res = await getLocalChatOffice()
      if (res.success) {
        setOfficeState(res.office)
        setOfficeDraft(res.office.workspace || '')
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '读取办公区失败')
    } finally {
      setOfficeBusy(false)
    }
  }, [])

  const saveOffice = useCallback(async (workspace: string) => {
    if (officeBusy) return
    setOfficeBusy(true)
    try {
      const res = await setLocalChatOffice({ workspace })
      if (res.success) {
        setOfficeState(res.office)
        setOfficeDraft(res.office.workspace || '')
        setOfficeOpen(false)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存办公区失败')
    } finally {
      setOfficeBusy(false)
    }
  }, [officeBusy])

  // 消息分组：连续同发送者的消息归为一组
  const groupedMessages = useMemo(() => {
    const groups: { sender: 'user' | 'assistant'; messages: Message[] }[] = []
    for (const msg of messages) {
      const last = groups[groups.length - 1]
      if (last && last.sender === msg.role) {
        last.messages.push(msg)
      } else {
        groups.push({ sender: msg.role, messages: [msg] })
      }
    }
    return groups
  }, [messages])

  const waitRemaining = runStatus?.state === 'waiting'
    ? (runStatus.wait_until
        ? Math.max(0, Math.floor((runStatus.wait_until - nowTick) / 1000))
        : (runStatus.wait_remaining ?? 0))
    : 0

  const formatTime = (ts?: number) => {
    if (!ts) return '时间未知'
    const d = new Date(ts)
    const now = new Date()
    const isToday = d.toDateString() === now.toDateString()
    const time = d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
    return isToday ? time : `${d.getMonth() + 1}/${d.getDate()} ${time}`
  }

  return (
    <div className="flex flex-col h-full" style={{ maxHeight: 'calc(100vh - 3.5rem)' }}>
      {/* 顶部标题栏 */}
      <div className="flex items-center justify-between gap-2 flex-wrap px-4 py-3 flex-shrink-0"
        style={{ borderBottom: '1px solid hsl(var(--border) / 0.5)' }}>
        <div className="flex items-center gap-3">
          <button
            onClick={() => navigate(-1)}
            className="flex items-center justify-center h-8 w-8 rounded-lg transition-colors hover:opacity-80"
            style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.5)' }}
            title="返回"
          >
            <ArrowLeft className="h-4 w-4" style={{ color: 'hsl(var(--text-secondary))' }} />
          </button>
          <div className="flex items-center gap-2">
            <div className="relative">
              <div className="h-8 w-8 rounded-xl flex items-center justify-center"
                style={{ background: 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--accent)) 100%)' }}>
                <Bot className="h-4 w-4 text-white" />
              </div>
              <div className="absolute -bottom-0.5 -right-0.5 h-3 w-3 rounded-full border-2 flex-shrink-0"
                style={{ background: loading ? 'hsl(38, 92%, 50%)' : 'hsl(142, 76%, 45%)', borderColor: 'hsl(var(--surface))' }} />
            </div>
            <div>
              <h2 className="text-sm font-semibold" style={{ color: 'hsl(var(--text-primary))' }}>
                {botName}
              </h2>
              <p className="text-[11px]" style={{ color: 'hsl(var(--text-muted))' }}>
                {runStatus?.state === 'waiting'
                  ? `等待中（${waitRemaining} 秒）${runStatus.wait_reason ? ' · ' + runStatus.wait_reason : ''}`
                  : loading ? '思考中 / 正在使用工具...' : `和 ${identityState?.user_address || '你'} 的私聊`}
                {!sseConnected ? ' · 实时连接重连中' : ''}
              </p>
            </div>
          </div>
        </div>
        <div className="flex items-center justify-end gap-1.5 flex-wrap">
        {runStatus?.state === 'waiting' && (
          <button
            onClick={handleCancelWait}
            className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs transition-all duration-150 hover:opacity-80"
            style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.5)' }}
          >
            <X className="h-3.5 w-3.5" />
            <span className="max-[420px]:hidden">取消等待</span>
          </button>
        )}
        <button
          onClick={openIdentityPanel}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs transition-all duration-150 hover:opacity-80"
          style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.5)' }}
          title={`${botName}与用户身份`}
        >
          <User className="h-3.5 w-3.5" />
          <span className="max-[420px]:hidden">身份</span>
        </button>
        <button
          onClick={openOfficePanel}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs transition-all duration-150 hover:opacity-80"
          style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.5)' }}
          title="选择本地办公区"
        >
          <Wrench className="h-3.5 w-3.5" />
          <span className="max-[420px]:hidden">办公区</span>
        </button>
        <button
          onClick={() => navigate('/voice-config')}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs transition-all duration-150 hover:opacity-80"
          style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.5)' }}
          title="语音引擎、语言映射与翻译模型"
        >
          <Mic className="h-3.5 w-3.5" />
          <span className="max-[420px]:hidden">语音</span>
        </button>
        <button
          onClick={openMCPPanel}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs transition-all duration-150 hover:opacity-80"
          style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.5)' }}
          title="本地 MCP 工具开关"
        >
          <Plug className="h-3.5 w-3.5" />
          <span className="max-[420px]:hidden">MCP</span>
        </button>
        <button
          onClick={handleClear}
          disabled={messages.length === 0}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs transition-all duration-150 hover:opacity-80"
          style={{
            color: 'hsl(var(--text-muted))',
            border: '1px solid hsl(var(--border) / 0.5)',
            opacity: messages.length === 0 ? 0.35 : 1,
          }}
          title="清空对话"
        >
          <Trash2 className="h-3.5 w-3.5" />
          <span className="max-[420px]:hidden">清空对话</span>
        </button>
        </div>
      </div>

      {/* 消息列表 */}
      <div ref={scrollContainerRef} className="flex-1 overflow-y-auto">
        {messages.length === 0 ? (
          /* 空状态 */
          <div className="flex flex-col items-center justify-center h-full text-center px-8 pb-20">
            <div className="relative mb-6">
              <div className="h-20 w-20 rounded-3xl flex items-center justify-center"
                style={{ background: 'hsl(var(--primary) / 0.08)' }}>
                <Sparkles className="h-10 w-10" style={{ color: 'hsl(var(--primary))' }} />
              </div>
              <div className="absolute inset-0 rounded-3xl animate-pulse"
                style={{ boxShadow: '0 0 40px hsl(var(--primary) / 0.15)' }} />
            </div>
            <h3 className="text-lg font-semibold mb-2" style={{ color: 'hsl(var(--text-primary))' }}>
              开始和{botName}聊天吧
            </h3>
            <p className="text-sm leading-relaxed max-w-sm" style={{ color: 'hsl(var(--text-muted))' }}>
              和{botName}一对一聊天的小角落，每条消息都会认真回复你～
            </p>
          </div>
        ) : (
          <div className="px-4 py-4 max-w-4xl mx-auto space-y-1">
            {groupedMessages.map((group) => (
              <div key={group.messages[0].id} className={group.messages.length > 1 ? 'space-y-0.5' : ''}>
                {group.messages.map((msg, idx) => {
                  const isFirst = idx === 0
                  const isLast = idx === group.messages.length - 1
                  const isUser = group.sender === 'user'
                  const placeholderOnly = !!(msg.attachments?.length && /^\[(图片|语音|图片\/语音)\]$/.test(msg.content.trim()))
                  const showText = msg.content.trim().length > 0 && !placeholderOnly

                  return (
                    <div key={msg.id}>
                      {/* 首条消息：显示头像和名字 */}
                      {isFirst && (
                        <div className={`flex items-end gap-2.5 ${isUser ? 'flex-row-reverse' : 'flex-row'} mt-4 first:mt-0`}>
                          {/* 头像 */}
                          <div className="relative flex-shrink-0">
                            <div className="h-8 w-8 rounded-xl flex items-center justify-center"
                              style={isUser
                                ? { background: 'hsl(var(--text-muted) / 0.15)' }
                                : { background: 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--accent)) 100%)' }}>
                              {isUser
                                ? <User className="h-4 w-4" style={{ color: 'hsl(var(--text-secondary))' }} />
                                : <Bot className="h-4 w-4 text-white" />}
                            </div>
                          </div>

                          {/* 名字 + 时间 + 气泡 */}
                          <div className={`flex flex-col min-w-0 ${isUser ? 'items-end' : 'items-start'}`} style={{ maxWidth: 'calc(100% - 48px)' }}>
                            <div className={`flex items-center gap-2 mb-1 px-1 ${isUser ? 'flex-row-reverse' : 'flex-row'}`}>
                              <span className="text-[11px] font-medium" style={{ color: 'hsl(var(--text-muted))' }}>
                                {isUser ? '我' : botName}
                              </span>
                              <span className="text-[10px]" style={{ color: 'hsl(var(--text-muted) / 0.6)' }}>
                                {formatTime(msg.timestamp)}
                              </span>
                            </div>
                            {showText && (
                              <div
                                className="rounded-2xl px-3.5 py-2 text-sm leading-relaxed whitespace-pre-wrap break-words"
                                style={isUser ? {
                                  background: 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--primary-dark)) 100%)',
                                  color: 'white',
                                  borderBottomRightRadius: isLast ? '0.5rem' : '1rem',
                                } : {
                                  background: 'hsl(var(--surface-elevated))',
                                  border: '1px solid hsl(var(--border) / 0.5)',
                                  color: 'hsl(var(--text-primary))',
                                  borderBottomLeftRadius: isLast ? '0.5rem' : '1rem',
                                }}
                              >
                                {msg.content}
                              </div>
                            )}
                            <MessageAttachments attachments={msg.attachments} isUser={isUser} />
                            <ToolTraceBlock traces={msg.toolTrace} isUser={isUser} />
                          </div>
                        </div>
                      )}

                      {/* 非首条消息：无头像，紧贴上一消息 */}
                      {!isFirst && (
                        <div className={`flex ${isUser ? 'justify-end' : 'justify-start'}`}>
                          <div className={`flex flex-col ${isUser ? 'items-end mr-10' : 'items-start ml-10'}`} style={{ maxWidth: 'calc(100% - 48px)' }}>
                            {showText && (
                              <div
                                className={`rounded-2xl px-3.5 py-2 text-sm leading-relaxed whitespace-pre-wrap break-words ${isUser ? 'ml-auto' : ''}`}
                                style={isUser ? {
                                  background: 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--primary-dark)) 100%)',
                                  color: 'white',
                                  borderBottomRightRadius: isLast ? '0.5rem' : '1rem',
                                } : {
                                  background: 'hsl(var(--surface-elevated))',
                                  border: '1px solid hsl(var(--border) / 0.5)',
                                  color: 'hsl(var(--text-primary))',
                                  borderBottomLeftRadius: isLast ? '0.5rem' : '1rem',
                                }}
                              >
                                {msg.content}
                              </div>
                            )}
                            <MessageAttachments attachments={msg.attachments} isUser={isUser} />
                            <ToolTraceBlock traces={msg.toolTrace} isUser={isUser} />
                          </div>
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ))}
          </div>
        )}

        {/* 加载指示器 */}
        {loading && (
          <div className="px-4 py-4 max-w-4xl mx-auto">
            <div className="flex items-end gap-2.5 mt-4">
              <div className="relative flex-shrink-0">
                <div className="h-8 w-8 rounded-xl flex items-center justify-center"
                  style={{ background: 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--accent)) 100%)' }}>
                  <Bot className="h-4 w-4 text-white" />
                </div>
                <div className="absolute -bottom-0.5 -right-0.5 h-3 w-3 rounded-full border-2 flex-shrink-0"
                  style={{ background: 'hsl(38, 92%, 50%)', borderColor: 'hsl(var(--surface))' }} />
              </div>
              <div className="flex flex-col">
                <span className="text-[11px] font-medium mb-1 px-1" style={{ color: 'hsl(var(--text-muted))' }}>{botName}</span>
                <div className="rounded-2xl px-4 py-2.5 flex items-center gap-2"
                  style={{
                    background: 'hsl(var(--surface-elevated))',
                    border: '1px solid hsl(var(--border) / 0.5)',
                    borderBottomLeftRadius: '0.5rem',
                  }}>
                  <div className="flex gap-1">
                    <div className="h-2 w-2 rounded-full animate-bounce" style={{ background: 'hsl(var(--primary))', animationDelay: '0ms' }} />
                    <div className="h-2 w-2 rounded-full animate-bounce" style={{ background: 'hsl(var(--primary))', animationDelay: '150ms' }} />
                    <div className="h-2 w-2 rounded-full animate-bounce" style={{ background: 'hsl(var(--primary))', animationDelay: '300ms' }} />
                  </div>
                </div>
              </div>
            </div>
          </div>
        )}

        {/* 错误提示 */}
        {error && (
          <div className="px-4 py-4 max-w-4xl mx-auto flex justify-center">
            <div className="flex items-center gap-2 px-4 py-2 rounded-full text-xs"
              style={{
                background: 'hsl(0 84% 60% / 0.1)',
                color: 'hsl(0 84% 60%)',
                border: '1px solid hsl(0 84% 60% / 0.2)',
              }}>
              <X className="h-3 w-3" />
              {error}
              <button
                onClick={() => setError('')}
                className="ml-1 hover:opacity-70"
                style={{ color: 'inherit' }}>
                <X className="h-3 w-3" />
              </button>
            </div>
          </div>
        )}

        {notice && (
          <div className="px-4 pb-2 max-w-4xl mx-auto flex justify-center">
            <div className="flex items-center gap-2 px-4 py-2 rounded-full text-xs"
              style={{
                background: 'hsl(142 70% 45% / 0.1)',
                color: 'hsl(142 70% 40%)',
                border: '1px solid hsl(142 70% 45% / 0.25)',
              }}>
              {notice}
              <button
                onClick={() => setNotice('')}
                className="ml-1 hover:opacity-70"
                style={{ color: 'inherit' }}
                aria-label="关闭提示">
                <X className="h-3 w-3" />
              </button>
            </div>
          </div>
        )}

        <div ref={messagesEndRef} />
      </div>

      {/* 输入区域 */}
      <div className="flex-shrink-0 px-4 py-3"
        style={{ borderTop: '1px solid hsl(var(--border) / 0.5)' }}>
        <div className="max-w-4xl mx-auto">
          {pendingAttachments.length > 0 && (
            <div className="flex flex-wrap gap-2 mb-2">
              {pendingAttachments.map((att) => (
                <div
                  key={att.media_id || att.url}
                  className="flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px]"
                  style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.5)' }}
                >
                  {att.kind === 'audio' ? '语音' : '图片'}
                  <span className="max-w-[180px] truncate" style={{ color: 'hsl(var(--text-muted))' }}>
                    {att.name || att.description || ''}
                  </span>
                  <button
                    onClick={() => setPendingAttachments(prev => prev.filter(item => item !== att))}
                    className="hover:opacity-70"
                    style={{ color: 'hsl(var(--text-muted))' }}
                    title="移除附件"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </div>
              ))}
            </div>
          )}
          <div className="flex items-end gap-2 rounded-2xl px-1 py-1 transition-all duration-150"
            style={{
              background: 'hsl(var(--surface))',
              border: '1px solid hsl(var(--border) / 0.5)',
              boxShadow: '0 1px 3px hsl(var(--border) / 0.1)',
            }}>
            <input
              ref={fileInputRef}
              type="file"
              accept="image/*,audio/*"
              multiple
              className="hidden"
              onChange={(e) => handleFiles(e.target.files)}
            />
            <button
              onClick={() => fileInputRef.current?.click()}
              disabled={uploading}
              className="h-9 w-9 rounded-xl flex items-center justify-center flex-shrink-0 transition-all duration-150 hover:opacity-80"
              title="添加图片或语音"
              style={{ opacity: uploading ? 0.4 : 1 }}
            >
              {uploading
                ? <Loader2 className="h-4 w-4 animate-spin" style={{ color: 'hsl(var(--text-muted))' }} />
                : <Paperclip className="h-4 w-4" style={{ color: 'hsl(var(--text-secondary))' }} />}
            </button>
            <textarea
              value={input}
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder={loading ? '继续输入会在当前回合插话...' : '输入消息，Enter 发送，Shift+Enter 换行...'}
              rows={1}
              className="flex-1 resize-none bg-transparent px-3 py-1.5 text-sm outline-none"
              style={{
                color: 'hsl(var(--text-primary))',
                minHeight: '28px',
                maxHeight: '120px',
              }}
              onInput={(e) => {
                const el = e.currentTarget
                el.style.height = 'auto'
                el.style.height = Math.min(el.scrollHeight, 120) + 'px'
              }}
            />
            <button
              onClick={handleSend}
              disabled={(!input.trim() && pendingAttachments.length === 0) || uploading}
              className="h-9 w-9 rounded-xl flex items-center justify-center flex-shrink-0 transition-all duration-150"
              style={{
                background: (input.trim() || pendingAttachments.length > 0) && !uploading
                  ? 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--primary-dark)) 100%)'
                  : 'transparent',
                opacity: (!input.trim() && pendingAttachments.length === 0) || uploading ? 0.35 : 1,
                cursor: (!input.trim() && pendingAttachments.length === 0) || uploading ? 'not-allowed' : 'pointer',
              }}
            >
              <Send className="h-4 w-4" style={{ color: (input.trim() || pendingAttachments.length > 0) && !uploading ? 'white' : 'hsl(var(--text-muted))' }} />
            </button>
          </div>
          <p className="text-[10px] mt-1.5 text-center" style={{ color: 'hsl(var(--text-muted) / 0.5)' }}>
            Enter 发送 · Shift+Enter 换行 · 支持图片/语音附件
          </p>
        </div>
      </div>

      {identityOpen && (
        <Dialog
          open={identityOpen}
          onOpenChange={(v) => { if (!v) setIdentityOpen(false) }}
          contentClassName="max-w-md"
          overlayClassName="animate-fade-in"
          overlayStyle={{ background: 'hsl(0 0% 0% / 0.45)' }}
          scrollable={false}
          labelledBy="localchat-identity-title"
        >
          <div
            className="w-full rounded-2xl p-4 max-h-[85vh] overflow-y-auto"
            style={{ background: 'hsl(var(--surface))', border: '1px solid hsl(var(--border) / 0.6)', boxShadow: '0 20px 60px hsl(0 0% 0% / 0.35)' }}
          >
            <div className="flex items-center justify-between mb-3">
              <div className="flex items-center gap-2">
                <User className="h-4 w-4" style={{ color: 'hsl(var(--primary))' }} />
                <h3 id="localchat-identity-title" className="text-sm font-semibold" style={{ color: 'hsl(var(--text-primary))' }}>身份设置</h3>
              </div>
              <button onClick={() => setIdentityOpen(false)} className="hover:opacity-70" style={{ color: 'hsl(var(--text-muted))' }}>
                <X className="h-4 w-4" />
              </button>
            </div>

            {identityBusy && !identityDraft ? (
              <div className="flex items-center gap-2 text-xs py-6 justify-center" style={{ color: 'hsl(var(--text-muted))' }}>
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> 读取中...
              </div>
            ) : identityDraft ? (
              <div className="space-y-3">
                <div>
                  <p className="text-[11px] mb-1" style={{ color: 'hsl(var(--text-secondary))' }}>用户昵称</p>
                  <input
                    value={identityDraft.user_nickname}
                    onChange={(e) => updateIdentityDraft('user_nickname', e.target.value)}
                    placeholder={identityDraft.default_user_nickname}
                    className="w-full rounded-lg px-3 py-2 text-xs outline-none"
                    style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.6)', color: 'hsl(var(--text-primary))' }}
                  />
                </div>
                <div>
                  <p className="text-[11px] mb-1" style={{ color: 'hsl(var(--text-secondary))' }}>希望被怎么称呼</p>
                  <input
                    value={identityDraft.user_address}
                    onChange={(e) => updateIdentityDraft('user_address', e.target.value)}
                    placeholder={identityDraft.default_user_address}
                    className="w-full rounded-lg px-3 py-2 text-xs outline-none"
                    style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.6)', color: 'hsl(var(--text-primary))' }}
                  />
                </div>
                <div className="flex items-center justify-between pt-1">
                  <button
                    onClick={resetIdentity}
                    disabled={identityBusy}
                    className="px-3 py-1.5 rounded-lg text-[11px]"
                    style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.6)', opacity: identityBusy ? 0.5 : 1 }}
                  >
                    恢复默认
                  </button>
                  <button
                    onClick={saveIdentity}
                    disabled={identityBusy}
                    className="px-4 py-1.5 rounded-lg text-[11px] font-medium"
                    style={{ background: 'hsl(var(--primary))', color: 'white', opacity: identityBusy ? 0.5 : 1 }}
                  >
                    {identityBusy ? '保存中...' : '保存并生效'}
                  </button>
                </div>
                <p className="text-[10px] leading-relaxed" style={{ color: 'hsl(var(--text-muted) / 0.8)' }}>
                  人设沿用配置文件，与群聊一致；这里只改你的昵称和称呼。
                  保存后立即影响下一轮 system prompt 与记忆展示，留空会回落到默认值。
                </p>
              </div>
            ) : null}
          </div>
        </Dialog>
      )}

      {officeOpen && (
        <Dialog
          open={officeOpen}
          onOpenChange={(v) => { if (!v) setOfficeOpen(false) }}
          contentClassName="max-w-md"
          overlayClassName="animate-fade-in"
          overlayStyle={{ background: 'hsl(0 0% 0% / 0.45)' }}
          scrollable={false}
          labelledBy="localchat-office-title"
        >
          <div
            className="w-full rounded-2xl p-4"
            style={{ background: 'hsl(var(--surface))', border: '1px solid hsl(var(--border) / 0.6)', boxShadow: '0 20px 60px hsl(0 0% 0% / 0.35)' }}
          >
            <div className="flex items-center justify-between mb-3">
              <div className="flex items-center gap-2">
                <Wrench className="h-4 w-4" style={{ color: 'hsl(var(--primary))' }} />
                <h3 id="localchat-office-title" className="text-sm font-semibold" style={{ color: 'hsl(var(--text-primary))' }}>办公区</h3>
              </div>
              <button onClick={() => setOfficeOpen(false)} className="hover:opacity-70" style={{ color: 'hsl(var(--text-muted))' }}>
                <X className="h-4 w-4" />
              </button>
            </div>
            {officeBusy ? (
              <div className="flex items-center gap-2 text-xs py-6 justify-center" style={{ color: 'hsl(var(--text-muted))' }}>
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> 读取中...
              </div>
            ) : (
              <div className="space-y-3">
                <p className="text-[11px] leading-relaxed" style={{ color: 'hsl(var(--text-secondary))' }}>
                  派后台任务时，工作目录落到这里。留空使用默认目录。
                  {officeState?.allowed?.length ? ` 允许范围：${officeState.allowed.join('、')}` : ''}
                </p>
                <input
                  value={officeDraft}
                  onChange={(e) => setOfficeDraft(e.target.value)}
                  placeholder={officeState?.default || '工作区绝对路径'}
                  className="w-full rounded-lg px-3 py-2 text-xs outline-none"
                  style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.6)', color: 'hsl(var(--text-primary))' }}
                />
                <div className="flex items-center justify-between pt-1">
                  <button
                    onClick={() => setOfficeDraft('')}
                    disabled={officeBusy}
                    className="px-3 py-1.5 rounded-lg text-[11px]"
                    style={{ color: 'hsl(var(--text-muted))', border: '1px solid hsl(var(--border) / 0.6)' }}
                  >
                    恢复默认
                  </button>
                  <button
                    onClick={() => saveOffice(officeDraft.trim())}
                    disabled={officeBusy}
                    className="px-4 py-1.5 rounded-lg text-[11px] font-medium"
                    style={{ background: 'hsl(var(--primary))', color: 'white', opacity: officeBusy ? 0.5 : 1 }}
                  >
                    {officeBusy ? '保存中...' : '保存办公区'}
                  </button>
                </div>
              </div>
            )}
          </div>
        </Dialog>
      )}

      {mcpOpen && (
        <Dialog
          open={mcpOpen}
          onOpenChange={(v) => { if (!v) setMcpOpen(false) }}
          contentClassName="max-w-md"
          overlayClassName="animate-fade-in"
          overlayStyle={{ background: 'hsl(0 0% 0% / 0.45)' }}
          scrollable={false}
          labelledBy="localchat-mcp-title"
        >
          <div
            className="w-full rounded-2xl p-4 max-h-[80vh] overflow-y-auto"
            style={{ background: 'hsl(var(--surface))', border: '1px solid hsl(var(--border) / 0.6)', boxShadow: '0 20px 60px hsl(0 0% 0% / 0.35)' }}
          >
            <div className="flex items-center justify-between mb-3">
              <div className="flex items-center gap-2">
                <Plug className="h-4 w-4" style={{ color: 'hsl(var(--primary))' }} />
                <h3 id="localchat-mcp-title" className="text-sm font-semibold" style={{ color: 'hsl(var(--text-primary))' }}>本地 MCP 工具</h3>
              </div>
              <button onClick={() => setMcpOpen(false)} className="hover:opacity-70" style={{ color: 'hsl(var(--text-muted))' }}>
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="flex items-center justify-between rounded-xl px-3 py-2 mb-3"
              style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.5)' }}>
              <div>
                <p className="text-xs font-medium" style={{ color: 'hsl(var(--text-primary))' }}>允许本地聊天使用 MCP 工具</p>
                <p className="text-[10px] mt-0.5" style={{ color: 'hsl(var(--text-muted))' }}>
                  对应 allow_mcp_tools；关闭后下一轮不再投放
                </p>
              </div>
              <button
                onClick={toggleMCPMaster}
                disabled={mcpBusy || !mcpState}
                className="px-3 py-1.5 rounded-lg text-[11px] font-medium transition-opacity"
                style={{
                  background: mcpState?.allow_mcp_tools ? 'hsl(var(--primary))' : 'hsl(var(--text-muted) / 0.15)',
                  color: mcpState?.allow_mcp_tools ? 'white' : 'hsl(var(--text-muted))',
                  opacity: mcpBusy ? 0.5 : 1,
                }}
              >
                {mcpState?.allow_mcp_tools ? '已开启' : '已关闭'}
              </button>
            </div>

            <div className="space-y-2">
              {mcpBusy && !mcpState && (
                <div className="flex items-center gap-2 text-xs" style={{ color: 'hsl(var(--text-muted))' }}>
                  <Loader2 className="h-3.5 w-3.5 animate-spin" /> 读取中...
                </div>
              )}
              {mcpState?.servers.length === 0 && (
                <p className="text-xs text-center py-4" style={{ color: 'hsl(var(--text-muted))' }}>还没有配置 MCP 服务器</p>
              )}
              {mcpState?.servers.map(server => (
                <div key={server.id}
                  className="flex items-center justify-between gap-3 rounded-xl px-3 py-2"
                  style={{ background: 'hsl(var(--surface-elevated))', border: '1px solid hsl(var(--border) / 0.5)' }}>
                  <div className="min-w-0">
                    <p className="text-xs font-medium truncate" style={{ color: 'hsl(var(--text-primary))' }}>{server.name}</p>
                    <p className="text-[10px] mt-0.5" style={{ color: 'hsl(var(--text-muted))' }}>
                      {server.enabled ? (server.status || '已启用') : '服务器已停用'} · {server.tool_count} 个工具
                    </p>
                  </div>
                  <button
                    onClick={() => toggleMCPServer(server.id, !server.local_enabled)}
                    disabled={mcpBusy || !server.enabled}
                    className="px-3 py-1 rounded-lg text-[11px] flex-shrink-0"
                    style={{
                      background: server.local_enabled ? 'hsl(var(--primary) / 0.12)' : 'hsl(var(--text-muted) / 0.12)',
                      color: server.local_enabled ? 'hsl(var(--primary))' : 'hsl(var(--text-muted))',
                      opacity: !server.enabled || mcpBusy ? 0.45 : 1,
                    }}
                  >
                    {server.local_enabled ? '本地已开' : '本地关闭'}
                  </button>
                </div>
              ))}
            </div>

            <p className="text-[10px] mt-3 leading-relaxed" style={{ color: 'hsl(var(--text-muted) / 0.8)' }}>
              总开关只影响当前运行实例；服务器本地开关会写回 MCP 配置。服务器仍需在 MCP 页配置连接。
            </p>
          </div>
        </Dialog>
      )}
    </div>
  )
}