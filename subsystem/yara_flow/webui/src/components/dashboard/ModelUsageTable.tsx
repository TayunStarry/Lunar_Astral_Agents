import { useEffect, useMemo, useState } from 'react'
import { ArrowDown, ArrowUp, ChevronsUpDown, Layers } from 'lucide-react'
import { fetchModelUsage } from '../../lib/api'
import type { ModelUsageItem } from '../../types/api'
import { EmptyState, Section, Segmented } from '../ui/primitives'

type RangeKey = '24h' | '7d' | '30d'
type SortKey = 'model' | 'requests' | 'tokens' | 'cost' | 'failureRate' | 'latency' | 'speed'

const RANGES: Array<{ key: RangeKey; label: string; hours: number }> = [
  { key: '24h', label: '24 小时', hours: 24 },
  { key: '7d', label: '7 天', hours: 24 * 7 },
  { key: '30d', label: '30 天', hours: 24 * 30 },
]

const COLUMNS: Array<{ key: SortKey; label: string; align: 'left' | 'right' }> = [
  { key: 'model', label: '模型 / 提供商', align: 'left' },
  { key: 'requests', label: '调用次数', align: 'right' },
  { key: 'tokens', label: 'Token（入 / 出）', align: 'right' },
  { key: 'cost', label: '花费', align: 'right' },
  { key: 'failureRate', label: '失败率', align: 'right' },
  { key: 'latency', label: '平均耗时', align: 'right' },
  { key: 'speed', label: '生成速度', align: 'right' },
]

const FAILURE_ALERT = 0.05

function formatNumber(value: number) {
  return value.toLocaleString('zh-CN')
}

function formatTokens(value: number) {
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(2)}M`
  if (value >= 1000) return `${(value / 1000).toFixed(1)}k`
  return String(value)
}

function formatCost(value: number) {
  if (value <= 0) return '¥0'
  if (value >= 1) return `¥${value.toFixed(2)}`
  return `¥${value.toFixed(4)}`
}

function formatLatency(ms: number) {
  if (ms <= 0) return '—'
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`
}

function formatSpeed(value: number) {
  return value > 0 ? `${value.toFixed(0)} tok/s` : '—'
}

/** 任务类型摘要：按调用次数取前三个，例如「replyer 512 · planner 200」。 */
function taskSummary(taskTypes?: Record<string, number>) {
  if (!taskTypes) return ''
  return Object.entries(taskTypes)
    .sort((a, b) => b[1] - a[1])
    .slice(0, 3)
    .map(([name, count]) => `${name} ${count}`)
    .join(' · ')
}

function sortValue(row: ModelUsageItem, key: SortKey): number | string {
  switch (key) {
    case 'model':
      return row.model
    case 'requests':
      return row.requests
    case 'tokens':
      return row.total_tokens
    case 'cost':
      return row.cost
    case 'failureRate':
      return row.failure_rate
    case 'latency':
      return row.avg_latency_ms
    case 'speed':
      return row.tokens_per_second
  }
}

function MiniBar({ ratio }: { ratio: number }) {
  return (
    <div className="mt-1 h-1 overflow-hidden rounded-full" style={{ background: 'hsl(var(--primary) / 0.12)' }} aria-hidden="true">
      <div
        className="h-full rounded-full"
        style={{ width: `${Math.min(1, Math.max(0, ratio)) * 100}%`, background: 'hsl(var(--primary))' }}
      />
    </div>
  )
}

/**
 * 按模型汇总的调用量表：调阅 /api/stats/models，支持 24h / 7d / 30d 切换与列排序。
 * 同一模型配置在不同提供商下会拆成两行，和后台记录的统计维度一致。
 */
export function ModelUsageTable() {
  const [rangeKey, setRangeKey] = useState<RangeKey>('24h')
  const [models, setModels] = useState<ModelUsageItem[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [sortKey, setSortKey] = useState<SortKey>('requests')
  const [ascending, setAscending] = useState(false)

  const hours = RANGES.find((range) => range.key === rangeKey)?.hours ?? 24

  useEffect(() => {
    let active = true
    const load = async () => {
      try {
        const result = await fetchModelUsage(hours)
        if (!active) return
        setModels(result.models || [])
        setError('')
      } catch (err) {
        if (active) setError(err instanceof Error ? err.message : '获取模型调用量失败')
      } finally {
        if (active) setLoading(false)
      }
    }
    void load()
    const timer = window.setInterval(load, 30_000)
    return () => {
      active = false
      window.clearInterval(timer)
    }
  }, [hours])

  const rows = useMemo(() => {
    return [...models].sort((left, right) => {
      const a = sortValue(left, sortKey)
      const b = sortValue(right, sortKey)
      const order = typeof a === 'string' ? a.localeCompare(b as string) : a - (b as number)
      return ascending ? order : -order
    })
  }, [models, sortKey, ascending])

  const maxRequests = models.reduce((max, row) => Math.max(max, row.requests), 0)
  const totals = rows.reduce(
    (sum, row) => ({
      requests: sum.requests + row.requests,
      failure: sum.failure + row.failure,
      prompt: sum.prompt + row.prompt_tokens,
      completion: sum.completion + row.completion_tokens,
      cached: sum.cached + (row.cached_tokens || 0),
      tracked: sum.tracked + (row.cache_tracked_tokens || 0),
      tokens: sum.tokens + row.total_tokens,
      cost: sum.cost + row.cost,
      saved: sum.saved + (row.cache_saved_cost || 0),
    }),
    { requests: 0, failure: 0, prompt: 0, completion: 0, cached: 0, tracked: 0, tokens: 0, cost: 0, saved: 0 }
  )

  const toggleSort = (key: SortKey) => {
    if (key === sortKey) {
      setAscending((current) => !current)
      return
    }
    setSortKey(key)
    setAscending(key === 'model')
  }

  const cell = (row: ModelUsageItem, key: SortKey) => {
    switch (key) {
      case 'model':
        return (
          <div className="min-w-0">
            <div className="truncate font-medium" title={row.model}>
              {row.model}
            </div>
            <div className="type-meta mt-0.5 truncate">
              {row.provider}
              {taskSummary(row.task_types) ? ` · ${taskSummary(row.task_types)}` : ''}
            </div>
          </div>
        )
      case 'requests':
        return (
          <div className="tabular-nums">
            {formatNumber(row.requests)}
            <MiniBar ratio={maxRequests > 0 ? row.requests / maxRequests : 0} />
          </div>
        )
      case 'tokens': {
        const isVector = row.model_type === 'embedding' || row.model_type === 'rerank'
        return (
          <div className="tabular-nums">
            {formatNumber(row.total_tokens)}
            {isVector ? (
              <div className="type-meta">输入 {formatTokens(row.prompt_tokens)} · 向量模型无输出</div>
            ) : (
              <div className="type-meta">
                {formatTokens(row.prompt_tokens)} / {formatTokens(row.completion_tokens)}
              </div>
            )}
            {row.cached_tokens > 0 && (
              <div className="type-meta" style={{ color: 'hsl(var(--success))' }} title={`命中前缀缓存 ${formatNumber(row.cached_tokens)} token，命中率只统计能上报缓存字段的调用`}>
                缓存 {formatTokens(row.cached_tokens)} · {(row.cache_hit_rate * 100).toFixed(0)}%
              </div>
            )}
          </div>
        )
      }
      case 'cost':
        return (
          <div className="tabular-nums">
            {formatCost(row.cost)}
            {row.cache_saved_cost > 0 && (
              <div className="type-meta" style={{ color: 'hsl(var(--success))' }} title="命中缓存相对普通输入价省下的金额">
                省 {formatCost(row.cache_saved_cost)}
              </div>
            )}
          </div>
        )
      case 'failureRate':
        return (
          <div className="tabular-nums">
            <span
              style={{ color: row.failure_rate >= FAILURE_ALERT ? 'hsl(var(--error))' : undefined }}
            >
              {(row.failure_rate * 100).toFixed(1)}%
            </span>
            <div className="type-meta">
              {formatNumber(row.failure)} / {formatNumber(row.requests)}
            </div>
          </div>
        )
      case 'latency':
        return <span className="tabular-nums">{formatLatency(row.avg_latency_ms)}</span>
      case 'speed':
        return <span className="tabular-nums">{formatSpeed(row.tokens_per_second)}</span>
    }
  }

  return (
    <Section
      icon={Layers}
      title="按模型调用量"
      description="按模型与提供商汇总调用次数、Token、缓存命中、花费和失败率"
      actions={
        <Segmented<RangeKey>
          items={RANGES.map((range) => ({ key: range.key, label: range.label }))}
          value={rangeKey}
          onChange={setRangeKey}
          ariaLabel="模型调用量统计范围"
        />
      }
    >
      {error ? (
        <p className="type-meta" role="alert">{error}</p>
      ) : loading && rows.length === 0 ? (
        <p className="type-meta">正在加载模型调用量…</p>
      ) : rows.length === 0 ? (
        <EmptyState
          icon={Layers}
          title="暂无模型调用记录"
          description="模型产生调用后，这里会按模型汇总调用量、Token 与花费。"
        />
      ) : (
        <div className="table-container">
          <table className="table min-w-[860px]">
            <thead>
              <tr>
                {COLUMNS.map((column) => {
                  const active = sortKey === column.key
                  return (
                    <th
                      key={column.key}
                      className={`whitespace-nowrap px-3 py-2.5 ${column.align === 'right' ? 'text-right' : 'text-left'}`}
                      aria-sort={active ? (ascending ? 'ascending' : 'descending') : 'none'}
                    >
                      <button
                        type="button"
                        onClick={() => toggleSort(column.key)}
                        className={`inline-flex items-center gap-1 transition-colors hover:text-foreground ${column.align === 'right' ? 'flex-row-reverse' : ''}`}
                      >
                        {column.label}
                        {active ? (
                          ascending ? <ArrowUp className="h-3 w-3" aria-hidden="true" /> : <ArrowDown className="h-3 w-3" aria-hidden="true" />
                        ) : (
                          <ChevronsUpDown className="h-3 w-3 opacity-40" aria-hidden="true" />
                        )}
                      </button>
                    </th>
                  )
                })}
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={`${row.provider}/${row.model}`}>
                  {COLUMNS.map((column) => (
                    <td
                      key={column.key}
                      className={`px-3 py-2.5 ${column.align === 'right' ? 'text-right' : 'text-left'}`}
                    >
                      {cell(row, column.key)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr className="font-semibold">
                <td className="px-3 py-2.5">合计 · {rows.length} 个模型</td>
                <td className="px-3 py-2.5 text-right tabular-nums">{formatNumber(totals.requests)}</td>
                <td className="px-3 py-2.5 text-right tabular-nums">
                  {formatNumber(totals.tokens)}
                  <div className="type-meta">
                    {formatTokens(totals.prompt)} / {formatTokens(totals.completion)}
                  </div>
                  {totals.cached > 0 && (
                    <div className="type-meta" style={{ color: 'hsl(var(--success))' }} title="合计命中率只统计能上报缓存字段的调用">
                      缓存 {formatTokens(totals.cached)} · {totals.tracked > 0 ? ((totals.cached / totals.tracked) * 100).toFixed(0) : '0'}%
                    </div>
                  )}
                </td>
                <td className="px-3 py-2.5 text-right tabular-nums">
                  {formatCost(totals.cost)}
                  {totals.saved > 0 && (
                    <div className="type-meta" style={{ color: 'hsl(var(--success))' }}>
                      省 {formatCost(totals.saved)}
                    </div>
                  )}
                </td>
                <td className="px-3 py-2.5 text-right tabular-nums">
                  {totals.requests > 0 ? `${((totals.failure / totals.requests) * 100).toFixed(1)}%` : '—'}
                </td>
                <td className="px-3 py-2.5 text-right">—</td>
                <td className="px-3 py-2.5 text-right">—</td>
              </tr>
            </tfoot>
          </table>
        </div>
      )}
    </Section>
  )
}
