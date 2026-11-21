import { useState, useEffect, useRef } from 'react'
import {
  Trash2,
  RefreshCw,
  Loader2,
  Image,
  Search,
  Eye,
  Hash,
  Tag,
  BarChart3,
  CircleDot,
  FolderOpen,
  Plus,
  X,
} from 'lucide-react'
import {
  fetchEmojiList,
  deleteEmoji,
  batchDeleteEmojis,
  cleanupEmojis,
  addEmojis,
} from '../lib/api'
import type { EmojiItem, EmojiAddItem } from '../lib/api'
import { Card, CardContent } from '../components/ui/card'
import { Button } from '../components/ui/button'
import { Badge } from '../components/ui/badge'
import { Input } from '../components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogClose,
} from '../components/ui/dialog'

export function Emoji() {
  const [emojis, setEmojis] = useState<EmojiItem[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [message, setMessage] = useState('')
  const [messageType, setMessageType] = useState<'success' | 'error'>('success')
  const [deleting, setDeleting] = useState<string | null>(null)
  const [cleaning, setCleaning] = useState(false)
  const [searchTerm, setSearchTerm] = useState('')
  const [selectedEmoji, setSelectedEmoji] = useState<EmojiItem | null>(null)
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [addOpen, setAddOpen] = useState(false)
  const [addBusy, setAddBusy] = useState(false)
  const [addPreviews, setAddPreviews] = useState<string[]>([])
  const [addResults, setAddResults] = useState<EmojiAddItem[]>([])
  const [dragActive, setDragActive] = useState(false)
  const fileInputRef = useRef<HTMLInputElement>(null)

  useEffect(() => { loadEmojis() }, [])

  async function loadEmojis() {
    try {
      setLoading(true)
      const data = await fetchEmojiList()
      setEmojis(data.emojis || [])
      setTotal(data.count || 0)
      setSelected(new Set())
    } catch {
      showMessage('加载表情包列表失败', 'error')
    } finally {
      setLoading(false)
    }
  }

  async function handleDelete(hash: string) {
    if (!confirm('确定要删除这个表情包吗？会同时清理存储文件和数据库记录。')) return
    try {
      setDeleting(hash)
      await deleteEmoji(hash)
      // 乐观更新：直接从本地状态移除，不重新加载整个列表
      // 这样删除后卡片就地消失、后面卡片自动补位，不会跳到页面顶部
      setEmojis(prev => prev.filter(e => e.hash !== hash))
      setTotal(prev => prev - 1)
      showMessage('已删除表情包并清理存储文件', 'success')
    } catch {
      showMessage('删除失败', 'error')
    } finally {
      setDeleting(null)
    }
  }

  async function handleBatchDelete() {
    if (selected.size === 0) return
    if (!confirm(`确定要删除选中的 ${selected.size} 个表情包吗？会同时清理存储文件和数据库记录。`)) return
    try {
      setCleaning(true)
      await batchDeleteEmojis(Array.from(selected))
      setEmojis(prev => prev.filter(e => !selected.has(e.hash)))
      setTotal(prev => prev - selected.size)
      showMessage(`已删除 ${selected.size} 个表情包并清理存储文件`, 'success')
      setSelected(new Set())
    } catch {
      showMessage('批量删除失败', 'error')
    } finally {
      setCleaning(false)
    }
  }

  function toggleSelect(hash: string) {
    setSelected(prev => {
      const next = new Set(prev)
      if (next.has(hash)) next.delete(hash)
      else next.add(hash)
      return next
    })
  }

  function toggleSelectAll() {
    const visible = filtered.map(e => e.hash)
    setSelected(prev => {
      const next = new Set(prev)
      const allSelected = visible.length > 0 && visible.every(h => next.has(h))
      visible.forEach(h => {
        if (allSelected) next.delete(h)
        else next.add(h)
      })
      return next
    })
  }

  async function handleCleanup() {
    if (!confirm('确定要运行清理吗？会检查文件完整性、清理孤儿文件和淘汰过期表情包。')) return
    try {
      setCleaning(true)
      const data = await cleanupEmojis()
      showMessage(`清理完成，移除了 ${data.removed} 个表情包`, 'success')
      loadEmojis()
    } catch {
      showMessage('清理失败', 'error')
    } finally {
      setCleaning(false)
    }
  }

  function showMessage(msg: string, type: 'success' | 'error') {
    setMessage(msg)
    setMessageType(type)
    setTimeout(() => setMessage(''), 3000)
  }

  function addFilesToList(files: FileList | null) {
    if (!files || files.length === 0) return
    Array.from(files).forEach(file => {
      if (!file.type.startsWith('image/')) return
      const reader = new FileReader()
      reader.onload = () => {
        setAddPreviews(prev => [...prev, reader.result as string])
      }
      reader.readAsDataURL(file)
    })
  }

  function handleAddFiles(e: React.ChangeEvent<HTMLInputElement>) {
    addFilesToList(e.target.files)
    // 重置 input 值，允许重复选择同一文件
    e.target.value = ''
  }

  function handleDropFiles(e: React.DragEvent) {
    e.preventDefault()
    setDragActive(false)
    addFilesToList(e.dataTransfer.files)
  }

  function removeAddPreview(index: number) {
    setAddPreviews(prev => prev.filter((_, i) => i !== index))
  }

  async function handleAddEmojis() {
    if (addPreviews.length === 0 || addBusy) return
    setAddBusy(true)
    setAddResults([])
    try {
      const data = await addEmojis(addPreviews)
      setAddResults(data.added || [])
      if (data.count > 0) {
        showMessage(`成功入库 ${data.count} 个表情包`, 'success')
        await loadEmojis()
      } else {
        showMessage('入库失败，请查看下方明细', 'error')
      }
    } catch {
      showMessage('增加表情包失败', 'error')
    } finally {
      setAddBusy(false)
    }
  }

  function closeAddDialog() {
    if (addBusy) return
    setAddOpen(false)
    setAddPreviews([])
    setAddResults([])
  }

  const filtered = emojis.filter(e => {
    if (searchTerm) {
      const term = searchTerm.toLowerCase()
      return e.hash.toLowerCase().includes(term) || e.emotions.some(em => em.toLowerCase().includes(term))
    }
    return true
  })

  const registeredCount = emojis.filter(e => e.is_registered).length
  const allVisibleSelected = filtered.length > 0 && filtered.every(e => selected.has(e.hash))

  return (
    <div className="p-6 max-w-7xl mx-auto space-y-6">
      {/* 页头 */}
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-bold" style={{ color: 'hsl(var(--text-primary))' }}>表情包管理</h1>
          <p className="text-sm mt-1" style={{ color: 'hsl(var(--text-muted))' }}>
            共 {total} 个（已入库 {registeredCount} 个）
          </p>
        </div>
        <div className="flex items-center gap-3">
          <Button
            variant="outline"
            onClick={handleCleanup}
            disabled={cleaning}
          >
            {cleaning ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
            {cleaning ? '清理中...' : '一键清理'}
          </Button>
          <Button
            onClick={() => { setAddOpen(true); setAddResults([]) }}
          >
            <Plus className="h-4 w-4" />
            增加表情包
          </Button>
          <Button
            onClick={loadEmojis}
            disabled={loading}
          >
            {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
            刷新
          </Button>
        </div>
      </div>

      {/* 消息提示 */}
      {message && (
        <div
          className="px-4 py-2 rounded-lg text-sm font-medium"
          style={{
            background: messageType === 'success' ? 'hsl(var(--success) / 0.1)' : 'hsl(var(--destructive) / 0.1)',
            color: messageType === 'success' ? 'hsl(var(--success))' : 'hsl(var(--destructive))',
          }}
        >
          {message}
        </div>
      )}

      {/* 搜索 */}
      <div className="flex items-center gap-4 flex-wrap">
        <div className="relative flex-1 min-w-[200px] max-w-sm">
          <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4" style={{ color: 'hsl(var(--text-muted))' }} />
          <Input
            type="text"
            placeholder="搜索标签..."
            value={searchTerm}
            onChange={e => setSearchTerm(e.target.value)}
            className="pl-10"
          />
        </div>
      </div>

      {/* 表情包卡片网格 */}
      {loading ? (
        <div className="flex items-center justify-center py-20">
          <Loader2 className="h-8 w-8 animate-spin" style={{ color: 'hsl(var(--primary))' }} />
        </div>
      ) : filtered.length === 0 ? (
        <div className="flex flex-col items-center justify-center py-20" style={{ color: 'hsl(var(--text-muted))' }}>
          <Image className="h-12 w-12 mb-3 opacity-30" />
          <p className="text-sm">暂无表情包</p>
        </div>
      ) : (
        <div className="space-y-3">
          {/* 全选栏 */}
          <div className="flex items-center justify-between">
            <button
              onClick={toggleSelectAll}
              className="inline-flex items-center gap-2 text-xs font-medium"
              style={{ color: 'hsl(var(--text-secondary))' }}
            >
              <span
                className="flex items-center justify-center w-4 h-4 rounded border transition-colors"
                style={{
                  borderColor: allVisibleSelected ? 'hsl(var(--primary))' : 'hsl(var(--border))',
                  background: allVisibleSelected ? 'hsl(var(--primary))' : 'transparent',
                  color: 'white',
                }}
              >
                {allVisibleSelected && '✓'}
              </span>
              全选当前列表
            </button>
            {selected.size > 0 && (
              <div className="flex items-center gap-3">
                <span className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>
                  已选 {selected.size} 个
                </span>
                <Button
                  variant="destructive"
                  size="sm"
                  onClick={handleBatchDelete}
                  disabled={cleaning}
                >
                  {cleaning ? <Loader2 className="h-4 w-4 animate-spin" /> : <Trash2 className="h-4 w-4" />}
                  删除选中
                </Button>
              </div>
            )}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5 gap-4 stagger">
          {filtered.map(emoji => (
            <Card key={emoji.hash} className="card-hover flex flex-col overflow-hidden">
              {/* 缩略图 */}
              <div
                className="relative w-full aspect-square flex items-center justify-center overflow-hidden"
                style={{ background: 'hsl(var(--surface-hover))' }}
              >
                <img
                  src={`/api/emoji/file?hash=${encodeURIComponent(emoji.hash)}`}
                  alt={emoji.file_name}
                  className="w-full h-full object-cover"
                  loading="lazy"
                  onError={(e) => {
                    const target = e.currentTarget
                    target.style.display = 'none'
                    const placeholder = target.nextElementSibling as HTMLElement
                    if (placeholder) placeholder.style.display = 'flex'
                  }}
                />
                <Image
                  className="h-10 w-10"
                  style={{ color: 'hsl(var(--text-muted))', display: 'none' }}
                />
                {/* 多选勾选 */}
                <button
                  onClick={() => toggleSelect(emoji.hash)}
                  className="absolute top-2 left-2 flex items-center justify-center w-5 h-5 rounded border transition-colors"
                  style={{
                    borderColor: selected.has(emoji.hash) ? 'hsl(var(--primary))' : 'rgba(255,255,255,0.8)',
                    background: selected.has(emoji.hash) ? 'hsl(var(--primary))' : 'rgba(0,0,0,0.3)',
                    color: 'white',
                    boxShadow: '0 1px 3px rgba(0,0,0,0.3)',
                  }}
                  title={selected.has(emoji.hash) ? '取消选择' : '选择'}
                >
                  {selected.has(emoji.hash) && '✓'}
                </button>
              </div>

              {/* 卡片内容 */}
              <CardContent className="flex flex-col gap-2 flex-1">
                {/* 文件名 */}
                <p
                  className="text-xs font-mono truncate"
                  style={{ color: 'hsl(var(--text-secondary))' }}
                  title={emoji.file_name}
                >
                  {emoji.file_name}
                </p>

                {/* 情感标签 */}
                <div className="flex flex-wrap gap-1 min-h-[20px]">
                  {emoji.emotions.length > 0 ? (
                    emoji.emotions.slice(0, 3).map(tag => (
                      <Badge key={tag} variant="primary">{tag}</Badge>
                    ))
                  ) : (
                    <span className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>未标记</span>
                  )}
                  {emoji.emotions.length > 3 && (
                    <span className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>
                      +{emoji.emotions.length - 3}
                    </span>
                  )}
                </div>

                {/* 底部操作栏 */}
                <div className="flex items-center justify-between mt-auto pt-2 border-t border-[hsl(var(--border)/0.3)]">
                  <span
                    className="inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium"
                    style={{
                      background: 'hsl(var(--success) / 0.1)',
                      color: 'hsl(var(--success))',
                    }}
                  >
                    已入库
                  </span>
                  <div className="flex items-center gap-1">
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => setSelectedEmoji(emoji)}
                      title="查看详细"
                      style={{ color: 'hsl(var(--text-secondary))' }}
                    >
                      <Eye className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => handleDelete(emoji.hash)}
                      disabled={deleting === emoji.hash}
                      title="删除"
                      style={{ color: 'hsl(var(--destructive))' }}
                    >
                      {deleting === emoji.hash ? (
                        <Loader2 className="h-4 w-4 animate-spin" />
                      ) : (
                        <Trash2 className="h-4 w-4" />
                      )}
                    </Button>
                  </div>
                </div>
              </CardContent>
            </Card>
          ))}
          </div>
        </div>
      )}

      {/* 详情弹窗 */}
      <Dialog open={!!selectedEmoji} onOpenChange={() => setSelectedEmoji(null)}>
        {selectedEmoji && (
          <DialogContent>
            <DialogHeader>
              <div className="flex items-center justify-between">
                <DialogTitle>表情包详情</DialogTitle>
                <DialogClose onClick={() => setSelectedEmoji(null)} />
              </div>
            </DialogHeader>
            <div className="px-5 py-4 space-y-4">
              {/* 大图预览 */}
              <div
                className="w-full aspect-video rounded-lg flex items-center justify-center overflow-hidden"
                style={{ background: 'hsl(var(--surface-hover))' }}
              >
                <img
                  src={`/api/emoji/file?hash=${encodeURIComponent(selectedEmoji.hash)}`}
                  alt={selectedEmoji.file_name}
                  className="max-w-full max-h-full object-contain"
                  onError={(e) => {
                    const target = e.currentTarget
                    target.style.display = 'none'
                    const placeholder = target.nextElementSibling as HTMLElement
                    if (placeholder) placeholder.style.display = 'flex'
                  }}
                />
                <Image
                  className="h-12 w-12"
                  style={{ color: 'hsl(var(--text-muted))', display: 'none' }}
                />
              </div>

              {/* 详细信息 */}
              <div className="space-y-3">
                {/* Hash */}
                <div className="flex items-start gap-3">
                  <Hash className="h-4 w-4 mt-0.5 flex-shrink-0" style={{ color: 'hsl(var(--text-muted))' }} />
                  <div className="min-w-0">
                    <p className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>Hash</p>
                    <p className="text-sm font-mono break-all" style={{ color: 'hsl(var(--text-primary))' }}>
                      {selectedEmoji.hash}
                    </p>
                  </div>
                </div>

                {/* 情感标签 */}
                <div className="flex items-start gap-3">
                  <Tag className="h-4 w-4 mt-0.5 flex-shrink-0" style={{ color: 'hsl(var(--text-muted))' }} />
                  <div className="min-w-0">
                    <p className="text-xs mb-1" style={{ color: 'hsl(var(--text-muted))' }}>情感标签</p>
                    <div className="flex flex-wrap gap-1">
                      {selectedEmoji.emotions.length > 0 ? (
                        selectedEmoji.emotions.map(tag => (
                          <Badge key={tag} variant="primary">{tag}</Badge>
                        ))
                      ) : (
                        <span className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>未标记</span>
                      )}
                    </div>
                  </div>
                </div>

                {/* 使用次数 */}
                <div className="flex items-start gap-3">
                  <BarChart3 className="h-4 w-4 mt-0.5 flex-shrink-0" style={{ color: 'hsl(var(--text-muted))' }} />
                  <div className="min-w-0">
                    <p className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>使用次数</p>
                    <p className="text-sm font-semibold" style={{ color: 'hsl(var(--text-primary))' }}>
                      {selectedEmoji.query_count}
                    </p>
                  </div>
                </div>

                {/* 状态 */}
                <div className="flex items-start gap-3">
                  <CircleDot className="h-4 w-4 mt-0.5 flex-shrink-0" style={{ color: 'hsl(var(--text-muted))' }} />
                  <div className="min-w-0">
                    <p className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>状态</p>
                    <span
                      className="inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium"
                      style={{
                        background: 'hsl(var(--success) / 0.1)',
                        color: 'hsl(var(--success))',
                      }}
                    >
                      已入库
                    </span>
                  </div>
                </div>

                {/* 文件路径 */}
                <div className="flex items-start gap-3">
                  <FolderOpen className="h-4 w-4 mt-0.5 flex-shrink-0" style={{ color: 'hsl(var(--text-muted))' }} />
                  <div className="min-w-0">
                    <p className="text-xs" style={{ color: 'hsl(var(--text-muted))' }}>文件路径</p>
                    <p className="text-sm font-mono text-xs break-all" style={{ color: 'hsl(var(--text-secondary))' }}>
                      ./data/emoji/{selectedEmoji.file_name}
                    </p>
                  </div>
                </div>
              </div>

              {/* 底部操作 */}
              <div className="flex items-center justify-end gap-2 pt-3 border-t border-[hsl(var(--border)/0.5)]">
                <Button
                  variant="destructive"
                  size="sm"
                  onClick={() => {
                    setSelectedEmoji(null)
                    handleDelete(selectedEmoji.hash)
                  }}
                  disabled={deleting === selectedEmoji.hash}
                >
                  {deleting === selectedEmoji.hash ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Trash2 className="h-3.5 w-3.5" />
                  )}
                  删除
                </Button>
              </div>
            </div>
          </DialogContent>
        )}
      </Dialog>

      {/* 增加表情包弹窗 */}
      <Dialog open={addOpen} onOpenChange={(open) => { if (!open) closeAddDialog() }}>
        <DialogContent>
          <DialogHeader>
            <div className="flex items-center justify-between">
              <DialogTitle>增加表情包</DialogTitle>
              <DialogClose onClick={closeAddDialog} />
            </div>
          </DialogHeader>
          <div className="px-5 py-4 space-y-4">
            {/* 选择图片 */}
            <div>
              <input
                ref={fileInputRef}
                type="file"
                accept="image/*"
                multiple
                className="hidden"
                onChange={handleAddFiles}
              />
              <div
                role="button"
                tabIndex={0}
                onClick={() => fileInputRef.current?.click()}
                onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') fileInputRef.current?.click() }}
                onDragOver={(e) => { e.preventDefault(); setDragActive(true) }}
                onDragEnter={(e) => { e.preventDefault(); setDragActive(true) }}
                onDragLeave={() => setDragActive(false)}
                onDrop={handleDropFiles}
                className="w-full flex flex-col items-center justify-center gap-2 py-8 rounded-lg border-2 border-dashed transition-colors cursor-pointer select-none"
                style={{
                  borderColor: dragActive ? 'hsl(var(--primary))' : 'hsl(var(--border))',
                  background: dragActive ? 'hsl(var(--primary) / 0.06)' : 'hsl(var(--surface-hover))',
                  color: 'hsl(var(--text-muted))',
                }}
              >
                <Image className="h-8 w-8 opacity-50" />
                <span className="text-sm font-medium">{dragActive ? '松开即可添加' : '点击选择或拖拽图片到此处'}</span>
                <span className="text-xs">支持多张、可拖拽，入库时自动识别情绪标签</span>
              </div>
            </div>

            {/* 已选预览 */}
            {addPreviews.length > 0 && (
              <div className="grid grid-cols-4 gap-2">
                {addPreviews.map((src, i) => (
                  <div key={i} className="relative aspect-square rounded-lg overflow-hidden" style={{ background: 'hsl(var(--surface-hover))' }}>
                    <img src={src} alt={`预览${i + 1}`} className="w-full h-full object-cover" />
                    {!addBusy && (
                      <button
                        onClick={() => removeAddPreview(i)}
                        className="absolute top-1 right-1 flex items-center justify-center w-5 h-5 rounded-full"
                        style={{ background: 'rgba(0,0,0,0.55)', color: 'white' }}
                        title="移除"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                ))}
              </div>
            )}

            {/* 入库结果 */}
            {addResults.length > 0 && (
              <div className="space-y-2 max-h-48 overflow-y-auto">
                {addResults.map((res, i) => (
                  <div
                    key={i}
                    className="flex items-center gap-2 px-3 py-2 rounded-lg text-xs"
                    style={{
                      background: res.success ? 'hsl(var(--success) / 0.08)' : 'hsl(var(--destructive) / 0.08)',
                      color: res.success ? 'hsl(var(--success))' : 'hsl(var(--destructive))',
                    }}
                  >
                    {res.success ? (
                      <>
                        <span className="font-mono flex-shrink-0">{res.hash.slice(0, 8)}</span>
                        <span className="truncate" style={{ color: 'hsl(var(--text-secondary))' }}>
                          标签：{res.emotions.length > 0 ? res.emotions.join('、') : '未标记'}
                        </span>
                      </>
                    ) : (
                      <span className="truncate">失败：{res.message}</span>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>

          {/* 底部操作 */}
          <div className="flex items-center justify-end gap-2 px-5 pb-5">
            <Button variant="outline" size="sm" onClick={closeAddDialog} disabled={addBusy}>
              关闭
            </Button>
            <Button size="sm" onClick={handleAddEmojis} disabled={addBusy || addPreviews.length === 0}>
              {addBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
              {addBusy ? '处理中...' : `开始入库${addPreviews.length > 0 ? `（${addPreviews.length}张）` : ''}`}
            </Button>
          </div>
        </DialogContent>
      </Dialog>

      {/* 底部统计 */}
      <div className="flex items-center gap-6 text-xs" style={{ color: 'hsl(var(--text-muted))' }}>
        <span>显示 {filtered.length} / {total} 个</span>
        <span>·</span>
        <span>表情包存储在 ./data/emoji/ 目录</span>
        <span>·</span>
        <span>数据库表: emojis (SQLite)</span>
      </div>
    </div>
  )
}