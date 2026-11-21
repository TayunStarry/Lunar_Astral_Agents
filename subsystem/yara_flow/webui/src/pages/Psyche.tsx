import { useCallback, useEffect, useState } from 'react'
import type { LucideIcon } from 'lucide-react'
import {
  Sparkles,
  Play,
  Link2,
  RefreshCw,
  Loader2,
  Clock,
  AlertCircle,
  Power,
  Eye,
  FileText,
  Music,
  MessageCircle,
  QrCode,
  X,
  Briefcase,
  Activity,
  Brain,
  History,
  Menu,
} from 'lucide-react'
import {
  fetchPsycheState,
  fetchPsycheActs,
  fetchPsycheStimuli,
  fetchPsycheThoughts,
  fetchPsycheDiaries,
  fetchPsycheSelf,
  actPsycheStimulus,
  triggerPsycheWatch,
  triggerPsycheListen,
  triggerPsycheWeb,
  triggerPsycheSearch,
  triggerPsycheThink,
  triggerPsycheDiary,
  refreshPsycheSelf,
  triggerPsycheSpeak,
  setPsycheEnabled,
  fetchPsycheWishes,
  actPsycheWish,
  fetchPsychePending,
  actPsychePending,
  fetchPsycheBiliEvents,
  fetchPsycheBiliAccount,
  startPsycheBiliQRLogin,
  pollPsycheBiliQRLogin,
  fetchPsycheBiliOutbox,
  cleanupPsycheBiliTest,
  deletePsycheBiliOutbox,
  fetchPsycheBiliWhitelist,
  savePsycheBiliWhitelist,
  fetchPsycheTasks,
  fetchPsycheTaskDetail,
  actPsycheTask,
  deletePsycheTask,
  createPsycheTask,
} from '../lib/api'
import type {
  PsycheAct,
  PsycheBiliAccount,
  PsycheBiliEvent,
  PsycheBiliMentionTarget,
  PsycheBiliOutbox,
  PsycheBudget,
  PsycheDiary,
  PsychePendingOp,
  PsycheSelfCard,
  PsycheSpeakQuota,
  PsycheState,
  PsycheStimulus,
  PsycheThought,
  PsycheWish,
  PsycheTask,
  PsycheTaskDetail,
} from '../lib/api'
import { EmptyState, PageHeader, Section } from '../components/ui/primitives'
import { TaskRunTimeline } from '../components/psyche/TaskRunTimeline'

interface WatchResult {
  video?: {
    title?: string
    owner_name?: string
    duration?: number
    url?: string
    tname?: string
  }
  title?: string
  url?: string
  summary?: { summary?: string; feeling?: string; tags?: string[]; key_points?: string[] } | string
  key_points?: string[]
  feeling?: string
  sites?: string[]
  song?: { name?: string; artist?: string }
  note_path?: string
  subtitle_lines?: number
  tokens?: number
  duration_ms?: number
  // 论坛活动的回报字段
  instruction?: string
  answer?: string
  posted_url?: string
  replied_url?: string
}

function parseResult(raw: string): WatchResult | null {
  if (!raw) return null
  try {
    return JSON.parse(raw) as WatchResult
  } catch {
    return null
  }
}

function mergeThoughts(prev: PsycheThought[], next: PsycheThought[]): PsycheThought[] {
  const map = new Map<number, PsycheThought>()
  for (const t of [...next, ...prev]) map.set(t.id, t)
  return [...map.values()].sort((a, b) => b.ts - a.ts || b.id - a.id)
}

function mergeActs(prev: PsycheAct[], next: PsycheAct[]): PsycheAct[] {
  const map = new Map<number, PsycheAct>()
  for (const act of [...next, ...prev]) map.set(act.id, act)
  return [...map.values()].sort((a, b) => b.ts - a.ts || b.id - a.id)
}

const ACT_FILTERS = [
  { key: 'all', label: '全部' },
  { key: 'bilibili', label: 'B 站' },
  { key: 'forum', label: '论坛' },
  { key: 'music', label: '听歌' },
  { key: 'web', label: '网页' },
  { key: 'web_search', label: '搜索' },
  { key: 'file', label: '办公' },
  { key: 'share', label: '群消息' },
  { key: 'speak', label: '发言' },
]

// 活动类型到中文标签；不要再用三元链兜底成 B 站，论坛/办公/休息会被认错。
const ACT_LABELS: Record<string, string> = {
  bilibili: 'B 站',
  bilibili_social: 'B 站互动',
  forum: '论坛',
  file: '办公',
  file_read: '办公',
  web: '网页',
  web_search: '搜索',
  music: '听歌',
  share: '群消息',
  speak: '发言',
  rest: '休息',
}
const actLabel = (a: string) => ACT_LABELS[a] || '记录'

function fmtTime(sec?: number) {
  if (!sec) return '—'
  const d = new Date(sec * 1000)
  return d.toLocaleString()
}

function fmtDuration(sec?: number) {
  if (!sec) return '—'
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return m > 0 ? `${m} 分 ${s} 秒` : `${s} 秒`
}

function opLabel(op: string) {
  switch (op) {
    case 'send_file':
      return '发文件到群'
    case 'bilibili_comment':
      return 'B 站评论'
    case 'permanent_delete':
      return '永久删除'
    default:
      return op
  }
}

const driveItems = [
  { key: 'boredom', label: '无聊', hint: '想找点乐子', color: 'bg-[hsl(var(--warning))]' },
  { key: 'curiosity', label: '好奇', hint: '想看新东西', color: 'bg-sky-500' },
  { key: 'social', label: '社交', hint: '想和人说话', color: 'bg-rose-500' },
  { key: 'expression', label: '表达', hint: '想分享/吐槽', color: 'bg-violet-500' },
  { key: 'energy', label: '精力', hint: '越低越想歇着', color: 'bg-[hsl(var(--success))]' },
] as const

const thoughtKindLabel: Record<string, string> = {
  intent: '下一步',
  activity_start: '开始',
  activity_done: '完成',
  sleep: '作息',
  wake: '作息',
  rest: '休息',
  thought: '念头',
  reflection: '反思',
  wish: '愿望',
  speak: '说了',
}

const biliOutboxStatusLabel: Record<string, string> = {
  sent: '已发出',
  failed: '发送失败',
  review: '仅自己可见',
  deleted: '已撤回',
  pending: '待发送',
}

const TABS = [
  { key: 'status', label: '状态' },
  { key: 'mind', label: '思绪与日记' },
  { key: 'queue', label: '待看与愿望' },
  { key: 'acts', label: '活动记录' },
  { key: 'tasks', label: '办公任务' },
  { key: 'bili', label: 'B站互动' },
  { key: 'pending', label: '待确认' },
] as const

type PsycheTab = (typeof TABS)[number]['key']

// 窄屏图标栏用的固定图标，跟导航顺序一一对应
const TAB_ICONS: Record<PsycheTab, LucideIcon> = {
  status: Activity,
  mind: Brain,
  queue: Eye,
  acts: History,
  tasks: Briefcase,
  bili: MessageCircle,
  pending: AlertCircle,
}

const TASK_FILTERS = [
  { key: '', label: '全部' },
  { key: 'queued', label: '排队' },
  { key: 'running', label: '进行中' },
  { key: 'done', label: '完成' },
  { key: 'failed', label: '失败' },
  { key: 'interrupted', label: '中断' },
] as const

const TASK_STATUS: Record<string, { label: string; cls: string }> = {
  queued: { label: '排队', cls: 'bg-muted text-muted-foreground' },
  running: { label: '进行中', cls: 'bg-primary/15 text-primary' },
  done: { label: '完成', cls: 'bg-[hsl(var(--success)/0.15)] text-[hsl(var(--success))]' },
  failed: { label: '失败', cls: 'bg-destructive/15 text-destructive' },
  interrupted: { label: '中断', cls: 'bg-[hsl(var(--warning)/0.15)] text-[hsl(var(--warning))]' },
  abandoned: { label: '已放弃', cls: 'bg-muted text-muted-foreground' },
}

const taskOriginLabel = (origin: string) =>
  origin === 'chat' ? '群聊委托' : origin === 'psyche' ? '她自己想做的' : origin === 'stimulus' ? '手动点开' : origin

const formatTaskTime = (ts: number) =>
  ts ? new Date(ts * 1000).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }) : '—'

const wishSourceLabel = (source: string) => {
  switch (source) {
    case 'user':
      return '用户塞的'
    case 'group':
      return '群友塞的'
    case 'private':
      return '私聊塞的'
    default:
      return '她自己想的'
  }
}

export function Psyche() {
  const [state, setState] = useState<PsycheState | null>(null)
  const [acts, setActs] = useState<PsycheAct[]>([])
  const [actHasMore, setActHasMore] = useState(false)
  const [actLoading, setActLoading] = useState(false)
  const [actFilter, setActFilter] = useState('all')
  const [stimuli, setStimuli] = useState<PsycheStimulus[]>([])
  const [pendingOps, setPendingOps] = useState<PsychePendingOp[]>([])
  const [thoughts, setThoughts] = useState<PsycheThought[]>([])
  const [thoughtHasMore, setThoughtHasMore] = useState(false)
  const [thoughtLoading, setThoughtLoading] = useState(false)
  const [diaries, setDiaries] = useState<PsycheDiary[]>([])
  const [diaryLimit, setDiaryLimit] = useState(10)
  const [tab, setTab] = useState<PsycheTab>('tasks')
  const [railOpen, setRailOpen] = useState(false)
  const [biliEvents, setBiliEvents] = useState<PsycheBiliEvent[]>([])
  const [biliOutbox, setBiliOutbox] = useState<PsycheBiliOutbox[]>([])
  const [biliAccount, setBiliAccount] = useState<PsycheBiliAccount | null>(null)
  const [biliQR, setBiliQR] = useState<{ key: string; image: string } | null>(null)
  const [biliQRStatus, setBiliQRStatus] = useState('')
  const [biliQRLoading, setBiliQRLoading] = useState(false)
  const [cleaningBili, setCleaningBili] = useState(false)
  const [deletingBili, setDeletingBili] = useState<number | null>(null)
  const [biliWhitelist, setBiliWhitelist] = useState<PsycheBiliMentionTarget[]>([])
  const [mentionDraft, setMentionDraft] = useState({ mid: '', name: '', relation: '' })
  const [savingWhitelist, setSavingWhitelist] = useState(false)
  const [selfCard, setSelfCard] = useState<PsycheSelfCard | null>(null)
  const [wishes, setWishes] = useState<PsycheWish[]>([])
  const [wishInput, setWishInput] = useState('')
  const [speakQuota, setSpeakQuota] = useState<PsycheSpeakQuota | null>(null)
  const [budget, setBudget] = useState<PsycheBudget | null>(null)
  const [tasks, setTasks] = useState<PsycheTask[]>([])
  const [taskFilter, setTaskFilter] = useState('')
  const [taskDetail, setTaskDetail] = useState<PsycheTaskDetail | null>(null)
  const [taskInput, setTaskInput] = useState('')
  const [taskBusy, setTaskBusy] = useState(false)
  const [input, setInput] = useState('')
  const [songInput, setSongInput] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [thinking, setThinking] = useState(false)
  const [diarying, setDiarying] = useState(false)
  const [selfing, setSelfing] = useState(false)
  const [speaking, setSpeaking] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')

  const watching = !!state?.activity_kind
  const visibleActs = acts.filter((act) => actFilter === 'all' || act.activity === actFilter)

  const load = useCallback(async () => {
    try {
      const [st, ac, si, th, di, sf, wi, pe, bi, bo] = await Promise.all([
        fetchPsycheState(),
        fetchPsycheActs(20),
        fetchPsycheStimuli('pending', 20),
        fetchPsycheThoughts(20),
        fetchPsycheDiaries(diaryLimit),
        fetchPsycheSelf(),
        fetchPsycheWishes(''),
        fetchPsychePending(),
        fetchPsycheBiliEvents(''),
        fetchPsycheBiliOutbox(''),
      ])
      if (st.success && st.state) {
        setState(st.state)
      } else if (!st.success) {
        // 心灵模块没初始化时后端仍返回 200，这里给出可读提示而不是空白页
        setError(st.message || '心灵模块还没就绪')
      }
      if (st.speak) {
        setSpeakQuota(st.speak)
      }
      if (st.budget) {
        setBudget(st.budget)
      }
      if (ac.success) {
        // 轮询只刷新第一页；已经"加载更多"出来的旧记录保留下来，按 id 合并。
        setActs((prev) => mergeActs(prev, ac.acts || []))
        setActHasMore(!!ac.has_more)
      }
      if (si.success) {
        setStimuli(si.stimuli || [])
      }
      if (pe.success) {
        setPendingOps(pe.items || [])
      }
      if (th.success) {
        // 轮询只刷新第一页；已经"加载更早"出来的念头保留，按 id 合并。
        setThoughts((prev) => mergeThoughts(prev, th.thoughts || []))
        setThoughtHasMore(!!th.has_more)
      }
      if (di.success) {
        setDiaries(di.diaries || [])
      }
      if (sf.success) {
        setSelfCard(sf.self)
      }
      if (wi.success) {
        setWishes(wi.items || [])
      }
      if (bi.success) {
        setBiliEvents(bi.items || [])
      }
      if (bo.success) {
        setBiliOutbox(bo.items || [])
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '读取心灵状态失败')
    } finally {
      setLoading(false)
    }
  }, [diaryLimit])

  const loadTasks = useCallback(async () => {
    try {
      const res = await fetchPsycheTasks(taskFilter, 30)
      if (res.success) setTasks(res.tasks || [])
    } catch (err) {
      setError(err instanceof Error ? err.message : '读取任务失败')
    }
  }, [taskFilter])

  const openTaskDetail = useCallback(async (id: number) => {
    try {
      const res = await fetchPsycheTaskDetail(id)
      if (res.success) setTaskDetail(res)
    } catch (err) {
      setError(err instanceof Error ? err.message : '读取任务详情失败')
    }
  }, [])

  const refreshAll = useCallback(() => {
    load()
    loadTasks()
  }, [load, loadTasks])

  const detailTaskID = taskDetail?.task.id ?? 0
  const detailTaskStatus = taskDetail?.task.status ?? ''

  // 选中任务还在跑时，详情跟着列表一起刷新，步骤能实时出现
  useEffect(() => {
    if (tab !== 'tasks' || detailTaskID <= 0) return
    if (detailTaskStatus !== 'running' && detailTaskStatus !== 'queued') return
    const timer = window.setInterval(() => openTaskDetail(detailTaskID), 5000)
    return () => window.clearInterval(timer)
  }, [tab, detailTaskID, detailTaskStatus, openTaskDetail])

  useEffect(() => {
    if (tab !== 'tasks') return
    loadTasks()
  }, [tab, loadTasks])

  useEffect(() => {
    if (tab !== 'tasks') return
    const timer = window.setInterval(loadTasks, 5000)
    return () => window.clearInterval(timer)
  }, [tab, loadTasks])

  const handleTaskAction = async (id: number, action: 'resume' | 'abandon') => {
    setTaskBusy(true)
    try {
      const res = await actPsycheTask(id, action)
      if (res.success) {
        setMessage(res.message || '已处理')
        await loadTasks()
        if (taskDetail?.task.id === id) await openTaskDetail(id)
      } else {
        setError(res.message || '操作失败')
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '操作失败')
    } finally {
      setTaskBusy(false)
    }
  }

  const handleDeleteTask = async (id: number) => {
    if (!window.confirm(`删除任务 #${id}？任务记录和它的工作区目录会一起删掉，不能恢复。`)) return
    setTaskBusy(true)
    try {
      const res = await deletePsycheTask(id)
      if (res.success) {
        setMessage(res.message || '已删除')
        if (taskDetail?.task.id === id) setTaskDetail(null)
        await loadTasks()
      } else {
        setError(res.message || '删除失败')
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '删除失败')
    } finally {
      setTaskBusy(false)
    }
  }

  const handleCreateTask = async () => {
    const goal = taskInput.trim()
    if (!goal) return
    setTaskBusy(true)
    try {
      const res = await createPsycheTask(goal)
      if (res.success) {
        setTaskInput('')
        setMessage(`已经交给她了：任务 #${res.id}`)
        await loadTasks()
      } else {
        setError('派任务失败')
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '派任务失败')
    } finally {
      setTaskBusy(false)
    }
  }

  useEffect(() => {
    load()
  }, [load])

  useEffect(() => {
    const timer = window.setInterval(load, watching ? 2000 : 10000)
    return () => window.clearInterval(timer)
  }, [load, watching])

  useEffect(() => {
    if (tab !== 'bili') return
    let alive = true
    fetchPsycheBiliAccount()
      .then((res) => {
        if (alive && res.success) setBiliAccount(res.account)
      })
      .catch(() => {})
    fetchPsycheBiliWhitelist()
      .then((res) => {
        if (alive && res.success) setBiliWhitelist(res.items || [])
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [tab])

  useEffect(() => {
    const key = biliQR?.key
    if (!key) return
    let alive = true
    const timer = window.setInterval(async () => {
      try {
        const res = await pollPsycheBiliQRLogin(key)
        if (!alive) return
        if (res.status === 'success') {
          setBiliQR(null)
          setBiliQRStatus('')
          if (res.account) setBiliAccount(res.account)
          setMessage(res.message || 'B 站账号登录成功')
          setError('')
        } else if (res.status === 'expired') {
          setBiliQR(null)
          setBiliQRStatus('')
          setError('二维码已过期，请重新生成')
        } else if (!res.success) {
          setBiliQR(null)
          setBiliQRStatus('')
          setError(res.message || '扫码登录失败')
        } else {
          setBiliQRStatus(res.status === 'scanned' ? '已扫码，请在手机上确认' : '等待扫码')
        }
      } catch (err) {
        if (!alive) return
        setBiliQR(null)
        setBiliQRStatus('')
        setError(err instanceof Error ? err.message : '扫码登录失败')
      }
    }, 2000)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [biliQR?.key])

  async function startBiliQRLogin() {
    try {
      setBiliQRLoading(true)
      setError('')
      setMessage('')
      const res = await startPsycheBiliQRLogin()
      if (!res.success || !res.key || !res.image) {
        throw new Error(res.message || '生成二维码失败')
      }
      setBiliQR({ key: res.key, image: res.image })
      setBiliQRStatus('等待扫码')
    } catch (err) {
      setError(err instanceof Error ? err.message : '生成二维码失败')
    } finally {
      setBiliQRLoading(false)
    }
  }

  async function toggleEnabled() {
    if (!state) return
    try {
      setError('')
      await setPsycheEnabled(!state.enabled)
      setMessage(state.enabled ? '心灵已暂停' : '心灵已启用')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '切换开关失败')
    }
  }

  async function cleanupBiliTest() {
    try {
      setCleaningBili(true)
      setError('')
      const res = await cleanupPsycheBiliTest()
      if (!res.success) {
        throw new Error(res.message || '清理失败')
      }
      setMessage(`已清理 ${res.deleted ?? 0} 条测试记录`)
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '清理测试评论失败')
    } finally {
      setCleaningBili(false)
    }
  }

  async function deleteBiliRecord(id: number) {
    if (!window.confirm('只删除本地记录，B 站上的评论不会被撤回。确定删除？')) return
    try {
      setDeletingBili(id)
      setError('')
      const res = await deletePsycheBiliOutbox(id)
      if (!res.success) {
        throw new Error(res.message || '删除记录失败')
      }
      setMessage('记录已删除')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '删除记录失败')
    } finally {
      setDeletingBili(null)
    }
  }

  function addWhitelistEntry() {
    const mid = mentionDraft.mid.trim()
    const name = mentionDraft.name.trim()
    const relation = mentionDraft.relation.trim()
    if (!mid && !name) {
      setError('至少填名字或 B 站 UID')
      return
    }
    if (biliWhitelist.length >= 20) {
      // 后端白名单上限 20 人，先在本地挡住
      setError('白名单最多 20 个人')
      return
    }
    setError('')
    setBiliWhitelist((prev) => [...prev, { mid, name, relation }])
    setMentionDraft({ mid: '', name: '', relation: '' })
  }

  async function saveWhitelist() {
    try {
      setSavingWhitelist(true)
      setError('')
      const res = await savePsycheBiliWhitelist(biliWhitelist)
      if (!res.success) {
        throw new Error(res.message || '保存白名单失败')
      }
      setBiliWhitelist(res.items || [])
      setMessage(res.message || '白名单已保存')
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存白名单失败')
    } finally {
      setSavingWhitelist(false)
    }
  }

  async function watchRandom() {
    try {
      setBusy(true)
      setError('')
      setMessage('')
      await triggerPsycheWatch({ random: true })
      setMessage('看完啦，总结已写下')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '观看失败')
    } finally {
      setBusy(false)
    }
  }

  async function watchInput() {
    const value = input.trim()
    if (!value) {
      setError('先贴一个 BV 号、B 站链接或网页链接')
      return
    }
    const isBili = /bilibili\.com|b23\.tv/i.test(value) || /^BV[0-9A-Za-z]{10}$/.test(value)
    const isURL = /^https?:\/\//i.test(value)
    try {
      setBusy(true)
      setError('')
      setMessage('')
      if (isBili) {
        await triggerPsycheWatch({ url: value })
      } else if (isURL) {
        await triggerPsycheWeb(value)
      } else {
        await triggerPsycheSearch(value)
      }
      setInput('')
      setMessage(
        isBili ? '看完啦，总结已写下' : isURL ? '读完了，理解和要点已写下' : '查完了，查到的内容已记下',
      )
      await load()
    } catch (err) {
      setError(
        err instanceof Error ? err.message : isBili ? '观看失败' : isURL ? '阅读失败' : '搜索失败',
      )
    } finally {
      setBusy(false)
    }
  }

  async function listenSong(random: boolean) {
    const value = songInput.trim()
    if (!random && !value) {
      setError('先写一个歌名，或者直接贴网易云歌曲链接')
      return
    }
    try {
      setBusy(true)
      setError('')
      setMessage('')
      const res = await triggerPsycheListen({ query: random ? undefined : value, random })
      setSongInput('')
      const where = res.result?.sites?.join(' + ') || '各网站'
      setMessage(`在${where}听完《${res.result?.song?.name || '一首歌'}》啦，感受已写下`)
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '听歌失败')
    } finally {
      setBusy(false)
    }
  }

  async function loadMoreActs() {
    if (actLoading) return
    const oldest = acts.length ? acts[acts.length - 1].id : 0
    if (!oldest) return
    try {
      setActLoading(true)
      setError('')
      const res = await fetchPsycheActs(20, oldest)
      if (res.success) {
        setActs((prev) => mergeActs(prev, res.acts || []))
        setActHasMore(!!res.has_more)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载更多记录失败')
    } finally {
      setActLoading(false)
    }
  }

  async function loadMoreThoughts() {
    if (thoughtLoading) return
    const oldest = thoughts.length ? thoughts[thoughts.length - 1].id : 0
    if (!oldest) return
    try {
      setThoughtLoading(true)
      setError('')
      const res = await fetchPsycheThoughts(20, oldest)
      if (res.success) {
        setThoughts((prev) => mergeThoughts(prev, res.thoughts || []))
        setThoughtHasMore(!!res.has_more)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载更早的念头失败')
    } finally {
      setThoughtLoading(false)
    }
  }

  async function thinkNow() {
    try {
      setThinking(true)
      setError('')
      setMessage('')
      const res = await triggerPsycheThink()
      const n = res.result?.thoughts?.length || 0
      setMessage(n > 0 ? `她想完了，写了 ${n} 条念头` : '她想完了')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '思考失败')
    } finally {
      setThinking(false)
    }
  }

  async function writeDiary() {
    try {
      setDiarying(true)
      setError('')
      setMessage('')
      await triggerPsycheDiary()
      setMessage('日记写好啦')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '写日记失败')
    } finally {
      setDiarying(false)
    }
  }

  async function updateSelf() {
    try {
      setSelfing(true)
      setError('')
      setMessage('')
      await refreshPsycheSelf()
      setMessage('自我卡更新好啦')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '更新自我卡失败')
    } finally {
      setSelfing(false)
    }
  }

  async function speakNow() {
    try {
      setSpeaking(true)
      setError('')
      setMessage('')
      const res = await triggerPsycheSpeak()
      if (!res.success) {
        setError(res.message || '现在没有可说话的群')
        return
      }
      const where = res.result?.group_name || res.result?.group_id || '群里'
      setMessage(`在「${where}」说：${res.result?.text || ''}`)
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '主动发言失败')
    } finally {
      setSpeaking(false)
    }
  }

  async function openStimulus(st: PsycheStimulus) {
    try {
      setBusy(true)
      setError('')
      setMessage('')
      await actPsycheStimulus(st.id, 'open')
      setMessage('看完啦，总结已写下')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '观看失败')
    } finally {
      setBusy(false)
    }
  }

  async function ignoreStimulus(st: PsycheStimulus) {
    try {
      setError('')
      await actPsycheStimulus(st.id, 'ignore')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '忽略失败')
    }
  }

  async function resolvePending(op: PsychePendingOp, action: 'approve' | 'reject') {
    try {
      setError('')
      setMessage('')
      setBusy(true)
      const res = await actPsychePending(op.id, action)
      if (!res.success) throw new Error(res.message || '处理失败')
      setMessage(action === 'approve' ? '已批准，她去办了' : '已拒绝')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '处理待办失败')
    } finally {
      setBusy(false)
    }
  }

  async function addWish() {
    const title = wishInput.trim()
    if (!title) return
    try {
      setError('')
      setMessage('')
      const res = await actPsycheWish('add', { title })
      if (!res.success) throw new Error(res.message || '记愿望失败')
      setMessage(res.message || '记下了')
      setWishInput('')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '记愿望失败')
    }
  }

  async function updateWish(id: number, action: 'pause' | 'resume' | 'done' | 'drop' | 'delete') {
    try {
      setError('')
      setMessage('')
      const res = await actPsycheWish(action, { id })
      if (!res.success) throw new Error(res.message || '更新愿望失败')
      setMessage(res.message || '改好了')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : '更新愿望失败')
    }
  }

  if (loading) {
    return (
      <div className="flex min-h-[280px] items-center justify-center p-6 type-subtitle">
        <Loader2 className="mr-2 h-5 w-5 animate-spin" aria-hidden="true" />
        正在读取心灵状态…
      </div>
    )
  }

  const runningTasks = tasks.filter(t => t.status === 'running')
  const queuedTasks = tasks.filter(t => t.status === 'queued')

  const statusText = state?.enabled ? (state?.sleeping ? '睡着' : watching ? '正在活动' : '醒着') : '已停用'
  const statusDot = state?.enabled
    ? state?.sleeping ? 'hsl(var(--warning))' : 'hsl(var(--success))'
    : 'hsl(var(--text-muted))'
  const navCounts: Record<PsycheTab, number | undefined> = {
    status: undefined,
    mind: thoughts.length,
    queue: stimuli.length + wishes.filter(w => w.status === 'active').length,
    acts: acts.length,
    tasks: runningTasks.length + queuedTasks.length,
    bili: biliEvents.length,
    pending: pendingOps.length,
  }
  const navigateTab = (key: PsycheTab) => {
    setTab(key)
    setRailOpen(false)
  }

  return (
    <div className="min-h-full space-y-4 p-4 sm:p-5 lg:p-6">
      <PageHeader
        icon={Sparkles}
        accent="psyche"
        title="心灵"
        description="她的状态、生活记录和办公任务集中在这里；窄屏用「导航」切换分块。"
        actions={
          <>
            <button
              onClick={() => setRailOpen(true)}
              className="btn btn-outline md:hidden"
              aria-label="打开心灵导航"
            >
              <Menu className="h-4 w-4" aria-hidden="true" />
              导航
            </button>
            <button onClick={refreshAll} className="btn btn-outline" aria-label="刷新心灵数据">
              <RefreshCw className="h-4 w-4" aria-hidden="true" />
              刷新
            </button>
            <button
              onClick={toggleEnabled}
              className={`btn ${state?.enabled ? 'btn-outline' : 'btn-primary'}`}
              style={state?.enabled ? { color: 'hsl(var(--success))', borderColor: 'hsl(var(--success) / 0.4)' } : undefined}
            >
              <Power className="h-4 w-4" aria-hidden="true" />
              {state?.enabled ? '已启用' : '已停用'}
            </button>
          </>
        }
      />

      {(message || error || state?.last_error) && (
        <div
          className={`rounded-lg border px-4 py-3 text-sm ${
            error || state?.last_error
              ? 'border-destructive/30 bg-destructive/10 text-destructive'
              : 'border-[hsl(var(--success)/0.3)] bg-[hsl(var(--success)/0.1)] text-[hsl(var(--success))]'
          }`}
        >
          {error || state?.last_error || message}
        </div>
      )}

      {railOpen && (
        <div
          className="fixed inset-0 z-40 bg-black/30 backdrop-blur-sm md:hidden"
          aria-hidden="true"
          onClick={() => setRailOpen(false)}
        />
      )}

      <div className="grid min-w-0 items-start gap-4 md:block lg:grid lg:grid-cols-[216px_minmax(0,1fr)] min-[1440px]:grid-cols-[264px_minmax(0,1fr)]">
        <aside
          className={`min-w-0 ${
            railOpen
              ? 'fixed inset-y-0 left-0 z-50 block w-[280px] overflow-y-auto border-r bg-card p-4 shadow-xl'
              : 'hidden'
          } md:static md:z-auto md:block md:w-auto md:overflow-visible md:border-0 md:bg-transparent md:p-0 md:shadow-none lg:sticky lg:top-0`}
        >
          {/* 小屏抽屉的关闭条；宽屏不出现 */}
          <div className="mb-3 flex items-center justify-between md:hidden">
            <span className="type-section">心灵导航</span>
            <button
              type="button"
              onClick={() => setRailOpen(false)}
              className="btn btn-ghost btn-sm"
              aria-label="关闭心灵导航"
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </button>
          </div>

          {/* 768–1024：只留一排图标，不再占满整列 */}
          <div className="panel hidden items-center gap-1 overflow-x-auto px-2 py-1.5 md:flex lg:hidden">
            <span className="inline-flex shrink-0 items-center gap-1.5 px-1 text-xs text-muted-foreground">
              <span className="h-2 w-2 shrink-0 rounded-full" style={{ background: statusDot }} />
              {statusText}
            </span>
            {TABS.map(t => {
              const Icon = TAB_ICONS[t.key]
              const count = navCounts[t.key]
              return (
                <button
                  key={t.key}
                  type="button"
                  onClick={() => navigateTab(t.key)}
                  aria-label={t.label}
                  aria-pressed={tab === t.key}
                  title={t.label}
                  className={`relative inline-flex h-8 shrink-0 items-center gap-1 rounded-md px-2 text-xs transition-colors ${
                    tab === t.key ? 'bg-primary/10 text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground'
                  }`}
                >
                  <Icon className="h-4 w-4" aria-hidden="true" />
                  {count ? <span className="tabular-nums">{count}</span> : null}
                </button>
              )
            })}
          </div>

          {/* 抽屉内与宽屏共用完整导航 */}
          <div className="block md:hidden lg:block">
            <div className="space-y-3">
              <Section title="她的状态" accent="psyche" bodyClassName="p-3">
                <div className="flex items-center gap-2">
                  <span className="h-2 w-2 shrink-0 rounded-full" style={{ background: statusDot }} />
                  <span className="min-w-0 truncate text-[13px] font-medium">{statusText}</span>
                  {pendingOps.length > 0 && (
                    <span className="badge badge-warning ml-auto shrink-0">待确认 {pendingOps.length}</span>
                  )}
                </div>
                {watching && <p className="type-meta mt-1 line-clamp-2">{state?.activity_title}</p>}
                {runningTasks.length > 0 && (
                  <p className="type-meta mt-1 truncate" title={runningTasks[0].title || runningTasks[0].goal}>
                    在跑：{runningTasks[0].title || runningTasks[0].goal}
                  </p>
                )}
                <div className="mt-2.5 grid grid-cols-3 gap-2">
                  {([
                    ['能量', state?.energy],
                    ['无聊', state?.boredom],
                    ['好奇', state?.curiosity],
                  ] as Array<[string, number | undefined]>).map(([label, val]) => (
                    <div key={label}>
                      <div className="flex items-center justify-between type-meta">
                        <span>{label}</span>
                        <span className="tabular-nums">{typeof val === 'number' ? `${Math.round(val * 100)}%` : '--'}</span>
                      </div>
                      <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                        <div
                          className="h-full rounded-full"
                          style={{
                            width: `${Math.min(Math.max((val ?? 0) * 100, 0), 100)}%`,
                            background: 'hsl(var(--scene-psyche))',
                          }}
                        />
                      </div>
                    </div>
                  ))}
                </div>
                <div className="mt-2.5 flex flex-wrap gap-x-3 gap-y-0.5 type-meta">
                  <span>待看 {stimuli.length}</span>
                  <span>排队 {queuedTasks.length}</span>
                  <span>执行 {runningTasks.length}</span>
                  <span>待确认 {pendingOps.length}</span>
                </div>
              </Section>

              <Section title="导航" bodyClassName="p-1.5">
                <div className="space-y-0.5">
                  {TABS.map(t => (
                    <RailNav
                      key={t.key}
                      label={t.label}
                      icon={TAB_ICONS[t.key]}
                      count={navCounts[t.key]}
                      active={tab === t.key}
                      onClick={() => navigateTab(t.key)}
                    />
                  ))}
                </div>
              </Section>
            </div>
          </div>
        </aside>

        <div className="min-w-0 space-y-4">

      {tab === 'bili' && (
        <section className="space-y-4">
          <div
            className="panel px-5 py-4"
            style={{
              borderColor: biliAccount?.is_login ? 'hsl(var(--success) / 0.35)' : 'hsl(var(--warning) / 0.35)',
              background: biliAccount?.is_login ? 'hsl(var(--success) / 0.05)' : 'hsl(var(--warning) / 0.05)',
            }}
          >
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              <MessageCircle className="h-4 w-4" />
              B 站账号{biliAccount ? (biliAccount.is_login ? '已登录' : '未登录') : '检查中…'}
            </h2>
            <p className="mt-1 text-xs text-muted-foreground">
              {biliAccount?.is_login
                ? `${biliAccount.name}（mid ${biliAccount.mid}）`
                : '用手机 B 站扫码登录要给她用的账号；也可以把整段 Cookie 粘到 psyche.bilibili.account.cookie。未登录时只能看视频，收不到 @ 和回复'}
            </p>
            <p className="mt-1 text-xs text-muted-foreground">
              每 10~60 分钟随机查一次通知；新互动会出现在她的思绪里，回不回由她自己决定。
            </p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <button
                onClick={startBiliQRLogin}
                disabled={biliQRLoading}
                className="inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium hover:bg-muted disabled:opacity-50"
              >
                {biliQRLoading ? <Loader2 className="h-3 w-3 animate-spin" /> : <QrCode className="h-3 w-3" />}
                {biliQRLoading ? '生成中…' : '扫码登录'}
              </button>
            </div>
            {biliQR && (
              <div className="mt-3 flex flex-col items-start gap-3 rounded-lg border bg-background/60 p-3 sm:flex-row sm:items-center">
                <img src={biliQR.image} alt="B 站登录二维码" className="h-40 w-40 rounded bg-white p-1" />
                <div className="text-xs text-muted-foreground">
                  <p className="font-medium text-foreground">{biliQRStatus}</p>
                  <p className="mt-1">用哔哩哔哩 App 扫码登录要给她用的账号，不要扫成主号。</p>
                  <button
                    onClick={() => {
                      setBiliQR(null)
                      setBiliQRStatus('')
                    }}
                    className="mt-2 inline-flex items-center gap-1 rounded border px-2 py-0.5 hover:bg-muted"
                  >
                    <X className="h-3 w-3" />
                    取消
                  </button>
                </div>
              </div>
            )}
          </div>

          <div className="panel">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-3">
              <h2 className="flex items-center gap-2 text-sm font-semibold">
                <MessageCircle className="h-4 w-4" />
                我可以 @ 的人（{biliWhitelist.length}）
              </h2>
              <button
                onClick={saveWhitelist}
                disabled={savingWhitelist}
                className="rounded-lg border px-2.5 py-1 text-xs font-medium hover:bg-muted disabled:opacity-50"
              >
                {savingWhitelist ? '保存中…' : '保存名单'}
              </button>
            </div>
            <div className="space-y-3 px-5 py-4">
              <p className="text-xs text-muted-foreground">
                模型只看到名字和关系；真正 @ 时优先用 UID，UID 留空就按名字 @。名单为空时她不会主动 @ 任何人。
              </p>
              <div className="flex flex-wrap gap-2">
                <input
                  className="w-40 rounded-lg border bg-background px-2 py-1.5 text-sm"
                  placeholder="B站 UID（可空）"
                  value={mentionDraft.mid}
                  onChange={(e) => setMentionDraft((d) => ({ ...d, mid: e.target.value }))}
                />
                <input
                  className="w-36 rounded-lg border bg-background px-2 py-1.5 text-sm"
                  placeholder="名字或昵称"
                  value={mentionDraft.name}
                  onChange={(e) => setMentionDraft((d) => ({ ...d, name: e.target.value }))}
                />
                <input
                  className="w-32 rounded-lg border bg-background px-2 py-1.5 text-sm"
                  placeholder="关系，如 姐姐"
                  value={mentionDraft.relation}
                  onChange={(e) => setMentionDraft((d) => ({ ...d, relation: e.target.value }))}
                />
                <button onClick={addWhitelistEntry} className="rounded-lg border px-2.5 py-1.5 text-sm font-medium hover:bg-muted">
                  加进名单
                </button>
              </div>
              {biliWhitelist.length === 0 ? (
                <p className="text-sm text-muted-foreground">还没有可以 @ 的人。</p>
              ) : (
                <ul className="flex flex-wrap gap-2">
                  {biliWhitelist.map((m, i) => (
                    <li
                      key={`${m.mid}-${m.name}-${i}`}
                      className="flex items-center gap-2 rounded-full border px-2.5 py-1 text-xs"
                    >
                      <span>{m.name || m.mid}</span>
                      {m.relation ? <span className="text-muted-foreground">（{m.relation}）</span> : null}
                      {m.mid ? <span className="text-muted-foreground">uid {m.mid}</span> : null}
                      <button
                        onClick={() => setBiliWhitelist((prev) => prev.filter((_, idx) => idx !== i))}
                        className="text-muted-foreground hover:text-red-500"
                      >
                        ×
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>

          <div className="panel">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-3">
              <h2 className="flex items-center gap-2 text-sm font-semibold">
                <MessageCircle className="h-4 w-4" />
                别人在 B 站找她（{biliEvents.length}）
              </h2>
              <span className="text-xs text-muted-foreground">她自愿回复；评论 / @ 需要你点头</span>
            </div>
            {biliEvents.length === 0 ? (
              <p className="px-5 py-6 text-sm text-muted-foreground">还没有收到 @ 或回复。</p>
            ) : (
              <ul className="divide-y">
                {biliEvents.map((ev) => (
                  <li key={`${ev.kind}-${ev.id}`} className="px-5 py-3 text-sm">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="rounded bg-muted px-1.5 py-0.5 text-xs">{ev.kind === 'reply' ? '回复' : '@'}</span>
                      <span className="font-medium">{ev.actor_name || '有人'}</span>
                      {ev.bvid ? (
                        <a
                          className="text-primary hover:underline"
                          href={`https://www.bilibili.com/video/${ev.bvid}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          《{ev.video_title || '一个视频'}》
                        </a>
                      ) : (
                        <span className="text-muted-foreground">《{ev.video_title || '一个视频'}》</span>
                      )}
                      <span className="ml-auto text-xs text-muted-foreground">
                        {fmtTime(ev.event_time)} · {ev.status}
                      </span>
                    </div>
                    <p className="mt-1 whitespace-pre-wrap break-words">{ev.content}</p>
                    {ev.my_comment ? (
                      <p className="mt-1 text-xs text-muted-foreground">我的原评论：{ev.my_comment}</p>
                    ) : null}
                    {ev.watched ? (
                      <p className="mt-1 text-xs text-muted-foreground">
                        看过的记录：{ev.watch_summary || '（这次没留下摘要）'}
                      </p>
                    ) : null}
                    {ev.thread_text ? (
                      <pre className="mt-1 whitespace-pre-wrap break-words rounded bg-muted/50 px-2 py-1 text-xs text-muted-foreground">
                        {ev.thread_text}
                      </pre>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </div>

          <div className="panel">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-3">
              <h2 className="flex items-center gap-2 text-sm font-semibold">
                <MessageCircle className="h-4 w-4" />
                她发出去的（{biliOutbox.length}）
              </h2>
              <button
                onClick={cleanupBiliTest}
                disabled={cleaningBili || !biliOutbox.some((o) => o.test)}
                className="rounded-lg border px-2.5 py-1 text-xs font-medium hover:bg-muted disabled:opacity-50"
              >
                {cleaningBili ? '清理中…' : '清理测试评论'}
              </button>
            </div>
            {biliOutbox.length === 0 ? (
              <p className="px-5 py-6 text-sm text-muted-foreground">还没在 B 站发过东西。</p>
            ) : (
              <ul className="divide-y">
                {biliOutbox.map((o) => (
                  <li key={o.id} className="px-5 py-3 text-sm">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="rounded bg-muted px-1.5 py-0.5 text-xs">{o.kind === 'reply' ? '回复' : '评论'}</span>
                      {o.bvid ? (
                        <a
                          className="text-primary hover:underline"
                          href={`https://www.bilibili.com/video/${o.bvid}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          《{o.video_title || '一个视频'}》
                        </a>
                      ) : (
                        <span className="text-muted-foreground">《{o.video_title || '一个视频'}》</span>
                      )}
                      {o.test ? <span className="rounded bg-[hsl(var(--warning)/0.15)] px-1.5 text-xs text-[hsl(var(--warning))]">测试</span> : null}
                      {o.status === 'review' ? (
                        <span className="rounded bg-red-500/15 px-1.5 text-xs text-red-500">仅自己可见/审核中</span>
                      ) : null}
                      {o.status === 'failed' ? (
                        <span className="rounded bg-red-500/15 px-1.5 text-xs text-red-500">发送失败</span>
                      ) : null}
                      <span className="ml-auto text-xs text-muted-foreground">
                        {fmtTime(o.created_at)} · {biliOutboxStatusLabel[o.status] || o.status}
                      </span>
                      <button
                        onClick={() => deleteBiliRecord(o.id)}
                        disabled={deletingBili === o.id}
                        className="rounded border px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted disabled:opacity-50"
                      >
                        {deletingBili === o.id ? '删除中…' : '删记录'}
                      </button>
                    </div>
                    <p className="mt-1 whitespace-pre-wrap break-words">{o.content}</p>
                    {o.error ? <p className="mt-1 text-xs text-red-500">{o.error}</p> : null}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </section>
      )}

      {tab === 'pending' && (
        <section
          className="panel"
          style={{ borderColor: 'hsl(var(--warning) / 0.35)', background: 'hsl(var(--warning) / 0.06)' }}
        >
          <div
            className="flex flex-wrap items-center justify-between gap-2 px-5 py-3"
            style={{ borderBottom: '1px solid hsl(var(--warning) / 0.2)' }}
          >
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              <AlertCircle className="h-4 w-4" style={{ color: 'hsl(var(--warning))' }} aria-hidden="true" />
              等你点头（{pendingOps.length}）
            </h2>
            <span className="type-meta">不可逆的事先问你 · 24 小时没处理会自动过期</span>
          </div>
          {pendingOps.length === 0 ? (
            <div className="px-5 py-8 text-center type-meta">现在没有需要你点头的事。</div>
          ) : (
            <div className="divide-y">
            {pendingOps.map((op) => (
              <div key={op.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3">
                <div className="min-w-0 flex-1">
                  <div className="text-sm">{op.detail}</div>
                  <div className="mt-1 text-xs text-muted-foreground">
                    {opLabel(op.op)} · {fmtTime(op.ts)}
                  </div>
                </div>
                <div className="flex shrink-0 gap-2">
                  <button
                    onClick={() => resolvePending(op, 'approve')}
                    disabled={busy}
                    className="btn btn-primary btn-sm"
                  >
                    批准
                  </button>
                  <button
                    onClick={() => resolvePending(op, 'reject')}
                    disabled={busy}
                    className="btn btn-outline btn-sm"
                  >
                    拒绝
                  </button>
                </div>
              </div>
            ))}
            </div>
          )}
        </section>
      )}

      <div className={tab === 'status' ? 'space-y-6' : 'hidden'}>
        <div className="grid min-w-0 gap-4 min-[1440px]:grid-cols-2">
        <section className="panel p-5">
          <h2 className="mb-3 flex items-center gap-2 text-sm font-semibold text-muted-foreground">
            <Clock className="h-4 w-4" />
            当前状态
          </h2>
          {watching ? (
            <div>
              <div className="flex items-center gap-2 text-lg font-medium">
                <Loader2 className="h-4 w-4 animate-spin text-primary" />
                正在看：{state?.activity_title}
              </div>
              <p className="mt-2 text-sm text-muted-foreground">
                开始于 {fmtTime(state?.activity_started_at)}
                {state?.activity_note ? ` · ${state.activity_note}` : ''}
              </p>
            </div>
          ) : (
            <div className="text-sm text-muted-foreground">待机中</div>
          )}

          {state?.recent_title && (
            <div className="mt-5 border-t pt-4">
              <div className="text-xs font-medium text-muted-foreground">最近一次</div>
              <div className="mt-1 font-medium">{state.recent_title}</div>
              <div className="mt-1 text-xs text-muted-foreground">{fmtTime(state.recent_at)}</div>
              {state.recent_summary && (
                <p className="mt-2 whitespace-pre-wrap text-sm leading-6">{state.recent_summary}</p>
              )}
              {state.recent_note && (
                <p className="mt-2 text-sm text-primary">“{state.recent_note}”</p>
              )}
            </div>
          )}

          <div className="mt-5 border-t pt-4">
            <div className="flex items-center justify-between text-xs">
              <span className="font-medium text-muted-foreground">今日 token 用量</span>
              {budget?.dormant ? (
                <span className="rounded-full bg-destructive/15 px-2 py-0.5 text-destructive">
                  预算耗尽，已停自主行为
                </span>
              ) : budget?.warn ? (
                <span className="rounded-full bg-[hsl(var(--warning)/0.15)] px-2 py-0.5 text-[hsl(var(--warning))]">接近预算</span>
              ) : (
                <span className="text-muted-foreground">次日自动重置</span>
              )}
            </div>
            <div className="mt-2 h-2 overflow-hidden rounded-full bg-muted">
              <div
                className={`h-full rounded-full transition-all ${
                  budget?.dormant ? 'bg-destructive' : budget?.warn ? 'bg-[hsl(var(--warning))]' : 'bg-primary'
                }`}
                style={{ width: `${Math.min(100, Math.round((budget?.ratio ?? 0) * 100))}%` }}
              />
            </div>
            <div className="mt-1 text-xs tabular-nums text-muted-foreground">
              {(budget?.used ?? 0).toLocaleString()} / {(budget?.limit ?? 0).toLocaleString()}
            </div>
          </div>
        </section>

        <section className="panel p-5">
          <h2 className="mb-3 flex items-center gap-2 text-sm font-semibold text-muted-foreground">
            <Eye className="h-4 w-4" />
            让她看点什么
          </h2>
          <div className="flex gap-2">
            <div className="relative flex-1">
              <Link2 className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <input
                value={input}
                onChange={(e) => setInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') watchInput()
                }}
                placeholder="BV 号 / B 站链接 / 网页链接 / 想查的话题"
                className="w-full rounded-lg border bg-background py-2 pl-9 pr-3 text-sm outline-none focus:ring-2 focus:ring-primary/30"
                disabled={!state?.enabled || busy || watching}
              />
            </div>
            <button
              onClick={watchInput}
              disabled={!state?.enabled || busy || watching}
              className="inline-flex items-center gap-2 rounded-lg bg-primary px-4 py-2 text-sm font-medium text-primary-foreground disabled:cursor-not-allowed disabled:opacity-50"
            >
              {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
              让她看
            </button>
          </div>

          <button
            onClick={watchRandom}
            disabled={!state?.enabled || busy || watching}
            className="mt-3 inline-flex w-full items-center justify-center gap-2 rounded-lg border px-4 py-2 text-sm font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            <RefreshCw className="h-4 w-4" />
            随便看一个（安全分区 · 1-30 分钟）
          </button>

          {!state?.enabled && (
            <p className="mt-3 flex items-center gap-1 text-xs text-muted-foreground">
              <AlertCircle className="h-3.5 w-3.5" />
              先启用心灵，才能让她去看。
            </p>
          )}
        </section>

        <section className="panel p-5">
          <h2 className="mb-3 flex items-center gap-2 text-sm font-semibold text-muted-foreground">
            <Music className="h-4 w-4" />
            让她听首歌
          </h2>
          <div className="flex gap-2">
            <div className="relative flex-1">
              <Music className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <input
                value={songInput}
                onChange={(e) => setSongInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') listenSong(false)
                }}
                placeholder="歌名 / 网易云歌曲链接"
                className="w-full rounded-lg border bg-background py-2 pl-9 pr-3 text-sm outline-none focus:ring-2 focus:ring-primary/30"
                disabled={!state?.enabled || busy || watching}
              />
            </div>
            <button
              onClick={() => listenSong(false)}
              disabled={!state?.enabled || busy || watching}
              className="inline-flex items-center gap-2 rounded-lg bg-primary px-4 py-2 text-sm font-medium text-primary-foreground disabled:cursor-not-allowed disabled:opacity-50"
            >
              {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
              听这首
            </button>
          </div>

          <button
            onClick={() => listenSong(true)}
            disabled={!state?.enabled || busy || watching}
            className="mt-3 inline-flex w-full items-center justify-center gap-2 rounded-lg border px-4 py-2 text-sm font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            <RefreshCw className="h-4 w-4" />
            从热歌榜随便听一首
          </button>

          <p className="mt-3 text-xs text-muted-foreground">
            真听真看需要 ffmpeg：程序优先用 <code className="rounded bg-muted px-1">YaraFlow/bin/ffmpeg.exe</code>，没放也能用系统里的。
            <a
              className="ml-1 text-primary underline"
              href="https://www.gyan.dev/ffmpeg/builds/#release-builds"
              target="_blank"
              rel="noreferrer"
            >
              下载 ffmpeg
            </a>
          </p>
        </section>
      </div>

      <section className="panel p-5">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="flex items-center gap-2 text-sm font-semibold text-muted-foreground">
              <RefreshCw className="h-4 w-4" />
              驱力
            </h2>
            <p className="mt-1 text-xs text-muted-foreground">
              本地每 10 秒推进一次，不调模型；驱力到阈值会唤醒一次思考，做什么由她自己决定。
            </p>
          </div>
          <div className="flex items-center gap-2">
            {state?.sleeping && (
              <span className="rounded-full bg-slate-500/15 px-2.5 py-1 text-xs text-slate-500">
                睡眠中
              </span>
            )}
          </div>
        </div>
        <div className="space-y-3">
          {driveItems.map((item) => {
            const value = Math.round(((state?.[item.key] ?? 0) as number) * 100)
            return (
              <div key={item.key} className="flex items-center gap-3">
                <div className="w-12 shrink-0 text-xs text-muted-foreground">{item.label}</div>
                <div className="h-2 flex-1 overflow-hidden rounded-full bg-muted">
                  <div
                    className={`h-full rounded-full ${item.color} transition-all`}
                    style={{ width: `${Math.max(0, Math.min(100, value))}%` }}
                  />
                </div>
                <div className="w-10 shrink-0 text-right text-xs tabular-nums text-muted-foreground">
                  {value}
                </div>
                <div className="hidden w-28 shrink-0 text-xs text-muted-foreground sm:block">
                  {item.hint}
                </div>
              </div>
            )
          })}
        </div>
        <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
          <p className="text-xs text-muted-foreground">
            {state?.sleeping
              ? '睡眠中，驱力暂停，等醒来再说。'
              : '无聊或好奇到阈值时，她会自己想想接下来要不要看点、听点什么；具体做什么由她决定。'}
          </p>
          <div className="flex items-center gap-3">
            <span className="text-xs text-muted-foreground">
              今日主动发言 {speakQuota?.today ?? 0}/{speakQuota?.global_daily ?? 8}
              {speakQuota ? ` · 每群 ${speakQuota.per_group_daily} 次` : ''}
            </span>
            <button
              onClick={speakNow}
              disabled={speaking || !state?.enabled}
              className="inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
            >
              {speaking ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              {speaking ? '正在想…' : '让她在群里说一句'}
            </button>
          </div>
        </div>
      </section>
      </div>

      <div className={tab === 'mind' ? 'space-y-6' : 'hidden'}>
      <section className="panel">
        <div className="flex items-center justify-between border-b px-5 py-3">
          <div>
            <h2 className="text-sm font-semibold text-muted-foreground">她眼里的自己</h2>
            <p className="mt-1 text-xs text-muted-foreground">
              只从日记里归纳，不会改核心人设；每 7 天或攒够 7 篇日记自动更新。
            </p>
          </div>
          <div className="flex items-center gap-3">
            {selfCard?.updated_at ? (
              <span className="text-xs text-muted-foreground">
                {new Date(selfCard.updated_at * 1000).toLocaleDateString()}
              </span>
            ) : null}
            <button
              onClick={updateSelf}
              disabled={selfing || !state?.enabled}
              className="inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
            >
              {selfing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              {selfing ? '正在更新…' : '更新自我'}
            </button>
          </div>
        </div>
        <div className="space-y-3 px-5 py-4">
          {selfCard && (selfCard.tastes?.length || selfCard.doing?.length || selfCard.caring?.length || selfCard.narrative) ? (
            <>
              {[
                { label: '喜欢', items: selfCard.tastes },
                { label: '在做', items: selfCard.doing },
                { label: '在意', items: selfCard.caring },
              ].map((group) =>
                group.items?.length ? (
                  <div key={group.label} className="flex flex-wrap items-center gap-2">
                    <span className="w-10 shrink-0 text-xs text-muted-foreground">{group.label}</span>
                    {group.items.map((item, i) => (
                      <span key={`${group.label}-${i}`} className="rounded-full bg-muted px-2.5 py-1 text-xs">
                        {item}
                      </span>
                    ))}
                  </div>
                ) : null,
              )}
              {selfCard.narrative && (
                <p className="whitespace-pre-wrap text-sm leading-6">{selfCard.narrative}</p>
              )}
            </>
          ) : (
            <div className="text-sm text-muted-foreground">
              还没有自我卡。写过日记后会自动更新，也可以现在更新一次。
            </div>
          )}
        </div>
      </section>

      <section className="panel">
        <div className="flex items-center justify-between border-b px-5 py-3">
          <div>
            <h2 className="text-sm font-semibold text-muted-foreground">她脑子里</h2>
            <p className="mt-1 text-xs text-muted-foreground">
              最近在想什么、准备做什么；到点会自己安静想一次，也可以手动让她想。
            </p>
          </div>
          <div className="flex items-center gap-3">
            <span className="text-xs text-muted-foreground">{thoughts.length} 条</span>
            <button
              onClick={thinkNow}
              disabled={thinking || !state?.enabled}
              className="inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
            >
              {thinking ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              {thinking ? '正在想…' : '让她想一次'}
            </button>
          </div>
        </div>
        {thoughts.length === 0 ? (
          <div className="px-5 py-8 text-center text-sm text-muted-foreground">
            还没什么念头。等驱力上来，或者让她看个视频。
          </div>
        ) : (
          <div className="divide-y">
            {thoughts.map((th) => (
              <div key={th.id} className="flex gap-3 px-5 py-3">
                <div className="w-12 shrink-0 pt-0.5 text-xs tabular-nums text-muted-foreground">
                  {new Date(th.ts * 1000).toLocaleTimeString([], {
                    hour: '2-digit',
                    minute: '2-digit',
                  })}
                </div>
                <div className="min-w-0 flex-1">
                  <span className="mr-2 rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                    {thoughtKindLabel[th.kind] || th.kind}
                  </span>
                  <span className="text-sm leading-6">{th.content}</span>
                </div>
              </div>
            ))}
          </div>
        )}
        {thoughtHasMore && (
          <div className="border-t px-5 py-3 text-center">
            <button
              onClick={loadMoreThoughts}
              disabled={thoughtLoading}
              className="text-xs text-muted-foreground hover:text-foreground disabled:opacity-50"
            >
              {thoughtLoading ? '正在加载…' : '加载更早的念头'}
            </button>
          </div>
        )}
      </section>

      <section className="panel">
        <div className="flex items-center justify-between border-b px-5 py-3">
          <div>
            <h2 className="text-sm font-semibold text-muted-foreground">日记</h2>
            <p className="mt-1 text-xs text-muted-foreground">
              把今天攒的念头压成一篇第一人称日记，同时写进长期记忆。
            </p>
          </div>
          <div className="flex items-center gap-3">
            <span className="text-xs text-muted-foreground">{diaries.length} 篇</span>
            <button
              onClick={writeDiary}
              disabled={diarying || !state?.enabled}
              className="inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
            >
              {diarying ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FileText className="h-3.5 w-3.5" />}
              {diarying ? '正在写…' : '写今天的日记'}
            </button>
          </div>
        </div>
        {diaries.length === 0 ? (
          <div className="px-5 py-8 text-center text-sm text-muted-foreground">
            还没写过日记。念头攒够重要度会自己写，也可以现在写一篇。
          </div>
        ) : (
          <div className="divide-y">
            {diaries.map((d) => (
              <article key={d.id} className="px-5 py-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-sm font-medium">{d.day}</span>
                  <span className="text-xs text-muted-foreground">
                    {d.thought_count} 条念头 · {new Date(d.created_at * 1000).toLocaleTimeString([], {
                      hour: '2-digit',
                      minute: '2-digit',
                    })}
                  </span>
                </div>
                <p className="mt-2 whitespace-pre-wrap text-sm leading-6">{d.content}</p>
                {d.mood_summary && (
                  <p className="mt-2 text-sm text-primary">“{d.mood_summary}”</p>
                )}
              </article>
            ))}
          </div>
        )}
        {diaries.length >= diaryLimit && diaryLimit < 50 && (
          <div className="border-t px-5 py-3 text-center">
            <button
              onClick={() => setDiaryLimit((n) => Math.min(50, n + 10))}
              className="text-xs text-muted-foreground hover:text-foreground"
            >
              加载更多日记
            </button>
          </div>
        )}
      </section>
      </div>

      <div className={tab === 'queue' ? 'space-y-6' : 'hidden'}>
      <section className="panel">
        <div className="flex items-center justify-between border-b px-5 py-3">
          <h2 className="text-sm font-semibold text-muted-foreground">她想要做的事</h2>
          <span className="text-xs text-muted-foreground">{wishes.filter((w) => w.status === 'active').length} 件在做</span>
        </div>
        <div className="flex gap-2 border-b px-5 py-3">
          <input
            value={wishInput}
            onChange={(e) => setWishInput(e.target.value)}
            placeholder="给她塞一件以后想做的事…"
            className="flex-1 rounded-lg border bg-background px-3 py-1.5 text-sm"
            onKeyDown={(e) => {
              if (e.key === 'Enter') addWish()
            }}
          />
          <button
            onClick={addWish}
            disabled={!wishInput.trim()}
            className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50"
          >
            记下
          </button>
        </div>
        {wishes.length === 0 ? (
          <div className="px-5 py-8 text-center text-sm text-muted-foreground">
            还没有想做成的事。她自己会从念头里长出来，你也可以在聊天里让她记。
          </div>
        ) : (
          <div className="divide-y">
            {wishes.map((wish) => (
              <div key={wish.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                      {wish.status === 'active'
                        ? '在做'
                        : wish.status === 'paused'
                          ? '先放一放'
                          : wish.status === 'done'
                            ? '做完了'
                            : wish.status === 'blocked'
                              ? '卡住了'
                              : '不做了'}
                    </span>
                    <span className={wish.status === 'active' ? 'font-medium' : 'text-muted-foreground'}>{wish.title}</span>
                    <span className="text-xs text-muted-foreground">
                      #{wish.id} · {wishSourceLabel(wish.source)}
                      {wish.max_rounds ? ` · 第 ${wish.rounds_started || 0}/${wish.max_rounds} 轮` : ''}
                    </span>
                  </div>
                  {wish.blocked_reason && <div className="mt-1 text-xs text-muted-foreground">卡在：{wish.blocked_reason}</div>}
                  {wish.direction && <div className="mt-1 text-xs text-muted-foreground">下一轮方向：{wish.direction}</div>}
                  {wish.progress && <div className="mt-1 text-xs text-muted-foreground">上次结果：{wish.progress}</div>}
                </div>
                <div className="flex shrink-0 gap-2">
                  {wish.status === 'active' && (
                    <>
                      <button onClick={() => updateWish(wish.id, 'pause')} className="rounded-lg border px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted">
                        先放一放
                      </button>
                      <button onClick={() => updateWish(wish.id, 'done')} className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground">
                        完成了
                      </button>
                    </>
                  )}
                  {(wish.status === 'paused' || wish.status === 'blocked') && (
                    <>
                      <button onClick={() => updateWish(wish.id, 'resume')} className="rounded-lg border px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted">
                        继续
                      </button>
                      <button onClick={() => updateWish(wish.id, 'drop')} className="rounded-lg border px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted">
                        不做了
                      </button>
                    </>
                  )}
                  {(wish.status === 'dropped' || wish.status === 'done') && (
                    <button onClick={() => updateWish(wish.id, 'delete')} className="rounded-lg border px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted">
                      删掉记录
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="panel">
        <div className="flex items-center justify-between border-b px-5 py-3">
          <h2 className="text-sm font-semibold text-muted-foreground">群里看到的待看</h2>
          <span className="text-xs text-muted-foreground">
            {stimuli.length} 条 · 按兴趣排序 · 7 天没动会自动过期
          </span>
        </div>
        {stimuli.length === 0 ? (
          <div className="px-5 py-8 text-center text-sm text-muted-foreground">
            群里有人发 B 站链接时，会先放这里；你点“看这个”她才真的去看。
          </div>
        ) : (
          <div className="divide-y">
            {stimuli.map((st) => (
              <div key={st.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3">
                <div className="min-w-0 flex-1">
                  <div className="text-sm">
                    <span className="mr-2 rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                      {st.kind === 'web_link' ? '网页' : st.kind === 'file_link' ? '文件' : st.kind === 'topic' ? '话题' : 'B 站'}
                    </span>
                    {st.context || st.url}
                  </div>
                  <div className="mt-1 text-xs text-muted-foreground">
                    {st.sender_name || st.person_id || '群里'} · {fmtTime(st.created_at)}
                  </div>
                </div>
                <div className="flex shrink-0 gap-2">
                  <button
                    onClick={() => openStimulus(st)}
                    disabled={busy || watching || !state?.enabled}
                    className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    {st.kind === 'topic' ? '查这个' : st.kind === 'file_link' ? '弄这个' : '看这个'}
                  </button>
                  <button
                    onClick={() => ignoreStimulus(st)}
                    disabled={busy || watching}
                    className="rounded-lg border px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted disabled:opacity-50"
                  >
                    忽略
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>
      </div>

      <div className={tab === 'tasks' ? 'space-y-3' : 'hidden'}>
        {/* 工具栏：筛选 + 派单，常用操作不用翻找 */}
        <div className="panel p-3 space-y-2">
          <div className="flex flex-wrap items-center gap-1.5">
            {TASK_FILTERS.map((item) => (
              <button
                key={item.key || 'all'}
                onClick={() => setTaskFilter(item.key)}
                aria-pressed={taskFilter === item.key}
                className={`rounded-full border px-2.5 py-1 text-xs transition-colors ${
                  taskFilter === item.key
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-border/70 text-muted-foreground hover:bg-muted hover:text-foreground'
                }`}
              >
                {item.label}
              </button>
            ))}
          </div>
          <div className="flex flex-wrap gap-2">
            <input
              value={taskInput}
              onChange={(e) => setTaskInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && taskInput.trim() && !taskBusy) handleCreateTask()
              }}
              placeholder="让她做点什么，例如：把下载的压缩包整理成一份 markdown 笔记"
              className="min-w-0 flex-1 input"
            />
            <button onClick={handleCreateTask} disabled={taskBusy || !taskInput.trim()} className="btn btn-primary">
              派任务
            </button>
          </div>
        </div>

        <div className="grid min-w-0 items-start gap-4 min-[1440px]:grid-cols-[320px_minmax(0,1fr)]">
          <section className="panel min-w-0 overflow-hidden">
            <div className="flex items-center justify-between border-b border-border/60 px-3 py-2">
              <h2 className="type-section">办公任务</h2>
              <span className="type-meta">{tasks.length} 条</span>
            </div>
            {tasks.length === 0 ? (
              <EmptyState icon={Briefcase} title="还没有办公任务" description="在上面写一句让她做的事，或从群里委托进来。" />
            ) : (
              <div className="max-h-[45vh] overflow-auto min-[1440px]:max-h-[calc(100vh-260px)]">
              {tasks.map((t) => {
                const badge = TASK_STATUS[t.status] || { label: t.status, cls: 'bg-muted text-muted-foreground' }
                const selected = taskDetail?.task.id === t.id
                return (
                  <button
                    key={t.id}
                    onClick={() => openTaskDetail(t.id)}
                    className={`w-full border-b border-border/50 px-3 py-2 text-left transition-colors last:border-b-0 ${
                      selected ? 'bg-primary/10' : 'hover:bg-muted'
                    }`}
                  >
                    <div className="flex items-center gap-1.5">
                      <span className={`badge ${badge.cls}`}>{badge.label}</span>
                      <span className="type-meta">#{t.id}</span>
                      {t.attempts > 1 && <span className="type-meta">第 {t.attempts} 次</span>}
                      <span className="type-meta ml-auto tabular-nums">{t.step_no} 步</span>
                    </div>
                    <p className="mt-1 truncate text-[13px] font-medium">{t.title || t.goal}</p>
                    <div className="mt-0.5 flex items-center gap-1.5 type-meta">
                      <span>{taskOriginLabel(t.origin)}</span>
                      <span>·</span>
                      <span>{formatTaskTime(t.created_at)}</span>
                      {t.failure_code && <span className="text-[hsl(var(--error))] ml-auto">{t.failure_code}</span>}
                    </div>
                  </button>
                )
              })}
            </div>
          )}
        </section>

        <section className="panel min-w-0">
          {taskDetail ? (
            <div className="p-4">
              <TaskRunTimeline
                key={taskDetail.task.id}
                detail={taskDetail}
                busy={taskBusy}
                onResume={(id) => handleTaskAction(id, 'resume')}
                onAbandon={(id) => handleTaskAction(id, 'abandon')}
                onDelete={handleDeleteTask}
              />
            </div>
          ) : (
            <EmptyState
              icon={Briefcase}
              title="选一条任务看完整链路"
              description="左侧点任务，这里按触发 → 工单 → 计划 → 执行 → 结果 → 回传展示。"
            />
          )}
        </section>
        </div>
      </div>
      <div className={tab === 'acts' ? 'space-y-6' : 'hidden'}>
      <section className="panel">
        <div className="flex items-center justify-between border-b px-5 py-3">
          <h2 className="text-sm font-semibold text-muted-foreground">活动记录</h2>
          <span className="type-meta">{visibleActs.length} 条</span>
        </div>
        <div className="flex flex-wrap gap-1.5 border-b px-5 py-2.5">
          {ACT_FILTERS.map((item) => (
            <button
              key={item.key}
              onClick={() => setActFilter(item.key)}
              className={`rounded-full px-2.5 py-1 text-xs ${
                actFilter === item.key
                  ? 'bg-primary text-primary-foreground'
                  : 'bg-muted text-muted-foreground hover:text-foreground'
              }`}
            >
              {item.label}
            </button>
          ))}
        </div>
        {visibleActs.length === 0 ? (
          <div className="px-5 py-10 text-center text-sm text-muted-foreground">
            {acts.length === 0 ? '还没有看过视频或网页' : '这个分类下还没有记录'}
          </div>
        ) : (
          <div className="divide-y">
            {visibleActs.map((act) => {
              const r = parseResult(act.result)
              const isWeb = act.activity === 'web'
              const isMusic = act.activity === 'music'
              const isForum = act.activity === 'forum'
              const title = act.title || r?.video?.title || r?.title || act.target || '未命名内容'
              const summaryObj = typeof r?.summary === 'string' ? null : r?.summary
              const summary =
                typeof r?.summary === 'string'
                  ? r.summary
                  : summaryObj?.summary || (isForum ? r?.answer || '' : '')
              const keyPoints: string[] = (Array.isArray(r?.key_points) ? r.key_points : summaryObj?.key_points) || []
              const feeling =
                (typeof r?.feeling === 'string' ? r.feeling : summaryObj?.feeling) || act.note
              const contentURL = r?.url || r?.video?.url || r?.posted_url || r?.replied_url
              return (
                <div key={act.id} className="px-5 py-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <span
                        className={`inline-flex h-2 w-2 rounded-full ${
                          act.ok ? 'bg-[hsl(var(--success))]' : 'bg-destructive'
                        }`}
                      />
                      <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                        {actLabel(act.activity)}
                      </span>
                      <span className="font-medium">{title}</span>
                      {!act.ok && act.error && (
                        <span className="text-xs text-destructive">{act.error}</span>
                      )}
                    </div>
                    <span className="text-xs text-muted-foreground">{fmtTime(act.ts)}</span>
                  </div>
                  {r?.video?.owner_name && (
                    <div className="mt-1 text-xs text-muted-foreground">
                      {r.video.owner_name} · {fmtDuration(r.video.duration)} · {r.video.tname}
                    </div>
                  )}
                  {isMusic && Array.isArray(r?.sites) && (
                    <div className="mt-1 text-xs text-muted-foreground">
                      在 {r.sites.join(' + ')} 听的
                    </div>
                  )}
                  {summary && (
                    <p className="mt-2 whitespace-pre-wrap text-sm leading-6">{summary}</p>
                  )}
                  {!!keyPoints.length && (
                    <ul className="mt-2 space-y-1 text-sm text-muted-foreground">
                      {keyPoints.map((point, i) => (
                        <li key={`${act.id}-kp-${i}`}>· {point}</li>
                      ))}
                    </ul>
                  )}
                  {feeling && <p className="mt-2 text-sm text-primary">“{feeling}”</p>}
                  <div className="mt-2 flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
                    <span>tokens: {act.tokens}</span>
                    <span>{act.duration_ms} ms</span>
                    {r?.subtitle_lines ? <span>字幕 {r.subtitle_lines} 行</span> : null}
                    {r?.note_path ? (
                      <span className="text-[hsl(var(--success))]" title={r.note_path}>
                        笔记：{r.note_path}
                      </span>
                    ) : null}
                    {contentURL && (
                      <a
                        href={contentURL}
                        target="_blank"
                        rel="noreferrer"
                        className="text-primary hover:underline"
                      >
                        {isForum ? '帖子链接' : isWeb ? '原网页' : '原视频'}
                      </a>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        )}
        {actHasMore && (
          <div className="border-t px-5 py-3 text-center">
            <button
              onClick={loadMoreActs}
              disabled={actLoading}
              className="rounded-lg border px-4 py-1.5 text-xs text-muted-foreground hover:bg-muted disabled:opacity-50"
            >
              {actLoading ? '正在加载…' : '加载更早的记录'}
            </button>
          </div>
        )}
      </section>
      </div>
        </div>
      </div>
    </div>
  )
}

// 导航行：图标 + 名称 + 数量；每个分块只有这一个入口
function RailNav({
  label,
  icon: Icon,
  count,
  active,
  onClick,
}: {
  label: string
  icon: LucideIcon
  count?: number
  active: boolean
  onClick: () => void
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-pressed={active}
      className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-[13px] transition-colors ${
        active ? 'bg-muted font-medium' : 'text-muted-foreground hover:bg-muted hover:text-foreground'
      }`}
    >
      <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 flex-1 truncate text-left">{label}</span>
      {typeof count === 'number' && count > 0 && <span className="type-meta tabular-nums">{count}</span>}
    </button>
  )
}
