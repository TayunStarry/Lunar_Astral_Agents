import { useEffect, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Search,
  RefreshCw,
  Loader2,
  Users,
  ChevronLeft,
  User as UserIcon,
  Brain,
  Pencil,
  Trash2,
  Download,
  Save,
  X,
  AlertTriangle,
  Check,
  Sparkles,
} from 'lucide-react'
import { fetchProfileList, fetchProfileDetail, updateProfile, deleteProfile, deleteMemory, resolveProfileConflict, exportProfileUrl, consolidateProfile, updateMemoryFact } from '../lib/api'
import type { PersonProfile } from '../lib/api'
import type { MemoryHitDetail } from '../types/api'
import { Dialog } from '../components/ui/dialog'

// 栏目展示顺序，与后端 profileSectionOrder 保持一致。
const SECTION_ORDER = ['identity', 'relationship', 'stable_facts', 'interaction', 'recent', 'uncertain']

// displayKey 隐藏内部键：statement:* 是“这句话自己一条”，关系键只展示“关系”。
function displayKey(key?: string) {
  if (!key) return ''
  if (key.startsWith('statement:')) return ''
  if (key.startsWith('关系')) return '关系'
  return key
}

export function PersonProfile() {
  const [profiles, setProfiles] = useState<PersonProfile[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [message, setMessage] = useState('')
  const [searchText, setSearchText] = useState('')
  const [selected, setSelected] = useState<PersonProfile | null>(null)
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState<PersonProfile | null>(null)
  const [saving, setSaving] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [detailError, setDetailError] = useState('')
  const [deletingId, setDeletingId] = useState('')
  const [resolvingId, setResolvingId] = useState('')
  const [consolidating, setConsolidating] = useState(false)
  const [consolidateMsg, setConsolidateMsg] = useState('')
  const [onlyInProfile, setOnlyInProfile] = useState(true)

  function beginEdit(p: PersonProfile) {
    setDraft({ ...p, profile_text: p.profile_text ?? '' })
    setEditing(true)
    setDetailError('')
  }

  function cancelEdit() {
    setEditing(false)
    setDraft(null)
    setDetailError('')
    setConfirmDelete(false)
  }

  async function saveEdit() {
    if (!draft) return
    setSaving(true)
    setDetailError('')
    try {
      await updateProfile(draft)
      setEditing(false)
      setDraft(null)
      await load()
    } catch (err) {
      setDetailError('保存失败：' + (err instanceof Error ? err.message : String(err)))
    } finally {
      setSaving(false)
    }
  }

  async function doDelete() {
    if (!selected) return
    setConfirmDelete(false)
    try {
      await deleteProfile(selected.person_id)
      const pid = selected.person_id
      setSelected(null)
      await load()
      setMessage(`已删除画像：${pid}`)
    } catch (err) {
      setDetailError('删除失败：' + (err instanceof Error ? err.message : String(err)))
    }
  }

  // 重新拉取当前人物详情（撤回/裁定后调用），保证画像结构与事实明细同步。
  async function refreshDetail(personId: string) {
    const res = await fetchProfileDetail(personId)
    if (res && res.data) setSelected(res.data)
  }

  // 单条事实撤回：关闭该事实并刷新详情与画像。
  async function deleteFact(factId: string) {
    if (!selected || !factId) return
    setDeletingId(factId)
    setDetailError('')
    try {
      await deleteMemory(factId)
      await refreshDetail(selected.person_id)
      await load()
    } catch (err) {
      setDetailError('撤回失败：' + (err instanceof Error ? err.message : String(err)))
    } finally {
      setDeletingId('')
    }
  }

  // 冲突裁定：同一槽位的多个候选值里保留选定的一条，其余自动标记为已被取代。
  async function resolveFact(claimId: string) {
    if (!selected || !claimId) return
    setResolvingId(claimId)
    setDetailError('')
    try {
      await resolveProfileConflict({ person_id: selected.person_id, claim_id: claimId })
      await refreshDetail(selected.person_id)
      await load()
      setMessage('已保留选定内容，其余候选标记为已被取代')
    } catch (err) {
      setDetailError('裁定失败：' + (err instanceof Error ? err.message : String(err)))
    } finally {
      setResolvingId('')
    }
  }

  function closeDetail() {
    setSelected(null)
    setEditing(false)
    setDraft(null)
    setConfirmDelete(false)
    setDetailError('')
  }

  async function load() {
    try {
      setLoading(true)
      const result = await fetchProfileList(200)
      setProfiles(result.data || [])
      setTotal(result.total || 0)
    } catch (err) {
      setMessage('加载人物画像失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const filtered = useMemo(() => {
    const q = searchText.trim().toLowerCase()
    if (!q) return profiles
    return profiles.filter((p) =>
      p.name.toLowerCase().includes(q) ||
      p.person_id.toLowerCase().includes(q)
    )
  }, [profiles, searchText])

  // 事实总条数取后端统计的真实值（画像块本身只有一条，用 memories.length 是假数据）。
  const totalMemories = profiles.reduce((sum, p) => sum + (p.fact_count ?? 0), 0)

  async function openDetail(p: PersonProfile) {
    // 用列表数据先占位（保证头像/名字立即显示）
    setSelected(p)
    setEditing(false)
    setDraft(null)
    setConfirmDelete(false)
    setDetailError('')
    setConsolidateMsg('')
    // 再拉详情：取拆分后的事实明细（每条一条记忆），而不是列表里的整块 markdown。
    try {
      const res = await fetchProfileDetail(p.person_id)
      if (res && res.data) {
        setSelected(res.data)
      }
    } catch {
      // 拉详情失败就保留列表占位数据
    }
  }

  // 手动整理这个人的事实：后台合并，不丢弃；页面不阻塞。
  async function doConsolidate() {
    if (!selected || consolidating) return
    if (!confirm(`整理「${selected.name}」的碎片事实？\n只合并同一件事，不丢弃事实；旧条目不删除。`)) {
      return
    }
    setConsolidating(true)
    setConsolidateMsg('')
    try {
      const res = await consolidateProfile(selected.person_id, false)
      setConsolidateMsg(res.message || '整理已在后台开始，稍后刷新查看')
      const personID = selected.person_id
      window.setTimeout(async () => {
        try {
          const detail = await fetchProfileDetail(personID)
          if (detail && detail.data) setSelected(detail.data)
          await load()
        } catch {
          // 刷新失败就等用户手动刷新
        }
      }, 30000)
    } catch (e) {
      setConsolidateMsg(e instanceof Error ? e.message : '整理失败')
    } finally {
      setConsolidating(false)
    }
  }

  // 修正一条事实：标为人工确认，同槽位其他活跃值会降为待确认。
  async function editFact(f: MemoryHitDetail) {
    if (!selected) return
    const next = window.prompt('修正这条事实（会标为人工确认）', f.content || '')
    if (next === null) return
    const value = next.trim()
    if (!value) return
    try {
      const res = await updateMemoryFact({ id: Number(f.id), value, section: f.section })
      setMessage(res.message || '已修正')
      const detail = await fetchProfileDetail(selected.person_id)
      if (detail && detail.data) setSelected(detail.data)
      await load()
    } catch (e) {
      setDetailError(e instanceof Error ? e.message : '修正失败')
    }
  }

  // 解析画像投影正文（markdown 风格分栏）为 [{ title, items }] 结构。
  function parseProfileSections(text: string): Array<{ title: string; items: string[] }> {
    const sections: Array<{ title: string; items: string[] }> = []
    let cur: { title: string; items: string[] } | null = null
    for (const line of text.split('\n')) {
      const t = line.trim()
      if (t.startsWith('## ')) {
        cur = { title: t.slice(3).trim(), items: [] }
        sections.push(cur)
      } else if (cur && t.startsWith('- ')) {
        cur.items.push(t.slice(2).trim())
      } else if (!cur && t.startsWith('# ')) {
        // 首行标题，跳过
      }
    }
    return sections
  }

  // 账本事实（带 status）与历史回退条目（无 status）分开渲染。
  const factItems = useMemo<MemoryHitDetail[]>(
    () => (selected?.memories || []).filter((m) => Boolean(m.status)),
    [selected]
  )
  const legacyItems = useMemo<MemoryHitDetail[]>(
    () => (selected?.memories || []).filter((m) => !m.status),
    [selected]
  )

  // 冲突组：同一 conflict_group 下存在多条候选，说明该槽位有互斥值待裁定。
  const conflictGroups = useMemo(() => {
    const byGroup = new Map<string, MemoryHitDetail[]>()
    for (const f of factItems) {
      if (!f.conflict_group) continue
      const arr = byGroup.get(f.conflict_group)
      if (arr) arr.push(f)
      else byGroup.set(f.conflict_group, [f])
    }
    return [...byGroup.entries()]
      .filter(([, arr]) => arr.length > 1)
      .map(([key, items]) => ({ key, items }))
  }, [factItems])

  const conflictedIds = useMemo(
    () => new Set(conflictGroups.flatMap((g) => g.items.map((i) => i.id))),
    [conflictGroups]
  )

  // 无冲突的事实按栏目分组，栏目顺序与后端投影一致。
  const sections = useMemo(() => {
    const byKey = new Map<string, { key: string; title: string; items: MemoryHitDetail[] }>()
    for (const f of factItems) {
      if (conflictedIds.has(f.id)) continue
      const key = f.section_key || 'stable_facts'
      const hit = byKey.get(key)
      if (hit) hit.items.push(f)
      else byKey.set(key, { key, title: f.section || '稳定了解', items: [f] })
    }
    return [...byKey.values()].sort((a, b) => {
      const ia = SECTION_ORDER.indexOf(a.key)
      const ib = SECTION_ORDER.indexOf(b.key)
      return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib)
    })
  }, [factItems, conflictedIds])

  // factLabelOf 与后端画像投影的渲染口径一致：槽位为空或与值相同则退回裸值。
  // 用来判断某条事实是否已经进入上方「画像结构」。
  function factLabelOf(f: MemoryHitDetail): string {
    const k = displayKey(f.fact_key)
    const v = (f.content || '').trim()
    if (!k || k === v) return v
    return `${k}：${v}`
  }

  // 画像投影正文里的条目集合
  const profileItems = useMemo(() => {
    const set = new Set<string>()
    for (const sec of parseProfileSections(selected?.profile_text || '')) {
      for (const it of sec.items) set.add(it)
    }
    return set
  }, [selected])

  const isInProfile = (f: MemoryHitDetail) => profileItems.has(factLabelOf(f))

  // 已进入画像的条数：用于向用户解释"明细 N 条"与"上方画像 M 条"的差异来源。
  const inProfileCount = useMemo(
    () => factItems.filter((f) => profileItems.has(factLabelOf(f))).length,
    [factItems, profileItems]
  )

  // 单条事实行：值 + 栏目槽位 + 来源 + 置信度。
  function renderFactRow(f: MemoryHitDetail, extra?: ReactNode) {
    return (
      <div className="flex items-start justify-between gap-3 p-3">
        <div className="min-w-0">
          <div className="text-xs font-medium mb-0.5" style={{ color: 'hsl(var(--text-muted))' }}>
            {displayKey(f.fact_key) || '事实'}
            {f.source_text ? ` · 来源：${f.source_text}` : ''}
            {typeof f.confidence === 'number' ? ` · 置信度 ${f.confidence.toFixed(2)}` : ''}
          </div>
          <p className="text-sm break-words whitespace-pre-wrap" style={{ color: 'hsl(var(--text-secondary))' }}>
            {f.content}
          </p>
          {extra}
        </div>
        <div className="flex items-center gap-1.5 flex-shrink-0">
          <button
            onClick={() => editFact(f)}
            className="btn btn-outline text-xs px-2 py-1"
            aria-label="修正该条事实"
          >
            修正
          </button>
          <button
            onClick={() => deleteFact(f.id)}
            disabled={deletingId === f.id}
            className="btn btn-outline text-xs px-2 py-1"
            aria-label="撤回该条事实"
            style={{ color: 'hsl(var(--danger))' }}
          >
            {deletingId === f.id ? '撤回中...' : '撤回'}
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-6 p-6 aurora-bg">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-bold font-tracking text-gradient">人物画像</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            查看系统为每个人物自动沉淀的画像投影（人物事实账本）
          </p>
        </div>
        <button onClick={load} className="btn btn-outline" aria-label="刷新画像数据">
          <RefreshCw className="h-4 w-4" aria-hidden="true" />
          刷新
        </button>
      </div>

      {message && (
        <div className="card border-green-500/20 bg-green-500/8 p-4 text-sm text-green-700 flex items-center justify-between" role="alert">
          <span className="font-medium">{message}</span>
          <button onClick={() => setMessage('')} aria-label="关闭提示" className="p-1 rounded-lg hover:bg-green-500/10 transition-colors">
            &times;
          </button>
        </div>
      )}

      {/* 概览统计 */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4 stagger">
        <div className="card card-glow-blue card-hover rounded-xl p-5">
          <div className="flex items-center gap-3">
            <div className="h-12 w-12 rounded-xl bg-primary/10 border border-primary/20 flex items-center justify-center">
              <Users className="h-6 w-6 text-primary" />
            </div>
            <div>
              <p className="text-sm text-muted-foreground font-medium">人物总数</p>
              <p className="text-2xl font-bold font-tabular text-primary">{loading ? '…' : total}</p>
            </div>
          </div>
        </div>
        <div className="card card-glow-pink card-hover rounded-xl p-5">
          <div className="flex items-center gap-3">
            <div className="h-12 w-12 rounded-xl bg-accent/10 border border-accent/20 flex items-center justify-center">
              <Brain className="h-6 w-6 text-accent" />
            </div>
            <div>
              <p className="text-sm text-muted-foreground font-medium">画像记忆总数</p>
              <p className="text-2xl font-bold font-tabular text-accent">
                {loading ? '…' : totalMemories}
              </p>
            </div>
          </div>
        </div>
      </div>

      <div className="card rounded-xl border border-primary/10 bg-gradient-to-r from-primary/3 to-accent/3 p-5 shadow-sm">
        <div className="relative">
          <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4" style={{ color: 'hsl(var(--text-muted))' }} aria-hidden="true" />
          <input
            value={searchText}
            onChange={(e) => setSearchText(e.target.value)}
            placeholder="按称呼 / ID 搜索人物..."
            aria-label="搜索人物"
            className="input w-full pl-10 pr-3"
          />
        </div>
      </div>

      {loading ? (
        <div className="flex items-center justify-center py-20">
          <Loader2 className="h-7 w-7 animate-spin text-accent" aria-hidden="true" />
          <span className="ml-3 text-accent font-medium">正在加载...</span>
        </div>
      ) : filtered.length === 0 ? (
        <div className="card flex flex-col items-center justify-center py-24 gap-5 rounded-xl">
          <div className="h-24 w-24 rounded-2xl bg-gradient-to-br from-accent/20 via-primary/20 to-purple-500/20 border border-accent/20 flex items-center justify-center">
            <Users size={44} className="text-accent/80" aria-hidden="true" />
          </div>
          <div className="text-center">
            <p className="text-lg font-bold text-foreground mb-1">
              {profiles.length === 0 ? '暂无人物画像' : '没有匹配的人物'}
            </p>
            <p className="text-sm text-muted-foreground">
              {profiles.length === 0
                ? '对话越多，系统会自动为交流对象沉淀画像'
                : '换个关键词再试试'}
            </p>
          </div>
        </div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
          {filtered.map((p) => (
            <button
              key={p.person_id}
              onClick={() => openDetail(p)}
              className="card card-hover rounded-xl p-5 text-left transition-all"
              aria-label={`查看 ${p.name} 的画像`}
            >
              <div className="flex items-start justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0">
                  <div className="relative h-11 w-11 rounded-full bg-gradient-to-br from-primary/20 to-accent/20 border border-accent/20 flex items-center justify-center flex-shrink-0 overflow-hidden">
                    <UserIcon className="h-5 w-5 text-accent" />
                    {p.person_id && /^\d+$/.test(p.person_id) ? (
                      <img
                        src={`https://q1.qlogo.cn/g?b=qq&nk=${p.person_id}&s=640`}
                        alt=""
                        className="absolute inset-0 h-full w-full object-cover"
                        loading="lazy"
                        onError={(e) => { e.currentTarget.style.display = 'none' }}
                      />
                    ) : null}
                  </div>
                  <div className="min-w-0">
                    <p className="font-bold text-foreground truncate">{p.name}</p>
                    <p className="text-xs text-muted-foreground truncate">{p.person_id}</p>
                  </div>
                </div>
              </div>

              <div className="mt-4 flex items-center justify-between border-t border-accent/10 pt-3">
                <span className="text-xs text-muted-foreground font-medium">{p.fact_count ?? 0} 条事实</span>
                {(p.conflicts ?? 0) > 0 && (
                  <span
                    className="text-xs font-medium px-1.5 py-0.5 rounded"
                    style={{ color: 'hsl(var(--danger))', background: 'hsl(var(--danger) / 0.12)' }}
                  >
                    {p.conflicts} 处待裁定
                  </span>
                )}
              </div>
            </button>
          ))}
        </div>
      )}

      {/* 详情抽屉 */}
      {selected && (
        <Dialog
          open={!!selected}
          onOpenChange={(v) => { if (!v) setSelected(null) }}
          contentClassName="max-w-2xl"
          overlayClassName="animate-fade-in"
          overlayStyle={{ backgroundColor: 'rgba(0,0,0,0.5)', backdropFilter: 'blur(4px)' }}
          scrollable={false}
        >
          <div
            className="w-full max-h-[90vh] overflow-y-auto rounded-xl p-6"
            style={{
              background: 'hsl(var(--surface))',
              border: '1px solid hsl(var(--border))',
              boxShadow: '0 25px 50px -12px rgba(0,0,0,0.25)',
            }}
          >
            <div className="flex items-center justify-between mb-1">
              <button
                onClick={closeDetail}
                className="flex items-center gap-1.5 text-sm font-medium hover:opacity-80 transition-opacity"
                style={{ color: 'hsl(var(--text-muted))' }}
              >
                <ChevronLeft className="h-4 w-4" aria-hidden="true" />
                返回列表
              </button>
              <div className="flex items-center gap-2">
                {!editing && (
                  <>
                    <button
                      onClick={doConsolidate}
                      disabled={consolidating}
                      className="btn btn-outline text-xs"
                      aria-label="整理此人事实"
                    >
                      {consolidating
                        ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                        : <Sparkles className="h-3.5 w-3.5" aria-hidden="true" />}
                      整理
                    </button>
                    <a href={exportProfileUrl(selected.person_id)} className="btn btn-outline text-xs" aria-label="导出画像">
                      <Download className="h-3.5 w-3.5" aria-hidden="true" />
                      导出
                    </a>
                    <button onClick={() => beginEdit(selected)} className="btn btn-outline text-xs" aria-label="编辑画像">
                      <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                      编辑
                    </button>
                    <button
                      onClick={() => { setConfirmDelete(true) }}
                      className="btn text-xs"
                      style={{ background: 'hsl(var(--danger) / 0.15)', color: 'hsl(var(--danger))', border: '1px solid hsl(var(--danger) / 0.3)' }}
                      aria-label="删除画像"
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      删除
                    </button>
                  </>
                )}
              </div>
            </div>

            {detailError && (
              <div className="mt-2 rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-sm" style={{ color: 'hsl(var(--danger))' }} role="alert">
                {detailError}
              </div>
            )}

            {consolidateMsg && (
              <div className="mt-2 rounded-lg border border-accent/30 bg-accent/10 px-3 py-2 text-sm" style={{ color: 'hsl(var(--text-secondary))' }} role="status">
                {consolidateMsg}
              </div>
            )}

            {confirmDelete && (
              <div className="mt-2 rounded-xl border border-red-500/30 bg-red-500/10 p-4" role="alert">
                <p className="text-sm font-medium mb-3" style={{ color: 'hsl(var(--danger))' }}>
                  确认删除「{selected.name}」的画像？将撤回该人全部事实并清除画像投影（账本保留变更历史）。
                </p>
                <div className="flex gap-2">
                  <button
                    onClick={doDelete}
                    className="btn text-sm"
                    style={{ background: 'hsl(var(--danger))', color: '#fff' }}
                  >
                    <Trash2 className="h-4 w-4" aria-hidden="true" />
                    确认删除
                  </button>
                  <button onClick={() => setConfirmDelete(false)} className="btn btn-outline text-sm">取消</button>
                </div>
              </div>
            )}

            <div className="flex items-center gap-4 mt-2 pb-5 border-b border-accent/10">
              <div className="relative h-16 w-16 rounded-full bg-gradient-to-br from-primary/20 to-accent/20 border border-accent/20 flex items-center justify-center flex-shrink-0 overflow-hidden">
                <UserIcon className="h-8 w-8 text-accent" />
                {selected.person_id && /^\d+$/.test(selected.person_id) ? (
                  <img
                    src={`https://q1.qlogo.cn/g?b=qq&nk=${selected.person_id}&s=640`}
                    alt=""
                    className="absolute inset-0 h-full w-full object-cover"
                    loading="lazy"
                    onError={(e) => { e.currentTarget.style.display = 'none' }}
                  />
                ) : null}
              </div>
              <div className="min-w-0 flex-1">
                <h2 className="text-2xl font-bold" style={{ color: 'hsl(var(--text-primary))' }}>{selected.name}</h2>
                <p className="text-sm text-muted-foreground mt-0.5">人物ID：{selected.person_id}</p>
              </div>
            </div>

            {!editing && selected.profile_text && (
              <div className="mt-5">
                <div className="flex items-center justify-between mb-3">
                  <span className="text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>
                    画像结构
                  </span>
                  <button onClick={() => beginEdit(selected)} className="btn btn-outline text-xs px-2 py-1" aria-label="编辑画像">
                    <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                    编辑
                  </button>
                </div>
                {(() => {
                  const sections = parseProfileSections(selected.profile_text || '')
                  if (sections.length === 0) {
                    return (
                      <div className="rounded-xl border border-accent/10 p-4">
                        <p className="text-sm whitespace-pre-wrap break-words leading-relaxed" style={{ color: 'hsl(var(--text-secondary))' }}>
                          {selected.profile_text}
                        </p>
                      </div>
                    )
                  }
                  return (
                    <div className="space-y-3">
                      {sections.map((sec) => (
                        <div key={sec.title} className="rounded-xl border border-accent/10 p-4">
                          <div className="flex items-center gap-2 mb-2">
                            <span className="h-1.5 w-1.5 rounded-full" style={{ background: 'hsl(var(--accent))' }} aria-hidden="true" />
                            <span className="text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>{sec.title}</span>
                          </div>
                          <ul className="space-y-1.5">
                            {sec.items.map((it, i) => (
                              <li key={i} className="text-sm leading-relaxed whitespace-pre-wrap break-words" style={{ color: 'hsl(var(--text-secondary))' }}>
                                {it}
                              </li>
                            ))}
                          </ul>
                        </div>
                      ))}
                    </div>
              )
            })()}
          </div>
        )}

            {/* 待裁定冲突：同一槽位的互斥候选，选定后其余标记为已被取代 */}
            {!editing && conflictGroups.length > 0 && (
              <div className="mt-5">
                <div className="flex items-center gap-2 mb-3">
                  <AlertTriangle className="h-4 w-4" style={{ color: 'hsl(var(--danger))' }} aria-hidden="true" />
                  <span className="text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>
                    待裁定冲突（{conflictGroups.length} 处）
                  </span>
                </div>
                <div className="space-y-3">
                  {conflictGroups.map((g) => (
                    <div key={g.key} className="rounded-xl border border-red-500/25 bg-red-500/5 p-3">
                      <div className="text-xs font-medium mb-2" style={{ color: 'hsl(var(--text-muted))' }}>
                        同一槽位「{displayKey(g.items[0].fact_key) || '事实'}」有 {g.items.length} 个候选说法
                      </div>
                      <div className="space-y-2">
                        {g.items.map((f) => (
                          <div
                            key={f.id}
                            className="flex items-start justify-between gap-3 rounded-lg p-2.5"
                            style={{ background: 'hsl(var(--surface))' }}
                          >
                            <div className="min-w-0">
                              <p className="text-sm break-words whitespace-pre-wrap" style={{ color: 'hsl(var(--text-secondary))' }}>
                                {f.content}
                              </p>
                              <div className="mt-1 text-xs" style={{ color: 'hsl(var(--text-muted))' }}>
                                {f.section || '稳定了解'}
                                {f.source_text ? ` · 来源：${f.source_text}` : ''}
                                {typeof f.confidence === 'number' ? ` · 置信度 ${f.confidence.toFixed(2)}` : ''}
                                {f.status === 'conflicted' ? ' · 待裁定' : ' · 当前采用'}
                              </div>
                            </div>
                            <div className="flex items-center gap-1.5 flex-shrink-0">
                              <button
                                onClick={() => resolveFact(f.id)}
                                disabled={resolvingId === f.id}
                                className="btn text-xs px-2 py-1"
                                aria-label="保留这条"
                              >
                                <Check className="h-3.5 w-3.5" aria-hidden="true" />
                                {resolvingId === f.id ? '处理中...' : '保留这条'}
                              </button>
                              <button
                                onClick={() => deleteFact(f.id)}
                                disabled={deletingId === f.id}
                                className="btn btn-outline text-xs px-2 py-1"
                                aria-label="撤回该条候选"
                                style={{ color: 'hsl(var(--danger))' }}
                              >
                                {deletingId === f.id ? '撤回中...' : '撤回'}
                              </button>
                            </div>
                          </div>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* 画像事实明细：按栏目分组展示，每条独立可撤回 */}
            {!editing && sections.length > 0 && (
              <div className="mt-5">
                <div className="flex items-center justify-between mb-3">
                  <span className="text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>
                    画像事实明细
                  </span>
                  <div className="flex items-center gap-3">
                    <label className="flex items-center gap-1.5 text-xs text-muted-foreground cursor-pointer">
                      <input
                        type="checkbox"
                        checked={onlyInProfile}
                        onChange={(e) => setOnlyInProfile(e.target.checked)}
                      />
                      只看进入画像
                    </label>
                    <span className="text-xs text-muted-foreground">
                      {factItems.length} 条，其中 {inProfileCount} 条已进入上方画像 · 每条可修正/撤回
                    </span>
                  </div>
                </div>
                <div className="space-y-3">
                  {sections.map((sec) => {
                    const inSec = sec.items.filter((f) => profileItems.has(factLabelOf(f))).length
                    const visibleItems = onlyInProfile
                      ? sec.items.filter((f) => profileItems.has(factLabelOf(f)))
                      : sec.items
                    if (visibleItems.length === 0) return null
                    return (
                    <div key={sec.key} className="rounded-xl border border-accent/10 overflow-hidden">
                      <div className="flex items-center gap-2 px-3 py-2" style={{ background: 'hsl(var(--surface))' }}>
                        <span className="h-1.5 w-1.5 rounded-full" style={{ background: 'hsl(var(--accent))' }} aria-hidden="true" />
                        <span className="text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>{sec.title}</span>
                        <span className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>
                          {visibleItems.length} 条{inSec < sec.items.length ? ` · 入画像 ${inSec} 条` : ''}
                        </span>
                      </div>
                      <div className="divide-y divide-accent/10">
                        {visibleItems.map((f) => {
                          const inProfile = profileItems.has(factLabelOf(f))
                          return (
                            <div key={f.id} className={inProfile ? '' : 'opacity-60'}>
                              {renderFactRow(f, !inProfile && (
                                <span
                                  className="inline-block mt-1.5 text-[11px] px-1.5 py-0.5 rounded"
                                  style={{ background: 'hsl(var(--surface))', color: 'hsl(var(--text-muted))' }}
                                >
                                  未进入画像 · 受分栏条数上限约束
                                </span>
                              ))}
                            </div>
                          )
                        })}
                      </div>
                    </div>
                    )
                  })}
                </div>
                <p className="mt-2 text-xs text-muted-foreground">
                  修正会把这目标为人工确认；撤回会把它移到“已关闭”，不再进入画像和召回，账本仍保留历史。
                  已关闭的条目可以在「记忆」页的状态筛选里查看。
                </p>
              </div>
            )}

            {/* 历史回退条目：未经账本沉淀的旧记忆，仅可撤回 */}
            {!editing && legacyItems.length > 0 && (
              <div className="mt-5">
                <div className="flex items-center justify-between mb-3">
                  <span className="text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>历史记忆条目</span>
                  <span className="text-xs text-muted-foreground">{legacyItems.length} 条</span>
                </div>
                <div className="rounded-xl border border-accent/10 divide-y divide-accent/10 overflow-hidden">
                  {legacyItems.map((m) => <div key={m.id}>{renderFactRow(m)}</div>)}
                </div>
              </div>
            )}

            <div className="mt-5">
              {editing && draft && (
                <div className="mt-4">
                  <label className="mb-2 block text-sm font-bold" style={{ color: 'hsl(var(--text-primary))' }}>
                    画像正文（可编辑）
                  </label>
                  <textarea
                    value={draft.profile_text ?? ''}
                    onChange={(e) => setDraft({ ...draft, profile_text: e.target.value })}
                    aria-label="画像正文"
                    rows={10}
                    className="input w-full resize-y font-mono text-xs leading-relaxed"
                    placeholder="# 人物画像&#10;&#10;## 身份设定&#10;- ..."
                  />
                  <p className="mt-1.5 text-xs text-muted-foreground">
                    保存后手动编辑的内容不会被自动投影覆盖；如需恢复自动投影，删除该画像后再由记忆重新生成。
                  </p>
                </div>
              )}
            </div>

            {editing && (
              <div className="mt-6 flex items-center justify-end gap-2 border-t border-accent/10 pt-4">
                <button onClick={cancelEdit} className="btn btn-outline" aria-label="取消编辑">
                  <X className="h-4 w-4" aria-hidden="true" />
                  取消
                </button>
                <button onClick={saveEdit} disabled={saving} className="btn" aria-label="保存画像">
                  <Save className="h-4 w-4" aria-hidden="true" />
                  {saving ? '保存中...' : '保存'}
                </button>
              </div>
            )}
          </div>
        </Dialog>
      )}
    </div>
  )
}