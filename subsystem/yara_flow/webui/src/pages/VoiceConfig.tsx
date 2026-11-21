import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  CheckCircle2,
  Cloud,
  Languages,
  Loader2,
  Mic,
  Play,
  Plus,
  RefreshCw,
  Save,
  Server,
  Square,
  Volume2,
  Zap,
} from 'lucide-react'
import {
  controlTTSEngine,
  fetchTTSVoiceConfig,
  previewTTS,
  saveTTSVoiceConfig,
  testTTSTranslate,
} from '../lib/api'
import type {
  TTSEngineStatus,
  TTSCloudField,
  TTSVoiceBinding,
  TTSVoiceConfig,
} from '../lib/api'

const LANGUAGE_LABEL: Record<string, string> = {
  zh: '中文',
  ja: '日语',
  en: '英语',
}

const FIXED_LANGUAGES = ['zh', 'ja', 'en']
const COMMON_CLOUD_KEYS = ['base_url', 'api_key', 'model', 'voice_id']

function languageLabel(code: string) {
  return LANGUAGE_LABEL[code] || code
}

function engineTone(state: string) {
  if (state === 'running') return 'badge-success'
  if (state === 'idle') return 'badge-blue'
  if (state === 'cooling') return 'badge-warning'
  return ''
}

function engineStateLabel(state: string) {
  if (state === 'running') return '运行中'
  if (state === 'idle') return '空壳（权重已卸）'
  if (state === 'cooling') return '冷却中'
  return '已停止'
}

interface CloudDraft {
  vendor: string
  base_url: string
  api_key: string
  model: string
  voice_id: string
  extra: Record<string, string>
}

const AUDIO_MIME: Record<string, string> = {
  wav: 'audio/wav',
  mp3: 'audio/mpeg',
  ogg: 'audio/ogg',
}

// 试听音频用 Blob URL：data: URL 在部分浏览器里拿不到时长、不能拖动进度，长音频还容易被拦。
function audioObjectURL(base64: string, format?: string) {
  const binary = atob(base64)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i)
  }
  const mime = AUDIO_MIME[(format || 'wav').toLowerCase()] || 'audio/wav'
  return URL.createObjectURL(new Blob([bytes], { type: mime }))
}

export function VoiceConfig() {
  const [config, setConfig] = useState<TTSVoiceConfig | null>(null)
  const [voiceMap, setVoiceMap] = useState<Record<string, TTSVoiceBinding>>({})
  const [cloud, setCloud] = useState<CloudDraft>({
    vendor: 'openai',
    base_url: '',
    api_key: '',
    model: '',
    voice_id: '',
    extra: {},
  })
  const [enabled, setEnabled] = useState(true)
  const [defaultLanguage, setDefaultLanguage] = useState('zh')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [message, setMessage] = useState('')
  const [messageKind, setMessageKind] = useState<'success' | 'error'>('success')
  const [showAddVoice, setShowAddVoice] = useState(false)
  const [addLanguage, setAddLanguage] = useState('')
  const [addVoice, setAddVoice] = useState('')

  const [previewText, setPreviewText] = useState('你好，今天过得怎么样？')
  const [previewLanguage, setPreviewLanguage] = useState('zh')
  const [previewProvider, setPreviewProvider] = useState<'local' | 'cloud'>('local')
  const [previewResult, setPreviewResult] = useState<{ url: string; duration_ms: number; chars: number; voice: string; provider: string } | null>(null)
  const [playbackHint, setPlaybackHint] = useState('')
  const previewAudioRef = useRef<HTMLAudioElement>(null)
  const previewUrlRef = useRef('')
  // 已保存的 voice_map 快照，用来提示“切换了音色但还没保存”。
  const savedVoiceMapRef = useRef('')

  const [translateText, setTranslateText] = useState('今天的天气很好，我们一起去散步吧。')
  const [translateTarget, setTranslateTarget] = useState('ja')
  const [translateResult, setTranslateResult] = useState<{ translated: string; duration_ms: number } | null>(null)

  function showMessage(text: string, kind: 'success' | 'error' = 'success') {
    setMessage(text)
    setMessageKind(kind)
  }

  const load = useCallback(async (silent = false) => {
    if (!silent) setLoading(true)
    try {
      const data = await fetchTTSVoiceConfig()
      setConfig(data)
      setVoiceMap(data.voice_map || {})
      savedVoiceMapRef.current = JSON.stringify(data.voice_map || {})
      setEnabled(data.enabled)
      setDefaultLanguage(data.default_language || 'zh')
      setCloud({
        vendor: data.cloud?.vendor || 'openai',
        base_url: data.cloud?.base_url || '',
        api_key: '',
        model: data.cloud?.model || '',
        voice_id: data.cloud?.voice_id || '',
        extra: data.cloud?.extra || {},
      })
      const enabledLanguages = data.enabled_languages || []
      if (enabledLanguages.length > 0) {
        setPreviewLanguage(current => enabledLanguages.includes(current) ? current : enabledLanguages[0])
      }
    } catch (err) {
      setMessage(err instanceof Error ? err.message : '加载语音配置失败')
      setMessageKind('error')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { void load() }, [load])

  // 试听结果渲染出来后再播放，避免 setTimeout 抢在 <audio> 挂载前导致没声音。
  useEffect(() => {
    const audio = previewAudioRef.current
    if (!previewResult || !audio) return
    audio.currentTime = 0
    void audio.play().catch((err: DOMException) => {
      // NotAllowedError 才是自动播放被拦；其它错误通常是音频压根没加载成功（CSP/格式）。
      setPlaybackHint(err?.name === 'NotAllowedError'
        ? '浏览器拦截了自动播放，点播放器上的播放按钮即可听到结果'
        : `音频播放失败：${err?.message || err?.name || '浏览器无法解码这段音频'}`)
    })
  }, [previewResult])

  useEffect(() => () => {
    if (previewUrlRef.current) URL.revokeObjectURL(previewUrlRef.current)
    previewUrlRef.current = ''
  }, [])

  const languages = useMemo(() => {
    const codes = new Set<string>(FIXED_LANGUAGES)
    for (const voice of config?.voices || []) {
      if (voice.language) codes.add(voice.language)
    }
    for (const code of Object.keys(voiceMap)) {
      if (code) codes.add(code)
    }
    return Array.from(codes)
  }, [config?.voices, voiceMap])

  // voiceLanguages 只统计音色库里真实存在的语言，避免把没有音色资产的语言当可选项。
  const voiceLanguages = useMemo(() => {
    const codes = new Set<string>()
    for (const voice of config?.voices || []) {
      if (voice.language) codes.add(voice.language)
    }
    return Array.from(codes)
  }, [config?.voices])

  const enabledLanguages = useMemo(
    () => languages.filter(code => voiceMap[code]?.enabled && voiceMap[code]?.voice),
    [languages, voiceMap],
  )
  const defaultLanguageOptions = useMemo(() => {
    if (voiceLanguages.length === 0) return languages
    return languages.filter(code => voiceLanguages.includes(code) || code === defaultLanguage)
  }, [languages, voiceLanguages, defaultLanguage])
  const previewLanguageOptions = enabledLanguages.length > 0
    ? enabledLanguages
    : voiceLanguages.length > 0 ? voiceLanguages : languages
  const addVoiceOptions = addLanguage ? voicesForLanguage(addLanguage) : []
  const hasUnsavedVoice = config !== null && JSON.stringify(voiceMap) !== savedVoiceMapRef.current

  const vendors = config?.cloud_vendors || []
  const activeVendor = vendors.find(vendor => vendor.id === cloud.vendor)
  const translateAssets = config?.translate || []

  const currentEngine = config?.engines?.find(engine => engine.id === config?.engine_id)
  // 试听会通过后端 Ensure 自动拉引擎，只有连续启动失败进入冷却时才必须先手动处理。
  const localEngineCooling = !!currentEngine && currentEngine.state === 'cooling'

  function voicesForLanguage(language: string) {
    return (config?.voices || []).filter(voice => voice.language === language)
  }

  function updateBinding(language: string, patch: Partial<TTSVoiceBinding>) {
    setVoiceMap(prev => {
      const next = { ...prev }
      const current = next[language] || { voice: '', enabled: false }
      next[language] = { ...current, ...patch }
      if (next[language].voice === '') next[language].enabled = false
      return next
    })
  }

  function cloudValue(key: string) {
    if (COMMON_CLOUD_KEYS.includes(key)) {
      return (cloud as unknown as Record<string, string>)[key] || ''
    }
    return cloud.extra[key] || ''
  }

  function setCloudValue(key: string, value: string) {
    if (COMMON_CLOUD_KEYS.includes(key)) {
      setCloud(prev => ({ ...prev, [key]: value }))
      return
    }
    setCloud(prev => ({ ...prev, extra: { ...prev.extra, [key]: value } }))
  }

  function selectVendor(id: string) {
    const preset = vendors.find(vendor => vendor.id === id)
    setCloud(prev => {
      const extra: Record<string, string> = {}
      for (const field of preset?.fields || []) {
        if (!COMMON_CLOUD_KEYS.includes(field.key) && field.default) extra[field.key] = field.default
      }
      return {
        vendor: id,
        base_url: preset?.base_url || '',
        model: preset?.model || '',
        voice_id: preset?.voice_id || '',
        api_key: prev.vendor === id ? prev.api_key : '',
        extra: prev.vendor === id ? { ...prev.extra, ...extra } : extra,
      }
    })
  }

  function cloudPlaceholder(field: TTSCloudField) {
    if (field.secret && (config?.cloud?.secrets_set || []).includes(field.key)) {
      return '已保存，留空保持不变'
    }
    return field.placeholder || ''
  }

  async function handleSave() {
    setBusy('save')
    setMessage('')
    try {
      const payloadMap: Record<string, TTSVoiceBinding> = {}
      for (const [language, binding] of Object.entries(voiceMap)) {
        payloadMap[language] = { voice: binding.voice || '', enabled: !!binding.enabled }
      }
      const result = await saveTTSVoiceConfig({
        enabled,
        voice_map: payloadMap,
        default_language: defaultLanguage,
        cloud: {
          vendor: cloud.vendor,
          provider: cloud.vendor,
          base_url: cloud.base_url,
          api_key: cloud.api_key,
          model: cloud.model,
          voice_id: cloud.voice_id,
          extra: cloud.extra,
        },
      })
      setMessage(result.message || '语音配置已保存')
      setMessageKind('success')
      await load(true)
    } catch (err) {
      setMessage(err instanceof Error ? err.message : '保存语音配置失败')
      setMessageKind('error')
    } finally {
      setBusy('')
    }
  }

  async function handleEngine(id: string, action: 'start' | 'stop' | 'unload') {
    setBusy(`${action}:${id}`)
    setMessage('')
    try {
      const result = await controlTTSEngine({ id, action })
      setConfig(prev => prev ? { ...prev, engines: result.engines } : prev)
      showMessage(action === 'start' ? '引擎已启动' : action === 'unload' ? '权重已卸载，空壳进程保留' : '引擎已停止')
    } catch (err) {
      showMessage(err instanceof Error ? err.message : '引擎操作失败', 'error')
    } finally {
      setBusy('')
    }
  }

  async function handleEngineUpdate(engine: TTSEngineStatus, patch: { idle_timeout_sec?: number; prewarm?: boolean; unload_mode?: 'process' | 'weights' }) {
    setBusy(`update:${engine.id}`)
    try {
      const result = await controlTTSEngine({ id: engine.id, action: 'update', ...patch })
      setConfig(prev => prev ? { ...prev, engines: result.engines } : prev)
      showMessage('引擎参数已保存')
    } catch (err) {
      showMessage(err instanceof Error ? err.message : '更新引擎参数失败', 'error')
    } finally {
      setBusy('')
    }
  }

  async function handlePreview(providerOverride?: 'local' | 'cloud') {
    const provider = providerOverride || previewProvider
    setBusy('preview')
    setMessage('')
    setPlaybackHint('')
    setPreviewResult(null)
    try {
      const result = await previewTTS({
        text: previewText,
        language: previewLanguage,
        provider,
        // 本地试听带上页面当前选择（含尚未保存的改动），否则只会用磁盘里已保存的映射。
        voice: provider === 'local' ? voiceMap[previewLanguage]?.voice || undefined : undefined,
        vendor: provider === 'cloud' ? cloud.vendor : undefined,
        base_url: provider === 'cloud' ? cloud.base_url : undefined,
        api_key: provider === 'cloud' ? cloud.api_key : undefined,
        model: provider === 'cloud' ? cloud.model : undefined,
        voice_id: provider === 'cloud' ? cloud.voice_id : undefined,
        extra: provider === 'cloud' ? cloud.extra : undefined,
      })
      const url = audioObjectURL(result.audio_base64, result.format)
      if (previewUrlRef.current) URL.revokeObjectURL(previewUrlRef.current)
      previewUrlRef.current = url
      setPlaybackHint('')
      setPreviewResult({
        url,
        duration_ms: result.duration_ms,
        chars: result.chars,
        voice: result.voice,
        provider: result.provider,
      })
    } catch (err) {
      showMessage(err instanceof Error ? err.message : '试听失败', 'error')
    } finally {
      setBusy('')
    }
  }

  async function handleTranslateTest() {
    setBusy('translate-test')
    setMessage('')
    setTranslateResult(null)
    try {
      const result = await testTTSTranslate({
        text: translateText,
        source: translateTarget === 'zh' ? 'ja' : 'zh',
        target: translateTarget,
      })
      setTranslateResult({ translated: result.translated, duration_ms: result.duration_ms })
    } catch (err) {
      showMessage(err instanceof Error ? err.message : '翻译试跑失败', 'error')
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="aurora-bg min-h-screen space-y-6 p-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <div className="flex items-center gap-3">
            <h1 className="text-2xl font-bold text-gradient">语音配置</h1>
            <span className={`badge ${enabled ? 'badge-success' : ''}`}>{enabled ? '语音已启用' : '语音未启用'}</span>
            {enabledLanguages.length === 0 && enabled && (
              <span className="badge badge-warning">未配置音色，语音不可用</span>
            )}
          </div>
          <p className="mt-1 text-sm text-muted-foreground">
            语言 → 音色映射决定模型能选哪些语言；音色参考音频与 prompt 只在本页维护，不会出现在工具里
          </p>
        </div>
        <div className="flex items-center gap-2">
          <label className="flex items-center gap-2 text-sm text-muted-foreground">
            <input type="checkbox" checked={enabled} onChange={e => setEnabled(e.target.checked)} />
            启用语音
          </label>
          <button onClick={() => void load()} className="btn btn-outline" disabled={loading}>
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </button>
          {hasUnsavedVoice && <span className="badge badge-warning">音色有未保存的修改</span>}
          <button onClick={() => void handleSave()} className="btn btn-primary" disabled={!!busy}>
            {busy === 'save' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
            保存语音配置
          </button>
        </div>
      </div>

      {message && (
        <div
          className={`card flex items-center justify-between p-4 text-sm ${messageKind === 'error' ? 'border-destructive/30 bg-destructive/10 text-destructive' : 'border-blue-500/20 bg-blue-500/8 text-blue-700'}`}
          role="alert"
        >
          <span className="font-medium">{message}</span>
          <button onClick={() => setMessage('')} className="rounded-lg px-2 text-lg leading-none opacity-70 hover:opacity-100">×</button>
        </div>
      )}

      {enabled && !voiceMap.zh?.voice && (
        <div className="card flex items-center gap-3 border-amber-500/30 p-4 text-sm text-amber-700">
          <AlertTriangle className="h-4 w-4" />
          未配置中文音色，中文语音不可用；默认语言不会自动切换到日语或其他语言。
        </div>
      )}

      {enabledLanguages.length === 0 && (
        <div className="card flex items-center gap-3 border-amber-500/30 p-4 text-sm text-amber-700">
          <AlertTriangle className="h-4 w-4" />
          未配置音色，语音不可用：send_voice 不会暴露给模型；不会自动切换到其他语言。
        </div>
      )}

      {/* 引擎 / 服务商 */}
      <section className="space-y-4">
        <div className="flex items-center gap-2">
          <Server className="h-4 w-4 text-primary" />
          <h2 className="text-base font-semibold">引擎 / 服务商</h2>
          <span className="text-xs text-muted-foreground">
            空闲显存：{config?.vram_free_mib && config.vram_free_mib >= 0 ? `${config.vram_free_mib} MiB` : '未知'}
          </span>
        </div>
        <div className="grid gap-4 xl:grid-cols-2">
          {(config?.engines || []).length === 0 && (
            <div className="card flex items-center gap-3 border-amber-500/30 p-5 text-sm text-amber-700">
              <AlertTriangle className="h-4 w-4" />
              未发现 models/TTS/engines 下的 engine.yaml
            </div>
          )}
          {(config?.engines || []).map(engine => (
            <div key={engine.id} className="card p-5">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="flex items-start gap-3">
                  <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-primary/10 text-primary">
                    <Mic className="h-5 w-5" />
                  </div>
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-semibold">{engine.display_name || engine.id}</span>
                      <span className={`badge ${engineTone(engine.state)}`}>
                        {engineStateLabel(engine.state)}
                      </span>
                      {engine.managed && <span className="badge badge-primary">本程序托管</span>}
                    </div>
                    <div className="mt-1 text-xs text-muted-foreground">
                      端口 {engine.port} · 预计占用 {engine.vram_mb} MiB 显存 / {engine.rss_mb} MiB 内存
                    </div>
                    <div className="mt-1 text-xs text-muted-foreground">
                      能力 {engine.capabilities?.join('、') || '-'} · 语言 {engine.languages?.map(languageLabel).join('、') || '-'}
                    </div>
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  {engine.state === 'running' && engine.unload_mode === 'weights' && (
                    <button className="btn btn-outline" disabled={!!busy} onClick={() => void handleEngine(engine.id, 'unload')}>
                      {busy === `unload:${engine.id}` ? <Loader2 className="h-4 w-4 animate-spin" /> : <Zap className="h-4 w-4" />}
                      卸权重
                    </button>
                  )}
                  {engine.state === 'running' || engine.state === 'idle' ? (
                    <button className="btn btn-outline" disabled={!!busy} onClick={() => void handleEngine(engine.id, 'stop')}>
                      {busy === `stop:${engine.id}` ? <Loader2 className="h-4 w-4 animate-spin" /> : <Square className="h-4 w-4" />}
                      停止
                    </button>
                  ) : (
                    <button className="btn btn-primary" disabled={!!busy} onClick={() => void handleEngine(engine.id, 'start')}>
                      {busy === `start:${engine.id}` ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                      启动
                    </button>
                  )}
                </div>
              </div>
              <div className="mt-4 grid gap-3 sm:grid-cols-2">
                <label className="text-xs text-muted-foreground">
                  空闲卸载（秒，0 = 不卸载）
                  <input
                    type="number"
                    className="input mt-1 w-full"
                    defaultValue={engine.idle_timeout_sec}
                    min={0}
                    onBlur={e => {
                      const value = parseInt(e.target.value, 10)
                      if (!Number.isNaN(value) && value !== engine.idle_timeout_sec) {
                        void handleEngineUpdate(engine, { idle_timeout_sec: value })
                      }
                    }}
                  />
                </label>
                <label className="flex h-[38px] items-center gap-2 self-end text-xs text-muted-foreground">
                  <input
                    type="checkbox"
                    className="h-4 w-4"
                    defaultChecked={engine.prewarm}
                    onChange={e => void handleEngineUpdate(engine, { prewarm: e.target.checked })}
                  />
                  启动后预热
                </label>
                <label className="text-xs text-muted-foreground">
                  空闲卸载策略
                  <select
                    className="input mt-1 w-full"
                    value={engine.unload_mode || 'process'}
                    disabled={!!busy}
                    onChange={e => void handleEngineUpdate(engine, { unload_mode: e.target.value as 'process' | 'weights' })}
                  >
                    <option value="process">process：杀进程，0 占用，冷启慢</option>
                    <option value="weights">weights：保留空壳，只卸权重，冷启快</option>
                  </select>
                </label>
              </div>
              <p className="mt-2 text-xs text-muted-foreground">
                预热文本：{engine.prewarm_text || '（未配置）'} · 连续 2 次启动失败会进入冷却
              </p>
            </div>
          ))}

          <div className="card p-5">
            <div className="flex items-start gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-accent/10 text-accent">
                <Cloud className="h-5 w-5" />
              </div>
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-semibold">云端语音</span>
                  <span className="badge">
                    {activeVendor?.adapter === 'unsupported'
                      ? '试听适配器未接入'
                      : cloud.api_key || (config?.cloud?.secrets_set || []).includes('api_key')
                        ? '密钥已配置'
                        : '未配置密钥'}
                  </span>
                </div>
                <p className="mt-1 text-xs text-muted-foreground">
                  每个厂商使用独立字段；保存前可直接用当前填写的值试听一句。
                </p>
              </div>
            </div>

            <div className="mt-4 grid gap-3 sm:grid-cols-2">
              <label className="text-xs text-muted-foreground sm:col-span-2">
                厂商
                <select className="input mt-1 w-full" value={cloud.vendor} onChange={e => selectVendor(e.target.value)}>
                  {vendors.map(vendor => (
                    <option key={vendor.id} value={vendor.id}>{vendor.label}</option>
                  ))}
                </select>
              </label>
              {(activeVendor?.fields || []).map(field => (
                <label key={field.key} className="text-xs text-muted-foreground">
                  {field.label}
                  <input
                    type={field.secret ? 'password' : 'text'}
                    className="input mt-1 w-full"
                    value={cloudValue(field.key)}
                    placeholder={cloudPlaceholder(field)}
                    onChange={e => setCloudValue(field.key, e.target.value)}
                  />
                </label>
              ))}
            </div>
            {activeVendor?.help && (
              <p className={`mt-3 text-xs ${activeVendor.adapter === 'unsupported' ? 'text-amber-600' : 'text-muted-foreground'}`}>
                {activeVendor.help}
              </p>
            )}
            <button
              className="btn btn-outline mt-3"
              disabled={!!busy || activeVendor?.adapter === 'unsupported' || !previewText.trim()}
              onClick={() => { setPreviewProvider('cloud'); void handlePreview('cloud') }}
              title={activeVendor?.adapter === 'unsupported' ? '该厂商的试听适配器尚未接入' : '用当前填写的云端字段试听'}
            >
              {busy === 'preview' && previewProvider === 'cloud' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
              试听云端（使用上方字段）
            </button>
          </div>
        </div>
      </section>

      {/* 语言映射 */}
      <section className="card p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <Languages className="h-4 w-4 text-primary" />
            <h2 className="text-base font-semibold">语言 → 音色</h2>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <label className="flex items-center gap-2 text-xs text-muted-foreground">
              默认语言
              <select className="input" value={defaultLanguage} onChange={e => { setDefaultLanguage(e.target.value); setPreviewLanguage(e.target.value) }}>
                {defaultLanguageOptions.map(code => (
                  <option key={code} value={code}>
                    {languageLabel(code)}{!voiceLanguages.includes(code) ? '（无音色）' : ''}
                  </option>
                ))}
              </select>
            </label>
            <button className="btn btn-outline" onClick={() => setShowAddVoice(value => !value)}>
              <Plus className="h-4 w-4" />
              新增语言/音色
            </button>
          </div>
        </div>
        <p className="mt-2 text-xs text-muted-foreground">
          只显示已启用且有音色的语言；这些语言才会出现在 send_voice 的 enum 里。切换音色后需点右上角“保存语音配置”才会写回配置，试听会直接用当前选择。
        </p>
        {enabledLanguages.length === 0 ? (
          <div className="mt-4 rounded-xl border border-border/60 p-4 text-sm text-muted-foreground">
            尚未配置音色，语音不可用。把 voice.yaml 与参考音频放到
            {' '}{config?.voices_dir || 'models/TTS/voices'}/&lt;语言&gt;/&lt;音色&gt;/ 后刷新，或点上方“新增语言/音色”。
          </div>
        ) : (
          <div className="mt-4 overflow-x-auto">
            <table className="w-full table-fixed text-sm">
              <thead>
                <tr className="text-left text-xs text-muted-foreground">
                  <th className="w-[80px] pb-2">语言</th>
                  <th className="w-[190px] pb-2">音色</th>
                  <th className="pb-2">音色说明</th>
                  <th className="w-[56px] pb-2">操作</th>
                </tr>
              </thead>
              <tbody>
                {enabledLanguages.map(code => {
                  const options = voicesForLanguage(code)
                  const binding = voiceMap[code] || { voice: '', enabled: false }
                  const selected = config?.voices?.find(voice => voice.name === binding.voice)
                  return (
                    <tr key={code} className="border-t border-border/60">
                      <td className="py-2 pr-3 font-medium">{languageLabel(code)}</td>
                      <td className="py-2 pr-3">
                        <select
                          className="input w-full"
                          value={binding.voice || ''}
                          onChange={e => updateBinding(code, { voice: e.target.value, enabled: e.target.value !== '' })}
                        >
                          {options.length === 0 && <option value="">（该语言暂无音色资产）</option>}
                          {options.map(voice => (
                            <option key={voice.name} value={voice.name}>{voice.display_name || voice.name}</option>
                          ))}
                          {binding.voice && !options.some(voice => voice.name === binding.voice) && (
                            <option value={binding.voice}>{binding.voice}（音色库里未找到）</option>
                          )}
                        </select>
                      </td>
                      <td className="truncate py-2 pr-3 text-xs text-muted-foreground" title={selected?.description || undefined}>
                        {selected?.description || '音色资产仅本页可见'}
                      </td>
                      <td className="py-2 text-xs">
                        <button className="text-muted-foreground hover:text-danger" onClick={() => updateBinding(code, { voice: '', enabled: false })}>
                          移除
                        </button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
        {showAddVoice && (
          <div className="mt-3 rounded-xl border border-border/60 p-3">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium">新增语言 / 音色</span>
              <button className="text-xs text-muted-foreground" onClick={() => setShowAddVoice(false)}>收起</button>
            </div>
            {voiceLanguages.length === 0 ? (
              <p className="mt-2 text-xs text-muted-foreground">
                音色库里还没有任何语言：把 voice.yaml 与参考音频放到 {config?.voices_dir || 'models/TTS/voices'}/&lt;语言&gt;/&lt;音色&gt;/ 后点刷新。
              </p>
            ) : (
              <div className="mt-2 flex flex-wrap items-end gap-2 text-xs">
                <label className="text-muted-foreground">
                  语言
                  <select
                    className="input mt-1"
                    value={addLanguage}
                    onChange={e => { setAddLanguage(e.target.value); setAddVoice('') }}
                  >
                    <option value="">选择语言</option>
                    {voiceLanguages.map(code => (
                      <option key={code} value={code}>
                        {languageLabel(code)}{enabledLanguages.includes(code) ? '（已启用）' : ''}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="text-muted-foreground">
                  音色
                  <select
                    className="input mt-1"
                    value={addVoice}
                    disabled={!addLanguage}
                    onChange={e => setAddVoice(e.target.value)}
                  >
                    <option value="">{addLanguage ? '选择音色' : '先选语言'}</option>
                    {addVoiceOptions.map(voice => (
                      <option key={voice.name} value={voice.name}>{voice.display_name || voice.name}</option>
                    ))}
                  </select>
                </label>
                <button
                  className="btn btn-outline"
                  disabled={!addLanguage || !addVoice}
                  onClick={() => {
                    updateBinding(addLanguage, { voice: addVoice, enabled: true })
                    setAddVoice('')
                    setShowAddVoice(false)
                  }}
                >
                  添加
                </button>
                <span className="text-muted-foreground">添加后记得点右上角“保存语音配置”才会生效</span>
              </div>
            )}
          </div>
        )}
      </section>

      {/* 试听 */}
      <section className="card p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <Volume2 className="h-4 w-4 text-primary" />
            <h2 className="text-base font-semibold">试听</h2>
            {previewProvider === 'local' && (
              <span className="text-xs text-muted-foreground">使用页面上当前选择的音色，无需先保存</span>
            )}
          </div>
          <div className="flex items-center gap-2 text-xs">
            <select className="input" value={previewProvider} onChange={e => setPreviewProvider(e.target.value as 'local' | 'cloud')}>
              <option value="local">本地引擎</option>
              <option value="cloud">云端</option>
            </select>
            <select className="input" value={previewLanguage} onChange={e => setPreviewLanguage(e.target.value)}>
              {previewLanguageOptions.map(code => (
                <option key={code} value={code}>{languageLabel(code)}</option>
              ))}
            </select>
          </div>
        </div>
        <div className="mt-3 flex flex-col gap-3 sm:flex-row">
          <input className="input flex-1" value={previewText} onChange={e => setPreviewText(e.target.value)} placeholder="输入要试听的文本" />
          <button
            className="btn btn-primary"
            disabled={!!busy || !previewText.trim() || (previewProvider === 'local' && localEngineCooling)}
            onClick={() => void handlePreview()}
            title={previewProvider === 'local' && localEngineCooling ? '本地引擎连续启动失败已进入冷却，请先手动启动' : undefined}
          >
            {busy === 'preview' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
            合成并播放
          </button>
        </div>
        {previewProvider === 'local' && localEngineCooling && (
          <p className="mt-2 text-xs text-amber-600">本地引擎处于冷却（连续启动失败），请先在上方手动启动成功后再试听。</p>
        )}
        {previewProvider === 'local' && currentEngine && !localEngineCooling && currentEngine.state !== 'running' && (
          <p className="mt-2 text-xs text-muted-foreground">
            本地引擎当前{currentEngine.state === 'idle' ? '已卸载权重（空壳进程保留）' : '未运行'}，试听会自动拉起，首次可能需要十几秒。
          </p>
        )}
        {previewResult && (
          <div className="mt-4 space-y-2">
            <audio
              ref={previewAudioRef}
              controls
              preload="auto"
              src={previewResult.url}
              className="w-full max-w-lg"
              onError={() => setPlaybackHint('音频加载失败：浏览器没能加载这段音频（安全策略或格式不支持）')}
            />
            <p className="text-xs text-muted-foreground">
              音色 {previewResult.voice || '默认'} · {previewResult.provider} · {previewResult.chars} 字 · 耗时 {previewResult.duration_ms} ms
            </p>
            {playbackHint && <p className="text-xs text-amber-600">{playbackHint}</p>}
          </div>
        )}
      </section>

      {/* 专用翻译资产 */}
      <section className="card p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <Languages className="h-4 w-4 text-primary" />
            <h2 className="text-base font-semibold">专用翻译模型</h2>
            <span className="badge">{translateAssets.length > 0 ? `${translateAssets.length} 个资产` : '未发现资产'}</span>
          </div>
        </div>
        <p className="mt-2 text-xs text-muted-foreground">
          翻译只使用 {config?.translate_dir || 'models/translate'}/&lt;name&gt;/ 下的 translate.yaml + gguf；
          没有资产时不翻译，直接按原文语言合成（日志 translate_unavailable），不会改用模型池里的通用模型。
        </p>
        {translateAssets.length === 0 ? (
          <div className="mt-3 flex items-center gap-2 rounded-xl border border-amber-500/30 p-3 text-xs text-amber-700">
            <AlertTriangle className="h-4 w-4" />
            未发现专用翻译资产：把 Q4_K_M 等 llama.cpp 兼容 gguf 与 translate.yaml 放进该目录后重启即可自动发现。
          </div>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="text-left text-xs text-muted-foreground">
                  <th className="pb-2">资产</th>
                  <th className="pb-2">语言对</th>
                  <th className="pb-2">引擎状态</th>
                  <th className="pb-2">显存</th>
                </tr>
              </thead>
              <tbody>
                {translateAssets.map(asset => (
                  <tr key={asset.name} className="border-t border-border/60">
                    <td className="py-2 pr-3">
                      <div className="font-medium">{asset.display_name || asset.name}</div>
                      <div className="text-xs text-muted-foreground">端口 {asset.port} · priority {asset.priority}</div>
                    </td>
                    <td className="py-2 pr-3 text-xs text-muted-foreground">
                      {asset.languages.map(pair => `${pair.source}→${pair.target}`).join('、')}
                    </td>
                    <td className="py-2 pr-3">
                      <span className={`badge ${engineTone(asset.state)}`}>{engineStateLabel(asset.state)}</span>
                    </td>
                    <td className="py-2 text-xs text-muted-foreground">{asset.vram_mb} MiB</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <div className="mt-3 flex flex-col gap-3 sm:flex-row">
          <input className="input flex-1" value={translateText} onChange={e => setTranslateText(e.target.value)} placeholder="输入一句用于验证" />
          <select className="input sm:w-32" value={translateTarget} onChange={e => setTranslateTarget(e.target.value)}>
            <option value="zh">中文</option>
            <option value="ja">日语</option>
            <option value="en">英语</option>
          </select>
          <button className="btn btn-outline" disabled={!!busy || !translateText.trim() || translateAssets.length === 0} onClick={() => void handleTranslateTest()}>
            {busy === 'translate-test' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Zap className="h-4 w-4" />}
            试跑一句
          </button>
        </div>
        {translateResult && (
          <div className="mt-3 rounded-xl border border-border/60 p-3 text-sm">
            <p>{translateResult.translated}</p>
            <p className="mt-1 text-xs text-muted-foreground">耗时 {translateResult.duration_ms} ms</p>
          </div>
        )}
      </section>

      <div className="flex items-center gap-2 text-xs text-muted-foreground">
        <CheckCircle2 className="h-3.5 w-3.5" />
        引擎生命周期：空闲超时卸载、预热、显存不足按 priority 降级；连续两次启动失败进入冷却。
      </div>
    </div>
  )
}
