import { useState, useEffect, useRef } from 'react'
import {
  Activity,
  Cpu,
  HardDrive,
  MessageSquare,
  Package,
  RefreshCw,
  RotateCcw,
  Clock,
  Zap,
  TrendingUp,
  DollarSign,
  Gauge,
  BrainCircuit,
  CheckCircle2,
  Shield,
  Server,
  Database,
  Layers,
  Globe,
  Radio,
  Heart,
} from 'lucide-react'
import { AreaChart, Area, XAxis, YAxis, CartesianGrid, Tooltip, ResponsiveContainer, BarChart, Bar, Legend } from 'recharts'
import { fetchDashboard, fetchStatus, fetchStats, fetchMetrics, fetchHealth, restartSystem, createResilientEventSource } from '../lib/api'
import { hasActiveTextSelection } from '../lib/selection'
import type { DashboardData, StatusData, StatsData, MetricsData, HealthData, PipelineEvent } from '../types/api'
import { EmptyState, PageHeader, Section, StatItem, StatStrip } from '../components/ui/primitives'
import { ModelUsageTable } from '../components/dashboard/ModelUsageTable'

const chartTooltipStyle = {
  borderRadius: '8px',
  border: '1px solid hsl(var(--border))',
  backgroundColor: 'hsl(var(--surface))',
  fontSize: '12px',
}

export function Dashboard() {
  const [data, setData] = useState<DashboardData | null>(null)
  const [status, setStatus] = useState<StatusData | null>(null)
  const [loading, setLoading] = useState(true)
  const [restarting, setRestarting] = useState(false)
  const [restartMessage, setRestartMessage] = useState('')
  const [stats, setStats] = useState<StatsData | null>(null)
  const [metrics, setMetrics] = useState<MetricsData | null>(null)
  const [pipelineEvents, setPipelineEvents] = useState<PipelineEvent[]>([])
  const [sseConnected, setSseConnected] = useState(false)
  const [health, setHealth] = useState<HealthData | null>(null)
  const pipelineEventIdsRef = useRef<Set<string>>(new Set())
  const restartPollRef = useRef<ReturnType<typeof setInterval> | null>(null)
  const restartReloadRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  // 卸载时清理重启轮询与刷新定时器，避免离开页面后仍触发 reload
  useEffect(() => () => {
    if (restartPollRef.current) clearInterval(restartPollRef.current)
    if (restartReloadRef.current) clearTimeout(restartReloadRef.current)
  }, [])

  useEffect(() => {
    loadData()
    // 每 10 秒轮询一次，避免高频请求触发服务端限流（原 5 秒轮询 + 初始请求会超过 60 次/分钟阈值）
    const interval = setInterval(loadData, 10000)
    return () => clearInterval(interval)
  }, [])

  // SSE 消息流连接
  useEffect(() => {
    const eventSource = createResilientEventSource('/messages/stream', {
      onOpen: () => setSseConnected(true),
      onError: () => setSseConnected(false),
      onMessage: (event) => {
        try {
          const evtData = JSON.parse(event.data) as PipelineEvent
          // 按 SSE 事件 id 去重，重连回放不会产生重复记录
          if (event.lastEventId) {
            if (pipelineEventIdsRef.current.has(event.lastEventId)) return
            pipelineEventIdsRef.current.add(event.lastEventId)
            if (pipelineEventIdsRef.current.size > 500) pipelineEventIdsRef.current.clear()
          }
          // 有选区时不插入新事件，避免列表重排打断复制
          if (hasActiveTextSelection()) return
          setPipelineEvents(prev => [evtData, ...prev].slice(0, 50))
        } catch {
          // 忽略解析错误
        }
      },
    })

    return () => {
      eventSource.close()
      setSseConnected(false)
    }
  }, [])

  const loadData = async () => {
    // 有文本选区时暂停轮询刷新，避免图表/指标重渲染清掉正在复制的选区
    if (hasActiveTextSelection()) return
    try {
      const [dashboardData, statusData, statsData, metricsData] = await Promise.allSettled([
        fetchDashboard(),
        fetchStatus(),
        fetchStats(),
        fetchMetrics()
      ])
      if (dashboardData.status === 'fulfilled') setData(dashboardData.value)
      if (statusData.status === 'fulfilled') setStatus(statusData.value)
      if (statsData.status === 'fulfilled') setStats(statsData.value)
      if (metricsData.status === 'fulfilled') setMetrics(metricsData.value)

      fetchHealth()
        .then(setHealth)
        .catch(() => setHealth(null))
    } catch (err) {
      console.error('加载仪表盘数据失败:', err)
    } finally {
      setLoading(false)
    }
  }

  const handleRestart = async () => {
    if (!confirm('确定要重启 YaraFlow 吗？')) return
    try {
      setRestarting(true)
      setRestartMessage('正在发送重启指令…')
      // 记录重启前的进程标识，只有进程真的换了才刷新页面
      const before = await fetchStatus().catch(() => null)
      const result = await restartSystem()
      setRestartMessage(result.message || '重启中…')

      let attempts = 0
      // 初始状态拿不到说明服务已经不可用，后续恢复即视为重启完成
      let sawFailure = before == null
      if (restartPollRef.current) clearInterval(restartPollRef.current)
      restartPollRef.current = setInterval(async () => {
        attempts++
        setRestartMessage(`正在等待 YaraFlow 重启… (${attempts}/30)`)
        try {
          const current = await fetchStatus()
          const restarted = sawFailure ||
            (before != null && (current.start_time !== before.start_time || current.uptime < before.uptime))
          if (!restarted) return
          if (restartPollRef.current) clearInterval(restartPollRef.current)
          restartPollRef.current = null
          setRestartMessage('重启成功！正在刷新页面…')
          restartReloadRef.current = setTimeout(() => window.location.reload(), 1000)
        } catch {
          sawFailure = true
          if (attempts >= 30) {
            if (restartPollRef.current) clearInterval(restartPollRef.current)
            restartPollRef.current = null
            setRestarting(false)
            setRestartMessage('重启超时，请手动刷新页面')
          }
        }
      }, 2000)
    } catch (err) {
      setRestarting(false)
      setRestartMessage(`重启请求失败：${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const formatUptime = (seconds: number) => {
    const d = Math.floor(seconds / 86400)
    const h = Math.floor((seconds % 86400) / 3600)
    const m = Math.floor((seconds % 3600) / 60)
    return d > 0 ? `${d}天 ${h}小时 ${m}分钟` : h > 0 ? `${h}小时 ${m}分钟` : `${m}分钟`
  }

  if (loading) {
    return (
      <div className="min-h-full p-5 lg:p-6">
        <div className="panel flex min-h-[280px] items-center justify-center">
          <p className="type-subtitle">正在加载系统状态…</p>
        </div>
      </div>
    )
  }

  const isRunning = status?.running ?? data?.status.running
  const stageNames: Record<string, string> = {
    dedupe: '去重检查',
    preprocess: '消息预处理',
    gate: '理解分析',
    reply: '生成回复',
  }
  const translateStage = (stage: string) => stageNames[stage] || stage

  // 健康检查组件中文标签
  const componentLabels: Record<string, { icon: typeof Database; label: string }> = {
    database: { icon: Database, label: '数据库' },
    llm: { icon: BrainCircuit, label: 'AI 模型' },
    runtime: { icon: Cpu, label: '运行时' },
    circuit_breaker: { icon: Shield, label: '熔断器' },
  }

  const plugins = data?.plugins.list || []

  // 按 trace 归并管线事件，只保留真正回复的消息
  const traceMap = new Map<string, { events: PipelineEvent[]; shouldReply: boolean; replyContent: string; groupId: string }>()
  for (const evt of pipelineEvents) {
    const tid = evt.trace_id
    if (!tid) continue
    if (!traceMap.has(tid)) {
      traceMap.set(tid, { events: [], shouldReply: false, replyContent: '', groupId: evt.group_id || '' })
    }
    const group = traceMap.get(tid)!
    group.events.push(evt)
    if (evt.type === 'pipeline_end') {
      group.shouldReply = evt.should_reply === true
      group.replyContent = evt.reply_content || ''
      if (evt.group_id) group.groupId = evt.group_id
    }
    if (evt.group_id && !group.groupId) group.groupId = evt.group_id
  }

  const replyTraces = Array.from(traceMap.entries())
    .filter(([, v]) => v.shouldReply)
    .sort((a, b) => {
      const aTime = a[1].events[0]?.created_at || 0
      const bTime = b[1].events[0]?.created_at || 0
      return bTime - aTime
    })

  const groupMap = new Map<string, typeof replyTraces>()
  for (const entry of replyTraces) {
    const gid = entry[1].groupId || 'private'
    if (!groupMap.has(gid)) groupMap.set(gid, [])
    groupMap.get(gid)!.push(entry)
  }

  // 近 7 天 Token 合计，与柱状图使用同一份持久化数据，避免和进程内实时计数对不上
  const tokenTotals = (stats?.token_usage || []).reduce(
    (acc, d) => ({
      prompt: acc.prompt + (d.prompt_tokens || 0),
      completion: acc.completion + (d.completion_tokens || 0),
      cached: acc.cached + (d.cached_tokens || 0),
    }),
    { prompt: 0, completion: 0, cached: 0 }
  )

  return (
    <div className="min-h-full p-5 lg:p-6 space-y-4">
      <PageHeader
        icon={Activity}
        title="仪表盘"
        description="实时监控运行状态、消息链路与模型消耗"
        actions={
          <>
            <button onClick={loadData} className="btn btn-outline">
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
              刷新
            </button>
            <button onClick={handleRestart} disabled={restarting} className="btn btn-primary">
              <RotateCcw className={`h-3.5 w-3.5 ${restarting ? 'animate-spin' : ''}`} aria-hidden="true" />
              {restarting ? '重启中…' : '重启'}
            </button>
          </>
        }
      />

      {/* 状态带：一行读完，替代四张等权卡片 */}
      <StatStrip>
        <StatItem
          label="运行状态"
          icon={Activity}
          accent="chat"
          value={
            <span className="flex items-center gap-2">
              <span
                className="h-2 w-2 rounded-full"
                style={{ background: isRunning ? 'hsl(var(--success))' : 'hsl(var(--error))' }}
              />
              {status || data ? (isRunning ? '运行中' : '已停止') : '--'}
            </span>
          }
        />
        <StatItem label="运行时间" icon={Clock} value={status ? formatUptime(status.uptime) : '--'} />
        <StatItem label="内存" icon={HardDrive} value={status ? `${status.memory_mb.toFixed(1)} MB` : '--'} />
        <StatItem label="Goroutines" icon={Cpu} value={status ? String(status.goroutines) : '--'} />
      </StatStrip>

      <div className="grid gap-4 lg:grid-cols-3">
        {/* 左栏：消息链路 + 趋势，占 2/3 */}
        <div className="lg:col-span-2 flex flex-col gap-4">
          <Section
            icon={Radio}
            title="实时消息处理"
            description="每条真正回复的消息会在这里按群归并"
            actions={
              <span className={`badge ${sseConnected ? 'badge-success' : 'badge-gray'}`}>
                {sseConnected ? '已连接' : '连接中…'}
              </span>
            }
          >
            {replyTraces.length === 0 ? (
              <EmptyState icon={MessageSquare} title="等待消息事件" description="连上消息流后，这里会显示每条回复的处理链路与阶段耗时。" />
            ) : (
              <div className="max-h-72 overflow-auto space-y-3">
                {Array.from(groupMap.entries()).map(([groupId, traces]) => (
                  <div key={groupId}>
                    <div className="flex items-center gap-2 mb-1.5">
                      <span className="badge badge-primary">{groupId || '私聊'}</span>
                      <span className="type-meta">{traces.length} 条回复</span>
                    </div>
                    <div className="space-y-1 ml-2 pl-3" style={{ borderLeft: '2px solid hsl(var(--primary) / 0.2)' }}>
                      {traces.map(([traceId, traceData]) => {
                        const startEvt = traceData.events.find((e) => e.type === 'pipeline_start')
                        const endEvt = traceData.events.find((e) => e.type === 'pipeline_end')
                        const stageEvts = traceData.events.filter((e) => e.type === 'stage_complete')

                        return (
                          <div key={traceId} className="inset p-2.5 text-xs">
                            <div className="flex items-center gap-2 flex-wrap">
                              <span className="font-medium" style={{ color: 'hsl(var(--primary))' }}>
                                {startEvt?.sender_id || '-'}
                              </span>
                              <span className="truncate max-w-28" style={{ color: 'hsl(var(--text-muted))' }}>
                                {startEvt?.content || '-'}
                              </span>
                              <span style={{ color: 'hsl(var(--text-muted))' }}>→</span>
                              <span className="truncate max-w-36 font-medium" style={{ color: 'hsl(var(--scene-psyche))' }}>
                                {traceData.replyContent || '回复'}
                              </span>
                              <span className="ml-auto type-meta">
                                {endEvt?.total_ms != null ? `${(endEvt.total_ms / 1000).toFixed(1)}s` : ''}
                              </span>
                            </div>
                            {stageEvts.length > 0 && (
                              <div className="flex items-center gap-1.5 mt-1.5 flex-wrap">
                                {stageEvts.map((s, si) => (
                                  <span key={si} className="type-meta px-1.5 py-0.5 rounded inset">
                                    {translateStage(s.stage || '')} {s.duration_ms != null ? (s.duration_ms >= 1000 ? `${(s.duration_ms / 1000).toFixed(1)}s` : `${s.duration_ms}ms`) : ''}
                                  </span>
                                ))}
                              </div>
                            )}
                          </div>
                        )
                      })}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Section>

          <div className="grid gap-4 md:grid-cols-2">
            <Section
              icon={TrendingUp}
              title="24h 调用趋势"
              actions={<span className="badge badge-primary">{stats?.total_calls?.toLocaleString() || 0} 次</span>}
            >
              <div className="h-48">
                {stats?.call_trend && stats.call_trend.length > 0 ? (
                  <ResponsiveContainer width="100%" height="100%">
                    <AreaChart data={stats.call_trend}>
                      <defs>
                        <linearGradient id="callsGrad" x1="0" y1="0" x2="0" y2="1">
                          <stop offset="5%" stopColor="hsl(var(--primary))" stopOpacity={0.3} />
                          <stop offset="95%" stopColor="hsl(var(--primary))" stopOpacity={0} />
                        </linearGradient>
                      </defs>
                      <CartesianGrid strokeDasharray="3 3" stroke="hsl(var(--border))" vertical={false} />
                      <XAxis dataKey="time" tick={{ fontSize: 11, fill: 'hsl(var(--text-muted))' }} tickLine={false} axisLine={false} interval={3} />
                      <YAxis tick={{ fontSize: 11, fill: 'hsl(var(--text-muted))' }} tickLine={false} axisLine={false} width={35} />
                      <Tooltip contentStyle={chartTooltipStyle} />
                      <Area type="monotone" dataKey="calls" stroke="hsl(var(--primary))" strokeWidth={2} fillOpacity={1} fill="url(#callsGrad)" />
                    </AreaChart>
                  </ResponsiveContainer>
                ) : (
                  <div className="flex items-center justify-center h-full type-meta">暂无数据</div>
                )}
              </div>
            </Section>

            <Section
              icon={DollarSign}
              title="24h 花费趋势"
              accent="psyche"
              actions={<span className="badge badge-accent">¥{stats?.total_cost != null ? stats.total_cost.toFixed(4) : '0.0000'}</span>}
            >
              <div className="h-48">
                {stats?.cost_trend && stats.cost_trend.length > 0 ? (
                  <ResponsiveContainer width="100%" height="100%">
                    <AreaChart data={stats.cost_trend}>
                      <defs>
                        <linearGradient id="costGrad" x1="0" y1="0" x2="0" y2="1">
                          <stop offset="5%" stopColor="hsl(var(--accent))" stopOpacity={0.3} />
                          <stop offset="95%" stopColor="hsl(var(--accent))" stopOpacity={0} />
                        </linearGradient>
                      </defs>
                      <CartesianGrid strokeDasharray="3 3" stroke="hsl(var(--border))" vertical={false} />
                      <XAxis dataKey="time" tick={{ fontSize: 11, fill: 'hsl(var(--text-muted))' }} tickLine={false} axisLine={false} interval={3} />
                      <YAxis tick={{ fontSize: 11, fill: 'hsl(var(--text-muted))' }} tickLine={false} axisLine={false} width={50} />
                      <Tooltip contentStyle={chartTooltipStyle} formatter={(v: unknown) => [`¥${Number(v).toFixed(6)}`, '花费']} />
                      <Area type="monotone" dataKey="cost" stroke="hsl(var(--accent))" strokeWidth={2} fillOpacity={1} fill="url(#costGrad)" />
                    </AreaChart>
                  </ResponsiveContainer>
                ) : (
                  <div className="flex items-center justify-center h-full type-meta">暂无数据</div>
                )}
              </div>
            </Section>
          </div>

          <Section
            icon={Layers}
            title="Token 消耗（近 7 天）"
            className="lg:flex-1 lg:flex lg:flex-col"
            bodyClassName="p-4 lg:flex-1 lg:flex lg:flex-col"
            actions={
              <span className="type-meta">
                输入 {tokenTotals.prompt.toLocaleString()} / 输出 {tokenTotals.completion.toLocaleString()}
                {tokenTotals.cached > 0 ? ` / 缓存命中 ${tokenTotals.cached.toLocaleString()}` : ''}
              </span>
            }
          >
            <div className="h-48 lg:flex-1 lg:min-h-[220px]">
              {stats?.token_usage && stats.token_usage.length > 0 ? (
                <ResponsiveContainer width="100%" height="100%">
                  <BarChart data={stats.token_usage}>
                    <CartesianGrid strokeDasharray="3 3" stroke="hsl(var(--border))" vertical={false} />
                    <XAxis dataKey="date" tick={{ fontSize: 11, fill: 'hsl(var(--text-muted))' }} tickLine={false} axisLine={false} />
                    <YAxis
                      tick={{ fontSize: 11, fill: 'hsl(var(--text-muted))' }}
                      tickLine={false}
                      axisLine={false}
                      width={45}
                      tickFormatter={(v: number) => (v >= 10000 ? `${Math.round(v / 10000)}万` : String(v))}
                    />
                    <Tooltip
                      contentStyle={chartTooltipStyle}
                      formatter={(v: unknown) => Number(v).toLocaleString()}
                    />
                    <Legend wrapperStyle={{ fontSize: '12px' }} />
                    <Bar dataKey="prompt_tokens" name="输入 Token" stackId="a" fill="hsl(var(--primary))" radius={[2, 2, 0, 0]} />
                    <Bar dataKey="completion_tokens" name="输出 Token" stackId="a" fill="hsl(var(--accent))" radius={[2, 2, 0, 0]} />
                  </BarChart>
                </ResponsiveContainer>
              ) : (
                <div className="flex items-center justify-center h-full type-meta">暂无数据</div>
              )}
            </div>
          </Section>
        </div>

        {/* 右栏：她现在的状态 + 系统健康 */}
        <div className="space-y-4">
          {status?.emotion && (
            <Section icon={Heart} title="当前心情" accent="psyche" description={status.emotion.mood}>
              <div className="flex items-center gap-2 mb-3">
                <span
                  className={`badge ${
                    status.emotion.direction === 'positive' ? 'badge-success' :
                    status.emotion.direction === 'negative' ? 'badge-error' : 'badge-primary'
                  }`}
                >
                  {status.emotion.direction === 'positive' ? '心情不错' :
                   status.emotion.direction === 'negative' ? '心情不佳' : '心情平稳'}
                </span>
              </div>
              {status.emotion.reason && (
                <div className="type-meta mb-1">为什么：{status.emotion.reason}</div>
              )}
              {status.emotion.updated_at && (
                <div className="type-meta mb-3">更新于 {status.emotion.updated_at}</div>
              )}
              <div className="space-y-2">
                {(
                  [
                    ['心情', status.emotion.happiness],
                    ['活力', status.emotion.energy],
                    ['兴奋', status.emotion.excitement],
                    ['平静', status.emotion.calmness],
                    ['好奇', status.emotion.curiosity],
                    ['无聊', status.emotion.boredom],
                  ] as Array<[string, number]>
                ).map(([label, val]) => (
                  <div key={label}>
                    <div className="flex items-center justify-between type-meta mb-1">
                      <span>{label}</span>
                      <span className="tabular-nums">{val != null ? `${Math.round(val * 100)}%` : '--'}</span>
                    </div>
                    <div className="h-1.5 rounded-full overflow-hidden" style={{ background: 'hsl(var(--primary) / 0.1)' }}>
                      <div
                        className="h-full rounded-full"
                        style={{
                          width: val != null ? `${Math.min(Math.max(val * 100, 0), 100)}%` : '0%',
                          background: val != null && val >= 0.7 ? 'hsl(var(--success))' : val != null && val <= 0.3 ? 'hsl(var(--warning))' : 'hsl(var(--scene-psyche))',
                        }}
                      />
                    </div>
                  </div>
                ))}
              </div>
              {status.emotion.recent && status.emotion.recent.length > 0 && (
                <div className="mt-3 pt-3" style={{ borderTop: '1px solid hsl(var(--border))' }}>
                  <div className="type-meta mb-2">最近</div>
                  <div className="space-y-1">
                    {status.emotion.recent.slice(0, 3).map((item, idx) => (
                      <div key={`${item.time}-${idx}`} className="flex items-start justify-between gap-3 type-meta">
                        <span className="tabular-nums shrink-0">{item.time}</span>
                        <span className="truncate text-right">
                          {`心情 ${Math.round(item.mood * 100)}%`}
                          {item.kind === 'decay' ? ' · 自然平复' : item.minor ? ' · 小波动' : ''}
                          {item.reason ? ` · ${item.reason}` : ''}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </Section>
          )}

          <Section icon={Gauge} title="管线延迟">
            <div className="space-y-2">
              <div className="inset flex items-center justify-between p-2.5">
                <span className="type-meta">P50</span>
                <span className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--primary))' }}>
                  {metrics?.pipeline?.latency_p50 != null ? `${(metrics.pipeline.latency_p50 / 1000).toFixed(1)}s` : '--'}
                </span>
              </div>
              <div className="inset flex items-center justify-between p-2.5">
                <span className="type-meta">P95</span>
                <span className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--primary))' }}>
                  {metrics?.pipeline?.latency_p95 != null ? `${(metrics.pipeline.latency_p95 / 1000).toFixed(1)}s` : '--'}
                </span>
              </div>
              <div className="inset flex items-center justify-between p-2.5">
                <span className="type-meta">P99</span>
                <span className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--text-primary))' }}>
                  {metrics?.pipeline?.latency_p99 != null ? `${(metrics.pipeline.latency_p99 / 1000).toFixed(1)}s` : '--'}
                </span>
              </div>
            </div>

            <div className="mt-3 pt-3 border-t border-border/60">
              <div className="flex items-center gap-2 mb-2">
                <BrainCircuit className="h-3.5 w-3.5" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
                <span className="type-label">LLM 调用</span>
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div className="inset p-2.5 text-center">
                  <p className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--text-primary))' }}>
                    {(metrics?.llm?.calls_total || 0).toLocaleString()}
                  </p>
                  <p className="type-meta">总调用</p>
                </div>
                <div className="inset p-2.5 text-center">
                  <p className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--text-primary))' }}>
                    {metrics?.llm && metrics.llm.calls_total > 0 ? `${((metrics.llm.calls_success / metrics.llm.calls_total) * 100).toFixed(1)}%` : '--'}
                  </p>
                  <p className="type-meta">成功率</p>
                </div>
              </div>
            </div>
          </Section>

          <Section
            icon={Shield}
            title="熔断器"
            actions={
              <span className={`badge ${
                metrics?.circuit_breaker === 'closed' ? 'badge-success' :
                metrics?.circuit_breaker === 'open' ? 'badge-error' : 'badge-warning'
              }`}>
                {metrics?.circuit_breaker === 'closed' ? '正常' :
                 metrics?.circuit_breaker === 'open' ? '熔断' :
                 metrics?.circuit_breaker === 'half-open' ? '半开' : '--'}
              </span>
            }
          >
            <div className="inset p-2.5 flex items-center justify-between">
              <span className="type-meta">状态</span>
              <span className="text-sm font-medium" style={{
                color: metrics?.circuit_breaker === 'closed' ? 'hsl(var(--success))' :
                       metrics?.circuit_breaker === 'open' ? 'hsl(var(--error))' : 'hsl(var(--warning))',
              }}>
                {metrics?.circuit_breaker === 'closed' ? 'Closed（正常通行）' :
                 metrics?.circuit_breaker === 'open' ? 'Open（拒绝请求）' :
                 metrics?.circuit_breaker === 'half-open' ? 'Half-Open（探测恢复）' : '未初始化'}
              </span>
            </div>
            <div className="grid grid-cols-2 gap-2 mt-2">
              <div className="inset p-2.5 text-center">
                <p className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--success))' }}>
                  {(metrics?.llm?.calls_success || 0).toLocaleString()}
                </p>
                <p className="type-meta">成功调用</p>
              </div>
              <div className="inset p-2.5 text-center">
                <p className="text-base font-semibold tabular-nums" style={{ color: 'hsl(var(--error))' }}>
                  {(metrics?.llm?.calls_error || 0).toLocaleString()}
                </p>
                <p className="type-meta">失败调用</p>
              </div>
            </div>
          </Section>

          {health && (
            <Section
              icon={Heart}
              title="系统健康"
              actions={
                <span className={`badge ${
                  health.status === 'ok' ? 'badge-success' :
                  health.status === 'degraded' ? 'badge-warning' : 'badge-error'
                }`}>
                  {health.status === 'ok' ? '正常' : health.status === 'degraded' ? '部分异常' : '异常'}
                </span>
              }
            >
              {health.components && Object.keys(health.components).length > 0 ? (
                <div className="space-y-1.5">
                  {Object.entries(health.components).map(([name, comp]) => {
                    const compInfo = componentLabels[name] || { icon: Server, label: name }
                    const Icon = compInfo.icon
                    return (
                      <div key={name} className="inset flex items-center gap-2 p-2.5">
                        <Icon className="h-3.5 w-3.5 shrink-0" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
                        <span className="text-xs font-medium shrink-0">{compInfo.label}</span>
                        <span className="type-meta truncate flex-1">{comp.message || '-'}</span>
                        <span className={`badge ${comp.status === 'ok' ? 'badge-success' : 'badge-error'} shrink-0`}>
                          {comp.status === 'ok' ? '正常' : '异常'}
                        </span>
                      </div>
                    )
                  })}
                </div>
              ) : (
                <p className="type-meta py-2">暂无组件信息</p>
              )}
            </Section>
          )}
        </div>
      </div>

      <ModelUsageTable />

      {/* 运行时指标：一行紧凑带 */}
      <Section icon={Activity} title="运行时指标">
        <div className="grid gap-2 grid-cols-3 sm:grid-cols-4 lg:grid-cols-7">
          <div className="inset p-2.5 text-center">
            <Server className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{status?.num_cpu || '--'}</p>
            <p className="type-meta">CPU 核心</p>
          </div>
          <div className="inset p-2.5 text-center">
            <MessageSquare className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{(metrics?.messages?.received || 0).toLocaleString()}</p>
            <p className="type-meta">收到消息</p>
          </div>
          <div className="inset p-2.5 text-center">
            <CheckCircle2 className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--success))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{(metrics?.messages?.replied || 0).toLocaleString()}</p>
            <p className="type-meta">已回复</p>
          </div>
          <div className="inset p-2.5 text-center">
            <Layers className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{(metrics?.messages?.deduped || 0).toLocaleString()}</p>
            <p className="type-meta">已去重</p>
          </div>
          <div className="inset p-2.5 text-center">
            <Database className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{(metrics?.memory?.queries || 0).toLocaleString()}</p>
            <p className="type-meta">记忆查询</p>
          </div>
          <div className="inset p-2.5 text-center">
            <Zap className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--warning))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{(metrics?.memory?.hits || 0).toLocaleString()}</p>
            <p className="type-meta">记忆命中</p>
          </div>
          <div className="inset p-2.5 text-center">
            <Globe className="h-4 w-4 mx-auto mb-1.5" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
            <p className="text-sm font-semibold tabular-nums">{status?.go_version?.replace('go', '') || '--'}</p>
            <p className="type-meta">Go 版本</p>
          </div>
        </div>
      </Section>

      <div className="grid gap-4 md:grid-cols-2">
        <Section icon={Package} title="插件状态" actions={<span className="badge badge-primary">{data?.plugins.count || 0} 个</span>}>
          {plugins.length > 0 ? (
            <div className="space-y-1.5">
              {plugins.slice(0, 4).map((plugin) => (
                <div key={plugin.id} className="inset flex items-center justify-between p-2.5">
                  <div className="flex items-center gap-2 min-w-0">
                    <div
                      className="h-1.5 w-1.5 rounded-full shrink-0"
                      style={{
                        background: plugin.status === 'loaded' ? 'hsl(var(--success))' :
                                     plugin.status === 'disabled' ? 'hsl(var(--text-muted))' : 'hsl(var(--error))'
                      }}
                    />
                    <span className="text-xs font-medium truncate">{plugin.id}</span>
                  </div>
                  <span className={`badge ${
                    plugin.status === 'loaded' ? 'badge-success' :
                    plugin.status === 'disabled' ? 'badge-gray' : 'badge-error'
                  }`}>
                    {plugin.status === 'loaded' ? '已加载' : plugin.status === 'disabled' ? '已禁用' : '错误'}
                  </span>
                </div>
              ))}
            </div>
          ) : (
            <EmptyState icon={Package} title="暂无插件" description="在插件管理里安装后，这里会显示运行状态。" />
          )}
        </Section>

        <Section icon={Cpu} title="LLM 概览">
          <div className="grid grid-cols-2 gap-3">
            <div className="inset p-4 text-center">
              <p className="text-2xl font-semibold tabular-nums" style={{ color: 'hsl(var(--primary))' }}>{data?.llm.providers || 0}</p>
              <p className="type-meta mt-1">AI 提供商</p>
            </div>
            <div className="inset p-4 text-center">
              <p className="text-2xl font-semibold tabular-nums" style={{ color: 'hsl(var(--scene-psyche))' }}>{data?.llm.models || 0}</p>
              <p className="type-meta mt-1">配置模型</p>
            </div>
          </div>
        </Section>
      </div>

      {status && (
        <div className="type-meta flex flex-wrap items-center gap-x-6 gap-y-1 px-1">
          <span>版本 <span className="font-medium" style={{ color: 'hsl(var(--text-primary))' }}>{status.version}</span></span>
          <span>Go <span className="font-medium" style={{ color: 'hsl(var(--text-primary))' }}>{status.go_version}</span></span>
          <span>CPU <span className="font-medium" style={{ color: 'hsl(var(--text-primary))' }}>{status.num_cpu} 核心</span></span>
          <span>启动于 <span className="font-medium" style={{ color: 'hsl(var(--text-primary))' }}>{new Date(status.start_time).toLocaleString('zh-CN')}</span></span>
        </div>
      )}

      {restarting && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/30 backdrop-blur-sm">
          <div className="panel p-6 max-w-xs w-full mx-4">
            <div
              className="h-12 w-12 rounded-xl flex items-center justify-center mx-auto mb-3"
              style={{ background: 'hsl(var(--primary) / 0.1)' }}
            >
              <RefreshCw className="h-6 w-6 animate-spin" style={{ color: 'hsl(var(--primary))' }} aria-hidden="true" />
            </div>
            <p className="text-sm font-semibold text-center">{restartMessage}</p>
            <p className="type-meta text-center mt-1">请耐心等待…</p>
          </div>
        </div>
      )}
    </div>
  )
}
