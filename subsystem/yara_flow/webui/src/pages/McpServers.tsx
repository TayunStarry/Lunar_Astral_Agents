import { useState, useEffect, useCallback, useRef } from 'react'
import {
  Waypoints,
  RefreshCw,
  Plus,
  Save,
  Trash2,
  CheckCircle2,
  AlertTriangle,
  Plug,
  PlugZap,
  Boxes,
  Wrench,
  Eye,
  Power,
} from 'lucide-react'
import {
  fetchMcpServers,
  createMcpServer,
  updateMcpServer,
  deleteMcpServer,
  fetchMcpServerTools,
  type McpServerItem,
  type McpToolInfo,
} from '../lib/api'

interface FormState {
  id: string
  name: string
  enabled: boolean
  visible: boolean
  transport: string // stdio | sse | http
  command: string
  argsText: string // 每行一个参数
  envText: string // 每行 K=V
  url: string
  headersText: string // 每行 K=V
  allowedGroups: string[]
  environments: string[] // group | office
  toolEnvironments: Record<string, string[]> // 按工具覆盖环境
  agent: string          // 交给哪个 B 级域代理
}

const emptyForm: FormState = {
  id: '',
  name: '',
  enabled: true,
  visible: false,
  transport: 'stdio',
  command: '',
  argsText: '',
  envText: '',
  url: '',
  headersText: '',
  allowedGroups: [],
  environments: ['group'],
  toolEnvironments: {},
  agent: '',
}

const ENV_OPTIONS = [
  { value: 'group', label: '群环境', desc: '聊天 / 决策链' },
  { value: 'office', label: '办公环境', desc: '办公循环' },
]

const AGENT_OPTIONS = [
  { value: '', label: '不分配（Planner 直接调用）' },
  { value: 'info', label: '查信息（B 级代理）' },
  { value: 'do_task', label: '动手做事（B 级代理）' },
  { value: 'social', label: '对外沟通（域）' },
  { value: 'self', label: '自身状态（域）' },
  { value: 'create', label: '生成内容（域）' },
]

const STATUS_META: Record<string, { label: string; cls: string }> = {
  connected: { label: '已连接', cls: 'bg-emerald-500/10 text-emerald-600' },
  connecting: { label: '连接中', cls: 'bg-amber-500/10 text-amber-600' },
  error: { label: '连接失败', cls: 'bg-red-500/10 text-red-600' },
  disabled: { label: '已停用', cls: 'bg-gray-500/10 text-gray-500' },
}

function parseKV(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const t = line.trim()
    if (!t) continue
    const eq = t.indexOf('=')
    if (eq <= 0) continue
    out[t.slice(0, eq).trim()] = t.slice(eq + 1).trim()
  }
  return out
}

function formatKV(obj: Record<string, string> | undefined): string {
  if (!obj) return ''
  return Object.entries(obj)
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

// buildServerPayload PUT 需要完整配置：按服务器现有信息回填，避免把 env/headers 清空。
function buildServerPayload(s: McpServerItem, extra: Partial<McpServerItem> = {}): Record<string, unknown> {
  const payload: Record<string, unknown> = {
    id: s.id,
    name: s.name,
    enabled: s.enabled ?? true,
    visible: s.visible ?? false,
    transport: s.transport,
    allowed_groups: s.allowed_groups || [],
    environments: (s.environments && s.environments.length > 0) ? s.environments : ['group'],
    tool_environments: s.tool_environments || {},
    agent: s.agent || '',
    ...extra,
  }
  if (s.transport === 'stdio') {
    payload.command = s.command || ''
    payload.args = s.args || []
    if (s.env && Object.keys(s.env).length > 0) payload.env = s.env
  } else {
    payload.url = s.url || ''
    if (s.headers && Object.keys(s.headers).length > 0) payload.headers = s.headers
  }
  return payload
}

export function McpServers() {
  const [servers, setServers] = useState<McpServerItem[]>([])
  const [selected, setSelected] = useState<string | null>(null)
  const [form, setForm] = useState<FormState>(emptyForm)
  const [isEditing, setIsEditing] = useState(false)

  const [tools, setTools] = useState<McpToolInfo[]>([])
  const [toolsShown, setToolsShown] = useState<Record<string, boolean>>({})

  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [toggleBusy, setToggleBusy] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [message, setMessage] = useState('')
  const [messageType, setMessageType] = useState<'success' | 'error'>('success')
  const messageTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  const showMessage = (msg: string, type: 'success' | 'error') => {
    setMessage(msg)
    setMessageType(type)
    // 每次提示都重置定时器，旧定时器不能提前清掉新提示
    if (messageTimerRef.current) clearTimeout(messageTimerRef.current)
    messageTimerRef.current = setTimeout(() => setMessage(''), 5000)
  }

  useEffect(() => () => {
    if (messageTimerRef.current) clearTimeout(messageTimerRef.current)
  }, [])

  const loadServers = useCallback(async () => {
    try {
      setLoading(true)
      const res = await fetchMcpServers()
      setServers(res.servers || [])
    } catch (err) {
      showMessage('加载 MCP 服务器失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    loadServers()
  }, [loadServers])

  const resetForm = () => {
    setForm(emptyForm)
    setIsEditing(false)
  }

  const selectServer = async (s: McpServerItem) => {
    setSelected(s.id)
    setIsEditing(true)
    setForm({
      id: s.id,
      name: s.name || '',
      enabled: s.enabled ?? true,
      visible: s.visible ?? false,
      transport: s.transport || 'stdio',
      command: s.command || '',
      argsText: (s.args || []).join('\n'),
      envText: formatKV(s.env),
      url: s.url || '',
      headersText: formatKV(s.headers),
      allowedGroups: s.allowed_groups || [],
      environments: (s.environments && s.environments.length > 0) ? s.environments : ['group'],
      toolEnvironments: s.tool_environments || {},
      agent: s.agent || '',
    })
  }

  // 列表页直接切换启用状态：PUT 需要完整配置，按现有服务器信息回填，避免清空 env/headers
  const handleToggleEnabled = async (s: McpServerItem) => {
    const next = !s.enabled
    const payload = buildServerPayload(s, { enabled: next })
    setToggleBusy(s.id)
    try {
      await updateMcpServer(s.id, payload)
      showMessage(`服务器「${s.name}」已${next ? '启用' : '停用'}`, 'success')
      await loadServers()
      if (selected === s.id) setForm(prev => ({ ...prev, enabled: next }))
    } catch (err) {
      showMessage('切换失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    } finally {
      setToggleBusy(null)
    }
  }

  // 单个工具的环境覆盖：envs=null 表示恢复"跟随服务器"。
  const handleToolEnvChange = async (s: McpServerItem, toolName: string, envs: string[] | null) => {
    const overrides: Record<string, string[]> = { ...(s.tool_environments || {}) }
    if (envs === null) {
      delete overrides[toolName]
    } else {
      overrides[toolName] = envs
    }
    try {
      const payload = buildServerPayload(s, { tool_environments: overrides })
      await updateMcpServer(s.id, payload)
      await loadServers()
    } catch (err) {
      showMessage('工具环境保存失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    }
  }

  const toggleTools = async (id: string) => {
    const willShow = !toolsShown[id]
    setToolsShown(prev => ({ ...prev, [id]: willShow }))
    if (!willShow) return
    // 选中该服务器，保证工具清单渲染条件 selected === s.id 成立
    setSelected(id)
    try {
      const res = await fetchMcpServerTools(id)
      setTools(res.tools || [])
    } catch (err) {
      setTools([])
      showMessage('拉取工具清单失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    }
  }

  const toggleEnv = (v: string) => {
    setForm(prev => {
      if (prev.environments.includes(v)) {
        return { ...prev, environments: prev.environments.filter(x => x !== v) }
      }
      return { ...prev, environments: [...prev.environments, v] }
    })
  }

  const addGroup = (v: string) => {
    const t = v.trim()
    if (!t) return
    setForm(prev => {
      if (prev.allowedGroups.includes(t)) return prev
      return { ...prev, allowedGroups: [...prev.allowedGroups, t] }
    })
  }

  const removeGroup = (g: string) => {
    setForm(prev => ({ ...prev, allowedGroups: prev.allowedGroups.filter(x => x !== g) }))
  }

  const handleSave = async () => {
    if (!form.id.trim() || !form.name.trim()) {
      showMessage('请填写服务器 ID 与名称', 'error')
      return
    }
    if (form.transport === 'stdio' && !form.command.trim()) {
      showMessage('stdio 需要填写命令', 'error')
      return
    }
    if (form.transport !== 'stdio' && !form.url.trim()) {
      showMessage('需要填写服务 URL', 'error')
      return
    }
    if (form.environments.length === 0) {
      showMessage('请至少选择一个投放环境（群环境或办公环境）', 'error')
      return
    }
    setSaving(true)
    try {
      const payload: any = {
        id: form.id,
        name: form.name,
        enabled: form.enabled,
        visible: form.visible,
        transport: form.transport,
        allowed_groups: form.allowedGroups,
        environments: form.environments,
        tool_environments: form.toolEnvironments,
        agent: form.agent,
      }
      if (form.transport === 'stdio') {
        payload.command = form.command
        payload.args = form.argsText.split('\n').map(s => s.trim()).filter(Boolean)
        const env = parseKV(form.envText)
        if (Object.keys(env).length > 0) payload.env = env
      } else {
        payload.url = form.url
        const headers = parseKV(form.headersText)
        if (Object.keys(headers).length > 0) payload.headers = headers
      }
      if (isEditing) {
        const res = await updateMcpServer(form.id, payload)
        showMessage(`服务器「${res.server.name}」已更新`, 'success')
      } else {
        const res = await createMcpServer(payload)
        showMessage(`服务器「${res.server.name}」已新增`, 'success')
      }
      await loadServers()
      // 保存后跳回列表，避免用不完整的 payload 反填导致 env/headers 丢失
      setSelected(null)
      setTools([])
      resetForm()
    } catch (err) {
      showMessage('保存失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    } finally {
      setSaving(false)
    }
  }

  const handleDelete = async () => {
    if (!form.id || deleting) return
    if (!window.confirm(`确定删除服务器「${form.name}」？其全部工具将不再可用。`)) return
    setDeleting(true)
    try {
      await deleteMcpServer(form.id)
      showMessage('服务器已删除', 'success')
      resetForm()
      setSelected(null)
      setTools([])
      await loadServers()
    } catch (err) {
      showMessage('删除失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    } finally {
      setDeleting(false)
    }
  }

  return (
    <div className="min-h-screen aurora-bg">
      <div className="h-1.5 bg-gradient-to-r from-[#60a5fa] via-[#f472b6] to-[#60a5fa]" />
      <div className="p-6 lg:p-8 stagger">
        {/* 标题区 */}
        <div className="mb-8">
          <div className="flex items-start justify-between flex-wrap gap-4">
            <div className="flex items-center gap-4">
              <div className="h-12 w-12 rounded-2xl card-glow-blue flex items-center justify-center">
                <Waypoints className="h-6 w-6 text-[#60a5fa]" />
              </div>
              <div>
                <h1 className="text-2xl font-bold tracking-tight text-gradient">MCP 服务器</h1>
                <p className="text-sm text-muted-foreground mt-1">
                  在运行时管理 MCP 服务器（stdio / SSE / StreamableHTTP），工具按所选环境接入群聊或办公
                </p>
              </div>
            </div>
            <div className="flex items-center gap-3">
              <button onClick={loadServers} className="flex items-center gap-2 btn btn-outline">
                <RefreshCw className="h-4 w-4" />
                刷新
              </button>
              <button onClick={resetForm} className="flex items-center gap-2 btn btn-accent">
                <Plus className="h-4 w-4" />
                新增服务器
              </button>
            </div>
          </div>
        </div>

        {/* 消息提示 */}
        {message && (
          <div className={`mb-6 flex items-center gap-3 card rounded-2xl p-4 border ${messageType === 'success' ? 'card-glow-blue' : 'border-red-200 bg-red-50/50'}`}>
            <div className={`h-10 w-10 rounded-full flex items-center justify-center shrink-0 ${messageType === 'success' ? 'bg-[#60a5fa]/10' : 'bg-red-100'}`}>
              {messageType === 'success'
                ? <CheckCircle2 className="h-5 w-5 text-[#60a5fa]" />
                : <AlertTriangle className="h-5 w-5 text-red-500" />}
            </div>
            <span className={`text-sm font-medium ${messageType === 'success' ? 'text-[#60a5fa]' : 'text-red-700'}`}>{message}</span>
          </div>
        )}

        <div className="grid gap-6 lg:grid-cols-[340px_1fr]">
          {/* 左侧：服务器列表 */}
          <div className="space-y-3">
            {loading ? (
              <div className="card rounded-2xl p-8 text-center text-sm text-muted-foreground">加载中…</div>
            ) : servers.length === 0 ? (
              <div className="card rounded-2xl p-10 text-center">
                <div className="h-12 w-12 rounded-full bg-[#60a5fa]/10 flex items-center justify-center mx-auto mb-3">
                  <Plug className="h-6 w-6 text-[#60a5fa]/50" />
                </div>
                <p className="text-sm text-muted-foreground font-medium">还没有 MCP 服务器</p>
                <p className="text-xs text-muted-foreground/60 mt-1">点击右上角「新增服务器」添加</p>
              </div>
            ) : (
              servers.map(s => {
                const meta = STATUS_META[s.status || 'error'] || STATUS_META.error
                const showTools = toolsShown[s.id]
                return (
                  <div key={s.id}>
                    <div
                      onClick={() => selectServer(s)}
                      className={`card card-hover rounded-2xl p-4 cursor-pointer transition-all ${selected === s.id ? 'ring-2 ring-[#60a5fa]/60 card-glow-blue' : ''}`}
                    >
                      <div className="flex items-center justify-between mb-2">
                        <div className="flex items-center gap-2 min-w-0">
                          <div className="h-9 w-9 rounded-xl bg-[#60a5fa]/10 flex items-center justify-center shrink-0">
                            {s.enabled === false ? <PlugZap className="h-4 w-4 text-[#f472b6]" /> : <Plug className="h-4 w-4 text-[#60a5fa]" />}
                          </div>
                          <div className="min-w-0">
                            <p className="text-sm font-semibold truncate">{s.name}</p>
                            <p className="text-xs font-mono text-muted-foreground truncate">{s.id}</p>
                            <div className="flex flex-wrap items-center gap-1 mt-1">
                              {((s.environments && s.environments.length > 0) ? s.environments : ['group']).map(env => (
                                <span key={env} className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#60a5fa]/10 text-[#60a5fa]">
                                  {env === 'office' ? '办公环境' : '群环境'}
                                </span>
                              ))}
                              {s.agent && (
                                <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#f472b6]/10 text-[#f472b6]">
                                  B 级：{AGENT_OPTIONS.find(o => o.value === s.agent)?.label || s.agent}
                                </span>
                              )}
                            </div>
                          </div>
                        </div>
                        <div className="flex items-center gap-2 shrink-0">
                          <span className={`text-[11px] font-medium px-2 py-0.5 rounded-full ${meta.cls}`}>{meta.label}</span>
                          <button
                            onClick={e => {
                              e.stopPropagation()
                              handleToggleEnabled(s)
                            }}
                            disabled={toggleBusy === s.id}
                            className={`relative inline-flex h-6 w-10 items-center rounded-full transition-all duration-200 ${s.enabled ? 'bg-gradient-to-r from-[#f472b6] to-[#60a5fa]' : 'bg-gray-200'} ${toggleBusy === s.id ? 'opacity-50 cursor-wait' : ''}`}
                            role="switch"
                            aria-checked={s.enabled}
                            title={s.enabled ? '点击停用（不删除配置）' : '点击启用'}
                          >
                            <span className={`inline-block h-4 w-4 rounded-full bg-white shadow-md transition-transform duration-200 ${s.enabled ? 'translate-x-5' : 'translate-x-1'}`} />
                          </button>
                        </div>
                      </div>
                      <div className="flex items-center gap-3 text-xs text-muted-foreground">
                        <span className="badge">{s.transport?.toUpperCase()}</span>
                        <span>{s.tool_count ?? 0} 工具</span>
                        {s.visible ? <span className="badge badge-blue">常驻可见</span> : <span className="badge">deferred</span>}
                      </div>
                    </div>
                    <button
                      onClick={() => toggleTools(s.id)}
                      className="mt-1 ml-2 flex items-center gap-1 text-xs text-[#60a5fa] hover:opacity-80"
                    >
                      <Boxes className="h-3.5 w-3.5" />
                      {showTools ? '收起工具清单' : '查看工具清单'}
                    </button>
                    {showTools && selected === s.id && (
                      <div className="mt-2">
                        <ToolList
                          serverId={s.id}
                          tools={tools}
                          environments={(s.environments && s.environments.length > 0) ? s.environments : ['group']}
                          overrides={s.tool_environments || {}}
                          onEnvChange={(toolName, envs) => handleToolEnvChange(s, toolName, envs)}
                        />

                      </div>
                    )}
                  </div>
                )
              })
            )}
          </div>

          {/* 右侧：编辑表单 */}
          <div className="card card-hover rounded-2xl overflow-hidden card-glow">
            <div className="px-6 pt-6 pb-4 border-b border-border/60">
              <div className="flex items-center gap-3">
                <div className="h-12 w-12 rounded-2xl card-glow-pink flex items-center justify-center">
                  <Wrench className="h-6 w-6 text-[#f472b6]" />
                </div>
                <div>
                  <h3 className="font-semibold text-sm">{isEditing ? '编辑服务器' : '新增服务器'}</h3>
                  <p className="text-xs text-muted-foreground">{isEditing ? `当前：${form.name || form.id}` : '填写连接信息以接入 MCP 工具'}</p>
                </div>
              </div>
            </div>

            <div className="px-6 py-6 space-y-5">
              {/* 基础信息 */}
              <div className="grid gap-4 sm:grid-cols-2">
                <div>
                  <label className="text-sm font-medium text-foreground mb-1.5 block">服务器 ID</label>
                  <input
                    type="text"
                    value={form.id}
                    disabled={isEditing}
                    onChange={e => setForm(prev => ({ ...prev, id: e.target.value.trim() }))}
                    placeholder="例: filesystem-server"
                    className={`w-full input ${isEditing ? 'opacity-60' : ''}`}
                  />
                  <p className="text-xs text-muted-foreground mt-1">唯一标识，用于工具命名前缀，创建后不可改</p>
                </div>
                <div>
                  <label className="text-sm font-medium text-foreground mb-1.5 block">名称</label>
                  <input
                    type="text"
                    value={form.name}
                    onChange={e => setForm(prev => ({ ...prev, name: e.target.value }))}
                    placeholder="例: 本地文件系统"
                    className="w-full input"
                  />
                </div>
              </div>

              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">连接方式</label>
                <div className="grid grid-cols-3 gap-3">
                  {[
                    { v: 'stdio', label: 'stdio', desc: '本机进程' },
                    { v: 'sse', label: 'SSE', desc: '服务端推送' },
                    { v: 'http', label: 'StreamableHTTP', desc: '流式 HTTP' },
                  ].map(t => (
                    <button
                      key={t.v}
                      onClick={() => setForm(prev => ({ ...prev, transport: t.v }))}
                      className={`rounded-xl border p-3 text-left transition-all ${form.transport === t.v ? 'border-[#60a5fa] bg-[#60a5fa]/10' : 'border-border hover:bg-muted'}`}
                    >
                      <p className={`text-sm font-semibold ${form.transport === t.v ? 'text-[#60a5fa]' : ''}`}>{t.label}</p>
                      <p className="text-[11px] text-muted-foreground">{t.desc}</p>
                    </button>
                  ))}
                </div>
              </div>

              {form.transport === 'stdio' ? (
                <>
                  <div>
                    <label className="text-sm font-medium text-foreground mb-1.5 block">启动命令</label>
                    <input
                      type="text"
                      value={form.command}
                      onChange={e => setForm(prev => ({ ...prev, command: e.target.value }))}
                      placeholder="例: npx"
                      className="w-full input"
                    />
                  </div>
                  <div>
                    <label className="text-sm font-medium text-foreground mb-1.5 block">命令参数（每行一个）</label>
                    <textarea
                      value={form.argsText}
                      onChange={e => setForm(prev => ({ ...prev, argsText: e.target.value }))}
                      placeholder={"-y\n@modelcontextprotocol/server-filesystem\n/path/to/folder"}
                      rows={3}
                      className="w-full input resize-y font-mono"
                    />
                  </div>
                  <div>
                    <label className="text-sm font-medium text-foreground mb-1.5 block">环境变量（每行 K=V，可选）</label>
                    <textarea
                      value={form.envText}
                      onChange={e => setForm(prev => ({ ...prev, envText: e.target.value }))}
                      placeholder={"API_KEY=xxx\nBASE_URL=http://localhost:8080"}
                      rows={3}
                      className="w-full input resize-y font-mono"
                    />
                  </div>
                </>
              ) : (
                <>
                  <div>
                    <label className="text-sm font-medium text-foreground mb-1.5 block">服务 URL</label>
                    <input
                      type="text"
                      value={form.url}
                      onChange={e => setForm(prev => ({ ...prev, url: e.target.value }))}
                      placeholder={form.transport === 'sse' ? '例: http://localhost:8080/sse' : '例: http://localhost:8080/mcp'}
                      className="w-full input font-mono"
                    />
                  </div>
                  <div>
                    <label className="text-sm font-medium text-foreground mb-1.5 block">请求头（每行 K=V，可选）</label>
                    <textarea
                      value={form.headersText}
                      onChange={e => setForm(prev => ({ ...prev, headersText: e.target.value }))}
                      placeholder={"Authorization=Bearer eyJ..."}
                      rows={3}
                      className="w-full input resize-y font-mono"
                    />
                  </div>
                </>
              )}

              {/* 启用开关 */}
              <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4 rounded-xl bg-[#f472b6]/5 border border-[#f472b6]/20 px-4 py-3">
                <div className="flex items-center gap-3">
                  <div className="h-9 w-9 rounded-xl bg-[#f472b6]/10 flex items-center justify-center shrink-0">
                    <Power className="h-4 w-4 text-[#f472b6]" />
                  </div>
                  <div>
                    <span className="text-sm font-medium text-foreground">启用该服务器</span>
                    <p className="text-xs text-muted-foreground mt-0.5">关闭后不再连接、工具从决策链中撤下，但配置保留，随时可再打开</p>
                  </div>
                </div>
                <button
                  onClick={() => setForm(prev => ({ ...prev, enabled: !prev.enabled }))}
                  className={`relative inline-flex h-7 w-12 shrink-0 items-center rounded-full transition-all duration-200 ${form.enabled ? 'bg-gradient-to-r from-[#f472b6] to-[#60a5fa]' : 'bg-gray-200'}`}
                  role="switch"
                  aria-checked={form.enabled}
                >
                  <span className={`inline-block h-5 w-5 rounded-full bg-white shadow-md transition-transform duration-200 ${form.enabled ? 'translate-x-6' : 'translate-x-0.5'}`} />
                </button>
              </div>

              {/* 投放环境 + B 级分配 */}
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="rounded-xl bg-[#60a5fa]/5 border border-[#60a5fa]/20 px-4 py-3">
                  <div className="flex items-center justify-between mb-2">
                    <span className="text-sm font-medium text-foreground">投放环境</span>
                    <span className="text-[11px] text-muted-foreground">至少选一个</span>
                  </div>
                  <div className="flex flex-wrap gap-2">
                    {ENV_OPTIONS.map(opt => {
                      const active = form.environments.includes(opt.value)
                      return (
                        <button
                          key={opt.value}
                          onClick={() => toggleEnv(opt.value)}
                          title={opt.desc}
                          className={`rounded-full border px-3 py-1.5 text-xs font-medium transition-all ${active ? 'border-[#60a5fa] bg-[#60a5fa]/10 text-[#60a5fa]' : 'border-border text-muted-foreground hover:bg-muted'}`}
                        >
                          {opt.label}
                        </button>
                      )
                    })}
                  </div>
                  <p className="text-[11px] text-muted-foreground mt-2">
                    群环境只给聊天/决策链，办公环境只给办公循环，两边不会串。
                  </p>
                </div>
                <div>
                  <label className="text-sm font-medium text-foreground mb-1.5 block">分配给哪个 B 级</label>
                  <select
                    className="input w-full"
                    value={form.agent}
                    onChange={e => setForm(prev => ({ ...prev, agent: e.target.value }))}
                  >
                    {AGENT_OPTIONS.map(o => (
                      <option key={o.value} value={o.value}>{o.label}</option>
                    ))}
                  </select>
                  <p className="text-[11px] text-muted-foreground mt-1">
                    只有「查信息 / 动手做事」是真正的 B 级入口；选其它域时工具直接给 Planner。
                  </p>
                </div>
              </div>

              {/* 工具注入方式 */}
              <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4 rounded-xl bg-[#60a5fa]/5 border border-[#60a5fa]/20 px-4 py-3">
                <div>
                  <span className="text-sm font-medium text-foreground">常驻可见</span>
                  <p className="text-xs text-muted-foreground mt-0.5">关闭时工具默认收起，由工具检索按需发现后注入，更省 token</p>
                </div>
                <button
                  onClick={() => setForm(prev => ({ ...prev, visible: !prev.visible }))}
                  className={`relative inline-flex h-7 w-12 shrink-0 items-center rounded-full transition-all duration-200 ${form.visible ? 'bg-gradient-to-r from-[#f472b6] to-[#60a5fa]' : 'bg-gray-200'}`}
                  role="switch"
                  aria-checked={form.visible}
                >
                  <span className={`inline-block h-5 w-5 rounded-full bg-white shadow-md transition-transform duration-200 ${form.visible ? 'translate-x-6' : 'translate-x-0.5'}`} />
                </button>
              </div>

              {/* 群白名单 */}
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">
                  群白名单（空 = 全部群可用{form.environments.includes('group') ? '' : '；仅办公环境时此项不生效'}）
                </label>
                <div className="flex items-center gap-2 mb-3">
                  <input
                    type="text"
                    placeholder="输入群号后回车"
                    className="flex-1 input"
                    onKeyDown={e => {
                      if (e.key === 'Enter') {
                        addGroup((e.target as HTMLInputElement).value)
                        ;(e.target as HTMLInputElement).value = ''
                      }
                    }}
                  />
                  <button
                    onClick={e => {
                      const input = (e.currentTarget.previousElementSibling as HTMLInputElement)
                      if (input) { addGroup(input.value); input.value = '' }
                    }}
                    className="flex items-center gap-1.5 shrink-0 btn btn-accent"
                  >
                    <Plus className="h-4 w-4" />
                    添加
                  </button>
                </div>
                <div className="space-y-2 max-h-40 overflow-y-auto pr-0.5">
                  {form.allowedGroups.length > 0 ? (
                    form.allowedGroups.map(g => (
                      <div key={g} className="flex items-center justify-between rounded-xl bg-[#f472b6]/5 px-4 py-2.5 group hover:bg-[#f472b6]/10 border border-[#f472b6]/20 transition-all">
                        <span className="text-sm font-mono text-[#f472b6]">{g}</span>
                        <button
                          onClick={() => removeGroup(g)}
                          className="text-[#60a5fa] hover:text-[#f472b6] transition-all p-1.5 rounded-lg opacity-0 group-hover:opacity-100"
                          aria-label="移除群组"
                        >
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </div>
                    ))
                  ) : (
                    <p className="text-xs text-muted-foreground/70 text-center py-2">未限制 → 全群可用</p>
                  )}
                </div>
              </div>

              {/* 操作按钮 */}
              <div className="flex items-center gap-3 pt-2 border-t border-border/60">
                <button
                  onClick={handleSave}
                  disabled={saving}
                  className="flex items-center gap-2 btn btn-accent"
                >
                  <Save className="h-4 w-4" />
                  {saving ? '保存中…' : isEditing ? '保存修改' : '创建服务器'}
                </button>
                {isEditing && (
                  <button onClick={handleDelete} disabled={deleting} className="flex items-center gap-2 btn btn-outline text-red-500 border-red-200 hover:bg-red-50" style={{ opacity: deleting ? 0.5 : 1 }}>
                    <Trash2 className="h-4 w-4" />
                    {deleting ? '删除中…' : '删除'}
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}

// parseParamValue 把表单输入按参数类型解析为实际值
function parseParamValue(type: string, raw: string): unknown {
  switch (type) {
    case 'number':
    case 'integer': {
      const n = Number(raw)
      if (Number.isNaN(n)) throw new Error('not a number')
      return n
    }
    case 'boolean': {
      if (raw === 'true') return true
      if (raw === 'false') return false
      throw new Error('not a boolean')
    }
    case 'array':
    case 'object':
    case 'any':
    case 'enum':
      return JSON.parse(raw) // 非法 JSON 会抛错，由调用方提示
    default:
      return raw // string 及未知类型原样传
  }
}

// paramPlaceholder 按类型给出输入提示
function paramPlaceholder(p: McpToolInfo['parameters'][number]): string {
  switch (p.type) {
    case 'number':
    case 'integer':
      return '数字，如 3'
    case 'boolean':
      return 'true 或 false'
    case 'array':
      return 'JSON 数组，如 ["a.txt", "b.txt"]'
    case 'object':
      return 'JSON 对象，如 {"key": "value"}'
    case 'enum':
      return p.description.includes('可选值') ? p.description.replace('可选值: ', '') : '从可选值中选一个'
    default:
      return p.description || '文本内容'
  }
}

// ToolList 展示某个服务器的工具清单；每个工具可以单独覆盖投放环境。
function ToolList({ serverId, tools, environments, overrides, onEnvChange }: {
  serverId: string
  tools: McpToolInfo[]
  environments: string[]
  overrides: Record<string, string[]>
  onEnvChange: (toolName: string, envs: string[] | null) => void
}) {
  const [openTool, setOpenTool] = useState<string | null>(null)
  const [values, setValues] = useState<Record<string, string>>({})
  const [callMsg, setCallMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [calling, setCalling] = useState(false)

  // 按参数列表把表单值组装成调用参数；校验必填与格式
  const buildArgs = (params: McpToolInfo['parameters']): Record<string, unknown> | null => {
    const args: Record<string, unknown> = {}
    for (const p of params) {
      const raw = (values[p.name] ?? '').trim()
      if (raw === '') {
        if (p.required) {
          setCallMsg({ ok: false, text: `必填参数「${p.name}」不能为空` })
          return null
        }
        continue
      }
      try {
        args[p.name] = parseParamValue(p.type, raw)
      } catch {
        setCallMsg({ ok: false, text: `参数「${p.name}」不是合法的 ${p.type} 格式` })
        return null
      }
    }
    return args
  }

  const runCall = async (tool: McpToolInfo) => {
    const args = buildArgs(tool.parameters || [])
    if (args === null) return
    setCalling(true)
    setCallMsg(null)
    try {
      const { callMcpServerTool } = await import('../lib/api')
      const res = await callMcpServerTool(serverId, tool.name, args)
      setCallMsg({ ok: true, text: res.result || '(空结果)' })
    } catch (err) {
      setCallMsg({ ok: false, text: err instanceof Error ? err.message : '调用失败' })
    } finally {
      setCalling(false)
    }
  }

  if (!tools || tools.length === 0) {
    return (
      <div className="card rounded-xl p-5 text-center">
        <p className="text-xs text-muted-foreground">该服务器暂无可用工具（可能未连接或未上报工具）</p>
      </div>
    )
  }

  return (
    <div className="card rounded-xl p-4 space-y-2">
      {tools.map(tool => (
        <div key={tool.name} className="rounded-xl border border-[#60a5fa]/20 bg-[#60a5fa]/5 p-3">
          <button
            onClick={() => {
              setOpenTool(openTool === tool.name ? null : tool.name)
              if (openTool !== tool.name) {
                // 展开时清空旧参数，只保留该工具的必填校验提示
                setValues({})
                setCallMsg(null)
              }
            }}
            className="w-full flex items-center justify-between gap-2 text-left"
          >
            <div className="min-w-0">
              <p className="text-sm font-semibold text-[#60a5fa] truncate">{tool.name}</p>
              {tool.description && <p className="text-xs text-muted-foreground line-clamp-2 mt-0.5">{tool.description}</p>}
            </div>
            <span className="shrink-0 badge">{(tool.parameters || []).length} 参数</span>
          </button>

          {/* 单个工具的投放环境：未覆盖时跟随服务器设置 */}
          {(() => {
            const isOverridden = Object.prototype.hasOwnProperty.call(overrides, tool.name)
            const envs = isOverridden ? (overrides[tool.name] || []) : environments
            return (
              <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px]">
                <span className="text-muted-foreground">投放：</span>
                {ENV_OPTIONS.map(opt => {
                  const active = envs.includes(opt.value)
                  return (
                    <button
                      key={opt.value}
                      onClick={() => {
                        const next = active ? envs.filter(e => e !== opt.value) : [...envs, opt.value]
                        onEnvChange(tool.name, next)
                      }}
                      className={`rounded-full border px-2 py-0.5 transition-all ${active ? 'border-[#60a5fa] bg-[#60a5fa]/10 text-[#60a5fa]' : 'border-border text-muted-foreground hover:bg-muted'}`}
                    >
                      {opt.label}
                    </button>
                  )
                })}
                {isOverridden && (
                  <button
                    onClick={() => onEnvChange(tool.name, null)}
                    className="rounded-full border border-border px-2 py-0.5 text-muted-foreground hover:bg-muted"
                    title="恢复为跟随服务器"
                  >
                    跟随服务器
                  </button>
                )}
              </div>
            )
          })()}
          {openTool === tool.name && (
            <div className="mt-3 space-y-3">
              {(tool.parameters || []).length > 0 && (
                <div className="space-y-2">
                  <p className="text-xs text-muted-foreground font-medium">参数（每行一个，必填项不能留空）</p>
                  {tool.parameters.map(p => (
                    <div key={p.name}>
                      <div className="flex items-center gap-2 mb-1">
                        <span className="text-xs font-mono font-semibold text-[#60a5fa]">{p.name}</span>
                        <span className="badge">{p.type}</span>
                        {p.required && <span className="badge badge-blue">必填</span>}
                      </div>
                      {p.description && !(p.type === 'enum' && p.description.includes('可选值')) && (
                        <p className="text-[11px] text-muted-foreground mb-1">{p.description}</p>
                      )}
                      <input
                        type="text"
                        value={values[p.name] ?? ''}
                        onChange={e => setValues(prev => ({ ...prev, [p.name]: e.target.value }))}
                        placeholder={paramPlaceholder(p)}
                        className="w-full input font-mono text-xs"
                      />
                    </div>
                  ))}
                </div>
              )}
              {tool.parameters?.some(p => p.type === 'enum') && (
                <p className="text-[11px] text-muted-foreground">enum 参数请直接填入其中一个可选值</p>
              )}
              <div className="flex items-start gap-2">
                <button
                  onClick={() => runCall(tool)}
                  disabled={calling}
                  className="shrink-0 btn btn-accent text-xs"
                >
                  <Eye className="h-3.5 w-3.5" />
                  {calling ? '调用中…' : '测试调用'}
                </button>
              </div>
              {callMsg && (
                <pre className={`text-xs rounded-lg p-2 whitespace-pre-wrap font-mono max-h-40 overflow-y-auto ${callMsg.ok ? 'bg-emerald-50 text-emerald-700' : 'bg-red-50 text-red-600'}`}>
                  {callMsg.text}
                </pre>
              )}
            </div>
          )}
        </div>
      ))}
    </div>
  )
}