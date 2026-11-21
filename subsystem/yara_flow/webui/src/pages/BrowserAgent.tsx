import { useEffect, useRef, useState } from 'react'
import {
  Brain,
  Zap,
  Clock,
  Globe,
  MousePointerClick,
  Keyboard,
  ListChecks,
  ArrowUpDown,
  KeyRound,
  Plus,
  X,
  PanelsTopLeft,
  Camera,
  CheckCircle2,
  AlertCircle,
  RefreshCw,
  Trash2,
  MonitorPlay,
} from 'lucide-react'
import { fetchBrowserAgentState, subscribeBrowserAgent, setBrowserAgentView, type BrowserAgentState, type BrowserAgentStep } from '../lib/api'

// 步骤类型 → 图标映射
const stepIcon: Record<string, typeof Brain> = {
  thought: Brain,
  action: Zap,
  wait: Clock,
  navigate: Globe,
  click: MousePointerClick,
  type: Keyboard,
  select: ListChecks,
  scroll: ArrowUpDown,
  key: KeyRound,
  new_tab: Plus,
  close_tab: X,
  list_tabs: PanelsTopLeft,
  screenshot: Camera,
  finish: CheckCircle2,
  error: AlertCircle,
}

// 步骤类型 → 描述前缀标签
const stepLabel: Record<string, string> = {
  thought: '思考',
  action: '操作',
  wait: '等待',
  navigate: '导航',
  click: '点击',
  type: '输入',
  select: '选择',
  scroll: '滚动',
  key: '按键',
  new_tab: '新建标签页',
  close_tab: '关闭标签页',
  list_tabs: '标签页',
  screenshot: '截图',
  finish: '完成',
  error: '错误',
}

const EMPTY_STATE: BrowserAgentState = {
  enabled: true,
  status: 'idle',
  task: '',
  current_url: '',
  tab_title: '',
  tab_count: 0,
  started_at: '',
  updated_at: '',
  model: '',
  steps: [],
  real_browser: false,
}

function formatTime(ts: number): string {
  const d = new Date(ts)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

export function BrowserAgent() {
  const [state, setState] = useState<BrowserAgentState>(EMPTY_STATE)
  const [connected, setConnected] = useState(false)   // SSE 是否连着
  const [apiError, setApiError] = useState(false)     // 后端接口不可用（未实现）
  const logRef = useRef<HTMLDivElement>(null)

  const status = state.status
  const running = status === 'running'
  const realBrowser = !!state.real_browser // 双面板真浏览器模式：右侧已是真浏览器，画面由右侧浮层接管

  // 拉取一次初始状态
  const load = async () => {
    try {
      const data = await fetchBrowserAgentState()
      if (data.success && data.state) {
        setState(data.state)
        setApiError(false)
      }
    } catch {
      // 后端未实现或未启用：保留空状态，走 SSE 兜底
    }
  }

  // SSE 实时订阅 + 定期轮询兜底（防止 SSE 断连时界面静止）
  useEffect(() => {
    // 进入浏览器代理页 → 显式显示右侧真浏览器面板（避免依赖 SSE 生命周期导致启动页误显示）
    setBrowserAgentView(true)
    const es = subscribeBrowserAgent((s) => {
      setState(s)
      setApiError(false)
      setConnected(true)
    })
    load()
    const interval = setInterval(() => {
      // SSE 断连时 3s 轮询兜底，保持状态刷新
      load()
    }, 3000)
    return () => {
      // 离开页面 → 显式隐藏真浏览器面板
      setBrowserAgentView(false)
      es.close()
      clearInterval(interval)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // 步骤变化时自动滚到底部
  useEffect(() => {
    const el = logRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [state.steps.length])

  const clearLog = () => {
    setState((s) => ({ ...s, steps: [] }))
  }

  const StatusBadge = () => {
    const cfg: Record<string, { label: string; color: string; dot: string }> = {
      idle: { label: '空闲', color: 'hsl(var(--text-muted))', dot: 'hsl(var(--border))' },
      running: { label: '运行中', color: 'hsl(var(--success))', dot: 'hsl(var(--success))' },
      done: { label: '已完成', color: 'hsl(var(--success))', dot: 'hsl(var(--success))' },
      error: { label: '出错', color: 'hsl(var(--error))', dot: 'hsl(var(--error))' },
    }
    const c = cfg[status] ?? cfg.idle
    return (
      <span
        className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium"
        style={{ color: c.color, background: `${c.color}1a`, border: `1px solid ${c.color}33` }}
      >
        <span
          className={`h-1.5 w-1.5 rounded-full ${running ? 'animate-pulse-soft' : ''}`}
          style={{ background: c.dot }}
        />
        {c.label}
      </span>
    )
  }

  return (
    <div className="flex h-full flex-col gap-4 p-4 lg:p-5">
      {/* 页头 */}
      <div className="glass flex flex-wrap items-center gap-3 rounded-2xl px-4 py-3">
        <div className="flex items-center gap-2.5">
          <div
            className="flex h-9 w-9 items-center justify-center rounded-xl"
            style={{ background: 'linear-gradient(135deg, hsl(var(--primary)) 0%, hsl(var(--accent)) 100%)' }}
          >
            <MonitorPlay className="h-4 w-4 text-white" aria-hidden="true" />
          </div>
          <div>
            <h1 className="text-sm font-bold tracking-tight">浏览器代理</h1>
            <p className="text-[11px]" style={{ color: 'hsl(var(--text-muted))' }}>
              LLM 操作浏览器 · 实时监控执行过程
            </p>
          </div>
        </div>

        <div className="flex items-center gap-2">
          <StatusBadge />
          {connected && running && (
            <span className="text-[11px]" style={{ color: 'hsl(var(--success))' }}>● 实时</span>
          )}
          {state.task && (
            <span
              className="max-w-[360px] truncate rounded-full px-2.5 py-0.5 text-xs"
              style={{ background: 'hsl(var(--primary) / 0.08)', color: 'hsl(var(--primary))' }}
              title={state.task}
            >
              任务：{state.task}
            </span>
          )}
        </div>

        <div className="flex-1" />

        {!state.enabled && (
          <span className="text-[11px]" style={{ color: 'hsl(var(--warning))' }}>
            功能未启用，请在「主程序配置 → 浏览器代理」开启
          </span>
        )}
        <button className="btn-ghost inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium" onClick={load} title="刷新状态">
          <RefreshCw className={`h-3.5 w-3.5 ${running ? 'animate-spin' : ''}`} aria-hidden="true" />
          刷新
        </button>
        <button className="btn-ghost inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium" onClick={clearLog} title="清空步骤日志">
          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
          清空日志
        </button>
      </div>

      {/* 主体：左执行步骤 / 右真浏览器（浮层覆盖）或旧预览 */}
      <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
        {/* ── 左：执行步骤日志 ── */}
        <div className="glass flex min-h-0 flex-col rounded-2xl">
          <div className="flex items-center justify-between border-b px-4 py-2.5" style={{ borderColor: 'hsl(var(--border) / 0.6)' }}>
            <h2 className="text-xs font-bold" style={{ color: 'hsl(var(--text-secondary))' }}>执行步骤</h2>
            <span className="text-[11px]" style={{ color: 'hsl(var(--text-muted))' }}>
              {state.steps.length} 步{state.model ? ` · ${state.model}` : ''}
            </span>
          </div>
          <div ref={logRef} className="min-h-0 flex-1 overflow-y-auto px-3 py-2">
            {state.steps.length === 0 ? (
              <EmptyHint text={apiError ? '后端接口暂不可用（待实现 browser-agent 接口）' : '暂无执行记录，等代理开始操作浏览器后会在这里列出每一步'} />
            ) : (
              <ol className="relative space-y-0.5">
                {state.steps.map((step, i) => (
                  <StepItem key={i} step={step} isLast={i === state.steps.length - 1 && running} />
                ))}
              </ol>
            )}
          </div>
        </div>

        {/* ── 右：真浏览器（右面板浮层覆盖）已接管画面；旧投屏预览已移除 ── */}
        {realBrowser ? (
          <div className="rounded-2xl" />
        ) : (
          <div className="glass flex min-h-0 flex-col items-center justify-center overflow-hidden rounded-2xl">
            <EmptyHint text={running ? '正在等待真浏览器画面…' : '浏览器空闲，没有画面可预览'} />
          </div>
        )}
      </div>
    </div>
  )
}

function EmptyHint({ text }: { text: string }) {
  return (
    <div className="flex h-full min-h-[160px] flex-col items-center justify-center gap-2 p-6 text-center">
      <MonitorPlay className="h-8 w-8" style={{ color: 'hsl(var(--text-muted))', opacity: 0.5 }} aria-hidden="true" />
      <p className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>{text}</p>
    </div>
  )
}

function StepItem({ step, isLast }: { step: BrowserAgentStep; isLast: boolean }) {
  const Icon = stepIcon[step.type] ?? Zap
  const label = stepLabel[step.type] ?? '步骤'
  const isError = step.type === 'error'
  const color = isError ? 'hsl(var(--error))' : step.type === 'finish' ? 'hsl(var(--success))' : 'hsl(var(--primary))'

  return (
    <li className="group flex items-start gap-2.5 rounded-lg px-2 py-1.5 transition-colors">
      <div
        className="mt-0.5 flex h-6 w-6 flex-shrink-0 items-center justify-center rounded-md"
        style={{ background: `${color}14`, color }}
      >
        <Icon className="h-3.5 w-3.5" aria-hidden="true" />
      </div>
      <div className="min-w-0 flex-1">
        <p className="text-xs leading-5" style={{ color: isError ? 'hsl(var(--error))' : 'hsl(var(--text-primary))' }}>
          <span className="mr-1 font-medium" style={{ color }}>{label}</span>
          <span className="break-all">{step.detail}</span>
        </p>
        <div className="mt-0.5 flex items-center gap-2">
          <span className="text-[10px]" style={{ color: 'hsl(var(--text-muted))' }}>{formatTime(step.ts)}</span>
          {step.ref !== undefined && (
            <span
              className="rounded px-1 text-[10px] font-medium"
              style={{ background: 'hsl(var(--primary) / 0.08)', color: 'hsl(var(--primary))' }}
            >
              #{step.ref}
            </span>
          )}
          {isLast && <span className="inline-block h-1.5 w-1.5 animate-pulse-soft rounded-full" style={{ background: 'hsl(var(--success))' }} />}
        </div>
        {step.thumb && (
          <img src={step.thumb} alt={`步骤截图 ${formatTime(step.ts)}`} className="mt-1.5 h-20 w-32 rounded-md border object-cover" style={{ borderColor: 'hsl(var(--border))' }} />
        )}
      </div>
    </li>
  )
}