import { useCallback, useEffect, useState } from 'react'
import { Blocks, RefreshCw, Loader2, AlertTriangle, PackageOpen } from 'lucide-react'
import {
  fetchDiscoveredExtensions,
  startExtension,
  stopExtension,
  type DiscoveredExtension,
} from '../lib/api'
import { EmptyState, PageHeader, Section } from '../components/ui/primitives'

// 扩展模块管理：列出 extensions/ 下已安装的模块，用开关手动启停子进程。
// 声明了 autoStart:false 的模块（如桌面桌宠）不会随主程序启动，需要在这里手动打开。
export function Extensions() {
  const [modules, setModules] = useState<DiscoveredExtension[]>([])
  const [loading, setLoading] = useState(true)
  const [busyId, setBusyId] = useState('')
  const [error, setError] = useState('')

  const load = useCallback(async () => {
    try {
      const data = await fetchDiscoveredExtensions()
      setModules(data.modules || [])
      setError('')
    } catch {
      setError('获取扩展模块列表失败')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    load()
    const timer = setInterval(load, 5000)
    return () => clearInterval(timer)
  }, [load])

  const toggle = async (mod: DiscoveredExtension) => {
    setBusyId(mod.id)
    setError('')
    try {
      if (mod.running) {
        await stopExtension(mod.id)
      } else {
        await startExtension(mod.id)
      }
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : `${mod.running ? '停止' : '启动'}「${mod.name}」失败`)
    } finally {
      setBusyId('')
    }
  }

  return (
    <div className="min-h-full p-6 lg:p-8">
      <PageHeader
        icon={Blocks}
        title="扩展模块"
        description="扩展按需启停：关闭即结束子进程，随主程序启动的模块由 manifest 的 autoStart 决定"
        accent="work"
        actions={
          <button className="btn btn-outline" onClick={load} disabled={loading}>
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} aria-hidden="true" />
            刷新
          </button>
        }
      />

      {error && (
        <div className="mt-4 flex items-center gap-2 px-4 py-3 panel" style={{ color: 'hsl(var(--text-primary))' }}>
          <AlertTriangle className="h-4 w-4 text-[hsl(var(--warning))]" aria-hidden="true" />
          <span className="type-meta">{error}</span>
        </div>
      )}

      <div className="mt-6">
        <Section
          title="已安装的扩展"
          description={`共 ${modules.length} 个，目录 extensions/`}
          bodyClassName="p-0"
          actions={
            <span className="type-meta">
              运行中 {modules.filter(m => m.running).length} 个
            </span>
          }
        >
          {loading ? (
            <div className="flex items-center justify-center py-14">
              <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" aria-hidden="true" />
            </div>
          ) : modules.length === 0 ? (
            <EmptyState
              icon={PackageOpen}
              title="还没有安装扩展模块"
              description="把扩展放到 extensions/ 目录下（每个模块一个文件夹，包含 manifest.json 和可执行文件）"
            />
          ) : (
            <div>
              {modules.map((mod, idx) => (
                <div
                  key={mod.id}
                  className="flex items-center justify-between gap-4 px-4 py-3"
                  style={idx > 0 ? { borderTop: '1px solid hsl(var(--border) / 0.6)' } : undefined}
                >
                  <div className="flex min-w-0 items-start gap-3">
                    <div
                      className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg ${mod.running ? 'bg-[hsl(var(--success)/0.12)]' : 'inset'}`}
                    >
                      <Blocks
                        className={`h-4 w-4 ${mod.running ? 'text-[hsl(var(--success))]' : 'text-muted-foreground'}`}
                        aria-hidden="true"
                      />
                    </div>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium" style={{ color: 'hsl(var(--text-primary))' }}>
                          {mod.name}
                        </span>
                        <span className="type-meta">v{mod.version || '-'}</span>
                        <span className="type-meta">{mod.auto_start ? '随主程序启动' : '手动启动'}</span>
                      </div>
                      <p className="type-meta mt-0.5 truncate">{mod.description || mod.id}</p>
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-3">
                    <span className="type-meta whitespace-nowrap">
                      {mod.running ? (mod.port ? `运行中 · ${mod.port}` : '运行中') : '已停止'}
                    </span>
                    <button
                      type="button"
                      role="switch"
                      aria-checked={mod.running}
                      aria-label={`${mod.running ? '停止' : '启动'} ${mod.name}`}
                      disabled={busyId === mod.id}
                      onClick={() => toggle(mod)}
                      className="relative inline-flex h-5 w-9 items-center rounded-full transition-colors disabled:opacity-50"
                      style={{ background: mod.running ? 'hsl(var(--primary))' : 'hsl(var(--border))' }}
                    >
                      <span
                        className="inline-block h-4 w-4 rounded-full bg-white shadow transition-transform"
                        style={{ transform: mod.running ? 'translateX(18px)' : 'translateX(2px)' }}
                      />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </Section>
      </div>
    </div>
  )
}
