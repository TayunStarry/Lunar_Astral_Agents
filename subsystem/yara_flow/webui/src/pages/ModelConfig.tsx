import { useState, useEffect, useCallback, useMemo, useRef, Fragment } from 'react'
import {
  Plus,
  Save,
  Trash2,
  Zap,
  X,
  Check,
  ChevronsUpDown,
  Eye,
  EyeOff,
  Copy,
  RefreshCw,
  Cpu,
  Search,
  Server,
  SlidersHorizontal,
  Wrench,
  Link2,
  Settings2,
  ArrowUpDown,
  ArrowUp,
  ArrowDown,
  AlertTriangle,
  Star,
} from 'lucide-react'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogClose } from '../components/ui/dialog'
import {
  fetchLLMConfig,
  saveLLMConfig,
  testConnection,
  fetchProviderModels,
} from '../lib/api'
import type { LLMConfig, APIProvider, ModelEntry, ModelTaskConfig, TaskConfig } from '../types/api'

// ── 提供商模板（常用模型提供商的预设信息） ──
interface ProviderTemplate {
  id: string
  displayName: string
  name: string
  baseUrl: string
  clientType: string
  help: string
}

const PROVIDER_TEMPLATES: ProviderTemplate[] = [
  { id: 'openai', displayName: 'OpenAI (官方)', name: 'OpenAI', baseUrl: 'https://api.openai.com/v1', clientType: 'openai', help: '从 platform.openai.com 获取 API Key，通常以 sk- 开头' },
  { id: 'deepseek', displayName: 'DeepSeek', name: 'DeepSeek', baseUrl: 'https://api.deepseek.com', clientType: 'openai', help: '从 platform.deepseek.com 获取 API Key' },
  { id: 'siliconflow', displayName: '硅基流动 (SiliconFlow)', name: 'SiliconFlow', baseUrl: 'https://api.siliconflow.cn/v1', clientType: 'openai', help: '从 cloud.siliconflow.cn 获取 API Key' },
  { id: 'zhipu', displayName: '智谱AI (GLM)', name: '智谱AI', baseUrl: 'https://open.bigmodel.cn/api/paas/v4', clientType: 'openai', help: '从 open.bigmodel.cn 获取 API Key' },
  { id: 'moonshot', displayName: '月之暗面 (Kimi)', name: 'Moonshot', baseUrl: 'https://api.moonshot.cn/v1', clientType: 'openai', help: '从 platform.moonshot.cn 获取 API Key' },
  { id: 'qwen', displayName: '通义千问 (DashScope)', name: '通义千问', baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1', clientType: 'openai', help: '从 dashscope.console.aliyun.com 获取 API Key' },
  { id: 'openrouter', displayName: 'OpenRouter', name: 'OpenRouter', baseUrl: 'https://openrouter.ai/api/v1', clientType: 'openai', help: '从 openrouter.ai 获取 API Key，可用多种模型' },
  { id: 'gemini', displayName: 'Google Gemini', name: 'Gemini', baseUrl: 'https://generativelanguage.googleapis.com/v1beta', clientType: 'gemini', help: '从 makersuite.google.com 获取 API Key' },
  { id: 'custom', displayName: '自定义', name: '', baseUrl: '', clientType: 'openai', help: '手动填写 API 地址和密钥' },
]

const TASK_TYPES: Array<{ key: string; label: string; desc: string; required?: boolean }> = [
  { key: 'replyer', label: '回复生成', desc: '日常对话回复', required: true },
  { key: 'planner', label: '决策规划', desc: '意图识别和计划', required: true },
  { key: 'tool_use', label: '工具调用', desc: '聊天侧单步工具调用', required: true },
  { key: 'omni', label: '全模态', desc: '心灵自主循环统一模型档（思考/日记/发言/看片），不含办公' },
  { key: 'office', label: '办公', desc: '办公循环（写文件/改代码/跑命令/多步任务）：要聪明、上下文长的模型，上下文太小或太弱扛不住；留空＝关闭办公' },
  { key: 'vlm', label: '视觉识别', desc: '图片理解和表情分析' },
  { key: 'voice', label: '语音处理', desc: 'ASR 语音转文字' },
  { key: 'embedding', label: '向量嵌入', desc: '文本向量化（经历语义召回），单一模型' },
  { key: 'rerank', label: '重排序', desc: '经历检索精排，单一模型' },
]

// 单模型任务（无模型池/无选择策略）：embedding、rerank
const SINGLE_MODEL_TASKS = ['embedding', 'rerank']

const STRATEGIES = [
  { value: 'random', label: '随机选择' },
  { value: 'balance', label: '负载均衡' },
  { value: 'first', label: '优先第一个' },
]

// 客户端协议的中文标签（配置值仍是 openai / anthropic / gemini / local）
const CLIENT_TYPE_LABELS: Record<string, string> = {
  openai: 'OpenAI 兼容',
  anthropic: 'Anthropic',
  gemini: 'Gemini',
  local: '本地模型',
}

export function ModelConfig() {
  const [config, setConfig] = useState<LLMConfig | null>(null)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState('')
  const [activeTab, setActiveTab] = useState<'providers' | 'models' | 'tasks'>('providers')

  // 提供商编辑状态
  const [editDialogOpen, setEditDialogOpen] = useState(false)
  const [editingProvider, setEditingProvider] = useState<APIProvider | null>(null)
  const [editingIndex, setEditingIndex] = useState<number | null>(null)
  const [selectedTemplate, setSelectedTemplate] = useState('custom')
  const [templateOpen, setTemplateOpen] = useState(false)
  const [showApiKey, setShowApiKey] = useState(false)
  const [testingProviders, setTestingProviders] = useState<Set<string>>(new Set())
  const [testResults, setTestResults] = useState<Map<string, { network_ok: boolean; api_key_valid: boolean; latency_ms: number; error: string }>>(new Map())

  // 模型编辑状态
  const [modelDialogOpen, setModelDialogOpen] = useState(false)
  const [editingModelIndex, setEditingModelIndex] = useState<number | null>(null)
  const [editingModel, setEditingModel] = useState<ModelEntry>({ name: '', model_identifier: '', api_provider: '' })
  const [remoteModels, setRemoteModels] = useState<Array<{ id: string; name: string; owned_by?: string }>>([])
  const [searchingModels, setSearchingModels] = useState(false)

  // 任务模型选择器状态
  const [taskPickerOpen, setTaskPickerOpen] = useState(false)
  const [taskPickerKey, setTaskPickerKey] = useState('')
  const [taskSearchQuery, setTaskSearchQuery] = useState('')
  const [modelSortField, setModelSortField] = useState<'name' | 'provider' | 'status' | 'identifier' | null>(null)
  const [modelSortDir, setModelSortDir] = useState<'asc' | 'desc'>('asc')
  const [modelIdSearch, setModelIdSearch] = useState('')
  const [modelSearchQuery, setModelSearchQuery] = useState('')
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false)
  // 拖拽只记录模型名与所属任务，不使用下标：模型池里可能有已被删除/无效的模型，
  // 显示下标和 model_list 下标会错位，按下标写回会把别的模型挪走。
  const dragPayloadRef = useRef<{ taskKey: string; modelName: string } | null>(null)
  const dropMarkRef = useRef<{ taskKey: string; index: number } | null>(null)
  const [dropMark, setDropMark] = useState<{ taskKey: string; index: number } | null>(null)
  const pointerDragRef = useRef<{ pointerId: number; startX: number; startY: number; active: boolean; taskKey: string; modelName: string } | null>(null)
  // 指针事件监听器在挂载时注册，用 ref 拿到每帧最新的放置逻辑（避免闭包捕获初始 config）
  const canDropRef = useRef<(taskKey: string) => boolean>(() => false)
  const applyModelDropRef = useRef<((payload: { taskKey: string; modelName: string }, targetTaskKey: string, displayIndex: number) => void) | null>(null)
  const dragJustEndedRef = useRef(false)
  const pendingTaskSaveRef = useRef<Set<string>>(new Set())
  const taskSaveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [deleteConfirmModel, setDeleteConfirmModel] = useState<{ name: string; origIdx: number } | null>(null)
  const [saveState, setSaveState] = useState<'idle' | 'dirty' | 'saving' | 'saved' | 'error'>('idle')
  const templateDropdownRef = useRef<HTMLDivElement>(null)
  // 自动保存：跟踪最新配置、跳过程序化加载、避免并发保存
  const configRef = useRef<LLMConfig | null>(null)
  const skipAutoSaveRef = useRef(false)
  const savingRef = useRef(false)
  const pendingSaveRef = useRef(false)
  const autoSaveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  useEffect(() => { loadConfig() }, [])
  // 配置任意变化（删除模型、改任务分配、改提供商）后 800ms 自动保存整份配置
  useEffect(() => {
    configRef.current = config
    if (!config) return
    if (skipAutoSaveRef.current) {
      skipAutoSaveRef.current = false
      return
    }
    setSaveState('dirty')
    if (autoSaveTimerRef.current) clearTimeout(autoSaveTimerRef.current)
    autoSaveTimerRef.current = setTimeout(() => {
      if (configRef.current) void persist(configRef.current, true)
    }, 800)
    return () => {
      if (autoSaveTimerRef.current) clearTimeout(autoSaveTimerRef.current)
    }
  }, [config])
  useEffect(() => {
    if (!templateOpen) return
    const handler = (e: MouseEvent) => {
      if (templateDropdownRef.current && !templateDropdownRef.current.contains(e.target as Node)) {
        setTemplateOpen(false)
      }
    }
    document.addEventListener('mousedown', handler)
    return () => document.removeEventListener('mousedown', handler)
  }, [templateOpen])

  async function loadConfig() {
    try {
      setLoading(true)
      const data = await fetchLLMConfig()
      skipAutoSaveRef.current = true
      setConfig(data.config as LLMConfig)
    } catch (err) {
      setMessage('加载配置失败')
    } finally {
      setLoading(false)
    }
  }

  // 只刷新模型/提供商列表，保留当前页面上还没保存的任务分配编辑。
  // 本地模型页注册新模型后，任务分配页不必整页重载就能看到。
  async function refreshModels() {
    try {
      const data = await fetchLLMConfig()
      const fresh = data.config as LLMConfig
      skipAutoSaveRef.current = true
      setConfig(prev => prev ? { ...prev, models: fresh.models, api_providers: fresh.api_providers } : fresh)
    } catch {
      // 静默失败，不影响当前编辑
    }
  }

  useEffect(() => {
    if (activeTab === 'tasks') void refreshModels()
  }, [activeTab])

  // 保存整份配置（模型列表 + 任务分配 + 提供商一起提交）
  async function persist(configToSave: LLMConfig, silent = false) {
    if (savingRef.current) {
      pendingSaveRef.current = true
      return
    }
    savingRef.current = true
    setSaving(true)
    setSaveState('saving')
    try {
      const result = await saveLLMConfig(configToSave)
      if (!silent) setMessage(result.message || '配置已保存')
      setSaveState('saved')
    } catch (err) {
      console.error('[模型配置] 保存失败', err)
      if (!silent) setMessage('保存失败')
      setSaveState('error')
    } finally {
      savingRef.current = false
      setSaving(false)
      if (pendingSaveRef.current) {
        pendingSaveRef.current = false
        if (configRef.current) void persist(configRef.current, true)
      }
    }
  }

  async function handleSave() {
    if (!config) return
    if (autoSaveTimerRef.current) {
      clearTimeout(autoSaveTimerRef.current)
      autoSaveTimerRef.current = null
    }
    if (taskSaveTimerRef.current) {
      clearTimeout(taskSaveTimerRef.current)
      taskSaveTimerRef.current = null
    }
    pendingTaskSaveRef.current.clear()
    await persist(config)
  }

  // 拖拽只改动了某几个任务的模型池：保存前先读最新配置，只覆盖这些任务的配置，
  // 避免把整份旧快照（例如别处刚注册的本地模型）一起写回去。
  async function flushTaskPoolSave() {
    taskSaveTimerRef.current = null
    const keys = Array.from(pendingTaskSaveRef.current)
    pendingTaskSaveRef.current.clear()
    if (keys.length === 0 || !configRef.current) return
    if (savingRef.current) {
      // 有整份保存正在进行，等它结束后再刷，避免两个 PUT 交错
      for (const key of keys) pendingTaskSaveRef.current.add(key)
      taskSaveTimerRef.current = setTimeout(() => { void flushTaskPoolSave() }, 300)
      return
    }
    savingRef.current = true
    setSaving(true)
    setSaveState('saving')
    try {
      const latest = (await fetchLLMConfig()).config as LLMConfig
      const localTasks = configRef.current.model_task_config
      const merged = { ...(latest.model_task_config || {}) } as ModelTaskConfig
      for (const key of keys) {
        const tc = localTasks?.[key as keyof ModelTaskConfig]
        if (tc) merged[key as keyof ModelTaskConfig] = tc as TaskConfig
      }
      await saveLLMConfig({ ...latest, model_task_config: merged })
      setSaveState('saved')
    } catch (err) {
      console.error('[模型配置] 保存任务模型池失败', err)
      setSaveState('error')
      setMessage('任务模型池保存失败')
    } finally {
      savingRef.current = false
      setSaving(false)
    }
  }

  function scheduleTaskPoolSave(taskKeys: string[]) {
    for (const key of taskKeys) pendingTaskSaveRef.current.add(key)
    setSaveState('dirty')
    if (taskSaveTimerRef.current) clearTimeout(taskSaveTimerRef.current)
    taskSaveTimerRef.current = setTimeout(() => { void flushTaskPoolSave() }, 800)
  }

  // ── 提供商操作 ──
  function openProviderDialog(provider: APIProvider | null, index: number | null) {
    if (provider) {
      setEditingProvider({ ...provider })
    } else {
      setEditingProvider({ name: '', base_url: '', api_key: '', client_type: 'openai', max_retry: 2, timeout: 30, retry_interval: 10 })
    }
    setEditingIndex(index)
    setEditDialogOpen(true)
    // 检测模板匹配
    const matched = PROVIDER_TEMPLATES.find(t => t.baseUrl === provider?.base_url && t.clientType === provider?.client_type)
    setSelectedTemplate(matched?.id || 'custom')
  }

  function applyTemplate(templateId: string) {
    setSelectedTemplate(templateId)
    setTemplateOpen(false)
    const tpl = PROVIDER_TEMPLATES.find(t => t.id === templateId)
    if (tpl && editingProvider) {
      setEditingProvider({
        ...editingProvider,
        name: tpl.name,
        base_url: tpl.baseUrl,
        client_type: tpl.clientType,
      })
    }
  }

  function handleSaveProvider() {
	    if (!editingProvider || !config) return
	    // API Key 允许为空：本地/内网无需鉴权的兼容服务可以直接使用
	    if (!editingProvider.name || !editingProvider.base_url) {
	      setMessage('请填写必要字段：名称、基础URL')
	      return
	    }
	    const providers = [...config.api_providers]
	    const cleaned = { ...editingProvider, max_retry: editingProvider.max_retry || 2, timeout: editingProvider.timeout || 30, retry_interval: editingProvider.retry_interval || 10 }
	    if (editingIndex !== null) {
	      const oldName = providers[editingIndex].name
	      providers[editingIndex] = cleaned
	      // 提供商改名时同步更新模型引用
	      if (oldName !== cleaned.name) {
	        const models = config.models.map(m =>
	          m.api_provider === oldName ? { ...m, api_provider: cleaned.name } : m
	        )
	        setConfig({ ...config, api_providers: providers, models })
	      } else {
	        setConfig({ ...config, api_providers: providers })
	      }
	    } else {
	      // 检查重名
	      if (providers.some(p => p.name === cleaned.name)) {
	        setMessage('提供商名称已存在')
	        return
	      }
	      providers.push(cleaned)
	      setConfig({ ...config, api_providers: providers })
	    }
	    setEditDialogOpen(false)
	    setEditingProvider(null)
	    setEditingIndex(null)
	    setMessage(`提供商 ${cleaned.name} 已添加，记得点击右上角"保存配置"键`)
	  }

  function handleDeleteProvider(index: number) {
	    if (!config) return
	    const providers = config.api_providers.filter((_, i) => i !== index)
	    const providerName = config.api_providers[index].name
	    // 同时删除引用该提供商的模型，以及任务分配中对应模型
	    const deletedModelNames = config.models.filter(m => m.api_provider === providerName).map(m => m.name)
	    const models = config.models.filter(m => m.api_provider !== providerName)
	    const taskConfig = { ...config.model_task_config }
	    for (const key of Object.keys(taskConfig)) {
	      const tc = taskConfig[key as keyof ModelTaskConfig]
	      if (tc && tc.model_list) {
	        taskConfig[key as keyof ModelTaskConfig] = {
	          ...tc,
	          model_list: tc.model_list.filter(m => !deletedModelNames.includes(m)),
	        } as TaskConfig
	      }
	    }
	    setConfig({ ...config, api_providers: providers, models, model_task_config: taskConfig })
	    setMessage(`已删除提供商 ${providerName} 及其关联模型`)
	  }

  async function handleTestConnection(providerName: string) {
    const provider = config?.api_providers.find(p => p.name === providerName)
    if (!provider) return
    setTestingProviders(prev => new Set(prev).add(providerName))
    try {
      const result = await testConnection({ name: provider.name, base_url: provider.base_url, api_key: provider.api_key })
      if (result.result) {
        setTestResults(prev => {
          const next = new Map(prev)
          next.set(providerName, result.result!)
          return next
        })
      }
    } catch (err) {
      // 测试结果已在 provider card 中显示
    } finally {
      setTestingProviders(prev => {
        const next = new Set(prev)
        next.delete(providerName)
        return next
      })
    }
  }

  async function handleTestAll() {
    if (!config) return
    const allProviders = config.api_providers
    if (allProviders.length === 0) return
    await Promise.all(allProviders.map(provider => handleTestConnection(provider.name)))
  }

  // ── 模型操作 ──
  function openModelDialog(index: number | null) {
    if (index !== null && config) {
      setEditingModel({ ...config.models[index] })
    } else {
      setEditingModel({ name: '', model_identifier: '', api_provider: config?.api_providers[0]?.name || '', price_in: 0, price_out: 0, force_stream_mode: false, thinking: 'auto' })
    }
    setEditingModelIndex(index)
    setModelDialogOpen(true)
    setRemoteModels([])
    setModelIdSearch('')
    // 自动搜索当前提供商的全部模型
    const providerName = index !== null && config ? config.models[index].api_provider : (config?.api_providers[0]?.name || '')
    if (providerName) {
      handleSearchAllModels(providerName)
    }
  }

  async function handleSearchAllModels(providerName: string) {
    if (!providerName) return
    try {
      setSearchingModels(true)
      const data = await fetchProviderModels(providerName)
      setRemoteModels(data.models || [])
    } catch (err) {
      setRemoteModels([])
    } finally {
      setSearchingModels(false)
    }
  }

  function handleModelIdentifierChange(identifier: string) {
    setEditingModel({ ...editingModel, model_identifier: identifier })
    setModelIdSearch(identifier)
  }

  function handleModelProviderChange(providerName: string) {
    setEditingModel({ ...editingModel, api_provider: providerName })
    // 切换到新提供商时重新搜索全部模型
    if (providerName) {
      handleSearchAllModels(providerName)
    }
  }

  function handleModelSort(field: 'name' | 'provider' | 'status' | 'identifier') {
    if (modelSortField === field) {
        setModelSortDir(prev => prev === 'asc' ? 'desc' : 'asc')
    } else {
        setModelSortField(field)
        setModelSortDir('asc')
    }
}

  function handleSaveModel() {
	    if (!config || !editingModel.name || !editingModel.model_identifier || !editingModel.api_provider) {
	      setMessage('请填写模型名称、标识符和提供商')
	      return
	    }
	    const models = [...config.models]
	    if (editingModelIndex !== null) {
	      const oldName = models[editingModelIndex].name
	      models[editingModelIndex] = { ...editingModel }
	      // 模型改名时同步更新任务分配中的引用
	      if (oldName !== editingModel.name) {
	        const taskConfig = { ...config.model_task_config }
	        for (const key of Object.keys(taskConfig)) {
	          const tc = taskConfig[key as keyof ModelTaskConfig]
	          if (tc && tc.model_list) {
	            taskConfig[key as keyof ModelTaskConfig] = {
	              ...tc,
	              model_list: tc.model_list.map(m => m === oldName ? editingModel.name : m),
	            } as TaskConfig
	          }
	        }
	        setConfig({ ...config, models, model_task_config: taskConfig })
	      } else {
	        setConfig({ ...config, models })
	      }
	    } else {
	      models.push({ ...editingModel })
	      setConfig({ ...config, models })
	    }
	    setModelDialogOpen(false)
	    setMessage('模型已添加，记得保存配置')
	  }

  function handleDeleteModel(index: number) {
    if (!config) return
    const models = config.models.filter((_, i) => i !== index)
    const modelName = config.models[index].name
    // 同时从任务配置中移除
    const taskConfig = { ...config.model_task_config }
    for (const key of Object.keys(taskConfig)) {
      const tc = taskConfig[key as keyof ModelTaskConfig]
      if (tc && tc.model_list) {
        taskConfig[key as keyof ModelTaskConfig] = {
          ...tc,
          model_list: tc.model_list.filter(m => m !== modelName),
        } as TaskConfig
      }
    }
    setConfig({ ...config, models, model_task_config: taskConfig })
    setMessage(`已删除模型 ${modelName}`)
  }

  // 检查哪些模型被任务分配使用
  const usedModelNames = useMemo(() => {
    if (!config) return new Set<string>()
    const names = new Set<string>()
    const tc = config.model_task_config
    if (!tc) return names
    for (const key of Object.keys(tc)) {
      const taskCfg = tc[key as keyof ModelTaskConfig]
      if (taskCfg && (taskCfg as TaskConfig).model_list) {
        for (const m of (taskCfg as TaskConfig).model_list) {
          names.add(m)
        }
      }
    }
    return names
  }, [config])

  // ── 任务分配操作 ──
  function handleTaskModelToggle(taskKey: string, modelName: string) {
    if (!config) return
    const taskConfig = { ...config.model_task_config }
    const tc = { ...taskConfig[taskKey as keyof ModelTaskConfig] }
    if (!tc.model_list) tc.model_list = []
    if (tc.model_list.includes(modelName)) {
      // 单模型/多模型：点已选 = 移除
      tc.model_list = tc.model_list.filter(m => m !== modelName)
    } else {
      // 单模型任务：只保留选中这一个（替换）
      if (SINGLE_MODEL_TASKS.includes(taskKey)) {
        tc.model_list = [modelName]
      } else {
        tc.model_list = [...tc.model_list, modelName]
      }
    }
    taskConfig[taskKey as keyof ModelTaskConfig] = tc as TaskConfig
    setConfig({ ...config, model_task_config: taskConfig })
  }

  function handleTaskStrategy(taskKey: string, strategy: string) {
    if (!config) return
    const taskConfig = { ...config.model_task_config }
    taskConfig[taskKey as keyof ModelTaskConfig] = {
      ...taskConfig[taskKey as keyof ModelTaskConfig],
      selection_strategy: strategy,
    } as TaskConfig
    setConfig({ ...config, model_task_config: taskConfig })
  }

  // ── 模型池拖拽 ──
  // 全程用模型名定位，不用下标：显示列表会过滤无效模型，和 model_list 下标可能不一致。
  function getTaskDisplayModels(taskKey: string): ModelEntry[] {
    if (!config) return []
    const list = (config.model_task_config?.[taskKey as keyof ModelTaskConfig] as TaskConfig | undefined)?.model_list || []
    return config.models
      .filter(m => m.name && list.includes(m.name))
      .sort((a, b) => list.indexOf(a.name) - list.indexOf(b.name))
  }

  // 同池内可排序；跨任务只允许放进多模型任务且该池里还没有这个模型
  function canDropOnTask(taskKey: string): boolean {
    const payload = dragPayloadRef.current
    if (!payload) return false
    if (payload.taskKey === taskKey) return true
    if (SINGLE_MODEL_TASKS.includes(taskKey)) return false
    const list = (config?.model_task_config?.[taskKey as keyof ModelTaskConfig] as TaskConfig | undefined)?.model_list || []
    return !list.includes(payload.modelName)
  }

  function setDropMarkAt(mark: { taskKey: string; index: number } | null) {
    const cur = dropMarkRef.current
    if (cur === null && mark === null) return
    if (cur && mark && cur.taskKey === mark.taskKey && cur.index === mark.index) return
    dropMarkRef.current = mark
    setDropMark(mark)
  }

  function resetModelDrag() {
    dragPayloadRef.current = null
    setDropMarkAt(null)
  }

  // ── 指针拖拽：唯一拖拽入口（鼠标 / 触摸 / 触控笔统一走 pointer 事件） ──
  // 不再依赖 HTML5 DnD：内嵌浏览器/WebView/部分触摸环境里 dragstart→dragover→drop 会断链，
  // 表现为“拖了完全没反应”。指针路径与 target 无关，命中判定用 elementFromPoint，写回仍走 applyModelDrop。
  useEffect(() => {
    canDropRef.current = canDropOnTask
    applyModelDropRef.current = applyModelDrop
  })

  function handleModelPointerDown(e: React.PointerEvent, taskKey: string, modelName: string) {
    if (e.pointerType === 'mouse' && e.button !== 0) return // 右键/中键不拖
    if (SINGLE_MODEL_TASKS.includes(taskKey)) return
    if ((e.target as HTMLElement).closest('button')) return
    pointerDragRef.current = {
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      active: false,
      taskKey,
      modelName,
    }
  }

  useEffect(() => {
    function handlePointerMove(e: PointerEvent) {
      const st = pointerDragRef.current
      if (!st || st.pointerId !== e.pointerId) return
      if (!st.active) {
        // 超过阈值才进入拖拽，避免轻点或页面滚动被误判
        if (Math.hypot(e.clientX - st.startX, e.clientY - st.startY) < 8) return
        st.active = true
        dragPayloadRef.current = { taskKey: st.taskKey, modelName: st.modelName }
      }
      if (e.cancelable) e.preventDefault()
      const under = document.elementFromPoint(e.clientX, e.clientY) as HTMLElement | null
      const chip = under?.closest('[data-model-chip]') as HTMLElement | null
      const pool = under?.closest('[data-model-pool]') as HTMLElement | null
      if (!chip && !pool) {
        setDropMarkAt(null)
        return
      }
      const taskKey = (chip || pool)!.getAttribute('data-task-key') || ''
      if (!taskKey || !canDropRef.current(taskKey)) {
        setDropMarkAt(null)
        return
      }
      if (chip) {
        const idx = Number(chip.getAttribute('data-model-index') || '0')
        const rect = chip.getBoundingClientRect()
        const isAfter = e.clientX > rect.left + rect.width / 2
        setDropMarkAt({ taskKey, index: idx + (isAfter ? 1 : 0) })
      } else {
        // 落在池内空白处 = 追加到末尾
        setDropMarkAt({ taskKey, index: Number(pool!.getAttribute('data-model-count') || '0') })
      }
    }

    function handlePointerUp(e: PointerEvent) {
      const st = pointerDragRef.current
      if (!st || st.pointerId !== e.pointerId) return
      pointerDragRef.current = null
      if (!st.active) return
      const mark = dropMarkRef.current
      const payload = dragPayloadRef.current
      resetModelDrag()
      if (!mark || !payload) return
      applyModelDropRef.current?.(payload, mark.taskKey, mark.index)
      // 触摸拖拽结束后同样拦截浏览器补发的 click
      dragJustEndedRef.current = true
      setTimeout(() => { dragJustEndedRef.current = false }, 200)
    }

    function handlePointerCancel() {
      pointerDragRef.current = null
      resetModelDrag()
    }

    window.addEventListener('pointermove', handlePointerMove, { passive: false })
    window.addEventListener('pointerup', handlePointerUp)
    window.addEventListener('pointercancel', handlePointerCancel)
    return () => {
      window.removeEventListener('pointermove', handlePointerMove)
      window.removeEventListener('pointerup', handlePointerUp)
      window.removeEventListener('pointercancel', handlePointerCancel)
    }
  }, [])

  function applyModelDrop(
    payload: { taskKey: string; modelName: string },
    targetTaskKey: string,
    displayIndex: number,
  ) {
    resetModelDrag()
    if (!config) return
    const tasks = config.model_task_config as ModelTaskConfig
    const source = tasks?.[payload.taskKey as keyof ModelTaskConfig] as TaskConfig | undefined
    if (!source) return
    const sourceList = [...(source.model_list || [])]
    if (!sourceList.includes(payload.modelName)) return

    // 显示插入位置 → 目标池里的锚点模型名（null 表示末尾）
    const display = getTaskDisplayModels(targetTaskKey)
    const anchorName = displayIndex < display.length ? display[displayIndex]?.name ?? null : null
    if (displayIndex < display.length && !anchorName) return

    if (targetTaskKey === payload.taskKey) {
      const rest = sourceList.filter(name => name !== payload.modelName)
      const insertAt = anchorName === null ? rest.length : rest.indexOf(anchorName)
      if (insertAt < 0) return
      const next = [...rest.slice(0, insertAt), payload.modelName, ...rest.slice(insertAt)]
      // 放到原位置附近、顺序没变 → 无操作，不发请求
      if (next.length === sourceList.length && next.every((name, i) => name === sourceList[i])) return
      skipAutoSaveRef.current = true
      setConfig({ ...config, model_task_config: { ...tasks, [payload.taskKey]: { ...source, model_list: next } } })
      scheduleTaskPoolSave([payload.taskKey])
      return
    }

    const target = tasks?.[targetTaskKey as keyof ModelTaskConfig] as TaskConfig | undefined
    const targetList = [...(target?.model_list || [])]
    if (targetList.includes(payload.modelName)) return
    const insertAt = anchorName === null ? targetList.length : targetList.indexOf(anchorName)
    if (insertAt < 0) return
    const nextTasks = {
      ...tasks,
      [payload.taskKey]: { ...source, model_list: sourceList.filter(name => name !== payload.modelName) },
      [targetTaskKey]: { ...(target || {}), model_list: [...targetList.slice(0, insertAt), payload.modelName, ...targetList.slice(insertAt)] } as TaskConfig,
    }
    skipAutoSaveRef.current = true
    setConfig({ ...config, model_task_config: nextTasks })
    scheduleTaskPoolSave([payload.taskKey, targetTaskKey])
  }

  if (loading) {
    return (
      <div className="flex items-center justify-center h-64" role="status" aria-label="加载中…">
        <div className="flex flex-col items-center gap-4">
          <div className="relative">
            <div className="h-10 w-10 rounded-full border-2 border-blue-200" />
            <RefreshCw className="absolute inset-0 m-auto h-5 w-5 animate-spin text-primary" aria-hidden="true" />
          </div>
          <p className="text-sm text-muted-foreground font-medium">正在加载模型配置…</p>
          <div className="flex gap-1">
            <span className="h-1.5 w-1.5 rounded-full bg-primary/60 animate-bounce" style={{ animationDelay: '0ms' }} />
            <span className="h-1.5 w-1.5 rounded-full bg-accent/60 animate-bounce" style={{ animationDelay: '150ms' }} />
            <span className="h-1.5 w-1.5 rounded-full bg-primary/60 animate-bounce" style={{ animationDelay: '300ms' }} />
          </div>
        </div>
      </div>
    )
  }

  const providers = config?.api_providers || []
	  const models = config?.models || []
	  // 排序/筛选前记录原始索引，避免编辑/删除时用错位置
	  const sortedModels = models
	    .map((m, i) => ({ ...m, _origIndex: i }))
    .sort((a, b) => {
      if (!modelSortField) return 0

      let fieldKey: keyof ModelEntry | 'status' = modelSortField;
      let va: string | number | boolean;
      let vb: string | number | boolean;

      // 确定排序字段和值
      switch (modelSortField) {
        case 'provider':
          fieldKey = 'api_provider';
          va = a.api_provider || '';
          vb = b.api_provider || '';
          break;
        case 'status':
          // 状态排序：使用过的排在前面 (true > false)
          const statusA = usedModelNames.has(a.name);
          const statusB = usedModelNames.has(b.name);
          if (statusA === statusB) return 0;
          return modelSortDir === 'asc' ? (statusA ? -1 : 1) : (statusA ? 1 : -1);
        case 'identifier':
          fieldKey = 'model_identifier';
          va = a.model_identifier || '';
          vb = b.model_identifier || '';
          break;
        case 'name':
        default:
          fieldKey = 'name';
          va = a.name || '';
          vb = b.name || '';
          break;
      }

      // 通用字符串/数字排序
      const strVa = String(va).toLowerCase();
      const strVb = String(vb).toLowerCase();

      if (strVa < strVb) return modelSortDir === 'asc' ? -1 : 1
      if (strVa > strVb) return modelSortDir === 'asc' ? 1 : -1
      return 0
    })
	  const filteredModels = sortedModels.filter(m => {
	    if (!modelSearchQuery) return true
	    const q = modelSearchQuery.toLowerCase()
	    return (m.name || '').toLowerCase().includes(q) ||
	      (m.model_identifier || '').toLowerCase().includes(q) ||
	      (m.api_provider || '').toLowerCase().includes(q)
	  })
  const taskConfig = config?.model_task_config || {} as ModelTaskConfig

  return (
    <div className="min-h-screen aurora-bg space-y-6 p-6 pb-12">
      {/* ═══════ 页面头部 ═══════ */}
      <div className="space-y-4">
        <div className="flex items-center justify-between gap-3 flex-wrap">
          <div className="flex items-center gap-4">
            <div className="flex items-center gap-3">
              <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-gradient-to-br from-blue-400/20 to-pink-400/20">
                <Settings2 className="h-6 w-6 text-primary" aria-hidden="true" />
              </div>
              <div>
                <h1 className="text-2xl font-bold tracking-tight text-gradient">模型配置</h1>
                <p className="text-sm text-muted-foreground">
                  管理 AI 提供商、模型列表和任务分配
                </p>
              </div>
            </div>
          </div>
          <div className="flex items-center gap-3 flex-wrap">
            <span className="text-xs text-muted-foreground">
              {saveState === 'dirty' && '有未保存修改…'}
              {saveState === 'saving' && '正在保存…'}
              {saveState === 'saved' && '已自动保存'}
              {saveState === 'error' && '自动保存失败，请手动保存'}
            </span>
            <button
              onClick={loadConfig}
              className="btn btn-outline"
            >
              <RefreshCw className="h-4 w-4" />
              刷新
            </button>
            <button
              onClick={handleSave}
              disabled={saving}
              className="btn btn-accent"
            >
              <Save className="h-4 w-4" />
              {saving ? '保存中…' : '保存配置'}
            </button>
          </div>
        </div>
        {/* 装饰线 */}
        <div className="h-1 rounded-full bg-gradient-to-r from-blue-400 via-primary to-accent" />
      </div>

      {/* ═══════ 消息提示 ═══════ */}
      {message && (
        <div
          className="flex items-center justify-between card rounded-xl px-4 py-3 text-sm"
          role="alert"
        >
          <div className="flex items-center gap-2">
            <Check className="h-4 w-4 text-primary" />
            <span>{message}</span>
          </div>
          <button
            onClick={() => setMessage('')}
            className="rounded-full p-1 hover:bg-muted transition-colors"
            aria-label="关闭提示"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      )}

      {/* ═══════ Pill 标签页导航 ═══════ */}
      <div className="flex gap-1.5 rounded-full bg-white/80 border border-blue-100 p-1.5 w-fit card shadow-sm">
        {[
          {
            key: 'providers' as const,
            label: 'AI 提供商',
            icon: Server,
            count: providers.length,
            isAccent: false
          },
          {
            key: 'models' as const,
            label: '模型管理',
            icon: Cpu,
            count: models.length,
            isAccent: true
          },
          {
            key: 'tasks' as const,
            label: '任务分配',
            icon: SlidersHorizontal,
            isAccent: false
          },
        ].map((tab) => {
          const isActive = activeTab === tab.key
          return (
            <button
              key={tab.key}
              onClick={() => setActiveTab(tab.key)}
              className={`group relative flex items-center gap-2 rounded-full px-4 py-2.5 text-sm font-medium transition-all duration-200 shadow-sm ${
                isActive
                  ? 'bg-gradient-to-r from-primary to-accent text-white shadow-md'
                  : 'text-muted-foreground hover:text-foreground hover:bg-surface'
              }`}
            >
              <tab.icon className="h-4 w-4" />
              <span>{tab.label}</span>
              {tab.count !== undefined && (
                <span
                  className={`inline-flex items-center justify-center min-w-[1.25rem] h-5 rounded-full px-1 text-[0.65rem] font-semibold leading-none ${
                    isActive
                      ? 'bg-white/20 text-white'
                      : 'bg-muted'
                  }`}
                >
                  {tab.count}
                </span>
              )}
            </button>
          )
        })}
      </div>

      {/* ═══════ 提供商 Tab ═══════ */}
      {activeTab === 'providers' && (
        <div className="space-y-5">
          <div className="flex items-center justify-between">
            <p className="text-sm text-muted-foreground">
              配置 AI 厂商的 API 连接信息，支持 OpenAI 兼容和 Gemini 格式
            </p>
            <div className="flex gap-2">
              <button
                onClick={handleTestAll}
                disabled={providers.length === 0 || testingProviders.size > 0}
                className="btn btn-outline"
              >
                <Zap className="h-4 w-4" />
                {testingProviders.size > 0 ? `测试中 (${testingProviders.size})…` : '测试全部'}
              </button>
              <button
                onClick={() => openProviderDialog(null, null)}
                className="btn btn-accent"
              >
                <Plus className="h-4 w-4" />
                添加提供商
              </button>
            </div>
          </div>

          {providers.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-20 text-muted-foreground card rounded-2xl p-8">
              <div className="flex h-16 w-16 items-center justify-center rounded-2xl bg-gradient-to-br from-blue-400/10 to-pink-400/10 mb-5">
                <Server size={32} className="text-primary/40" aria-hidden="true" />
              </div>
              <p className="text-sm font-semibold text-foreground/60">暂无 AI 提供商</p>
              <p className="text-xs mt-1.5 text-muted-foreground/70">
                点击上方「添加提供商」开始配置
              </p>
            </div>
          ) : (
            <div className="grid gap-4 stagger">
              {providers.map((provider, idx) => {
                const isAccent = idx % 2 === 1
                return (
                  <div
                    key={idx}
                    className={`group relative card card-hover rounded-2xl p-5 overflow-hidden ${isAccent ? 'card-glow-pink' : 'card-glow-blue'}`}
                  >
                    {/* 左侧装饰条 */}
                    <div className={`absolute left-0 top-0 bottom-0 w-[4px] rounded-full ${isAccent ? 'bg-gradient-to-b from-accent to-primary' : 'bg-gradient-to-b from-primary to-blue-400'}`} />

                    <div className="flex items-start justify-between gap-4 pl-3">
                      <div className="flex-1 min-w-0">
                        <div className="flex items-center gap-2.5 flex-wrap">
                          <h3 className="font-semibold text-base text-foreground">{provider.name}</h3>
                          <span className={`badge ${isAccent ? 'badge-pink' : 'badge-blue'}`}>
                            {CLIENT_TYPE_LABELS[provider.client_type] || provider.client_type}
                          </span>
                          {/* 状态指示点 */}
                          {testResults.has(provider.name) && !testingProviders.has(provider.name) && (
                            <span
                              className={`inline-flex h-2 w-2 rounded-full ${
                                testResults.get(provider.name)!.network_ok && testResults.get(provider.name)!.api_key_valid
                                  ? 'bg-emerald-500'
                                  : 'bg-red-500'
                              }`}
                              title={
                                testResults.get(provider.name)!.network_ok && testResults.get(provider.name)!.api_key_valid
                                  ? '连接正常'
                                  : '连接失败'
                              }
                            />
                          )}
                        </div>
                        <p className="mt-1.5 font-mono text-xs text-muted-foreground/80 truncate">
                          {provider.base_url}
                        </p>
                        <div className="mt-2.5 flex gap-4 text-xs text-muted-foreground">
                          <span className="inline-flex items-center gap-1">
                            <span className="h-1 w-1 rounded-full bg-muted-foreground/40" />
                            重试: {provider.max_retry ?? 2}次
                          </span>
                          <span className="inline-flex items-center gap-1">
                            <span className="h-1 w-1 rounded-full bg-muted-foreground/40" />
                            超时: {provider.timeout ?? 30}s
                          </span>
                          <span className="inline-flex items-center gap-1">
                            <span className="h-1 w-1 rounded-full bg-muted-foreground/40" />
                            间隔: {provider.retry_interval ?? 10}s
                          </span>
                        </div>
                      </div>

                      <div className="flex items-center gap-1.5 flex-shrink-0">
                        <button
                          onClick={() => handleTestConnection(provider.name)}
                          disabled={testingProviders.has(provider.name)}
                          className="btn btn-outline text-xs"
                        >
                          <Zap
                            className={`h-3.5 w-3.5 ${
                              testingProviders.has(provider.name)
                                ? 'animate-pulse text-yellow-500'
                                : 'text-accent'
                            }`}
                          />
                          {testingProviders.has(provider.name) ? '测试中…' : '测试连接'}
                        </button>
                        <button
                          onClick={() => openProviderDialog(provider, idx)}
                          className="btn btn-outline text-xs"
                        >
                          <Wrench className="h-3.5 w-3.5 text-accent" />
                          编辑
                        </button>
                        <button
                          onClick={() => handleDeleteProvider(idx)}
                          className="btn btn-outline text-xs text-red-500 hover:bg-red-50 hover:border-red-200 hover:text-red-600"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                          删除
                        </button>
                      </div>
                    </div>

                    {/* 测试结果内联显示 */}
                    {testResults.has(provider.name) && !testingProviders.has(provider.name) && (() => {
                      const tr = testResults.get(provider.name)!
                      const ok = tr.network_ok && tr.api_key_valid
                      return (
                        <div
                          className={`mt-4 ml-2 rounded-xl px-3 py-2 text-xs font-medium flex items-center gap-2 ${
                            ok
                              ? 'bg-primary/5 text-primary border border-primary/20'
                              : 'bg-red-50 text-red-700 border border-red-200'
                          }`}
                        >
                          <div
                            className={`flex h-5 w-5 items-center justify-center rounded-full ${
                              ok ? 'bg-primary/10' : 'bg-red-100'
                            }`}
                          >
                            {ok ? (
                              <Check className="h-3 w-3 text-primary" />
                            ) : (
                              <X className="h-3 w-3 text-red-600" />
                            )}
                          </div>
                          <span>
                            {ok ? `✓ 连接正常 · 延迟 ${tr.latency_ms}ms` : `✗ ${tr.error || '连接失败'}`}
                          </span>
                        </div>
                      )
                    })()}
                  </div>
                )
              })}
            </div>
          )}
        </div>
      )}

      {/* ═══════ 模型管理 Tab ═══════ */}
      {activeTab === 'models' && (
        <div className="space-y-5">
          <div className="flex items-center justify-between">
            <p className="text-sm text-muted-foreground">
              管理可用的 AI 模型，每个模型需关联一个已配置的提供商
            </p>
            <button
              onClick={() => openModelDialog(null)}
              disabled={providers.length === 0}
              className="btn btn-accent"
              title={providers.length === 0 ? '请先添加提供商' : '添加模型'}
            >
              <Plus className="h-4 w-4" />
              添加模型
            </button>
          </div>

          {/* 搜索框 */}
          {models.length > 0 && (
            <div className="relative">
              <Search className="absolute left-3.5 top-1/2 -translate-y-1/2 h-4 w-4 text-primary" />
              <input
                value={modelSearchQuery}
                onChange={(e) => setModelSearchQuery(e.target.value)}
                placeholder="搜索模型名称、标识符或提供商…"
                className="input w-full rounded-full pl-10"
              />
              {modelSearchQuery && (
                <button
                  onClick={() => setModelSearchQuery('')}
                  className="absolute right-3.5 top-1/2 -translate-y-1/2 rounded-full p-1 hover:bg-muted transition-colors"
                >
                  <X className="h-4 w-4 text-muted-foreground" />
                </button>
              )}
            </div>
          )}

          {models.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-20 text-muted-foreground card rounded-2xl p-8">
              <div className="flex h-16 w-16 items-center justify-center rounded-2xl bg-gradient-to-br from-blue-400/10 to-pink-400/10 mb-5">
                <Cpu size={32} className="text-primary/40" aria-hidden="true" />
              </div>
              <p className="text-sm font-semibold text-foreground/60">暂无模型</p>
              <p className="text-xs mt-1.5 text-muted-foreground/70">
                添加模型后可在「任务分配」中配置各任务使用的模型
              </p>
            </div>
          ) : filteredModels.filter(m => m.name && m.model_identifier).length === 0 ? (
            <div className="flex flex-col items-center justify-center py-20 text-muted-foreground card rounded-2xl p-8">
              <div className="flex h-16 w-16 items-center justify-center rounded-2xl bg-gradient-to-br from-blue-400/10 to-pink-400/10 mb-5">
                <Search size={32} className="text-primary/40" aria-hidden="true" />
              </div>
              <p className="text-sm font-semibold text-foreground/60">没有匹配的模型</p>
              <p className="text-xs mt-1.5 text-muted-foreground/70">
                试试其他搜索词
              </p>
            </div>
          ) : (
            <div className="overflow-hidden card rounded-2xl">
              <div className="table-container">
                <table className="table table-fixed" style={{ tableLayout: 'fixed' }}>
                  <colgroup>
                    <col style={{ width: '9%', minWidth: '80px' }} />
                    <col style={{ width: '18%', minWidth: '130px' }} />
                    <col style={{ width: '18%', minWidth: '130px' }} />
                    <col style={{ width: '13%', minWidth: '100px' }} />
                    <col style={{ width: '9%', minWidth: '80px' }} />
                    <col style={{ width: '9%', minWidth: '80px' }} />
                    <col style={{ width: '8%', minWidth: '70px' }} />
                    <col style={{ width: '16%', minWidth: '120px' }} />
                  </colgroup>
                  <thead>
                    <tr className="border-b bg-muted">
                      <th className="px-4 py-4 text-center text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '10%' }}>
                        <button
                          onClick={() => handleModelSort('status')}
                          className="inline-flex items-center justify-center gap-1 transition-colors hover:text-foreground w-full">
                          使用状态
                          {modelSortField === 'status' ? (
                            modelSortDir === 'asc' ? <ArrowUp className="h-3.5 w-3.5 text-primary" /> : <ArrowDown className="h-3.5 w-3.5 text-primary" />
                          ) : (
                            <ChevronsUpDown className="h-3.5 w-3.5 text-muted-foreground/50" />
                          )}
                        </button>
                      </th>
                      <th className="px-4 py-4 text-left text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '22%' }}>
                        <button
                          onClick={() => handleModelSort('name')}
                          className="inline-flex items-center gap-1 transition-colors hover:text-foreground w-full">
                          模型名称
                          {modelSortField === 'name' ? (
                            modelSortDir === 'asc' ? <ArrowUp className="h-3.5 w-3.5 text-primary" /> : <ArrowDown className="h-3.5 w-3.5 text-primary" />
                          ) : (
                            <ChevronsUpDown className="h-3.5 w-3.5 text-muted-foreground/50" />
                          )}
                        </button>
                      </th>
                      <th className="px-4 py-4 text-left text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '22%' }}>
                        <button
                          onClick={() => handleModelSort('identifier')}
                          className="inline-flex items-center gap-1 transition-colors hover:text-foreground w-full">
                          模型标识符
                          {modelSortField === 'identifier' ? (
                            modelSortDir === 'asc' ? <ArrowUp className="h-3.5 w-3.5 text-primary" /> : <ArrowDown className="h-3.5 w-3.5 text-primary" />
                          ) : (
                            <ChevronsUpDown className="h-3.5 w-3.5 text-muted-foreground/50" />
                          )}
                        </button>
                      </th>
                      <th className="px-4 py-4 text-left text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '18%' }}>
                        <button
                          onClick={() => handleModelSort('provider')}
                          className="inline-flex items-center gap-1 transition-colors hover:text-foreground w-full">
                          提供商
                          {modelSortField === 'provider' ? (
                            modelSortDir === 'asc' ? <ArrowUp className="h-3.5 w-3.5 text-primary" /> : <ArrowDown className="h-3.5 w-3.5 text-primary" />
                          ) : (
                            <ChevronsUpDown className="h-3.5 w-3.5 text-muted-foreground/50" />
                          )}
                        </button>
                      </th>
                      <th className="px-4 py-4 text-right text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '13%' }}>
                        输入价格
                      </th>
                      <th className="px-4 py-4 text-right text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '12%' }}>
                        输出价格
                      </th>
                      <th className="px-4 py-4 text-center text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '10%' }}>
                        超时(s)
                      </th>
                      <th className="px-4 py-4 text-right text-sm font-semibold text-muted-foreground uppercase tracking-wider" style={{ width: '10%' }}>
                        操作
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y" style={{ borderColor: 'hsl(var(--border) / 0.5)' }}>
                    {filteredModels.filter(m => m.name && m.model_identifier).map((model, idx) => {
	                      const origIdx = (model as ModelEntry & { _origIndex: number })._origIndex
	                      const isAccent = idx % 2 === 1
	                      return (
	                        <tr
                          key={idx}
                          className="group hover:bg-muted/50 transition-colors duration-150"
                        >
                          <td className="px-4 py-3.5 text-center" style={{ wordBreak: 'keep-all' }}>
                            {usedModelNames.has(model.name) ? (
                              <span className="inline-flex items-center rounded-full bg-emerald-500/10 px-2.5 py-1 text-sm font-medium text-emerald-500">
                                已使用
                              </span>
                            ) : (
                              <span className="inline-flex items-center rounded-full bg-muted px-2.5 py-1 text-sm font-medium text-muted-foreground">
                                未使用
                              </span>
                            )}
                          </td>
                          <td className="px-4 py-3.5 text-left" style={{ wordBreak: 'break-word', overflowWrap: 'break-word' }}>
                            <span className="text-sm font-semibold text-foreground">{model.name}</span>
                          </td>
                          <td className="px-4 py-3.5 text-left" style={{ wordBreak: 'break-word', overflowWrap: 'break-word' }}>
                            <code className="rounded-full bg-muted px-3 py-1 text-sm font-mono" style={{ color: 'hsl(var(--primary))' }}>
                              {model.model_identifier}
                            </code>
                          </td>
                          <td className="px-4 py-3.5 text-left" style={{ wordBreak: 'break-word', overflowWrap: 'break-word' }}>
                            <span className="text-sm font-semibold text-muted-foreground">{model.api_provider}</span>
                          </td>
                          <td className="px-4 py-3.5 text-right" style={{ wordBreak: 'keep-all' }}>
                            <span className="text-sm text-muted-foreground font-mono">
                              {model.price_in != null ? `¥${model.price_in.toFixed(2)}` : '-'}
                            </span>
                            {model.price_cache != null && (
                              <div className="text-[11px] text-muted-foreground font-mono" title="命中前缀缓存时的输入单价">
                                缓存 ¥{model.price_cache.toFixed(2)}
                              </div>
                            )}
                          </td>
                          <td className="px-4 py-3.5 text-right" style={{ wordBreak: 'keep-all' }}>
                            <span className="text-sm text-muted-foreground font-mono">
                              {model.price_out != null ? `¥${model.price_out.toFixed(2)}` : '-'}
                            </span>
                          </td>
                          <td className="px-4 py-3.5 text-center" style={{ wordBreak: 'keep-all' }}>
                            <span className="text-sm text-muted-foreground font-mono">
                              {model.timeout ? `${model.timeout}s` : '-'}
                            </span>
                          </td>
                          <td className="px-4 py-3.5 text-right" style={{ wordBreak: 'keep-all' }}>
                            <div className="flex items-center justify-end gap-2">
                              <button
                                onClick={() => openModelDialog(origIdx)}
                                className="btn btn-outline text-xs"
                                title="编辑"
                              >
                                <Wrench className="h-3.5 w-3.5" />
                              </button>
                              <button
                                onClick={() => { setDeleteConfirmModel({ name: model.name, origIdx }); setDeleteConfirmOpen(true); }}
                                className="btn btn-outline text-xs text-red-500 hover:bg-red-50 hover:border-red-200 hover:text-red-600"
                                title={usedModelNames.has(model.name) ? '删除（已使用，需确认）' : '删除'}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            </div>
                          </td>
                        </tr>
	                      )
	                    })}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </div>
      )}

      {/* ═══════ 任务分配 Tab ═══════ */}
      {activeTab === 'tasks' && (
        <div className="space-y-5">
          <p className="text-sm text-muted-foreground">
            为每种任务类型配置可用的模型池和推理参数。点击模型区域添加模型。
            带「必需」徽章的任务缺失时聊天不可用；其余任务关闭后只影响对应功能。
          </p>

          {(() => {
            const missing = TASK_TYPES.filter(task => task.required).filter(task => {
              const tc = taskConfig[task.key as keyof ModelTaskConfig] as TaskConfig | undefined
              return !(tc?.model_list || []).length
            })
            if (missing.length === 0) return null
            return (
              <div className="flex items-start gap-2 rounded-xl border border-red-300/60 bg-red-50/70 px-4 py-3 text-sm text-red-700">
                <AlertTriangle className="mt-0.5 h-4 w-4 flex-shrink-0" />
                <span>必需任务缺少模型：{missing.map(task => task.label).join('、')}。补齐前本地聊天与群聊无法正常工作。</span>
              </div>
            )
          })()}

          <div className="grid gap-5 stagger">
            {TASK_TYPES.map((task, index) => {
              const isAccent = index % 2 === 1
              const tcRaw = taskConfig[task.key as keyof ModelTaskConfig] as TaskConfig | undefined
              const modelList = tcRaw?.model_list || []
              const strategy = tcRaw?.selection_strategy || 'random'
              const temperature = (tcRaw as Record<string, unknown>)?.temperature as number ?? 0.7
              const maxTokens = (tcRaw as Record<string, unknown>)?.max_tokens as number ?? 1024
              const selectedModels = models
                .filter(m => m.name && modelList.includes(m.name))
                .sort((a, b) => modelList.indexOf(a.name) - modelList.indexOf(b.name))
              return (
                <div
                  key={task.key}
                  className={`group relative card card-hover rounded-2xl p-5 overflow-hidden ${isAccent ? 'card-glow-pink' : 'card-glow-blue'}`}
                >
                  {/* 左侧装饰条 */}
                  <div className={`absolute left-0 top-0 bottom-0 w-[4px] rounded-full ${isAccent ? 'bg-gradient-to-b from-accent to-primary' : 'bg-gradient-to-b from-primary to-blue-400'}`} />

                  <div className="mb-5 pl-3">
                    <div className="flex items-center gap-2.5">
                      <h3 className="font-semibold text-base text-foreground">{task.label}</h3>
                      <span className="badge badge-blue">
                        {task.key}
                      </span>
                      {task.required && <span className="badge badge-error">必需</span>}
                    </div>
                    <p className="mt-1 text-sm text-muted-foreground">{task.desc}</p>
                  </div>

                  {/* 办公池体检：上下文窗口太小会在几轮工具输出后爆掉 */}
                  {task.key === 'office' && selectedModels.length > 0 && (
                    <div className="mb-5 ml-3 space-y-1.5">
                      {selectedModels.filter(m => (m.context_window || 0) > 0 && (m.context_window || 0) < 32768).map(m => (
                        <p key={m.name} className="rounded-xl border border-amber-300/60 bg-amber-50/70 px-3 py-2 text-xs text-amber-700">
                          ⚠ 「{m.name}」上下文只有 {m.context_window} tokens，办公每轮固定约 6k 工具定义，建议 ≥32k（最好 ≥128k）。
                        </p>
                      ))}
                      {selectedModels.every(m => !m.context_window) && (
                        <p className="rounded-xl border border-amber-300/40 bg-amber-50/50 px-3 py-2 text-xs text-amber-700">
                          办公池建议在模型详情里填「上下文窗口」，方便检查是否够用（建议 ≥32k，最好 ≥128k）。
                        </p>
                      )}
                    </div>
                  )}

                  {/* 模型池 */}
                  <div className="mb-5 pl-3">
                    <label className="mb-2 block text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                      模型池
                      {selectedModels.length > 0 && (
                        <span className="ml-1.5 text-[0.65rem] text-muted-foreground/60 normal-case">
                          ({selectedModels.length})
                        </span>
                      )}
                    </label>
                    <div
                      onClick={() => {
                        // 刚结束一次拖拽时浏览器可能补发 click，别顺手把选择弹窗打开
                        if (dragJustEndedRef.current) return
                        setTaskPickerKey(task.key); setTaskSearchQuery(''); setTaskPickerOpen(true); void refreshModels()
                      }}
                      data-model-pool
                      data-task-key={task.key}
                      data-model-count={selectedModels.length}
                      className={`w-full rounded-xl border-2 border-dashed p-5 min-h-[68px] cursor-pointer transition-all duration-200 group/zone ${
                        dropMark?.taskKey === task.key
                          ? 'border-primary bg-primary/10 ring-2 ring-primary/30'
                          : isAccent ? 'border-accent/30 hover:bg-accent/5 hover:border-accent' : 'border-primary/30 hover:bg-primary/5 hover:border-primary'
                      }`}
                    >
                      {selectedModels.length > 0 ? (
                        <div className="flex flex-wrap items-center gap-2">
                          {selectedModels.map((m, idx) => {
                            const isFirst = idx === 0
                            const showMarkBefore = dropMark?.taskKey === task.key && dropMark.index === idx
                            return (
                              <Fragment key={m.name}>
                                {showMarkBefore && (
                                  <span className="h-6 w-0.5 rounded-full bg-primary" aria-hidden="true" />
                                )}
                                <span
                                  onPointerDown={(e) => handleModelPointerDown(e, task.key, m.name)}
                                  data-model-chip
                                  data-task-key={task.key}
                                  data-model-index={idx}
                                  style={{ touchAction: 'none' }}
                                  className={`inline-flex items-center gap-1.5 rounded-full ${
                                    isAccent
                                      ? 'bg-accent/10 border-accent/20 text-accent'
                                      : 'bg-primary/10 border-primary/20 text-primary'
                                  } border px-3 py-1.5 text-xs font-medium shadow-sm select-none transition-colors duration-150 ${
                                    SINGLE_MODEL_TASKS.includes(task.key) ? 'cursor-default' : 'cursor-grab active:cursor-grabbing'
                                  } ${isFirst ? 'ring-2 ring-primary/30' : ''}`}
                                >
                                  {isFirst && <Star className="h-3 w-3 fill-yellow-400 text-yellow-400" />}
                                  <Link2 className="h-3 w-3" />
                                  {m.name}
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      handleTaskModelToggle(task.key, m.name)
                                    }}
                                    className="ml-0.5 rounded-full p-0.5 hover:bg-white/30 transition-colors"
                                    aria-label={`移除 ${m.name}`}
                                  >
                                    <X className="h-3 w-3" />
                                  </button>
                                </span>
                              </Fragment>
                            )
                          })}
                          {dropMark?.taskKey === task.key && dropMark.index === selectedModels.length && (
                            <span className="h-6 w-0.5 rounded-full bg-primary" aria-hidden="true" />
                          )}
                        </div>
                      ) : (
                        <div className="flex flex-col items-center text-muted-foreground py-1">
                          <Plus className="h-5 w-5 mb-1.5 opacity-30 group-hover/zone:opacity-60 transition-opacity" />
                          <span className="text-xs font-medium opacity-50 group-hover/zone:opacity-80 transition-opacity">
                            {dropMark?.taskKey === task.key ? '松开即可放入此任务' : '点击添加模型'}
                          </span>
                        </div>
                      )}
                    </div>
                  </div>

                  {/* 推理参数 */}
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-5 pl-3">
                    {/* 温度 */}
                    <div>
                      <label className="mb-2 block text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                        温度
                      </label>
                      <div className="flex items-center gap-3">
                        <input
                          type="range"
                          min="0"
                          max="2"
                          step="0.1"
                          value={temperature}
                          onChange={(e) => {
                            const newTc = { model_list: modelList, selection_strategy: strategy, temperature: parseFloat(e.target.value), max_tokens: maxTokens }
                            const newTaskConfig = { ...taskConfig }
                            newTaskConfig[task.key as keyof ModelTaskConfig] = newTc as TaskConfig
                            setConfig(config ? { ...config, model_task_config: newTaskConfig } : null)
                          }}
                          className="flex-1 h-1.5 rounded-full appearance-none cursor-pointer accent-primary"
                          style={{ backgroundColor: 'hsl(var(--border))' }}
                        />
                        <span className="inline-flex items-center justify-center min-w-[2.5rem] rounded-full bg-muted px-2 py-1 text-xs font-mono font-semibold" style={{ color: 'hsl(var(--primary))' }}>
                          {temperature}
                        </span>
                      </div>
                    </div>

                    {/* 最大 Token */}
                    <div>
                      <label className="mb-2 block text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                        最大 Token
                      </label>
                      <input
                        type="number"
                        min="1"
                        value={maxTokens}
                        onChange={(e) => {
                          const newTc = { model_list: modelList, selection_strategy: strategy, temperature, max_tokens: parseInt(e.target.value) || 1024 }
                          const newTaskConfig = { ...taskConfig }
                          newTaskConfig[task.key as keyof ModelTaskConfig] = newTc as TaskConfig
                          setConfig(config ? { ...config, model_task_config: newTaskConfig } : null)
                        }}
                        className="input w-full rounded-full"
                      />
                      <p className="mt-1.5 text-[11px] leading-relaxed text-muted-foreground">
                        仅插件与翻译链路生效，主对话链路不受此值限制。
                      </p>
                    </div>

                    {/* 选择策略：单模型任务（embedding/rerank）无选择策略，显示"单一模型"；其余任务显示下拉 */}
                    <div>
                      <label className="mb-2 block text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                        选择策略
                      </label>
                      {SINGLE_MODEL_TASKS.includes(task.key) ? (
                        <div className="flex items-center gap-2 rounded-full bg-muted px-3 py-2 text-xs font-medium text-muted-foreground h-[38px]">
                          <span className="h-2 w-2 rounded-full bg-emerald-400" />
                          单一模型
                        </div>
                      ) : (
                        <select
                          value={strategy}
                          onChange={(e) => handleTaskStrategy(task.key, e.target.value)}
                          className="input w-full rounded-full"
                        >
                          {STRATEGIES.map(s => (
                            <option key={s.value} value={s.value}>{s.label}</option>
                          ))}
                        </select>
                      )}
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      )}

      {/* ═══════ 任务模型选择器弹窗 ═══════ */}
      {taskPickerOpen && (
        <Dialog
          open={taskPickerOpen}
          onOpenChange={(v) => { if (!v) { setTaskPickerOpen(false); setTaskSearchQuery('') } }}
          contentClassName="max-w-md"
          overlayClassName="bg-black/40 backdrop-blur-sm animate-fade-in"
          scrollable={false}
        >
          <div className="w-full card rounded-2xl p-6 shadow-2xl max-h-[80vh] overflow-y-auto animate-in zoom-in-95 border border-blue-100">
            <div className="flex items-center justify-between mb-5">
              <div>
                <h2 className="text-lg font-bold text-foreground">选择模型</h2>
                <p className="text-xs text-muted-foreground mt-0.5">
                  {TASK_TYPES.find(t => t.key === taskPickerKey)?.label || taskPickerKey}
                </p>
              </div>
              <button
                onClick={() => { setTaskPickerOpen(false); setTaskSearchQuery('') }}
                className="rounded-full p-2 hover:bg-muted transition-colors"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            {/* 搜索框 */}
            <div className="relative mb-4">
              <Search className="absolute left-3.5 top-1/2 -translate-y-1/2 h-4 w-4 text-primary" />
              <input
                value={taskSearchQuery}
                onChange={(e) => setTaskSearchQuery(e.target.value)}
                placeholder="搜索已添加到模型管理的模型…"
                className="input w-full rounded-full pl-10"
                autoFocus
              />
            </div>

            {/* 模型列表 */}
            <div className="space-y-1 max-h-[50vh] overflow-y-auto rounded-xl">
              {models.filter(m => m.name && m.model_identifier)
                .filter(m => !taskSearchQuery || m.name.toLowerCase().includes(taskSearchQuery.toLowerCase()))
                .map(model => {
                  const taskList = (taskConfig[taskPickerKey as keyof ModelTaskConfig] as TaskConfig | undefined)?.model_list || []
                  const isSelected = taskList.includes(model.name)
                  return (
                    <button
                      key={model.name}
                      onClick={() => handleTaskModelToggle(taskPickerKey, model.name)}
                      className={`flex w-full items-center gap-3 rounded-xl px-3.5 py-3 text-left text-sm transition-all duration-150 ${
                        isSelected
                          ? 'bg-surface border border-primary/20'
                          : 'hover:bg-surface/50 border border-transparent'
                      }`}
                    >
                      <div
                        className={`flex h-6 w-6 flex-shrink-0 items-center justify-center rounded-full border-2 transition-all duration-200 ${
                          isSelected
                            ? 'border-emerald-500 bg-emerald-500 ring-[3px] ring-emerald-300/50 shadow-md shadow-emerald-500/30 scale-110'
                            : 'border-muted-foreground/30 hover:border-emerald-400/60'
                        }`}
                      >
                        {isSelected && <Check className="h-5 w-5 text-white" strokeWidth={3.5} />}
                      </div>
                      <div className="flex-1 min-w-0">
                        <div className="font-semibold truncate">{model.name}</div>
                        <div className="text-xs text-muted-foreground font-mono truncate mt-0.5">
                          {model.model_identifier}
                        </div>
                      </div>
                      <span className="badge badge-blue">
                        {model.api_provider}
                      </span>
                    </button>
                  )
                })}
              {models.filter(m => m.name && m.model_identifier).length === 0 && (
                <div className="py-12 text-center text-sm text-muted-foreground">
                  <Cpu size={28} className="mx-auto mb-3 opacity-30" />
                  <p className="font-medium">暂无模型</p>
                  <p className="text-xs mt-1 opacity-70">请先在「模型管理」中添加模型</p>
                </div>
              )}
              {models.filter(m => m.name && m.model_identifier).length > 0 &&
                models.filter(m => m.name && m.model_identifier).filter(m => !taskSearchQuery || m.name.toLowerCase().includes(taskSearchQuery.toLowerCase())).length === 0 && (
                <div className="py-12 text-center text-sm text-muted-foreground">
                  <Search size={28} className="mx-auto mb-3 opacity-30" />
                  <p className="font-medium">没有匹配的模型</p>
                  <p className="text-xs mt-1 opacity-70">尝试其他搜索词</p>
                </div>
              )}
            </div>

            <div className="mt-6 flex justify-end">
              <button
                onClick={() => { setTaskPickerOpen(false); setTaskSearchQuery('') }}
                className="btn btn-accent"
              >
                完成
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {/* ═══════ 提供商编辑弹窗 ═══════ */}
      {editDialogOpen && editingProvider && (
        <Dialog
          open={editDialogOpen}
          onOpenChange={(v) => { if (!v) setEditDialogOpen(false) }}
          contentClassName="max-w-lg"
          overlayClassName="bg-black/40 backdrop-blur-sm animate-fade-in"
          scrollable={false}
        >
          <div className="w-full card rounded-2xl p-6 shadow-2xl max-h-[90vh] overflow-y-auto animate-in zoom-in-95 border border-blue-100">
            <div className="flex items-center justify-between mb-5">
              <div>
                <h2 className="text-lg font-bold text-foreground">
                  {editingIndex !== null ? '编辑提供商' : '添加提供商'}
                </h2>
                {editingProvider.name && (
                  <p className="text-xs text-muted-foreground mt-0.5">{editingProvider.name}</p>
                )}
              </div>
              <button
                onClick={() => setEditDialogOpen(false)}
                className="rounded-full p-2 hover:bg-muted transition-colors"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            <div className="space-y-5">
              {/* 模板选择 */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  提供商模板
                  <span className="ml-1 text-xs font-normal text-muted-foreground">（辅助填写）</span>
                </label>
                <div className="relative">
                  <button
                    type="button"
                    onClick={() => setTemplateOpen(!templateOpen)}
                    className="input flex w-full items-center justify-between rounded-full"
                  >
                    <span className={selectedTemplate === 'custom' ? 'text-muted-foreground' : 'text-primary'}>
                      {PROVIDER_TEMPLATES.find(t => t.id === selectedTemplate)?.displayName || '选择模板…'}
                    </span>
                    <ChevronsUpDown className="h-4 w-4 opacity-40" />
                  </button>
                  {templateOpen && (
                    <div ref={templateDropdownRef} className="absolute z-10 mt-1.5 w-full rounded-xl border border-border bg-card shadow-xl max-h-64 overflow-y-auto animate-in slide-in-from-top-2">
                      {PROVIDER_TEMPLATES.map(tpl => (
                        <button
                          key={tpl.id}
                          type="button"
                          onClick={() => applyTemplate(tpl.id)}
                          className={`flex w-full items-center gap-3 px-4 py-3 text-sm transition-colors hover:bg-surface ${
                            selectedTemplate === tpl.id
                              ? 'bg-surface'
                              : ''
                          }`}
                        >
                          {selectedTemplate === tpl.id ? (
                            <Check className="h-4 w-4 flex-shrink-0 text-primary" />
                          ) : (
                            <div className="h-4 w-4 flex-shrink-0 rounded-full border-2 border-primary/30" />
                          )}
                          <span className="font-semibold">{tpl.displayName}</span>
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              </div>

              {/* 名称 */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  提供商名称 <span className="text-red-400">*</span>
                </label>
                <input
                  value={editingProvider.name}
                  onChange={(e) => setEditingProvider({ ...editingProvider, name: e.target.value })}
                  placeholder="例如: DeepSeek, OpenAI"
                  className="input w-full rounded-full placeholder:text-muted-foreground/50"
                />
              </div>

              {/* 基础URL */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  基础 URL <span className="text-red-400">*</span>
                </label>
                <input
                  value={editingProvider.base_url}
                  onChange={(e) => setEditingProvider({ ...editingProvider, base_url: e.target.value })}
                  placeholder="https://api.example.com/v1"
                  disabled={selectedTemplate !== 'custom'}
                  className={`input w-full rounded-full ${
                    selectedTemplate !== 'custom' ? 'opacity-50 cursor-not-allowed border-primary/20' : ''
                  }`}
                />
                {selectedTemplate !== 'custom' && (
                  <p className="mt-1.5 text-xs text-muted-foreground">使用模板时 URL 自动填充</p>
                )}
              </div>

              {/* API Key */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  API Key <span className="text-red-400">*</span>
                </label>
                <div className="flex gap-2">
                  <div className="relative flex-1">
                    <input
                      type={showApiKey ? 'text' : 'password'}
                      value={editingProvider.api_key}
                      onChange={(e) => setEditingProvider({ ...editingProvider, api_key: e.target.value })}
                      placeholder="sk-…"
                      className="input w-full rounded-full pr-10"
                    />
                  </div>
                  <button
                    type="button"
                    onClick={() => setShowApiKey(!showApiKey)}
                    className="btn btn-outline rounded-full px-3"
                    title={showApiKey ? '隐藏' : '显示'}
                  >
                    {showApiKey ? <EyeOff className="h-4 w-4 text-primary" /> : <Eye className="h-4 w-4 text-primary" />}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      navigator.clipboard.writeText(editingProvider.api_key)
                      setMessage('已复制 API Key')
                    }}
                    className="btn btn-outline rounded-full px-3"
                    title="复制"
                  >
                    <Copy className="h-4 w-4 text-primary" />
                  </button>
                </div>
              </div>

              {/* 客户端类型 */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">客户端类型</label>
                <select
                  value={editingProvider.client_type}
                  onChange={(e) => setEditingProvider({ ...editingProvider, client_type: e.target.value })}
                  disabled={selectedTemplate !== 'custom'}
                  className={`input w-full rounded-full ${
                    selectedTemplate !== 'custom' ? 'opacity-50 cursor-not-allowed border-primary/20' : ''
                  }`}
                >
                  <option value="openai">OpenAI 兼容</option>
                  <option value="anthropic">Anthropic（原生协议）</option>
                  <option value="gemini">Gemini（原生协议）</option>
                  <option value="local">本地模型（llama.cpp）</option>
                </select>
              </div>

              {/* 高级参数 */}
              <div className="rounded-xl border border-border bg-muted p-4">
                <p className="mb-3 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                  高级参数
                </p>
                <div className="grid grid-cols-3 gap-3">
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">最大重试</label>
                    <input
                      type="number"
                      min="0"
                      value={editingProvider.max_retry ?? ''}
                      onChange={(e) => setEditingProvider({ ...editingProvider, max_retry: parseInt(e.target.value) || 0 })}
                      className="input w-full rounded-full text-center"
                      placeholder="2"
                    />
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">超时(秒)</label>
                    <input
                      type="number"
                      min="1"
                      value={editingProvider.timeout ?? ''}
                      onChange={(e) => setEditingProvider({ ...editingProvider, timeout: parseInt(e.target.value) || 30 })}
                      className="input w-full rounded-full text-center"
                      placeholder="30"
                    />
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">重试间隔(秒)</label>
                    <input
                      type="number"
                      min="1"
                      value={editingProvider.retry_interval ?? ''}
                      onChange={(e) => setEditingProvider({ ...editingProvider, retry_interval: parseInt(e.target.value) || 10 })}
                      className="input w-full rounded-full text-center"
                      placeholder="10"
                    />
                  </div>
                </div>
              </div>
            </div>

            <div className="mt-6 flex justify-end gap-3">
              <button
                onClick={() => setEditDialogOpen(false)}
                className="btn btn-outline"
              >
                取消
              </button>
              <button
                onClick={handleSaveProvider}
                className="btn btn-accent"
              >
                保存提供商
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {/* ═══════ 删除确认弹窗 ═══════ */}
      {deleteConfirmOpen && deleteConfirmModel && (
        <Dialog open={deleteConfirmOpen} onOpenChange={(v) => { if (!v) setDeleteConfirmOpen(false) }}>
          <DialogContent className="max-w-sm">
            <div className="p-5">
              <div className="flex items-start gap-4">
                <div className="flex h-10 w-10 flex-shrink-0 items-center justify-center rounded-full bg-red-100">
                  <AlertTriangle className="h-5 w-5 text-red-600" />
                </div>
                <div className="flex-1 min-w-0">
                  <DialogHeader className="border-0 p-0">
                    <DialogTitle className="text-base">确认删除</DialogTitle>
                  </DialogHeader>
                  <p className="mt-2 text-sm text-muted-foreground">
                    确定要删除模型 <strong className="text-foreground">{deleteConfirmModel.name}</strong> 吗？
                  </p>
                  {usedModelNames.has(deleteConfirmModel.name) && (
                    <div className="mt-3 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-xs text-amber-700">
                      <p>该模型正在被任务使用，删除后相关任务将无法使用此模型，此操作无法撤销。</p>
                    </div>
                  )}
                </div>
              </div>
              <div className="mt-5 flex justify-end gap-3">
                <button
                  onClick={() => { setDeleteConfirmOpen(false); setDeleteConfirmModel(null) }}
                  className="btn btn-outline"
                >
                  取消
                </button>
                <button
                  onClick={() => {
                    handleDeleteModel(deleteConfirmModel.origIdx)
                    setDeleteConfirmOpen(false)
                    setDeleteConfirmModel(null)
                  }}
                  className="btn bg-red-600 text-white hover:bg-red-700"
                >
                  确认删除
                </button>
              </div>
            </div>
            <DialogClose onClick={() => { setDeleteConfirmOpen(false); setDeleteConfirmModel(null) }} className="absolute top-3 right-3" />
          </DialogContent>
        </Dialog>
      )}

      {/* ═══════ 模型编辑弹窗 ═══════ */}
      {modelDialogOpen && (
        <Dialog
          open={modelDialogOpen}
          onOpenChange={(v) => { if (!v) setModelDialogOpen(false) }}
          contentClassName="max-w-3xl"
          overlayClassName="bg-black/40 backdrop-blur-sm animate-fade-in"
          scrollable={false}
        >
          <div className="w-full card rounded-2xl p-6 shadow-2xl max-h-[90vh] overflow-y-auto animate-in zoom-in-95 border border-blue-100">
            <div className="flex items-center justify-between mb-5">
              <div>
                <h2 className="text-lg font-bold text-foreground">
                  {editingModelIndex !== null ? '编辑模型' : '添加模型'}
                </h2>
                {editingModel.name && (
                  <p className="text-xs text-muted-foreground mt-0.5">{editingModel.name}</p>
                )}
              </div>
              <button
                onClick={() => { setModelDialogOpen(false); }}
                className="rounded-full p-2 hover:bg-muted transition-colors"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            <div className="space-y-5">
              {/* 模型名称 */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  模型名称 <span className="text-red-400">*</span>
                </label>
                <input
                  value={editingModel.name}
                  onChange={(e) => setEditingModel({ ...editingModel, name: e.target.value })}
                  placeholder="例如: deepseek-chat"
                  className="input w-full rounded-full placeholder:text-muted-foreground/50"
                />
                <p className="mt-1.5 text-xs text-muted-foreground">
                  用于在任务分配中引用的名称
                </p>
              </div>

              {/* 所属提供商 */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  所属提供商 <span className="text-red-400">*</span>
                </label>
                <select
                  value={editingModel.api_provider}
                  onChange={(e) => handleModelProviderChange(e.target.value)}
                  className="input w-full rounded-full"
                >
                  {providers.map(p => (
                    <option key={p.name} value={p.name}>{p.name}</option>
                  ))}
                </select>
              </div>

              {/* 模型标识符 */}
              <div>
                <label className="mb-2 block text-sm font-semibold text-foreground">
                  模型标识符 <span className="text-red-400">*</span>
                </label>
                <div className="relative">
                  <input
                    value={editingModel.model_identifier}
                    onChange={(e) => handleModelIdentifierChange(e.target.value)}
                    placeholder="例如: deepseek-chat"
                    className="input w-full rounded-full pr-10"
                  />
                  {searchingModels && (
                    <RefreshCw className="absolute right-3.5 top-1/2 -translate-y-1/2 h-4 w-4 animate-spin text-primary" />
                  )}
                </div>
                <p className="mt-1.5 text-xs text-muted-foreground">
                  实际传递给 API 的模型 ID，下方列表为当前提供商的可用模型
                </p>

                {/* 远程模型列表 */}
                {remoteModels.length > 0 && (
                  <div className="mt-3 max-h-44 overflow-y-auto rounded-xl border border-border bg-muted p-2 space-y-1">
                    {remoteModels
                      .filter(m => !modelIdSearch || m.id.toLowerCase().includes(modelIdSearch.toLowerCase()))
                      .map(m => (
                      <button
                        key={m.id}
                        type="button"
                        onClick={() => setEditingModel({
                          ...editingModel,
                          name: m.id,
                          model_identifier: m.id,
                        })}
                        className="flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left text-sm hover:bg-surface transition-all duration-150"
                      >
                        <div className="flex h-6 w-6 items-center justify-center rounded-full bg-surface">
                          <Cpu className="h-3 w-3" style={{ color: 'hsl(var(--primary))' }} />
                        </div>
                        <div className="flex-1 min-w-0">
                          <code className="text-xs font-mono font-medium">{m.id}</code>
                          {m.owned_by && (
                            <span className="ml-2 text-xs text-muted-foreground">by {m.owned_by}</span>
                          )}
                        </div>
                      </button>
                    ))}
                  </div>
                )}
              </div>

              {/* 高级参数 */}
              <div className="rounded-xl border border-border bg-muted p-4">
                <p className="mb-3 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                  高级参数（可选）
                </p>
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">输入价格</label>
                    <input
                      type="number"
                      min="0"
                      step="0.001"
                      value={editingModel.price_in ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, price_in: parseFloat(e.target.value) || 0 })}
                      className="input w-full rounded-full text-center"
                      placeholder="0"
                    />
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">输出价格</label>
                    <input
                      type="number"
                      min="0"
                      step="0.001"
                      value={editingModel.price_out ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, price_out: parseFloat(e.target.value) || 0 })}
                      className="input w-full rounded-full text-center"
                      placeholder="0"
                    />
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">缓存命中价格</label>
                    <input
                      type="number"
                      min="0"
                      step="0.001"
                      value={editingModel.price_cache ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, price_cache: e.target.value === '' ? undefined : parseFloat(e.target.value) || 0 })}
                      className="input w-full rounded-full text-center"
                      placeholder="同输入价"
                    />
                    <p className="mt-1.5 text-[11px] leading-relaxed text-muted-foreground">
                      命中前缀缓存的输入 Token 单价；不填则按输入价格计费。
                    </p>
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">温度</label>
                    <input
                      type="number"
                      min="0"
                      max="2"
                      step="0.1"
                      value={editingModel.temperature ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, temperature: parseFloat(e.target.value) || undefined })}
                      className="input w-full rounded-full text-center"
                      placeholder="默认"
                    />
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">最大 Token</label>
                    <input
                      type="number"
                      min="1"
                      step="1"
                      value={editingModel.max_tokens ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, max_tokens: parseInt(e.target.value) || undefined })}
                      className="input w-full rounded-full text-center"
                      placeholder="默认"
                    />
                    <p className="mt-1.5 text-[11px] leading-relaxed text-muted-foreground">
                      仅插件与翻译链路生效，主对话链路不受此值限制。
                    </p>
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">超时(秒)</label>
                    <input
                      type="number"
                      min="1"
                      step="1"
                      value={editingModel.timeout ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, timeout: parseInt(e.target.value) || undefined })}
                      className="input w-full rounded-full text-center"
                      placeholder="默认"
                    />
                  </div>
                  <div>
                    <label className="mb-1.5 block text-xs font-medium text-muted-foreground">上下文窗口(tokens)</label>
                    <input
                      type="number"
                      min="1"
                      step="1"
                      value={editingModel.context_window ?? ''}
                      onChange={(e) => setEditingModel({ ...editingModel, context_window: parseInt(e.target.value) || undefined })}
                      className="input w-full rounded-full text-center"
                      placeholder="可空，如 131072"
                    />
                  </div>
                </div>
                <div className="mt-3 pt-3 border-t" style={{ borderColor: 'hsl(var(--border) / 0.5)' }}>
                  <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
                    <label className="flex items-center gap-2.5 text-xs text-muted-foreground cursor-pointer select-none">
                      <input
                        type="checkbox"
                        checked={editingModel.force_stream_mode ?? false}
                        onChange={(e) => setEditingModel({ ...editingModel, force_stream_mode: e.target.checked })}
                        className="rounded border-primary/30 text-primary focus:ring-primary/20"
                      />
                      <span className="font-medium">强制流式模式</span>
                    </label>
                    <label className="flex items-center gap-2.5 text-xs text-foreground">
                      <span className="font-medium whitespace-nowrap">思考模式</span>
                      <select
                        value={editingModel.thinking || 'auto'}
                        onChange={(e) => setEditingModel({ ...editingModel, thinking: e.target.value })}
                        className="input w-44 rounded-full text-xs"
                      >
                        <option value="auto">自动（交给模型判断）</option>
                        <option value="enabled">开启深度思考</option>
                        <option value="disabled">关闭深度思考</option>
                        <option value="low">深度思考：低强度（low）</option>
                        <option value="medium">深度思考：中强度（medium）</option>
                        <option value="high">深度思考：高强度（high）</option>
                        <option value="max">深度思考：最高强度（max）</option>
                      </select>
                    </label>
                  </div>
                  <p className="mt-2 text-xs text-muted-foreground/70">
                    深度思考（DeepThink）开启时首 token 等待会更长；工具调用等确定性场景建议关闭以降低耗时与超时风险。
                    默认就是「自动」：云端不下发思考参数，交给服务端按模型自身默认处理；本地写成 reasoning=auto，由模型模板决定。
                    始终思考的模型（如 GLM-5.3 系列）不能关闭，只能选 low / high / max；选「开启」时使用模型默认档位。
                    本地模型会把选择写进推理预设：自动 → reasoning=auto；开启/强度档位 → reasoning=on + reasoning-effort；
                    关闭时普通模型用 reasoning-budget=0（保住工具调用），多模态用 reasoning=off。
                  </p>
                </div>
              </div>
            </div>

            <div className="mt-6 flex justify-end gap-3">
              <button
                onClick={() => { setModelDialogOpen(false); }}
                className="btn btn-outline"
              >
                取消
              </button>
              <button
                onClick={handleSaveModel}
                className="btn btn-accent"
              >
                保存模型
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </div>
  )
}
