import { useState, useEffect, useCallback } from 'react'
import { BookOpen, TrendingUp, Clock, RefreshCw, Loader2, Search, X, Trash2, Pencil, AlertTriangle } from 'lucide-react'
import { fetchJargonList, fetchJargonStats, deleteJargon, updateJargon } from '../lib/api'
import type { JargonEntry } from '../types/api'
import { Dialog } from '../components/ui/dialog'

export function Jargon() {
  const [entries, setEntries] = useState<JargonEntry[]>([])
  const [stats, setStats] = useState<{ total: number; recent_7d?: number }>({ total: 0 })
  const [loading, setLoading] = useState(true)
  const [search, setSearch] = useState('')
  const [editingEntry, setEditingEntry] = useState<JargonEntry | null>(null)
  const [editMeaning, setEditMeaning] = useState('')
  const [editFrequency, setEditFrequency] = useState(0)
  const [saving, setSaving] = useState(false)
  const [deleteTarget, setDeleteTarget] = useState<{ id: number; word: string } | null>(null)
  const [deleting, setDeleting] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [listData, statsData] = await Promise.all([fetchJargonList(500), fetchJargonStats()])
      if (listData.success) setEntries(listData.entries || [])
      if (statsData.success) setStats(statsData.stats || { total: 0 })
    } catch {} finally { setLoading(false) }
  }, [])

  useEffect(() => { load() }, [load])

  const handleDelete = async () => {
    if (!deleteTarget) return
    setDeleting(true)
    try {
      const res = await deleteJargon(deleteTarget.id)
      if (res.success) {
        setEntries(prev => prev.filter(e => e.id !== deleteTarget.id))
        setStats(prev => ({ ...prev, total: Math.max(0, prev.total - 1) }))
        setDeleteTarget(null)
      }
    } catch { /* 静默失败 */ } finally { setDeleting(false) }
  }

  const openEdit = (entry: JargonEntry) => {
    setEditingEntry(entry)
    setEditMeaning(entry.meaning)
    setEditFrequency(entry.frequency)
  }

  const handleSave = async () => {
    if (!editingEntry) return
    setSaving(true)
    try {
      const res = await updateJargon(editingEntry.id, editMeaning, editFrequency)
      if (res.success) {
        setEntries(prev => prev.map(e => e.id === editingEntry.id ? { ...e, meaning: editMeaning, frequency: editFrequency, updated_at: new Date().toISOString() } : e))
        setEditingEntry(null)
      }
    } catch { /* 静默失败 */ } finally { setSaving(false) }
  }

  const filtered = search
    ? entries.filter(e => e.word.includes(search) || e.meaning.includes(search))
    : entries

  const sorted = [...filtered].sort((a, b) => b.frequency - a.frequency)

  return (
    <div className="space-y-4">
      {/* 页头 */}
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-bold tracking-tight">黑话/新词词典</h1>
          <p className="text-sm text-muted-foreground mt-1">
            自动从群聊中学习新词汇，记录释义与使用频次
          </p>
        </div>
        <button onClick={load} className="btn btn-outline text-xs flex items-center gap-1">
          <RefreshCw className="h-3.5 w-3.5" />刷新
        </button>
      </div>

      {/* 统计卡片 */}
      <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
        <div className="rounded-xl card p-4 flex items-center gap-3">
          <div className="h-10 w-10 rounded-lg flex items-center justify-center" style={{ background: 'hsl(var(--accent) / 0.1)' }}>
            <BookOpen className="h-5 w-5" style={{ color: 'hsl(var(--accent))' }} />
          </div>
          <div>
            <p className="text-2xl font-bold">{stats.total}</p>
            <p className="text-xs text-muted-foreground">已收录词汇</p>
          </div>
        </div>
        <div className="rounded-xl card p-4 flex items-center gap-3">
          <div className="h-10 w-10 rounded-lg flex items-center justify-center" style={{ background: 'hsl(var(--primary) / 0.1)' }}>
            <TrendingUp className="h-5 w-5" style={{ color: 'hsl(var(--primary))' }} />
          </div>
          <div>
            <p className="text-2xl font-bold">{stats.recent_7d ?? '-'}</p>
            <p className="text-xs text-muted-foreground">近7日新增</p>
          </div>
        </div>
        <div className="rounded-xl card p-4 flex items-center gap-3">
          <div className="h-10 w-10 rounded-lg flex items-center justify-center" style={{ background: 'hsl(var(--success) / 0.1)' }}>
            <Clock className="h-5 w-5" style={{ color: 'hsl(var(--success))' }} />
          </div>
          <div>
            <p className="text-2xl font-bold">{sorted.filter(e => e.frequency >= 5).length}</p>
            <p className="text-xs text-muted-foreground">高频词汇 (≥5次)</p>
          </div>
        </div>
      </div>

      {/* 搜索栏 */}
      <div className="relative">
        <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" />
        <input
          value={search}
          onChange={e => setSearch(e.target.value)}
          placeholder="搜索词汇或释义..."
          className="input text-sm pl-9 pr-8 w-full"
        />
        {search && (
          <button onClick={() => setSearch('')} className="absolute right-3 top-1/2 -translate-y-1/2">
            <X className="h-3.5 w-3.5 text-muted-foreground" />
          </button>
        )}
      </div>

      {/* 词汇表格 */}
      <div className="rounded-2xl card card-glow overflow-hidden">
        {loading ? (
          <div className="flex items-center justify-center py-20">
            <Loader2 className="h-6 w-6 animate-spin" style={{ color: 'hsl(var(--primary))' }} />
            <span className="ml-2 text-muted-foreground">加载中...</span>
          </div>
        ) : sorted.length === 0 ? (
          <div className="flex flex-col items-center justify-center py-20 text-muted-foreground gap-3">
            <BookOpen className="h-10 w-10 opacity-30" />
            <p className="text-sm">{search ? '没有匹配的词汇' : '暂无学习到的黑话/新词'}</p>
            <p className="text-xs opacity-60">等待 Bot 在群聊中自动发现新词汇...</p>
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b" style={{ borderColor: 'hsl(var(--border) / 0.3)' }}>
                  <th className="text-left py-3 px-4 font-medium text-muted-foreground whitespace-nowrap">词汇</th>
                  <th className="text-left py-3 px-4 font-medium text-muted-foreground hidden sm:table-cell">释义</th>
                  <th className="text-center py-3 px-4 font-medium text-muted-foreground whitespace-nowrap">频次</th>
                  <th className="text-left py-3 px-4 font-medium text-muted-foreground hidden md:table-cell whitespace-nowrap">来源</th>
                  <th className="text-right py-3 px-4 font-medium text-muted-foreground hidden lg:table-cell whitespace-nowrap">最近更新</th>
                  <th className="text-center py-3 px-4 font-medium text-muted-foreground whitespace-nowrap">操作</th>
                </tr>
              </thead>
              <tbody>
                {sorted.map(entry => (
                  <tr
                    key={entry.id}
                    className="border-b transition-colors hover:brightness-105"
                    style={{ borderColor: 'hsl(var(--border) / 0.1)' }}
                  >
                    <td className="py-3 px-4">
                      <span className="font-semibold break-all" style={{ color: 'hsl(var(--accent))' }}>
                        {entry.word}
                      </span>
                      <p className="text-xs text-muted-foreground mt-0.5 sm:hidden break-words">{entry.meaning || '暂无释义'}</p>
                    </td>
                    <td className="py-3 px-4 text-muted-foreground hidden sm:table-cell break-words max-w-[280px]">
                      {entry.meaning || '暂无释义'}
                    </td>
                    <td className="py-3 px-4 text-center whitespace-nowrap">
                      <span
                        className="inline-flex items-center gap-1 font-medium"
                        style={{ color: entry.frequency >= 5 ? '#4ade80' : entry.frequency >= 3 ? '#facc15' : 'hsl(var(--text-muted))' }}
                      >
                        <TrendingUp className="h-3.5 w-3.5" />
                        {entry.frequency}
                      </span>
                    </td>
                    <td className="py-3 px-4 text-muted-foreground text-xs hidden md:table-cell">
                      {entry.source || '-'}
                    </td>
                    <td className="py-3 px-4 text-right text-muted-foreground text-xs hidden lg:table-cell whitespace-nowrap">
                      {entry.updated_at || entry.created_at || '-'}
                    </td>
                    <td className="py-3 px-4 text-center whitespace-nowrap">
                      <div className="inline-flex items-center justify-center gap-1">
                        <button
                          onClick={() => openEdit(entry)}
                          className="inline-flex items-center justify-center h-8 w-8 rounded-lg hover:bg-[hsl(var(--accent)/0.1)] transition-colors"
                          title="编辑"
                        >
                          <Pencil className="h-4 w-4" style={{ color: 'hsl(var(--accent))' }} />
                        </button>
                        <button
                          onClick={() => setDeleteTarget({ id: entry.id, word: entry.word })}
                          className="inline-flex items-center justify-center h-8 w-8 rounded-lg hover:bg-[hsl(0_84%_60%/0.1)] transition-colors"
                          title="删除"
                        >
                          <Trash2 className="h-4 w-4" style={{ color: 'hsl(0 84% 60%)' }} />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* 编辑弹窗 */}
      {editingEntry && (
        <Dialog
          open={!!editingEntry}
          onOpenChange={(v) => { if (!v && !saving) setEditingEntry(null) }}
          contentClassName="max-w-lg"
          overlayClassName="bg-black/40 backdrop-blur-sm animate-fade-in"
          scrollable={false}
        >
          <div className="w-full card rounded-2xl p-0 shadow-2xl overflow-hidden animate-in zoom-in-95">
            {/* 顶部标题栏 */}
            <div className="flex items-center justify-between px-6 py-4" style={{ borderBottom: '1px solid hsl(var(--border) / 0.5)' }}>
              <div>
                <h2 className="text-base font-bold text-foreground">编辑黑话</h2>
                <p className="text-xs text-muted-foreground mt-0.5">修改词汇释义与使用频次</p>
              </div>
              <button
                onClick={() => setEditingEntry(null)}
                className="rounded-full p-1.5 hover:bg-muted/60 transition-colors"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            {/* 表单内容 */}
            <div className="px-6 py-5 space-y-5">
              {/* 词汇（只读） */}
              <div>
                <label className="mb-1.5 block text-xs font-semibold text-foreground uppercase tracking-wider">词汇</label>
                <div
                  className="w-full rounded-xl px-4 py-3 text-sm text-foreground cursor-default select-none break-all"
                  style={{ background: 'hsl(var(--muted) / 0.3)', border: '1px solid hsl(var(--border) / 0.4)' }}
                >
                  {editingEntry.word}
                </div>
              </div>

              {/* 释义 */}
              <div>
                <label className="mb-1.5 block text-xs font-semibold text-foreground uppercase tracking-wider">释义</label>
                <textarea
                  value={editMeaning}
                  onChange={e => setEditMeaning(e.target.value)}
                  rows={4}
                  className="w-full rounded-xl px-4 py-3 text-sm resize-none bg-transparent transition-colors focus:outline-none focus:ring-2"
                  style={{
                    border: '1px solid hsl(var(--border) / 0.5)',
                    '--tw-ring-color': 'hsl(var(--accent) / 0.3)',
                  } as React.CSSProperties}
                  placeholder="请输入新的释义..."
                />
              </div>

              {/* 频次 */}
              <div>
                <label className="mb-1.5 block text-xs font-semibold text-foreground uppercase tracking-wider">使用频次</label>
                <input
                  type="number"
                  value={editFrequency}
                  onChange={e => setEditFrequency(parseInt(e.target.value) || 0)}
                  min={0}
                  className="w-28 rounded-xl px-4 py-2.5 text-sm bg-transparent transition-colors focus:outline-none focus:ring-2"
                  style={{
                    border: '1px solid hsl(var(--border) / 0.5)',
                    '--tw-ring-color': 'hsl(var(--accent) / 0.3)',
                  } as React.CSSProperties}
                />
              </div>
            </div>

            {/* 底部操作栏 */}
            <div className="flex items-center justify-end gap-3 px-6 py-4" style={{ borderTop: '1px solid hsl(var(--border) / 0.5)' }}>
              <button
                onClick={() => setEditingEntry(null)}
                className="btn text-sm px-5 py-2 rounded-xl"
                style={{ background: 'hsl(var(--muted))', color: 'hsl(var(--text-muted))' }}
                disabled={saving}
              >
                取消
              </button>
              <button
                onClick={handleSave}
                className="btn text-sm px-5 py-2 rounded-xl font-semibold flex items-center gap-1.5"
                style={{ background: 'hsl(var(--primary))', color: '#fff' }}
                disabled={saving}
              >
                {saving ? (
                  <>
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    保存中...
                  </>
                ) : (
                  '保存'
                )}
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {/* 删除确认弹窗 */}
      {deleteTarget && (
        <Dialog
          open={!!deleteTarget}
          onOpenChange={(v) => { if (!v && !deleting) setDeleteTarget(null) }}
          contentClassName="max-w-sm"
          overlayClassName="bg-black/40 backdrop-blur-sm animate-fade-in"
          scrollable={false}
        >
          <div className="w-full card rounded-2xl p-0 shadow-2xl overflow-hidden animate-in zoom-in-95">
            <div className="px-6 py-8 text-center">
              <div className="mx-auto mb-4 h-14 w-14 rounded-full flex items-center justify-center" style={{ background: 'hsl(0 84% 60% / 0.12)' }}>
                <AlertTriangle className="h-7 w-7" style={{ color: 'hsl(0 84% 60%)' }} />
              </div>
              <h3 className="text-base font-bold text-foreground mb-2">确认删除</h3>
              <p className="text-sm text-muted-foreground leading-relaxed">
                确定要删除黑话 <strong className="text-foreground">{deleteTarget.word}</strong> 吗？此操作不可撤销。
              </p>
            </div>
            <div className="flex items-center justify-center gap-3 px-6 pb-6">
              <button
                onClick={() => setDeleteTarget(null)}
                className="btn text-sm px-5 py-2.5 rounded-xl flex-1"
                style={{ background: 'hsl(var(--muted))', color: 'hsl(var(--text-muted))' }}
                disabled={deleting}
              >
                取消
              </button>
              <button
                onClick={handleDelete}
                className="btn text-sm px-5 py-2.5 rounded-xl flex-1 flex items-center justify-center gap-1.5 font-semibold"
                style={{ background: 'hsl(0 84% 60%)', color: '#fff' }}
                disabled={deleting}
              >
                {deleting ? (
                  <>
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    删除中...
                  </>
                ) : (
                  '确认删除'
                )}
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </div>
  )
}