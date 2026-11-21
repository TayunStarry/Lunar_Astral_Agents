import { useCallback, useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Wrench,
  RefreshCw,
  Search,
  Package,
  Puzzle,
  Waypoints,
  ChevronDown,
  AlertTriangle,
  Briefcase,
  ArrowRight,
  Settings,
  Boxes,
} from 'lucide-react'
import { fetchTools, type ToolInfo } from '../lib/api'
import { EmptyState, PageHeader, Section, Segmented } from '../components/ui/primitives'

type ScopeKey = 'all' | 'chat' | 'work'
type SourceKey = 'all' | ToolInfo['source']

// 来源：决定工具从哪来、去哪里改
const SOURCE_META: Record<ToolInfo['source'], { label: string; icon: typeof Wrench; color: string; bg: string; manage: string; manageLabel: string }> = {
  builtin: {
    label: '内置',
    icon: Wrench,
    color: 'scene-chat',
    bg: 'scene-chat-soft',
    manage: '/bot-config',
    manageLabel: '主程序配置',
  },
  plugin: {
    label: '插件',
    icon: Package,
    color: 'text-[hsl(var(--accent))]',
    bg: 'bg-[hsl(var(--accent)/0.1)]',
    manage: '/plugins',
    manageLabel: '插件管理',
  },
  extension: {
    label: '扩展',
    icon: Puzzle,
    color: 'text-[hsl(var(--success))]',
    bg: 'bg-[hsl(var(--success)/0.1)]',
    manage: '/plugins',
    manageLabel: '插件管理',
  },
  mcp: {
    label: 'MCP',
    icon: Waypoints,
    color: 'text-[hsl(var(--warning))]',
    bg: 'bg-[hsl(var(--warning)/0.1)]',
    manage: '/mcp-servers',
    manageLabel: 'MCP 服务器',
  },
  office: {
    label: '办公',
    icon: Briefcase,
    color: 'scene-psyche',
    bg: 'scene-psyche-soft',
    manage: '/psyche',
    manageLabel: '心灵 / 办公',
  },
}

const SOURCE_ORDER: Array<ToolInfo['source']> = ['builtin', 'plugin', 'extension', 'mcp', 'office']

// 归属：常驻给 Planner、办公任务
const OWNER_META: Record<string, { label: string; cls: string }> = {
  planner: { label: '常驻', cls: 'text-muted-foreground bg-muted' },
  office: { label: '办公', cls: 'scene-psyche scene-psyche-soft' },
}

// 办公工具的授予条件，与后端 toolDefinitionsFor 的投影规则一致
const ACCESS_META: Record<string, { label: string; hint: string }> = {
  read: { label: '基础只读', hint: '所有办公任务默认授予' },
  write: { label: '需产出文件', hint: '群聊委托、写任务，或工单指定了交付物时授予' },
  project: { label: '需项目目录', hint: '工单指定 project_dir 时授予' },
  acquire: { label: '需获取素材', hint: '研究模式、工单带参考链接或群聊委托时授予' },
  plan: { label: '需分步计划', hint: '任务先定下分步计划才授予' },
}

function scopeOf(tool: ToolInfo): 'chat' | 'work' {
  return tool.scope === 'work' ? 'work' : 'chat'
}

function compareTools(a: ToolInfo, b: ToolInfo): number {
  const rank = SOURCE_ORDER.indexOf(a.source) - SOURCE_ORDER.indexOf(b.source)
  return rank !== 0 ? rank : a.name.localeCompare(b.name)
}

interface ToolGroup {
  key: string
  title: string
  description: string
  tools: ToolInfo[]
}

export function Tools() {
  const navigate = useNavigate()
  const [tools, setTools] = useState<ToolInfo[]>([])
  const [counts, setCounts] = useState<Record<string, number>>({})
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [query, setQuery] = useState('')
  const [scope, setScope] = useState<ScopeKey>('all')
  const [source, setSource] = useState<SourceKey>('all')
  const [expanded, setExpanded] = useState<string | null>(null)

  const loadTools = useCallback(async () => {
    try {
      setLoading(true)
      setError('')
      const res = await fetchTools()
      setTools(res.tools || [])
      setCounts(res.counts || {})
    } catch (err) {
      setError('加载工具列表失败: ' + (err instanceof Error ? err.message : '未知错误'))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    loadTools()
  }, [loadTools])

  // 切换场景时校正来源，避免「群聊 + 办公来源」这类空组合
  const pickScope = (next: ScopeKey) => {
    setScope(next)
    if (next === 'work' && source !== 'all' && source !== 'office' && source !== 'mcp') setSource('all')
    if (next === 'chat' && source === 'office') setSource('all')
  }

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return tools
      .filter(t => scope === 'all' || scopeOf(t) === scope)
      .filter(t => source === 'all' || t.source === source)
      .filter(t => {
        if (!q) return true
        return (
          t.name.toLowerCase().includes(q) ||
          (t.description || '').toLowerCase().includes(q) ||
          (t.group || '').toLowerCase().includes(q)
        )
      })
  }, [tools, query, scope, source])

  // 按归属分组：常驻 → 办公
  const groups = useMemo<ToolGroup[]>(() => {
    const out: ToolGroup[] = []
    const plannerTools = filtered.filter(t => t.owner === 'planner' || !t.owner).slice().sort(compareTools)
    if (plannerTools.length > 0) {
      out.push({
        key: 'planner',
        title: '常驻 Planner',
        description: '对话时直接可见、可直接调用的工具',
        tools: plannerTools,
      })
    }
    const officeTools = filtered.filter(t => scopeOf(t) === 'work' || t.owner === 'office').slice().sort(compareTools)
    const claimedOffice = new Set(out.flatMap(g => g.tools.map(t => `${t.source}:${t.name}`)))
    const officeOnly = officeTools.filter(t => !claimedOffice.has(`${t.source}:${t.name}`))
    if (officeOnly.length > 0) {
      out.push({
        key: 'office',
        title: '办公任务',
        description: '进入办公任务后按工单动态授予；办公 MCP 工具在办公环境常驻',
        tools: officeOnly,
      })
    }
    return out
  }, [filtered])

  const showSourceFilter = scope !== 'work'
  const sourceKeys = SOURCE_ORDER.filter(key => {
    if (scope === 'chat') return key !== 'office'
    if (scope === 'work') return false
    return true
  })
  const scopedCount = useMemo(
    () => tools.filter(t => scope === 'all' || scopeOf(t) === scope).length,
    [tools, scope],
  )

  return (
    <div className="min-h-full aurora-bg">
      <div className="p-5 lg:p-6 space-y-4">
        <PageHeader
          icon={Wrench}
          accent="chat"
          title="工具"
          description={`共 ${counts.total ?? tools.length} 个 · 常驻 ${counts.planner ?? 0} · 办公 ${counts.work ?? 0}`}
          actions={
            <button onClick={loadTools} className="btn btn-outline">
              <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} aria-hidden="true" />
              刷新
            </button>
          }
        />

        {error && (
          <div
            className="panel flex items-center gap-3 p-4"
            style={{ borderColor: 'hsl(var(--error) / 0.35)', background: 'hsl(var(--error) / 0.06)' }}
          >
            <AlertTriangle className="h-5 w-5 shrink-0" style={{ color: 'hsl(var(--error))' }} aria-hidden="true" />
            <span className="text-sm font-medium">{error}</span>
          </div>
        )}

        <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_320px] items-start">
          <div className="min-w-0 space-y-4">
            {/* 筛选条：场景 + 搜索 + 来源，一行拿全 */}
            <div className="panel p-3 space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <Segmented
                  ariaLabel="工具场景"
                  value={scope}
                  onChange={pickScope}
                  items={[
                    { key: 'all', label: '全部', count: counts.total ?? tools.length },
                    { key: 'chat', label: '群聊', count: counts.chat ?? 0 },
                    { key: 'work', label: '办公', count: counts.work ?? 0 },
                  ]}
                />
                <div className="relative min-w-[200px] flex-1">
                  <Search className="h-4 w-4 absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
                  <input
                    type="text"
                    value={query}
                    onChange={e => setQuery(e.target.value)}
                    placeholder="搜工具名或描述"
                    className="w-full input pl-9"
                  />
                </div>
                <span className="type-meta shrink-0">
                  {filtered.length} / {scopedCount}
                </span>
              </div>
              {showSourceFilter && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="type-label mr-1">来源</span>
                  <SourceChip active={source === 'all'} label="全部" onClick={() => setSource('all')} />
                  {sourceKeys.map(key => (
                    <SourceChip
                      key={key}
                      active={source === key}
                      label={`${SOURCE_META[key].label} ${counts[key] ?? 0}`}
                      onClick={() => setSource(key)}
                    />
                  ))}
                </div>
              )}
            </div>

            {loading ? (
              <div className="panel p-10 text-center type-meta">加载中…</div>
            ) : groups.length === 0 ? (
              <div className="panel">
                <EmptyState icon={Wrench} title="没有匹配的工具" description="换个关键词，或者切换场景与来源筛选。" />
              </div>
            ) : (
              groups.map(group => (
                <section key={group.key} className="space-y-2">
                  <div className="flex items-baseline justify-between gap-3 px-1">
                    <div className="min-w-0">
                      <h2 className="type-section">{group.title}</h2>
                      <p className="type-meta mt-0.5">{group.description}</p>
                    </div>
                    <span className="type-meta shrink-0">{group.tools.length} 个</span>
                  </div>
                  <div className="panel divide-y divide-border/60 overflow-hidden">
                    {group.tools.map(tool => (
                      <ToolRow
                        key={`${tool.source}:${tool.name}`}
                        tool={tool}
                        expanded={expanded === `${tool.source}:${tool.name}`}
                        onToggle={() => setExpanded(expanded === `${tool.source}:${tool.name}` ? null : `${tool.source}:${tool.name}`)}
                        onManage={() => navigate(SOURCE_META[tool.source].manage)}
                      />
                    ))}
                  </div>
                </section>
              ))
            )}
          </div>

          {/* 右侧：管理入口与说明 */}
          <aside className="space-y-4 xl:sticky xl:top-0">
            <Section icon={Settings} title="去哪里改">
              <div className="space-y-1.5">
                <ManageButton label="主程序配置" hint="内置开关、搜索与浏览器代理" path="/bot-config" onGo={navigate} />
                <ManageButton label="插件与扩展" hint="安装、启用、配置插件" path="/plugins" onGo={navigate} />
                <ManageButton label="MCP 服务器" hint="连接状态、投放环境" path="/mcp-servers" onGo={navigate} />
                <ManageButton label="心灵 / 办公" hint="办公任务与工具授予记录" path="/psyche" onGo={navigate} />
              </div>
            </Section>

            <Section icon={Boxes} title="怎么读这页">
              <ul className="space-y-1 type-meta">
                <li>· 常驻工具对话时直接可见；按需发现的多一步 tool_search。</li>
                <li>· 办公工具不在对话里出现，只在办公任务中按工单授予。</li>
              </ul>
            </Section>
          </aside>
        </div>
      </div>
    </div>
  )
}

function ToolRow({
  tool,
  expanded,
  onToggle,
  onManage,
}: {
  tool: ToolInfo
  expanded: boolean
  onToggle: () => void
  onManage: () => void
}) {
  const sourceMeta = SOURCE_META[tool.source]
  const SourceIcon = sourceMeta.icon
  const ownerMeta = OWNER_META[tool.owner || 'planner'] || OWNER_META.planner
  const access = tool.scope === 'work' ? tool.access || [] : []
  const params = tool.parameters || []

  return (
    <div>
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={expanded}
        className="flex w-full items-center gap-2 px-3 py-2.5 text-left transition-colors hover:bg-muted"
      >
        <span className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-md ${sourceMeta.bg}`}>
          <SourceIcon className={`h-3.5 w-3.5 ${sourceMeta.color}`} aria-hidden="true" />
        </span>
        <span className="shrink-0 font-mono text-[13px] font-medium scene-chat">{tool.name}</span>
        <span className={`badge shrink-0 ${ownerMeta.cls}`}>{ownerMeta.label}</span>
        <span className="badge shrink-0">{sourceMeta.label}</span>
        {tool.visibility === 'deferred' && <span className="badge shrink-0">按需发现</span>}
        {tool.async && <span className="badge shrink-0">异步</span>}
        <span className="min-w-0 flex-1 truncate type-meta" title={tool.description}>
          {tool.description}
        </span>
        <span className="type-meta shrink-0 tabular-nums">{params.length} 参数</span>
        <ChevronDown
          className={`h-4 w-4 shrink-0 text-muted-foreground transition-transform ${expanded ? 'rotate-180' : ''}`}
          aria-hidden="true"
        />
      </button>

      {expanded && (
        <div className="space-y-3 border-t border-border/60 bg-muted/30 px-4 py-3">
          {access.length > 0 && (
            <div
              className="rounded-lg px-3 py-2"
              style={{ background: 'hsl(var(--scene-work) / 0.06)', border: '1px solid hsl(var(--scene-work) / 0.2)' }}
            >
              <p className="text-xs font-medium mb-1.5" style={{ color: 'hsl(var(--scene-work))' }}>
                授予条件（按工单动态下发）
              </p>
              <div className="space-y-1">
                {access.map(a => {
                  const info = ACCESS_META[a]
                  return (
                    <div key={a} className="flex items-start gap-2 type-meta">
                      <span className="badge shrink-0">{info?.label ?? a}</span>
                      <span>{info?.hint ?? '任务满足对应条件时授予'}</span>
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {tool.guide && (
            <div className="rounded-lg border border-border/60 px-3 py-2">
              <p className="type-label mb-1">使用教程</p>
              <p className="type-meta whitespace-pre-wrap">{tool.guide}</p>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 type-meta">
            {tool.tool_type && <span className="badge">类型: {tool.tool_type === 'office' ? '办公任务' : tool.tool_type}</span>}
            {tool.timeout_sec ? <span className="badge">超时 {tool.timeout_sec}s</span> : null}
            {tool.group && <span className="badge">组 {tool.group}</span>}
            <span className="badge">
              {tool.visibility === 'deferred' ? 'deferred（按需发现）' : '常驻可见'}
            </span>
          </div>

          {params.length > 0 ? (
            <div className="grid gap-1.5 sm:grid-cols-2">
              {params.map(p => (
                <div key={p.name} className="inset px-2.5 py-1.5">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-mono text-xs font-medium scene-chat">{p.name}</span>
                    <span className="badge">{p.type}</span>
                    {p.required && <span className="badge badge-blue">必填</span>}
                  </div>
                  {p.description && <p className="type-meta mt-0.5">{p.description}</p>}
                  {p.enum && p.enum.length > 0 && <p className="type-meta mt-0.5">可选：{p.enum.join(' / ')}</p>}
                </div>
              ))}
            </div>
          ) : (
            <p className="type-meta">该工具无需参数。</p>
          )}

          <div className="flex items-center justify-between gap-2 pt-1">
            <span className="type-meta">来源：{sourceMeta.label}</span>
            <button onClick={onManage} className="btn btn-outline btn-sm">
              去{sourceMeta.manageLabel}
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
        </div>
      )}
    </div>
  )
}

function SourceChip({ active, label, onClick }: { active: boolean; label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-pressed={active}
      className={`rounded-full border px-2.5 py-1 text-xs transition-colors ${
        active
          ? 'border-primary bg-primary/10 text-primary'
          : 'border-border/70 text-muted-foreground hover:bg-muted hover:text-foreground'
      }`}
    >
      {label}
    </button>
  )
}

function ManageButton({
  label,
  hint,
  path,
  onGo,
}: {
  label: string
  hint: string
  path: string
  onGo: (path: string) => void
}) {
  return (
    <button
      type="button"
      onClick={() => onGo(path)}
      className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left transition-colors hover:bg-muted"
    >
      <span className="min-w-0">
        <span className="block text-[13px] font-medium">{label}</span>
        <span className="type-meta block">{hint}</span>
      </span>
      <ArrowRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
    </button>
  )
}
