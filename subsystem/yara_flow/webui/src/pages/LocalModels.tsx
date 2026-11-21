import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import {
  AlertTriangle,
  CheckCircle2,
  Cpu,
  HardDrive,
  Loader2,
  Mic,
  Play,
  RefreshCw,
  Square,
  Trash2,
  Unplug,
  Upload,
  Zap,
} from 'lucide-react'
import {
  fetchLocalModels,
  fetchTTSEngines,
  controlTTSEngine,
  saveLocalModelsConfig,
  startLocalServer,
  stopLocalServer,
  unloadLocalModel,
  loadLocalModel,
  uploadLocalEngine,
  registerLocalModel,
  removeLocalModel,
} from '../lib/api'
import type { LocalModelFile, LocalModelsSnapshot, LocalRouterModel, TTSEngineStatus } from '../lib/api'
import type { LocalModelsConfig } from '../types/api'

const EMPTY_CONFIG: LocalModelsConfig = {
  enabled: false,
  engine_path: 'YaraFlow/models/llama.cpp/llama-server.exe',
  models_dir: 'YaraFlow/models',
  preset_file: 'YaraFlow/models/models.auto.ini',
  port: 8080,
  max_loaded: 2,
  idle_unload_sec: 300,
  start_timeout_sec: 120,
  ctx_size: 16384,
  n_gpu_layers: 99,
  cache_type_k: 'q8_0',
  cache_type_v: 'q8_0',
  spec_draft_n_max: 2,
  device: '',
  extra_args: [],
}

export function LocalModels() {
  const [snapshot, setSnapshot] = useState<LocalModelsSnapshot | null>(null)
  const [config, setConfig] = useState<LocalModelsConfig>(EMPTY_CONFIG)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [message, setMessage] = useState('')
  const [ttsEngines, setTtsEngines] = useState<TTSEngineStatus[]>([])
  const [ttsBusy, setTtsBusy] = useState('')
  const engineInputRef = useRef<HTMLInputElement>(null)
  // 轮询只刷新服务状态，不能覆盖用户正在编辑但还没保存的配置
  const configInitializedRef = useRef(false)

  const load = useCallback(async (silent = false) => {
    if (!silent) setLoading(true)
    try {
      const data = await fetchLocalModels()
      setSnapshot(data)
      if (!configInitializedRef.current) {
        setConfig({ ...EMPTY_CONFIG, ...data.config, extra_args: data.config.extra_args ?? [] })
        configInitializedRef.current = true
      }
    } catch (err) {
      setMessage(err instanceof Error ? err.message : '加载本地模型状态失败')
    } finally {
      setLoading(false)
    }
  }, [])

  const loadTTS = useCallback(async () => {
    try {
      const data = await fetchTTSEngines()
      setTtsEngines(data.engines || [])
    } catch {
      // TTS 未配置时不影响本地模型页
    }
  }, [])

  useEffect(() => { void load() }, [load])
  useEffect(() => { void loadTTS() }, [loadTTS])

  // 加载状态会变化，静默轮询保持页面与实际一致
  useEffect(() => {
    const timer = setInterval(() => { void load(true); void loadTTS() }, 8000)
    return () => clearInterval(timer)
  }, [load, loadTTS])

  async function handleTTSEngine(engine: TTSEngineStatus, action: 'start' | 'stop') {
    setTtsBusy(`${action}:${engine.id}`)
    setMessage('')
    try {
      const result = await controlTTSEngine({ id: engine.id, action })
      setTtsEngines(result.engines || [])
      setMessage(action === 'start' ? `TTS 引擎 ${engine.id} 已启动` : `TTS 引擎 ${engine.id} 已停止`)
    } catch (err) {
      setMessage(err instanceof Error ? err.message : 'TTS 引擎操作失败')
    } finally {
      setTtsBusy('')
    }
  }

  async function handleTTSEngineUpdate(engine: TTSEngineStatus, patch: { idle_timeout_sec?: number; prewarm?: boolean }) {
    setTtsBusy(`update:${engine.id}`)
    try {
      const result = await controlTTSEngine({ id: engine.id, action: 'update', ...patch })
      setTtsEngines(result.engines || [])
    } catch (err) {
      setMessage(err instanceof Error ? err.message : 'TTS 引擎参数失败')
    } finally {
      setTtsBusy('')
    }
  }

  async function run(action: string, fn: () => Promise<LocalModelsSnapshot | void>) {
    setBusy(action)
    setMessage('')
    try {
      const result = await fn()
      if (result) setSnapshot(result)
      else await load(true)
    } catch (err) {
      setMessage(err instanceof Error ? err.message : '操作失败')
    } finally {
      setBusy('')
    }
  }

  async function handleSave() {
    await run('save', async () => {
      const result = await saveLocalModelsConfig({ ...config, extra_args: config.extra_args ?? [] })
      setConfig({ ...EMPTY_CONFIG, ...result.config, extra_args: result.config.extra_args ?? [] })
      configInitializedRef.current = true
      setMessage('本地模型配置已保存，服务会在下次使用时按新配置启动')
      return result
    })
  }

  async function handleRegister(file: LocalModelFile) {
    await run(`register:${file.path}`, async () => {
      const result = await registerLocalModel(file.path)
      setMessage(`已注册模型 ${result.name}`)
      return result.snapshot
    })
  }

  async function handleRemove(name: string) {
    if (!confirm(`确定从模型池移除 ${name} 吗？`)) return
    await run(`remove:${name}`, async () => {
      const result = await removeLocalModel(name)
      setMessage(`已移除模型 ${name}`)
      return result.snapshot
    })
  }

  async function handleUnload(model?: string) {
    await run(`unload:${model ?? 'all'}`, async () => {
      const result = await unloadLocalModel(model)
      setMessage(model ? `已卸载 ${model}` : '已卸载全部模型')
      return result.snapshot
    })
  }

  async function handleLoad(model: string) {
    await run(`load:${model}`, async () => {
      const result = await loadLocalModel(model)
      setMessage(`已加载 ${model}`)
      return result.snapshot
    })
  }

  async function handleEngineUpload(file: File) {
    if (!file.name.toLowerCase().endsWith('.zip')) {
      setMessage('引擎更新包需要是 zip 格式')
      return
    }
    await run('engine', async () => {
      const result = await uploadLocalEngine(file)
      setMessage(result.message || '引擎已更新')
      return result.snapshot
    })
    if (engineInputRef.current) engineInputRef.current.value = ''
  }

  const statusMap = useMemo(() => {
    const map = new Map<string, LocalRouterModel>()
    snapshot?.models.forEach(m => map.set(m.id, m))
    return map
  }, [snapshot])

  const registered = snapshot?.registered ?? []
  const draftModels = snapshot?.draft_models ?? []
  const files = snapshot?.files ?? []
  const devices = snapshot?.engine.devices ?? []
  const autoDevice = snapshot?.engine.auto_device ?? ''
  const autoDeviceInfo = devices.find(d => d.id === autoDevice)
  const server = snapshot?.server
  const running = !!server?.running
  const engineVersion = snapshot?.engine.version ?? ''
  const engineBroken = engineVersion.includes('无法运行') || engineVersion.includes('缺少') || engineVersion.includes('未找到')
  const loadedCount = (snapshot?.models ?? []).filter(m => m.status === 'loaded').length

  return (
    <div className="aurora-bg min-h-screen space-y-6 p-6">
      {/* 标题栏 */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <div className="flex items-center gap-3">
            <h1 className="text-2xl font-bold text-gradient">本地模型</h1>
            <span className={`badge ${running ? 'badge-success' : ''}`}>
              {running ? '服务运行中' : '服务未启动'}
            </span>
          </div>
          <p className="mt-1 text-sm text-muted-foreground">
            引擎与模型都在 YaraFlow 自己的目录；模型按需加载、空闲自动卸载
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button onClick={() => void load()} className="btn btn-outline" disabled={loading}>
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </button>
          {running ? (
            <button
              className="btn btn-outline"
              disabled={!!busy}
              onClick={() => void run('stop', async () => { await stopLocalServer(); await load(true) })}
            >
              {busy === 'stop' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Square className="h-4 w-4" />}
              停止服务
            </button>
          ) : (
            <button
              className="btn btn-primary"
              disabled={!!busy}
              onClick={() => void run('start', async () => {
                const result = await startLocalServer()
                setMessage('本地推理服务已启动')
                return result
              })}
            >
              {busy === 'start' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
              启动服务
            </button>
          )}
        </div>
      </div>

      {message && (
        <div className="card flex items-center justify-between border-blue-500/20 bg-blue-500/8 p-4 text-sm text-blue-700" role="alert">
          <span className="font-medium">{message}</span>
          <button onClick={() => setMessage('')} className="rounded-lg px-2 text-lg leading-none hover:bg-blue-500/10">×</button>
        </div>
      )}

      {/* 概览 */}
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <StatCard
          icon={<Cpu className="h-5 w-5" />}
          label="服务状态"
          value={running ? '运行中' : '已停止'}
          tone={running ? 'success' : 'muted'}
          hint={server?.base_url ?? '-'}
        />
        <StatCard
          icon={<HardDrive className="h-5 w-5" />}
          label="已注册模型"
          value={`${registered.length}`}
          tone="primary"
          hint={`扫描到 ${files.length} 个 GGUF`}
        />
        <StatCard
          icon={<Zap className="h-5 w-5" />}
          label="已加载模型"
          value={`${loadedCount} / ${config.max_loaded}`}
          tone={loadedCount > 0 ? 'success' : 'muted'}
          hint={loadedCount > 0 ? '常驻显存中' : '首次调用时自动加载'}
        />
        <StatCard
          icon={<Unplug className="h-5 w-5" />}
          label="空闲显存"
          value={server && typeof server.vram_free_mib === 'number' && server.vram_free_mib >= 0
            ? `${server.vram_free_mib} MiB`
            : '未知'}
          tone="muted"
          hint={`${config.idle_unload_sec > 0 ? `空闲 ${config.idle_unload_sec} 秒卸载` : '不自动卸载'}`}
        />
      </div>

      {/* TTS 引擎 */}
      <section className="card rounded-xl border border-border bg-surface p-5 shadow-sm">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <Mic className="h-4 w-4 text-primary" />
            <h2 className="text-base font-semibold">语音引擎（TTS）</h2>
            <span className="text-xs text-muted-foreground">models/TTS/engines</span>
          </div>
          <a href="/voice-config" className="text-xs text-primary hover:underline">打开语音配置</a>
        </div>
        {ttsEngines.length === 0 ? (
          <p className="mt-3 text-xs text-muted-foreground">
            未发现 TTS 引擎；在 models/TTS/engines/&lt;id&gt;/engine.yaml 放一份描述即可自动注册。
          </p>
        ) : (
          <div className="mt-4 space-y-3">
            {ttsEngines.map(engine => (
              <div key={engine.id} className="rounded-xl border border-border/60 p-4">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-semibold">{engine.display_name || engine.id}</span>
                      <span className={`badge ${engine.state === 'running' ? 'badge-success' : engine.state === 'idle' ? 'badge-blue' : engine.state === 'cooling' ? 'badge-warning' : ''}`}>
                        {engine.state === 'running' ? '运行中' : engine.state === 'idle' ? '空壳（权重已卸）' : engine.state === 'cooling' ? '冷却中' : '已停止'}
                      </span>
                    </div>
                    <div className="mt-1 text-xs text-muted-foreground">
                      端口 {engine.port} · 预计占用 {engine.vram_mb} MiB 显存 / {engine.rss_mb} MiB 内存 · 卸载策略 {engine.unload_mode || 'process'} · 优先级 {engine.priority}
                    </div>
                  </div>
                  <button
                    className={engine.state === 'running' ? 'btn btn-outline' : 'btn btn-primary'}
                    disabled={!!ttsBusy}
                    onClick={() => void handleTTSEngine(engine, engine.state === 'running' ? 'stop' : 'start')}
                  >
                    {ttsBusy === `${engine.state === 'running' ? 'stop' : 'start'}:${engine.id}`
                      ? <Loader2 className="h-4 w-4 animate-spin" />
                      : engine.state === 'running' ? <Square className="h-4 w-4" /> : <Play className="h-4 w-4" />}
                    {engine.state === 'running' ? '停止' : '启动'}
                  </button>
                </div>
                <div className="mt-3 grid gap-3 sm:grid-cols-2">
                  <label className="text-xs text-muted-foreground">
                    空闲卸载（秒，0 = 不卸载）
                    <input
                      type="number"
                      min={0}
                      className="input mt-1 w-full"
                      defaultValue={engine.idle_timeout_sec}
                      disabled={!!ttsBusy}
                      onBlur={e => {
                        const value = parseInt(e.target.value, 10)
                        if (!Number.isNaN(value) && value !== engine.idle_timeout_sec) {
                          void handleTTSEngineUpdate(engine, { idle_timeout_sec: value })
                        }
                      }}
                    />
                  </label>
                  <label className="flex items-center justify-between rounded-xl border border-border px-3 py-2 text-xs text-muted-foreground">
                    启动后预热
                    <input
                      type="checkbox"
                      defaultChecked={engine.prewarm}
                      disabled={!!ttsBusy}
                      onChange={e => void handleTTSEngineUpdate(engine, { prewarm: e.target.checked })}
                    />
                  </label>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      {/* 内置引擎 */}
      <section className={`card rounded-xl border bg-surface p-5 shadow-sm ${engineBroken ? 'border-red-500/30' : 'border-border'}`}>
        <div className="flex flex-wrap items-start gap-4">
          <div className={`flex h-11 w-11 items-center justify-center rounded-xl ${engineBroken ? 'bg-red-500/10 text-red-500' : 'bg-blue-500/10 text-blue-500'}`}>
            {engineBroken ? <AlertTriangle className="h-5 w-5" /> : <CheckCircle2 className="h-5 w-5" />}
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2">
              <span className="text-sm font-semibold">内置推理引擎</span>
              <span className="badge badge-primary">llama.cpp</span>
            </div>
            <div className={`mt-1 text-sm ${engineBroken ? 'text-red-600' : 'text-foreground'}`}>
              {engineVersion || '检测中…'}
            </div>
            <div className="mt-1 truncate text-xs text-muted-foreground">{snapshot?.engine.path ?? config.engine_path}</div>
            <p className="mt-2 text-xs text-muted-foreground">
              上传 llama.cpp 官方 Windows 发布包（zip，含 DLL）即可替换引擎；更新会先停掉旧服务。
            </p>
          </div>
          <input
            ref={engineInputRef}
            type="file"
            accept=".zip"
            className="hidden"
            onChange={e => {
              const file = e.target.files?.[0]
              if (file) void handleEngineUpload(file)
            }}
          />
          <button
            className="btn btn-outline"
            disabled={!!busy}
            onClick={() => engineInputRef.current?.click()}
          >
            {busy === 'engine' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Upload className="h-4 w-4" />}
            更新引擎
          </button>
        </div>
      </section>

      {/* 配置 */}
      <section className="card rounded-xl border border-border bg-surface p-5 shadow-sm">
        <div className="mb-4 flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Cpu className="h-4 w-4 text-blue-500" />
            <h2 className="text-sm font-semibold">服务配置</h2>
          </div>
          <button className="btn btn-primary" disabled={!!busy} onClick={() => void handleSave()}>
            {busy === 'save' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Zap className="h-4 w-4" />}
            保存配置
          </button>
        </div>

        <div className="space-y-5">
          <ConfigGroup title="路径与端口">
            <label className="flex items-center justify-between rounded-lg border border-border bg-muted/40 px-3 py-2">
              <span className="text-sm">启用本地模型</span>
              <input
                type="checkbox"
                checked={config.enabled}
                onChange={e => setConfig({ ...config, enabled: e.target.checked })}
              />
            </label>
            <Field label="推理引擎路径" hint="YaraFlow/models/llama.cpp/llama-server.exe">
              <input className="input" value={config.engine_path}
                onChange={e => setConfig({ ...config, engine_path: e.target.value })} />
            </Field>
            <Field label="模型目录" hint="递归扫描 .gguf">
              <input className="input" value={config.models_dir}
                onChange={e => setConfig({ ...config, models_dir: e.target.value })} />
            </Field>
            <Field label="预设文件" hint="默认自动生成，手写 INI 则原样使用">
              <input className="input" value={config.preset_file}
                onChange={e => setConfig({ ...config, preset_file: e.target.value })} />
            </Field>
            <Field label="端口">
              <input className="input" type="number" value={config.port}
                onChange={e => setConfig({ ...config, port: Number(e.target.value) || 0 })} />
            </Field>
          </ConfigGroup>

          <ConfigGroup title="加载与卸载">
            <Field label="同时驻留上限" hint="超出后按 LRU 淘汰">
              <input className="input" type="number" value={config.max_loaded}
                onChange={e => setConfig({ ...config, max_loaded: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="空闲卸载（秒）" hint="0 表示不自动卸载">
              <input className="input" type="number" value={config.idle_unload_sec}
                onChange={e => setConfig({ ...config, idle_unload_sec: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="启动超时（秒）">
              <input className="input" type="number" value={config.start_timeout_sec}
                onChange={e => setConfig({ ...config, start_timeout_sec: Number(e.target.value) || 0 })} />
            </Field>
          </ConfigGroup>

          <ConfigGroup title="上下文与显存">
            <Field label="默认上下文 ctx-size" hint="普通/多模态模型没单独配置时用这个值；嵌入/ASR/重排固定 4096">
              <input className="input" type="number" value={config.ctx_size}
                onChange={e => setConfig({ ...config, ctx_size: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="GPU 层数 n-gpu-layers" hint="99 为尽量全部放 GPU">
              <input className="input" type="number" value={config.n_gpu_layers}
                onChange={e => setConfig({ ...config, n_gpu_layers: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="KV 缓存类型 K">
              <input className="input" value={config.cache_type_k}
                onChange={e => setConfig({ ...config, cache_type_k: e.target.value })} />
            </Field>
            <Field label="KV 缓存类型 V">
              <input className="input" value={config.cache_type_v}
                onChange={e => setConfig({ ...config, cache_type_v: e.target.value })} />
            </Field>
            <Field label="MTP 草稿 token 数" hint="spec-draft-n-max，0 用默认 2，-1 关闭 MTP">
              <input className="input" type="number" value={config.spec_draft_n_max}
                onChange={e => setConfig({ ...config, spec_draft_n_max: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="推理设备" hint="默认自动优先独显">
              <select
                className="input"
                value={config.device ?? ''}
                onChange={e => setConfig({ ...config, device: e.target.value })}
              >
                <option value="">
                  自动{autoDevice ? `（当前 ${autoDevice}${autoDeviceInfo ? ` · ${autoDeviceInfo.name}` : ''}）` : '（优先独显）'}
                </option>
                {devices.map(d => (
                  <option key={d.id} value={d.id}>
                    {d.id} · {d.name}{d.vram_mib > 0 ? ` · ${d.vram_mib} MiB` : ''}
                  </option>
                ))}
              </select>
            </Field>
            <Field label="额外启动参数" hint="空格分隔，例如 --no-mmap">
              <input className="input" value={(config.extra_args ?? []).join(' ')}
                onChange={e => setConfig({
                  ...config,
                  extra_args: e.target.value.split(/\s+/).map(s => s.trim()).filter(Boolean),
                })} />
            </Field>
          </ConfigGroup>
        </div>
      </section>

      {/* 已注册模型 */}
      <section className="card rounded-xl border border-border bg-surface p-5 shadow-sm">
        <div className="mb-3 flex items-center gap-2">
          <Cpu className="h-4 w-4 text-blue-500" />
          <h2 className="text-sm font-semibold">已注册模型</h2>
          <span className="badge">{registered.length}</span>
          <button
            className="btn btn-outline ml-auto"
            disabled={!running || !!busy}
            onClick={() => void handleUnload()}
          >
            <Unplug className="h-4 w-4" />
            全部卸载
          </button>
        </div>
        {registered.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            还没有注册本地模型。把 .gguf 放进模型目录后重启，或在下方面板点「注册」。
          </p>
        ) : (
          <div className="space-y-2">
            {registered.map(name => {
              const state = statusMap.get(name)
              const status = state?.status ?? (running ? 'unloaded' : 'stopped')
              return (
                <div
                  key={name}
                  className={`flex flex-wrap items-center gap-3 rounded-lg border border-border bg-muted/30 py-2 pl-3 pr-2 border-l-4 ${statusBorder(status, state?.failed)}`}
                >
                  <span className="text-sm font-medium">{name}</span>
                  {draftModels.includes(name) && (
                    <span className="badge" title="同目录检测到 mtp-*.gguf，已启用 MTP 投机解码">MTP</span>
                  )}
                  <StatusBadge status={status} failed={state?.failed} />
                  {state?.failed && (
                    <span className="w-full text-xs text-red-500">
                      {state.message || `推理子进程异常退出${state.exit_code ? `（exit_code=${state.exit_code}）` : ''}`}
                    </span>
                  )}
                  <span className="ml-auto flex gap-2">
                    {status !== 'loaded' && (
                      <button
                        className="btn btn-outline"
                        disabled={!!busy}
                        onClick={() => void handleLoad(name)}
                      >
                        {busy === `load:${name}` ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                        加载
                      </button>
                    )}
                    <button
                      className="btn btn-outline"
                      disabled={!running || status !== 'loaded' || !!busy}
                      onClick={() => void handleUnload(name)}
                    >
                      <Unplug className="h-4 w-4" />
                      卸载
                    </button>
                    <button className="btn btn-outline" disabled={!!busy} onClick={() => void handleRemove(name)}>
                      <Trash2 className="h-4 w-4" />
                      移除
                    </button>
                  </span>
                </div>
              )
            })}
          </div>
        )}
      </section>

      {/* 扫描文件 */}
      <section className="card rounded-xl border border-border bg-surface p-5 shadow-sm">
        <div className="mb-3 flex items-center gap-2">
          <HardDrive className="h-4 w-4 text-blue-500" />
          <h2 className="text-sm font-semibold">扫描到的 GGUF 文件</h2>
          <span className="badge">{files.length}</span>
        </div>
        {files.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            在模型目录 {config.models_dir} 下没有找到 .gguf 文件。
          </p>
        ) : (
          <div className="space-y-2">
            {files.map(file => (
              <div key={file.path} className="flex flex-wrap items-center gap-3 rounded-lg border border-border bg-muted/30 px-3 py-2">
                <div className="min-w-0 flex-1">
                  <div className="truncate text-sm font-medium">{file.name}</div>
                  <div className="truncate text-xs text-muted-foreground">{file.path}</div>
                </div>
                <span className="badge">{file.model_type}</span>
                <span className="text-xs text-muted-foreground">{file.size_mb} MB</span>
                {file.registered ? (
                  <span className="badge badge-success">已注册{file.model_name && file.model_name !== file.name.replace(/\.gguf$/i, '') ? `：${file.model_name}` : ''}</span>
                ) : (
                  <button
                    className="btn btn-outline"
                    disabled={!!busy}
                    onClick={() => void handleRegister(file)}
                  >
                    {busy === `register:${file.path}` ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                    注册
                  </button>
                )}
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  )
}

function StatCard({ icon, label, value, hint, tone }: {
  icon: ReactNode
  label: string
  value: string
  hint: string
  tone: 'success' | 'primary' | 'muted'
}) {
  const toneClass = tone === 'success'
    ? 'text-green-600 bg-green-500/10'
    : tone === 'primary'
      ? 'text-blue-600 bg-blue-500/10'
      : 'text-muted-foreground bg-muted'
  return (
    <div className="card rounded-xl border border-border bg-surface p-4 shadow-sm">
      <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
        <span className={`flex h-7 w-7 items-center justify-center rounded-lg ${toneClass}`}>{icon}</span>
        {label}
      </div>
      <div className="mt-3 text-xl font-semibold text-foreground">{value}</div>
      <div className="mt-1 truncate text-xs text-muted-foreground">{hint}</div>
    </div>
  )
}

function ConfigGroup({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div>
      <div className="mb-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">{title}</div>
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">{children}</div>
    </div>
  )
}

function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div className="space-y-1">
      <div className="text-xs font-medium text-muted-foreground">
        {label}{hint ? <span className="ml-1 text-muted-foreground/70">· {hint}</span> : null}
      </div>
      {children}
    </div>
  )
}

function statusBorder(status: string, failed?: boolean) {
  if (failed) return 'border-l-red-500'
  switch (status) {
    case 'loaded':
      return 'border-l-green-500'
    case 'loading':
      return 'border-l-yellow-500'
    default:
      return 'border-l-gray-400'
  }
}

function StatusBadge({ status, failed }: { status: string; failed?: boolean }) {
  if (failed) return <span className="badge badge-error">加载失败</span>
  if (status === 'loaded') return <span className="badge badge-success">已加载</span>
  if (status === 'loading') return <span className="badge badge-warning">加载中</span>
  if (status === 'stopped') return <span className="badge">服务未启动</span>
  return <span className="badge">未加载</span>
}
