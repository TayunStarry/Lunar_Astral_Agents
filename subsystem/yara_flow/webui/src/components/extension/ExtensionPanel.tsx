import { useState, useEffect, useRef, useCallback } from 'react'
import { X, Loader2 } from 'lucide-react'
import { fetchExtensions } from '../../lib/api'

interface ExtensionWithManifest {
  id: string
  name: string
  description: string
  version: string
  port: number
  status: string
  last_seen: string
  button_icon?: string
  button_label?: string
  panel_title?: string
}

export function ExtensionPanel() {
  const [open, setOpen] = useState(false)
  const [openModuleId, setOpenModuleId] = useState<string | null>(null)
  const [flashOn, setFlashOn] = useState(true)
  const [modules, setModules] = useState<ExtensionWithManifest[]>([])
  const [loading, setLoading] = useState(false)
  const panelRef = useRef<HTMLDivElement>(null)
  const iframeRef = useRef<HTMLIFrameElement>(null)
  // 稳定 iframe src：只在打开面板时生成一次 _t，避免每次渲染都换新 URL 导致 iframe 重载
  const iframeKeyRef = useRef<string>('')

  // 点击外部关闭
  useEffect(() => {
    if (!open) return
    const handler = (e: MouseEvent) => {
      if (panelRef.current && !panelRef.current.contains(e.target as Node)) {
        setOpen(false)
        setOpenModuleId(null)
      }
    }
    document.addEventListener('mousedown', handler)
    return () => document.removeEventListener('mousedown', handler)
  }, [open])

  // ★ 敲击闪光开关变化时，通知 iframe 内的扩展页面
  useEffect(() => {
    if (!open || !iframeRef.current || !iframeRef.current.contentWindow) return
    iframeRef.current.contentWindow.postMessage({ type: 'yf-flash-toggle', enabled: flashOn }, '*')
  }, [open, flashOn])

  // 定时获取扩展模块列表（仅在线状态变化时才更新，避免无意义重渲染导致 iframe 闪烁）
  useEffect(() => {
    const load = () => {
      fetchExtensions()
        .then(data => {
          const onlineModules = (data.modules || [])
            .filter((m: Record<string, unknown>) => m.status === 'online')
            .map((m: any) => ({
              id: m.id as string,
              name: m.name as string,
              status: m.status as string,
              button_icon: m.button_icon as string,
              button_label: m.button_label as string,
              panel_title: m.panel_title as string,
            })) as ExtensionWithManifest[]
          // 只在列表真正变化时才更新状态，避免触发不必要的重渲染
          setModules(prev => {
            const prevIds = prev.map(m => m.id + m.status).sort().join(',')
            const newIds = onlineModules.map(m => m.id + m.status).sort().join(',')
            if (prevIds === newIds) return prev
            return onlineModules
          })
        })
        .catch((err) => { console.error('[ExtensionPanel] 获取扩展列表失败:', err) })
    }
    load()
    const interval = setInterval(load, 10000)
    return () => clearInterval(interval)
  }, [])

  // 打开面板时加载
  useEffect(() => {
    if (!open) return
    setLoading(true)
    fetchExtensions()
      .then(data => {
        const onlineModules = (data.modules || [])
          .filter((m: Record<string, unknown>) => m.status === 'online')
          .map((m: any) => ({
            id: m.id as string,
            name: m.name as string,
            status: m.status as string,
            button_icon: m.button_icon as string,
            button_label: m.button_label as string,
            panel_title: m.panel_title as string,
          })) as ExtensionWithManifest[]
        setModules(prev => {
          const prevIds = prev.map(m => m.id + m.status).sort().join(',')
          const newIds = onlineModules.map(m => m.id + m.status).sort().join(',')
          if (prevIds === newIds) return prev
          return onlineModules
        })
      })
      .catch((err) => { console.error('[ExtensionPanel] 获取扩展列表失败:', err) })
      .finally(() => setLoading(false))
  }, [open])

  const activeModule = modules.find(m => m.id === openModuleId)

  // 获取 auth token 用于 iframe URL 参数（iframe 标签不会带 Authorization header）
  const getAuthToken = (): string => {
    try { return localStorage.getItem('yf_auth_token') || '' } catch { return '' }
  }

  // 打开扩展模块面板：生成稳定的缓存破坏 key，避免每次渲染都换 URL
  const handleOpenModule = useCallback((moduleId: string) => {
    iframeKeyRef.current = Date.now().toString()
    setOpenModuleId(moduleId)
    setOpen(true)
  }, [])

  // 构建 iframe src：使用稳定的 _t 参数，不会随组件重渲染而变化
  const buildIframeSrc = (moduleId: string): string => {
    const token = getAuthToken()
    const params = new URLSearchParams()
    if (token) params.set('token', token)
    params.set('_t', iframeKeyRef.current)
    return `/api/extensions/${moduleId}/panel?${params.toString()}`
  }

  return (
    <div className="relative" ref={panelRef}>
      {/* 工具栏按钮区域：每个在线的扩展模块一个按钮 */}
      {modules.map(mod => (
        <button
          key={mod.id}
          onClick={() => handleOpenModule(mod.id)}
          className="btn btn-outline text-xs flex items-center gap-1"
          title={mod.panel_title || mod.name}
        >
          <span>{mod.button_icon || '🔌'}</span>
          <span className="hidden sm:inline">{mod.button_label || mod.name}</span>
        </button>
      ))}

      {/* 弹出面板 */}
      {open && activeModule && (
        <div
          className="absolute right-0 top-full mt-2 z-50 w-[420px] max-h-[560px] rounded-xl overflow-hidden flex flex-col"
          style={{
            background: 'hsl(var(--surface))',
            border: '1px solid hsl(var(--border))',
            boxShadow: '0 16px 48px rgba(0,0,0,0.3)',
          }}
        >
          {/* 面板头部 */}
          <div
            className="flex items-center justify-between px-4 py-3 shrink-0"
            style={{ borderBottom: '1px solid hsl(var(--border))' }}
          >
            <div className="flex items-center gap-2">
              <span>{activeModule.button_icon || '🔌'}</span>
              <span className="text-sm font-semibold" style={{ color: 'hsl(var(--text-primary))' }}>
                {activeModule.panel_title || activeModule.name}
              </span>
            </div>
            <div className="flex items-center gap-3">
              {activeModule.id === 'com.yaraflow.music-dlc' && (
              <label className="flex items-center gap-1.5 cursor-pointer text-xs" style={{ color: 'hsl(var(--text-muted))' }} title="音乐敲击闪光开关">
                <span>敲击闪光</span>
                <button
                  type="button"
                  aria-pressed={flashOn}
                  onClick={() => setFlashOn(v => !v)}
                  className="relative inline-flex h-4 w-8 items-center rounded-full transition-colors"
                  style={{ background: flashOn ? 'hsl(var(--primary))' : 'hsl(var(--border))' }}
                >
                  <span
                    className="inline-block h-3 w-3 rounded-full bg-white shadow transition-transform"
                    style={{ transform: flashOn ? 'translateX(18px)' : 'translateX(2px)' }}
                  />
                </button>
              </label>
              )}
              <button
              onClick={() => { setOpen(false); setOpenModuleId(null) }}
              className="p-1 rounded-md hover:bg-white/5 transition-colors"
            >
              <X className="h-4 w-4" style={{ color: 'hsl(var(--text-muted))' }} />
            </button>
            </div>
          </div>

          {/* 面板内容：iframe 嵌入扩展模块自带的前端页面 */}
          <div className="flex-1 overflow-hidden">
            {loading ? (
              <div className="flex items-center justify-center py-12">
                <Loader2 className="h-6 w-6 animate-spin" style={{ color: 'hsl(var(--text-muted))' }} />
              </div>
            ) : (
              <iframe
                ref={iframeRef}
                src={buildIframeSrc(activeModule.id)}
                className="w-full h-full border-0"
                style={{ minHeight: '480px' }}
                title={activeModule.panel_title || activeModule.name}
                sandbox="allow-scripts allow-same-origin allow-forms"
              />
            )}
          </div>
        </div>
      )}
    </div>
  )
}