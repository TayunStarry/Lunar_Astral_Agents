import { useState, useEffect } from 'react'
import {
  Radio,
  Save,
  RefreshCw,
  Plus,
  Trash2,
  Eye,
  EyeOff,
  CheckCircle2,
  AlertTriangle,
  Shield,
  ShieldOff,
} from 'lucide-react'
import { fetchAdapterConfig, saveAdapterConfig, type AdapterConfig } from '../lib/api'

const defaultConfig: AdapterConfig = {
  napcat_ws_server: '',
  napcat_ws_token: '',
  lunar_core_url: '',
  lunar_ws_server: '',
  poll_interval: 10,
  log_level: 'info',
  ban_qq_bot: false,
  blocked_user_ids: [],
  group_list_type: 'whitelist',
  group_list: [],
  private_list_type: 'whitelist',
  private_list: [],
}

export function AdapterConfig() {
  const [config, setConfig] = useState<AdapterConfig>(defaultConfig)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState('')
  const [messageType, setMessageType] = useState<'success' | 'error'>('success')
  const [showToken, setShowToken] = useState(false)
  const [configPath, setConfigPath] = useState('')
  const [newGroupId, setNewGroupId] = useState('')
  const [newUserId, setNewUserId] = useState('')
  const [newBlockedId, setNewBlockedId] = useState('')

  useEffect(() => {
    loadConfig()
  }, [])

  const loadConfig = async () => {
    try {
      setLoading(true)
      const result = await fetchAdapterConfig()
      if (result.config && Object.keys(result.config).length > 0) {
        setConfig(result.config)
      }
      setConfigPath(result.path || '')
    } catch (err) {
      showMessage('加载适配器配置失败', 'error')
    } finally {
      setLoading(false)
    }
  }

  const handleSave = async () => {
    try {
      setSaving(true)
      setMessage('')
      await saveAdapterConfig(config)
      showMessage('适配器配置已保存并热重载生效', 'success')
    } catch (err) {
      showMessage('保存失败: ' + (err instanceof Error ? err.message : '未知错误'), 'error')
    } finally {
      setSaving(false)
    }
  }

  const showMessage = (msg: string, type: 'success' | 'error') => {
    setMessage(msg)
    setMessageType(type)
    setTimeout(() => setMessage(''), 5000)
  }

  const updateField = (field: keyof AdapterConfig, value: unknown) => {
    setConfig(prev => ({ ...prev, [field]: value }))
  }

  const addItem = (field: 'group_list' | 'private_list' | 'blocked_user_ids', value: string, inputSetter: (v: string) => void) => {
    const trimmed = value.trim()
    if (!trimmed) return
    setConfig(prev => {
      const list = prev[field] || []
      if (list.includes(trimmed)) return prev
      return { ...prev, [field]: [...list, trimmed] }
    })
    inputSetter('')
  }

  const removeItem = (field: 'group_list' | 'private_list' | 'blocked_user_ids', id: string) => {
    setConfig(prev => ({
      ...prev,
      [field]: (prev[field] || []).filter(item => item !== id),
    }))
  }

  if (loading) {
    return (
      <div className="flex items-center justify-center min-h-[60vh]">
        <div className="flex flex-col items-center gap-4">
          <div className="relative">
            <div className="h-14 w-14 rounded-2xl bg-gradient-to-br from-[#60a5fa] to-[#f472b6] flex items-center justify-center shadow-lg card-glow-blue">
              <RefreshCw className="h-6 w-6 text-white animate-spin" />
            </div>
          </div>
          <p className="text-sm text-muted-foreground font-medium">正在加载适配器配置…</p>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen aurora-bg">
      {/* 顶部装饰渐变色条 */}
      <div className="h-1.5 bg-gradient-to-r from-[#60a5fa] via-[#f472b6] to-[#60a5fa]" />

      <div className="p-6 lg:p-8 stagger">
        {/* 标题区 */}
        <div className="mb-8">
          <div className="flex items-start justify-between flex-wrap gap-4">
            <div className="flex items-center gap-4">
              <div className="h-12 w-12 rounded-2xl card-glow-pink flex items-center justify-center">
                <Radio className="h-6 w-6 text-[#f472b6]" />
              </div>
              <div>
                <h1 className="text-2xl font-bold tracking-tight text-gradient">适配器配置</h1>
                <p className="text-sm text-muted-foreground mt-1">
                  配置 QQ 适配器（NapCat）连接参数与行为
                  {configPath && <span className="ml-2 badge badge-pink">📁 {configPath}</span>}
                </p>
              </div>
            </div>
            <div className="flex items-center gap-3">
              <button
                onClick={loadConfig}
                className="flex items-center gap-2 btn btn-outline"
              >
                <RefreshCw className="h-4 w-4" />
                刷新
              </button>
              <button
                onClick={handleSave}
                disabled={saving}
                className="flex items-center gap-2 btn btn-accent"
              >
                <Save className="h-4 w-4" />
                {saving ? '保存中…' : '保存配置'}
              </button>
            </div>
          </div>
        </div>

        {/* 消息提示 */}
        {message && (
          <div
            className={`mb-6 flex items-center gap-3 card rounded-2xl p-4 border ${messageType === 'success' ? 'card-glow-blue' : 'border-red-200 bg-red-50/50'}`}
          >
            <div className={`h-10 w-10 rounded-full flex items-center justify-center shrink-0 ${messageType === 'success' ? 'bg-[#60a5fa]/10' : 'bg-red-100'}`}>
              {messageType === 'success'
                ? <CheckCircle2 className="h-5 w-5 text-[#60a5fa]" />
                : <AlertTriangle className="h-5 w-5 text-red-500" />
              }
            </div>
            <span className={`text-sm font-medium ${messageType === 'success' ? 'text-[#60a5fa]' : 'text-red-700'}`}>{message}</span>
          </div>
        )}

        <div className="grid gap-6 lg:grid-cols-2">
          {/* WebSocket 连接 */}
          <div className="relative card card-hover rounded-2xl overflow-hidden card-glow-blue">
            <div className="px-6 pt-6 pb-4">
              <div className="flex items-center gap-3">
                <div className="h-12 w-12 rounded-2xl card-glow-pink flex items-center justify-center">
                  <Radio className="h-6 w-6 text-[#f472b6]" />
                </div>
                <div>
                  <h3 className="font-semibold text-sm">WebSocket 连接</h3>
                  <p className="text-xs text-muted-foreground">NapCat 桥接服务配置</p>
                </div>
              </div>
            </div>
            <div className="px-6 pb-6 space-y-5">
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">NapCat WebSocket 服务器</label>
                <input
                  type="text"
                  value={config.napcat_ws_server || ''}
                  onChange={e => updateField('napcat_ws_server', e.target.value)}
                  placeholder="例: ws://localhost:3001"
                  className="w-full input"
                />
                <p className="text-xs text-muted-foreground mt-1">NapCat 正向 WebSocket 服务地址</p>
              </div>

              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">NapCat Token</label>
                <div className="relative">
                  <input
                    type={showToken ? 'text' : 'password'}
                    value={config.napcat_ws_token || ''}
                    onChange={e => updateField('napcat_ws_token', e.target.value)}
                    placeholder="Token（可选）"
                    className="w-full input pr-12"
                  />
                  <button
                    onClick={() => setShowToken(!showToken)}
                    className="absolute right-3 top-1/2 -translate-y-1/2 p-1.5 rounded-lg text-[#f472b6] hover:text-[#60a5fa] hover:bg-[#60a5fa]/10 transition-all"
                    aria-label={showToken ? '隐藏 Token' : '显示 Token'}
                  >
                    {showToken ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  </button>
                </div>
              </div>

              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">Lunar 核心 URL</label>
                <input
                  type="text"
                  value={config.lunar_core_url || ''}
                  onChange={e => updateField('lunar_core_url', e.target.value)}
                  placeholder="例: http://localhost:8080"
                  className="w-full input"
                />
              </div>

              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">Lunar WebSocket 服务器</label>
                <input
                  type="text"
                  value={config.lunar_ws_server || ''}
                  onChange={e => updateField('lunar_ws_server', e.target.value)}
                  placeholder="例: ws://localhost:8080/ws"
                  className="w-full input"
                />
              </div>
            </div>
          </div>

          {/* 行为设置 */}
          <div className="relative card card-hover rounded-2xl overflow-hidden card-glow-pink">
            <div className="px-6 pt-6 pb-4">
              <div className="flex items-center gap-3">
                <div className="h-12 w-12 rounded-2xl card-glow-blue flex items-center justify-center">
                  <Radio className="h-6 w-6 text-[#60a5fa]" />
                </div>
                <div>
                  <h3 className="font-semibold text-sm">行为设置</h3>
                  <p className="text-xs text-muted-foreground">适配器行为参数</p>
                </div>
              </div>
            </div>
            <div className="px-6 pb-6 space-y-5">
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">轮询间隔 (秒)</label>
                <input
                  type="number"
                  value={config.poll_interval ?? 10}
                  onChange={e => updateField('poll_interval', parseInt(e.target.value) || 10)}
                  min={1}
                  max={60}
                  className="w-full input"
                />
              </div>

              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">日志级别</label>
                <select
                  value={config.log_level || 'info'}
                  onChange={e => updateField('log_level', e.target.value)}
                  className="w-full input"
                >
                  <option value="debug">Debug - 输出所有日志（含调试信息）</option>
                  <option value="info">Info - 输出常规日志（默认）</option>
                  <option value="warn">Warn - 仅输出警告和错误</option>
                  <option value="error">Error - 仅输出错误</option>
                </select>
                <p className="text-xs text-muted-foreground mt-1.5">
                  Debug 模式会输出详细的调试信息，适合排查问题；生产环境建议使用 Info 或 Warn
                </p>
              </div>
            </div>
          </div>

          {/* 群聊名单 */}
          <div className="relative card card-hover rounded-2xl overflow-hidden card-glow">
            <div className="px-6 pt-6 pb-4">
              <div className="flex items-center gap-3">
                <div className="h-12 w-12 rounded-2xl card-glow-blue flex items-center justify-center">
                  <Shield className="h-6 w-6 text-[#60a5fa]" />
                </div>
                <div>
                  <h3 className="font-semibold text-sm">群聊名单</h3>
                  <p className="text-xs text-muted-foreground">设置群聊名单模式，默认白名单</p>
                </div>
              </div>
            </div>
            <div className="px-6 pb-6 space-y-5">
              {/* 模式选择 */}
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">名单模式</label>
                <div className="flex gap-3">
                  <button
                    onClick={() => updateField('group_list_type', 'whitelist')}
                    className={`flex items-center gap-2 px-4 py-2.5 rounded-xl text-sm font-medium transition-all border ${
                      config.group_list_type === 'whitelist'
                        ? 'bg-[#60a5fa]/10 border-[#60a5fa] text-[#60a5fa]'
                        : 'border-border text-muted-foreground hover:bg-muted'
                    }`}
                  >
                    <Shield className="h-4 w-4" />
                    白名单
                  </button>
                  <button
                    onClick={() => updateField('group_list_type', 'blacklist')}
                    className={`flex items-center gap-2 px-4 py-2.5 rounded-xl text-sm font-medium transition-all border ${
                      config.group_list_type === 'blacklist'
                        ? 'bg-[#f472b6]/10 border-[#f472b6] text-[#f472b6]'
                        : 'border-border text-muted-foreground hover:bg-muted'
                    }`}
                  >
                    <ShieldOff className="h-4 w-4" />
                    黑名单
                  </button>
                </div>
                <p className="text-xs text-muted-foreground mt-1.5">
                  {config.group_list_type === 'whitelist'
                    ? '仅处理名单中群组的消息，名单为空时不处理任何群'
                    : '忽略名单中群组的消息，名单为空时处理所有群'}
                </p>
              </div>

              {/* 群聊列表 */}
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">群聊列表</label>
                <div className="flex items-center gap-2 mb-4">
                  <input
                    type="text"
                    value={newGroupId}
                    onChange={e => setNewGroupId(e.target.value)}
                    onKeyDown={e => e.key === 'Enter' && addItem('group_list', newGroupId, setNewGroupId)}
                    placeholder="输入群号"
                    className="flex-1 input"
                  />
                  <button
                    onClick={() => addItem('group_list', newGroupId, setNewGroupId)}
                    className="flex items-center gap-1.5 shrink-0 btn btn-accent"
                  >
                    <Plus className="h-4 w-4" />
                    添加
                  </button>
                </div>
                <div className="space-y-2 max-h-52 overflow-y-auto pr-0.5">
                  {config.group_list && config.group_list.length > 0 ? (
                    config.group_list.map(id => (
                      <div key={id} className="flex items-center justify-between rounded-xl bg-[#60a5fa]/5 px-4 py-2.5 group hover:bg-[#60a5fa]/10 border border-[#60a5fa]/20 transition-all">
                        <span className="text-sm font-mono text-[#60a5fa]">{id}</span>
                        <button
                          onClick={() => removeItem('group_list', id)}
                          className="text-[#f472b6] hover:text-[#60a5fa] transition-all p-1.5 rounded-lg opacity-0 group-hover:opacity-100 hover:bg-[#f472b6]/10"
                          aria-label="移除群组"
                        >
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </div>
                    ))
                  ) : (
                    <div className="flex flex-col items-center justify-center py-8 text-center">
                      <div className="h-12 w-12 rounded-full bg-[#60a5fa]/10 flex items-center justify-center mb-2">
                        <Shield className="h-6 w-6 text-[#60a5fa]/50" />
                      </div>
                      <p className="text-sm text-muted-foreground">
                        {config.group_list_type === 'whitelist' ? '未设置群聊名单' : '未设置黑名单群组'}
                      </p>
                      <p className="text-xs text-muted-foreground/60 mt-1">
                        {config.group_list_type === 'whitelist'
                          ? '白名单模式：当前不会处理任何群的消息'
                          : '黑名单模式：当前会处理所有群的消息'}
                      </p>
                    </div>
                  )}
                </div>
              </div>
            </div>
          </div>

          {/* 私聊名单 */}
          <div className="relative card card-hover rounded-2xl overflow-hidden card-glow">
            <div className="px-6 pt-6 pb-4">
              <div className="flex items-center gap-3">
                <div className="h-12 w-12 rounded-2xl card-glow-pink flex items-center justify-center">
                  <Shield className="h-6 w-6 text-[#f472b6]" />
                </div>
                <div>
                  <h3 className="font-semibold text-sm">私聊名单</h3>
                  <p className="text-xs text-muted-foreground">设置私聊名单模式，默认白名单</p>
                </div>
              </div>
            </div>
            <div className="px-6 pb-6 space-y-5">
              {/* 模式选择 */}
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">名单模式</label>
                <div className="flex gap-3">
                  <button
                    onClick={() => updateField('private_list_type', 'whitelist')}
                    className={`flex items-center gap-2 px-4 py-2.5 rounded-xl text-sm font-medium transition-all border ${
                      config.private_list_type === 'whitelist'
                        ? 'bg-[#60a5fa]/10 border-[#60a5fa] text-[#60a5fa]'
                        : 'border-border text-muted-foreground hover:bg-muted'
                    }`}
                  >
                    <Shield className="h-4 w-4" />
                    白名单
                  </button>
                  <button
                    onClick={() => updateField('private_list_type', 'blacklist')}
                    className={`flex items-center gap-2 px-4 py-2.5 rounded-xl text-sm font-medium transition-all border ${
                      config.private_list_type === 'blacklist'
                        ? 'bg-[#f472b6]/10 border-[#f472b6] text-[#f472b6]'
                        : 'border-border text-muted-foreground hover:bg-muted'
                    }`}
                  >
                    <ShieldOff className="h-4 w-4" />
                    黑名单
                  </button>
                </div>
                <p className="text-xs text-muted-foreground mt-1.5">
                  {config.private_list_type === 'whitelist'
                    ? '仅处理名单中用户的私聊消息，名单为空时不处理任何私聊'
                    : '忽略名单中用户的私聊消息，名单为空时处理所有私聊'}
                </p>
              </div>

              {/* 私聊列表 */}
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">私聊列表</label>
                <div className="flex items-center gap-2 mb-4">
                  <input
                    type="text"
                    value={newUserId}
                    onChange={e => setNewUserId(e.target.value)}
                    onKeyDown={e => e.key === 'Enter' && addItem('private_list', newUserId, setNewUserId)}
                    placeholder="输入QQ号"
                    className="flex-1 input"
                  />
                  <button
                    onClick={() => addItem('private_list', newUserId, setNewUserId)}
                    className="flex items-center gap-1.5 shrink-0 btn btn-accent"
                  >
                    <Plus className="h-4 w-4" />
                    添加
                  </button>
                </div>
                <div className="space-y-2 max-h-52 overflow-y-auto pr-0.5">
                  {config.private_list && config.private_list.length > 0 ? (
                    config.private_list.map(id => (
                      <div key={id} className="flex items-center justify-between rounded-xl bg-[#f472b6]/5 px-4 py-2.5 group hover:bg-[#f472b6]/10 border border-[#f472b6]/20 transition-all">
                        <span className="text-sm font-mono text-[#f472b6]">{id}</span>
                        <button
                          onClick={() => removeItem('private_list', id)}
                          className="text-[#60a5fa] hover:text-[#f472b6] transition-all p-1.5 rounded-lg opacity-0 group-hover:opacity-100 hover:bg-[#60a5fa]/10"
                          aria-label="移除用户"
                        >
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </div>
                    ))
                  ) : (
                    <div className="flex flex-col items-center justify-center py-8 text-center">
                      <div className="h-12 w-12 rounded-full bg-[#f472b6]/10 flex items-center justify-center mb-2">
                        <Shield className="h-6 w-6 text-[#f472b6]/50" />
                      </div>
                      <p className="text-sm text-muted-foreground">
                        {config.private_list_type === 'whitelist' ? '未设置私聊名单' : '未设置黑名单用户'}
                      </p>
                      <p className="text-xs text-muted-foreground/60 mt-1">
                        {config.private_list_type === 'whitelist'
                          ? '白名单模式：当前不会处理任何私聊消息'
                          : '黑名单模式：当前会处理所有私聊消息'}
                      </p>
                    </div>
                  )}
                </div>
              </div>
            </div>
          </div>

          {/* 全局封禁 & 屏蔽机器人 */}
          <div className="relative card card-hover rounded-2xl overflow-hidden card-glow">
            <div className="px-6 pt-6 pb-4">
              <div className="flex items-center gap-3">
                <div className="h-12 w-12 rounded-2xl card-glow-blue flex items-center justify-center">
                  <ShieldOff className="h-6 w-6 text-[#f472b6]" />
                </div>
                <div>
                  <h3 className="font-semibold text-sm">全局封禁 & 屏蔽</h3>
                  <p className="text-xs text-muted-foreground">全局封禁用户和屏蔽QQ官方机器人</p>
                </div>
              </div>
            </div>
            <div className="px-6 pb-6 space-y-5">
              {/* 封禁用户 */}
              <div>
                <label className="text-sm font-medium text-foreground mb-1.5 block">封禁用户（全局，不接收此人的任何消息）</label>
                <div className="flex items-center gap-2 mb-4">
                  <input
                    type="text"
                    value={newBlockedId}
                    onChange={e => setNewBlockedId(e.target.value)}
                    onKeyDown={e => e.key === 'Enter' && addItem('blocked_user_ids', newBlockedId, setNewBlockedId)}
                    placeholder="输入QQ号"
                    className="flex-1 input"
                  />
                  <button
                    onClick={() => addItem('blocked_user_ids', newBlockedId, setNewBlockedId)}
                    className="flex items-center gap-1.5 shrink-0 btn btn-accent"
                  >
                    <Plus className="h-4 w-4" />
                    添加
                  </button>
                </div>
                <div className="space-y-2 max-h-36 overflow-y-auto pr-0.5">
                  {config.blocked_user_ids && config.blocked_user_ids.length > 0 ? (
                    config.blocked_user_ids.map(id => (
                      <div key={id} className="flex items-center justify-between rounded-xl bg-red-50 px-4 py-2.5 group hover:bg-red-100 border border-red-200 transition-all">
                        <span className="text-sm font-mono text-red-600">{id}</span>
                        <button
                          onClick={() => removeItem('blocked_user_ids', id)}
                          className="text-red-400 hover:text-red-600 transition-all p-1.5 rounded-lg opacity-0 group-hover:opacity-100 hover:bg-red-200/50"
                          aria-label="移除封禁用户"
                        >
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </div>
                    ))
                  ) : (
                    <p className="text-sm text-muted-foreground text-center py-4">暂无封禁用户</p>
                  )}
                </div>
              </div>

              {/* 屏蔽QQ官方机器人 */}
              <div className="flex items-center justify-between py-2">
                <div>
                  <span className="text-sm font-medium text-foreground">屏蔽QQ官方机器人</span>
                  <p className="text-xs text-muted-foreground">启用后将自动过滤QQ官方机器人的消息</p>
                </div>
                <button
                  onClick={() => updateField('ban_qq_bot', !config.ban_qq_bot)}
                  className={`relative inline-flex h-7 w-12 shrink-0 items-center rounded-full transition-all duration-200 ${
                    config.ban_qq_bot ? 'bg-gradient-to-r from-[#f472b6] to-[#60a5fa]' : 'bg-gray-200'
                  }`}
                  role="switch"
                  aria-checked={config.ban_qq_bot}
                >
                  <span className={`inline-block h-5 w-5 rounded-full bg-white shadow-md transition-transform duration-200 ${
                    config.ban_qq_bot ? 'translate-x-6' : 'translate-x-0.5'
                  }`} />
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}