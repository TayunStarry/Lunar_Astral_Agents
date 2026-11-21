import { useEffect, useState } from 'react'
import {
  RefreshCw,
  Search,
  Trash2,
  Loader2,
  Database,
  MessageSquare,
  Heart,
  SlidersHorizontal,
  X,
} from 'lucide-react'
import {
  fetchMemoryStats,
  fetchMemoryList,
  fetchMemoryEpisodes,
  deleteMemory,
  fetchBotConfig,
} from '../lib/api'
import type { MemoryHitDetail, MemoryStats } from '../types/api'
import type { EpisodeItem } from '../lib/api'

type View = 'facts' | 'chat' | 'psyche'

const PAGE_SIZE = 30

// sourceLabel 把记忆的来源统一成中文：群聊 / 私聊 / 心灵本地 / 关于机器人。
// 机器人名字从配置读取，不写死具体角色名。
function sourceLabel(mem: MemoryHitDetail, botName: string) {
  if (mem.subject_role === 'bot') return `关于${botName}`
  if (mem.group_id?.startsWith('private:local_')) return '心灵/本地'
  if (mem.group_id?.startsWith('private:')) return '私聊'
  if (mem.group_id) return '群聊'
  return '其他'
}

// displayFactKey 只展示人类看得懂的键；statement:* 是“这句话自己一条”，不显示键。
function displayFactKey(key?: string) {
  if (!key) return ''
  if (key.startsWith('statement:')) return ''
  if (key.startsWith('关系')) return '关系'
  return key
}

function statusLabel(status?: string) {
  switch (status) {
    case 'conflicted': return '待确认'
    case 'superseded': return '已取代'
    case 'expired': return '已过期'
    default: return ''
  }
}

export function Memory() {
  const [view, setView] = useState<View>('facts')
  const [stats, setStats] = useState<MemoryStats | null>(null)
  const [facts, setFacts] = useState<MemoryHitDetail[]>([])
  const [episodes, setEpisodes] = useState<EpisodeItem[]>([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(0)
  const [loading, setLoading] = useState(true)
  const [message, setMessage] = useState('')

  const [query, setQuery] = useState('')
  const [group, setGroup] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [sort, setSort] = useState('newest')
  const [source, setSource] = useState('all')
  const [factStatus, setFactStatus] = useState('live')
  const [advanced, setAdvanced] = useState(false)
  const [botName, setBotName] = useState('机器人')

  // 助手名称来自 bot.nickname；取不到就用通用占位，不在界面写死角色名。
  useEffect(() => {
    fetchBotConfig()
      .then((res) => {
        const nickname = (res.config as { bot?: { nickname?: string } } | null)?.bot?.nickname
        if (nickname && nickname.trim()) setBotName(nickname.trim())
      })
      .catch(() => {})
  }, [])

  useEffect(() => {
    setPage(0)
    void load(0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view])

  async function load(nextPage = page) {
    setLoading(true)
    try {
      const statsResult = await fetchMemoryStats()
      setStats(statsResult.stats || null)

      if (view === 'facts') {
        const res = await fetchMemoryList({
          limit: PAGE_SIZE,
          offset: nextPage * PAGE_SIZE,
          status: factStatus,
          q: query.trim() || undefined,
          groupId: group.trim() || undefined,
          from: from || undefined,
          to: to || undefined,
          sort,
          source,
        })
        setFacts(res.data || [])
        setTotal(res.total || 0)
        if ((res.data || []).length === 0 && nextPage > 0) {
          setPage(0)
          return load(0)
        }
      } else {
        const res = await fetchMemoryEpisodes({
          limit: PAGE_SIZE,
          offset: nextPage * PAGE_SIZE,
          kind: view,
          q: query.trim() || undefined,
          groupId: group.trim() || undefined,
          from: from || undefined,
          to: to || undefined,
          sort,
        })
        setEpisodes(res.data || [])
        setTotal(res.total || 0)
        if ((res.data || []).length === 0 && nextPage > 0) {
          setPage(0)
          return load(0)
        }
      }
      setPage(nextPage)
    } catch (err) {
      setMessage('加载记忆系统数据失败')
    } finally {
      setLoading(false)
    }
  }

  function applyFilters() {
    setPage(0)
    void load(0)
  }

  async function removeFact(id: string) {
    if (!confirm('确认删除这条记忆？')) return
    try {
      await deleteMemory(id)
      setMessage('记忆已删除')
      await load(page)
    } catch (err) {
      setMessage('删除记忆失败')
    }
  }

  const pages = Math.max(1, Math.ceil(total / PAGE_SIZE))
  const pageLoading = loading && !stats

  const cards = [
    { label: '人物事实', value: stats?.active ?? 0, icon: Database },
    { label: '待确认', value: stats?.conflicted ?? 0, icon: SlidersHorizontal },
    { label: '聊天经历', value: stats?.chat_episodes ?? 0, icon: MessageSquare },
    { label: '心灵经历', value: stats?.psyche_episodes ?? 0, icon: Heart },
  ]

  return (
    <div className="space-y-6 p-6 aurora-bg">
      <div className="flex items-center justify-between gap-4">
        <div>
          <h1 className="text-2xl font-bold font-tracking text-gradient">记忆系统</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            人物事实、聊天经历和心灵经历分开查看；事实由对话自动抽取，原文可在聊天记录里检索。
          </p>
        </div>
        <button onClick={() => load(page)} className="btn btn-outline" aria-label="刷新记忆数据">
          <RefreshCw className="h-4 w-4" aria-hidden="true" />
          刷新
        </button>
      </div>

      {message && (
        <div className="card border-green-500/20 bg-green-500/8 p-4 text-sm text-green-700 flex items-center justify-between" role="alert">
          <span className="font-medium">{message}</span>
          <button onClick={() => setMessage('')} aria-label="关闭提示" className="p-1 rounded-lg hover:bg-green-500/10 transition-colors">
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      )}

      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        {cards.map((card) => {
          const Icon = card.icon
          return (
            <div key={card.label} className="card rounded-xl p-4">
              <div className="flex items-center gap-3">
                <div className="h-9 w-9 rounded-lg bg-primary/10 border border-primary/15 flex items-center justify-center">
                  <Icon className="h-4 w-4 text-primary" aria-hidden="true" />
                </div>
                <div>
                  <p className="text-xs text-muted-foreground font-medium">{card.label}</p>
                  <p className="text-xl font-bold font-tabular text-foreground">
                    {pageLoading ? '…' : card.value}
                  </p>
                </div>
              </div>
            </div>
          )
        })}
      </div>

      <div className="card rounded-xl border border-accent/10 overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-accent/10 px-5 py-3">
          <div className="flex flex-wrap items-center gap-1">
            <button
              onClick={() => setView('facts')}
              className={`rounded-lg px-3 py-1.5 text-sm font-bold transition-colors ${view === 'facts' ? 'bg-accent/15 text-accent' : 'text-muted-foreground hover:bg-accent/5'}`}
            >
              人物事实（{stats?.active ?? 0}）
            </button>
            <button
              onClick={() => setView('chat')}
              className={`rounded-lg px-3 py-1.5 text-sm font-bold transition-colors ${view === 'chat' ? 'bg-accent/15 text-accent' : 'text-muted-foreground hover:bg-accent/5'}`}
            >
              聊天经历（{stats?.chat_episodes ?? 0}）
            </button>
            <button
              onClick={() => setView('psyche')}
              className={`rounded-lg px-3 py-1.5 text-sm font-bold transition-colors ${view === 'psyche' ? 'bg-accent/15 text-accent' : 'text-muted-foreground hover:bg-accent/5'}`}
            >
              心灵经历（{stats?.psyche_episodes ?? 0}）
            </button>
          </div>
        </div>

        <div className="border-b border-accent/10 px-5 py-3 space-y-3">
          <div className="flex flex-wrap items-end gap-2">
            <div className="relative flex-1 min-w-[220px]">
              <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" aria-hidden="true" />
              <input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && applyFilters()}
                placeholder={view === 'facts' ? '搜索事实内容或键名…' : '搜索这段经历…'}
                aria-label="搜索记忆"
                className="input w-full pl-10 pr-3"
              />
            </div>

            {view === 'facts' && (
              <>
                <div className="w-28">
                  <select value={factStatus} onChange={(e) => setFactStatus(e.target.value)} aria-label="事实状态" className="input w-full">
                    <option value="live">仅活跃</option>
                    <option value="conflicted">待确认</option>
                    <option value="closed">已关闭</option>
                    <option value="all">全部状态</option>
                  </select>
                </div>
                <div className="w-28">
                  <select value={source} onChange={(e) => setSource(e.target.value)} aria-label="事实来源" className="input w-full">
                    <option value="all">全部来源</option>
                    <option value="group">群聊</option>
                    <option value="private">私聊</option>
                    <option value="local">心灵/本地</option>
                    <option value="bot">关于{botName}</option>
                  </select>
                </div>
              </>
            )}

            <div className="w-24">
              <select value={sort} onChange={(e) => setSort(e.target.value)} aria-label="排序" className="input w-full">
                <option value="newest">最新</option>
                <option value="oldest">最早</option>
                {view === 'facts' && <option value="confidence">置信度</option>}
              </select>
            </div>

            <button onClick={applyFilters} className="btn btn-primary">
              <Search className="h-4 w-4" aria-hidden="true" />
              筛选
            </button>
            <button onClick={() => setAdvanced((v) => !v)} className="btn btn-outline">
              <SlidersHorizontal className="h-4 w-4" aria-hidden="true" />
              高级
            </button>
          </div>

          {advanced && (
            <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
              <input
                value={group}
                onChange={(e) => setGroup(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && applyFilters()}
                placeholder="群组 / 私聊 ID"
                aria-label="群组筛选"
                className="input"
              />
              <input type="date" value={from} onChange={(e) => setFrom(e.target.value)} aria-label="开始日期" className="input" />
              <input type="date" value={to} onChange={(e) => setTo(e.target.value)} aria-label="结束日期" className="input" />
            </div>
          )}
        </div>

        {loading ? (
          <div className="flex items-center justify-center py-20">
            <Loader2 className="h-7 w-7 animate-spin text-accent" aria-hidden="true" />
            <span className="ml-3 text-accent font-medium">正在加载...</span>
          </div>
        ) : view === 'facts' ? (
          facts.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-20 gap-3">
              <Database size={36} className="text-muted-foreground/50" aria-hidden="true" />
              <p className="text-sm font-bold text-foreground">没有匹配的人物事实</p>
              <p className="text-xs text-muted-foreground">换个关键词，或把筛选条件放宽一点</p>
            </div>
          ) : (
            <div className="divide-y divide-accent/10">
              {facts.map((mem) => (
                <div key={mem.id} className="px-5 py-4">
                  <div className="flex items-start justify-between gap-4">
                    <div className="min-w-0 flex-1">
                      <p className="text-sm leading-relaxed whitespace-pre-wrap break-words text-foreground">
                        {displayFactKey(mem.fact_key) && (
                          <span className="font-bold text-accent">{displayFactKey(mem.fact_key)}：</span>
                        )}
                        {mem.content}
                      </p>
                      <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                        <span className="badge badge-gray">{sourceLabel(mem, botName)}</span>
                        {statusLabel(mem.status) && (
                          <span
                            className="badge"
                            style={mem.status === 'conflicted'
                              ? { background: 'hsl(38 92% 50% / 0.12)', color: 'hsl(32 90% 38%)', border: '1px solid hsl(38 92% 50% / 0.25)' }
                              : undefined}
                          >
                            {statusLabel(mem.status)}
                          </span>
                        )}
                        <span>置信度 {Math.round((mem.confidence || 0) * 100)}%</span>
                        {mem.group_id && <span>会话：{mem.group_id}</span>}
                        {mem.user_id && <span>用户：{mem.user_id}</span>}
                        {mem.updated_at && <span>{mem.updated_at}</span>}
                      </div>
                    </div>
                    <button onClick={() => removeFact(mem.id)} aria-label="删除记忆" className="p-2 rounded-lg text-muted-foreground hover:text-red-500 hover:bg-red-500/10 transition-colors">
                      <Trash2 className="h-4 w-4" aria-hidden="true" />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )
        ) : episodes.length === 0 ? (
          <div className="flex flex-col items-center justify-center py-20 gap-3">
            <MessageSquare size={36} className="text-muted-foreground/50" aria-hidden="true" />
            <p className="text-sm font-bold text-foreground">没有匹配的经历</p>
            <p className="text-xs text-muted-foreground">聊天经历会在对话攒够后自动蒸馏；心灵经历来自她的生活记录</p>
          </div>
        ) : (
          <div className="divide-y divide-accent/10">
            {episodes.map((ep) => (
              <div key={ep.id} className="px-5 py-4">
                <p className="text-sm leading-relaxed whitespace-pre-wrap break-words text-foreground">
                  {ep.summary}
                </p>
                <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                  <span className="badge badge-blue">{ep.kind === 'psyche' ? '心灵经历' : '聊天经历'}</span>
                  {ep.topic && <span className="badge badge-gray">话题：{ep.topic}</span>}
                  {ep.group_id && <span>会话：{ep.group_id}</span>}
                  {ep.event_time && <span>{ep.event_time}</span>}
                </div>
              </div>
            ))}
          </div>
        )}

        {total > 0 && (
          <div className="flex items-center justify-between border-t border-accent/10 px-5 py-3 text-sm text-muted-foreground">
            <span>共 {total} 条 · 第 {page + 1}/{pages} 页</span>
            <div className="flex items-center gap-2">
              <button onClick={() => load(Math.max(0, page - 1))} disabled={page <= 0} className="btn btn-outline">
                上一页
              </button>
              <button onClick={() => load(page + 1)} disabled={page >= pages - 1} className="btn btn-outline">
                下一页
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
