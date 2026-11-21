import { useState, type ReactNode } from 'react'
import {
  ChevronDown,
  CircleAlert,
  FileText,
  Play,
  Ban,
  Trash2,
  RotateCcw,
  Coins,
  Clock,
  ListChecks,
  Send,
  Sparkles,
  Target,
  Zap,
} from 'lucide-react'
import type { PsycheTaskDetail, PsycheTaskStep } from '../../lib/api'

function fmtTime(sec: number): string {
  if (!sec) return '--'
  return new Date(sec * 1000).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}

function fmtDuration(ms: number): string {
  if (ms <= 0) return '不到 1 秒'
  const total = Math.round(ms / 1000)
  if (total < 60) return `${total} 秒`
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  if (minutes < 60) return seconds > 0 ? `${minutes} 分 ${seconds} 秒` : `${minutes} 分`
  const hours = Math.floor(minutes / 60)
  return `${hours} 小时 ${minutes % 60} 分`
}

function fmtTokenCount(n: number): string {
  if (n >= 100000) return `${Math.round(n / 10000)} 万`
  if (n >= 10000) return `${(n / 10000).toFixed(1)} 万`
  return n.toLocaleString('zh-CN')
}

// 前缀缓存命中率：命中 token / 累计 prompt。没有 prompt 数据的老任务返回空。
function fmtCacheRate(task: { prompt_tokens?: number; cache_hit_tokens?: number }): string {
  const prompt = task.prompt_tokens ?? 0
  const hit = task.cache_hit_tokens ?? 0
  if (prompt <= 0) return ''
  const pct = (hit / prompt) * 100
  return pct >= 10 ? `${pct.toFixed(0)}%` : `${pct.toFixed(1)}%`
}

const STATUS_META: Record<string, { label: string; color: string; dot: string }> = {
  queued: { label: '排队中', color: 'text-muted-foreground', dot: 'hsl(var(--text-muted))' },
  running: { label: '执行中', color: 'scene-chat', dot: 'hsl(var(--primary))' },
  done: { label: '已完成', color: 'text-[hsl(var(--success))]', dot: 'hsl(var(--success))' },
  failed: { label: '失败', color: 'text-[hsl(var(--error))]', dot: 'hsl(var(--error))' },
  interrupted: { label: '已中断', color: 'text-[hsl(var(--warning))]', dot: 'hsl(var(--warning))' },
}

function statusOf(status: string) {
  return STATUS_META[status] || { label: status, color: 'text-muted-foreground', dot: 'hsl(var(--text-muted))' }
}

function isAbnormal(status: string): boolean {
  return status === 'failed' || status === 'interrupted'
}

function originLabel(origin: string): string {
  switch (origin) {
    case 'chat':
      return '群里委托'
    case 'psyche':
      return '她自己想做'
    case 'stimulus':
      return '待看/手动派发'
    default:
      return origin || '未知来源'
  }
}

// 阶段头：一行读完，点开看细节（状态点 + 标题 + 摘要）
function Stage({
  title,
  summary,
  dot,
  open,
  onToggle,
  children,
}: {
  title: string
  summary: string
  dot: string
  open: boolean
  onToggle: () => void
  children: ReactNode
}) {
  return (
    <div className="flex gap-3">
      <div className="flex w-3 shrink-0 flex-col items-center">
        <span className="mt-2 h-2 w-2 shrink-0 rounded-full" style={{ background: dot }} />
        <span className="mt-1 w-px flex-1 bg-border/60" />
      </div>
      <div className="min-w-0 flex-1 pb-3">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={open}
          className="flex min-h-8 w-full items-center gap-2 rounded-md px-1.5 text-left transition-colors hover:bg-muted"
        >
          <span className="text-[13px] font-medium shrink-0">{title}</span>
          <span className="min-w-0 flex-1 truncate type-meta">{summary}</span>
          <ChevronDown
            className={`h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform ${open ? 'rotate-180' : ''}`}
            aria-hidden="true"
          />
        </button>
        {open && <div className="mt-1.5 space-y-2 pl-1.5">{children}</div>}
      </div>
    </div>
  )
}

function KV({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="flex gap-2 type-meta">
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <span className="min-w-0 break-words">{value}</span>
    </div>
  )
}

function StepRow({ step }: { step: PsycheTaskStep }) {
  const [openOutput, setOpenOutput] = useState(false)
  const full = step.obs || step.out || ''
  const preview = step.out || step.obs || ''
  const shown = openOutput ? full : preview.length > 160 ? preview.slice(0, 160) + '…' : preview
  return (
    <div className="relative pl-3">
      <span
        className="absolute left-0 top-3 h-1.5 w-1.5 rounded-full"
        style={{ background: step.ok ? 'hsl(var(--success))' : 'hsl(var(--error))' }}
      />
      <div className="rounded-lg border border-border/60 px-2.5 py-1.5">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="type-meta tabular-nums">#{step.i}</span>
          <span className="font-mono text-xs font-medium">{step.tool}</span>
          <span className={step.ok ? 'text-xs text-[hsl(var(--success))]' : 'text-xs text-[hsl(var(--error))]'}>
            {step.ok ? '成功' : '失败'}
          </span>
          {step.new && <span className="badge scene-chat">有进展</span>}
          <span className="type-meta tabular-nums ml-auto">{step.ms ?? 0}ms</span>
        </div>
        {step.args && (
          <p className="mt-1 truncate font-mono text-[11px] text-muted-foreground" title={step.args}>
            {step.args}
          </p>
        )}
        {shown && (
          <div className="mt-1">
            <p className={`whitespace-pre-wrap break-words text-[11px] text-muted-foreground ${openOutput ? 'max-h-64 overflow-auto' : ''}`}>
              {shown}
            </p>
            {full.length > preview.length + 20 && (
              <button onClick={() => setOpenOutput(!openOutput)} className="mt-0.5 text-[11px] text-primary hover:opacity-80">
                {openOutput ? '收起输出' : '展开完整输出'}
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

export function TaskRunTimeline({
  detail,
  busy,
  onResume,
  onAbandon,
  onDelete,
}: {
  detail: PsycheTaskDetail
  busy: boolean
  onResume: (id: number) => void
  onAbandon: (id: number) => void
  onDelete: (id: number) => void
}) {
  const task = detail.task
  const status = statusOf(task.status)
  const abnormal = isAbnormal(task.status)
  const running = task.status === 'running'
  const elapsed = task.started_at && task.finished_at
    ? (task.finished_at - task.started_at) * 1000
    : task.started_at && task.updated_at
      ? (task.updated_at - task.started_at) * 1000
      : 0
  const failedSteps = detail.steps.filter(s => !s.ok).length

  // 默认展开规则：异常展开失败处，运行中展开执行，干净完成只留摘要
  const [open, setOpen] = useState<Record<string, boolean>>({
    trigger: true,
    brief: true,
    plan: task.status === 'queued' || running,
    exec: running || abnormal,
    result: task.status === 'done' || abnormal,
    output: !!(detail.draft || task.result || detail.artifacts.length),
  })
  const toggle = (key: string) => setOpen(prev => ({ ...prev, [key]: !prev[key] }))

  return (
    <div className="space-y-3">
      {/* 摘要头 */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <span className="h-2 w-2 rounded-full" style={{ background: status.dot }} />
            <span className={`badge ${status.color}`}>{status.label}</span>
            <span className="type-meta">#{task.id} · {originLabel(task.origin)}</span>
            {task.attempts > 1 && <span className="badge">第 {task.attempts} 次尝试</span>}
          </div>
          <h2 className="type-section mt-1.5 break-words">{task.title || task.goal}</h2>
          <div className="mt-1 flex flex-wrap gap-x-4 gap-y-1 type-meta">
            <span className="inline-flex items-center gap-1"><Clock className="h-3 w-3" />{task.started_at ? fmtDuration(elapsed) : '未开始'}</span>
            <span className="inline-flex items-center gap-1"><ListChecks className="h-3 w-3" />{detail.steps.length} 步</span>
            <span className="inline-flex items-center gap-1"><Coins className="h-3 w-3" />{task.tokens_used.toLocaleString('zh-CN')} tokens</span>
            {!!task.prompt_tokens && (
              <span
                className="inline-flex items-center gap-1"
                title={`前缀缓存命中 ${fmtTokenCount(task.cache_hit_tokens ?? 0)} / prompt 共 ${fmtTokenCount(task.prompt_tokens)}`}
              >
                <Zap className="h-3 w-3" />缓存命中 {fmtCacheRate(task)}
              </span>
            )}
            {failedSteps > 0 && <span className="text-[hsl(var(--error))]">{failedSteps} 步失败</span>}
            {task.source_group && <span>来源群 {task.source_group}</span>}
            {task.requester && <span>委托人 {task.requester}</span>}
          </div>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {task.status !== 'running' && task.status !== 'done' && task.status !== 'queued' && (
            <button onClick={() => onResume(task.id)} disabled={busy} className="btn btn-outline btn-sm">
              <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />续跑
            </button>
          )}
          {!running && task.status !== 'done' && (
            <button onClick={() => onAbandon(task.id)} disabled={busy} className="btn btn-outline btn-sm">
              <Ban className="h-3.5 w-3.5" aria-hidden="true" />放弃
            </button>
          )}
          {running && (
            <button onClick={() => onAbandon(task.id)} disabled={busy} className="btn btn-outline btn-sm">
              <Ban className="h-3.5 w-3.5" aria-hidden="true" />停止
            </button>
          )}
          {task.status !== 'running' && (
            <button onClick={() => onDelete(task.id)} disabled={busy} className="btn btn-outline btn-sm" style={{ color: 'hsl(var(--error))' }}>
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />删除
            </button>
          )}
        </div>
      </div>

      {/* 执行链路 */}
      <div className="pt-1">
        <Stage
          title="触发"
          summary={`${originLabel(task.origin)} · ${fmtTime(task.created_at)}${task.wish_id ? ` · 愿望 #${task.wish_id}` : ''}`}
          dot="hsl(var(--success))"
          open={!!open.trigger}
          onToggle={() => toggle('trigger')}
        >
          <div className="space-y-1">
            <KV label="来源" value={originLabel(task.origin)} />
            {task.source_group && <KV label="来源群" value={task.source_group} />}
            {task.requester && <KV label="委托人" value={task.requester} />}
            {task.target && <KV label="目标" value={task.target} />}
            {task.wish_id ? <KV label="关联愿望" value={`#${task.wish_id}`} /> : null}
            <KV label="创建" value={fmtTime(task.created_at)} />
            {task.started_at ? <KV label="开始" value={fmtTime(task.started_at)} /> : null}
            {task.finished_at ? <KV label="结束" value={fmtTime(task.finished_at)} /> : null}
          </div>
        </Stage>

        <Stage
          title="工单"
          summary={detail.brief?.objective || task.goal}
          dot="hsl(var(--success))"
          open={!!open.brief}
          onToggle={() => toggle('brief')}
        >
          <div className="space-y-1">
            <KV label="目标" value={detail.brief?.objective || task.goal} />
            {detail.brief?.why && <KV label="为什么" value={detail.brief.why} />}
            {detail.brief?.mode && <KV label="模式" value={detail.brief.mode} />}
            {detail.brief?.deliverable && <KV label="交付物" value={<span className="font-mono">{detail.brief.deliverable}</span>} />}
            {detail.brief?.project_dir && <KV label="项目" value={<span className="font-mono">{detail.brief.project_dir}</span>} />}
            {detail.brief?.inputs && detail.brief.inputs.length > 0 && (
              <KV label="只读输入" value={detail.brief.inputs.join('、')} />
            )}
            {detail.brief?.reference_url && <KV label="参考链接" value={detail.brief.reference_url} />}
            {detail.brief?.non_goals && detail.brief.non_goals.length > 0 && (
              <KV label="不做" value={detail.brief.non_goals.join('、')} />
            )}
            {detail.brief?.done_when && detail.brief.done_when.length > 0 && (
              <KV label="完成标准" value={detail.brief.done_when.join('；')} />
            )}
          </div>
        </Stage>

        <Stage
          title="计划"
          summary={
            detail.plan?.items && detail.plan.items.length > 0
              ? `${detail.plan.items.filter(i => i.status === 'done').length}/${detail.plan.items.length} 步完成`
              : detail.plan?.steps && detail.plan.steps.length > 0
                ? `${detail.plan.steps.length} 步（未标状态）`
                : '没有分步计划，直接执行'
          }
          dot={detail.plan?.items?.length ? 'hsl(var(--primary))' : 'hsl(var(--text-muted))'}
          open={!!open.plan}
          onToggle={() => toggle('plan')}
        >
          {detail.plan?.items && detail.plan.items.length > 0 ? (
            <div className="space-y-1">
              {detail.plan.items.map((item, index) => {
                const done = item.status === 'done'
                const doing = item.status === 'doing'
                return (
                  <div key={index} className="flex items-start gap-2 type-meta">
                    <span
                      className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full"
                      style={{ background: done ? 'hsl(var(--success))' : doing ? 'hsl(var(--primary))' : 'hsl(var(--border))' }}
                    />
                    <span className={done ? 'line-through opacity-70' : ''}>
                      {index + 1}. {item.text}
                      {item.note ? `（${item.note}）` : ''}
                    </span>
                  </div>
                )
              })}
            </div>
          ) : detail.plan?.steps && detail.plan.steps.length > 0 ? (
            <p className="type-meta">{detail.plan.steps.join(' → ')}</p>
          ) : (
            <p className="type-meta">这张工单没有要求先规划。</p>
          )}
          {detail.plan?.deliverables && detail.plan.deliverables.length > 0 && (
            <KV label="计划交付" value={detail.plan.deliverables.join('、')} />
          )}
        </Stage>

        <Stage
          title="执行"
          summary={
            detail.steps.length === 0
              ? running ? '正在准备第一步…' : '还没有执行步骤'
              : `${detail.steps.length} 步 · ${failedSteps > 0 ? `${failedSteps} 步失败 · ` : ''}${task.step_no} 步已记账`
          }
          dot={abnormal ? 'hsl(var(--error))' : running ? 'hsl(var(--primary))' : 'hsl(var(--success))'}
          open={!!open.exec}
          onToggle={() => toggle('exec')}
        >
          {detail.steps.length === 0 ? (
            <p className="type-meta">{running ? '执行器已接手，等第一条工具调用。' : '这条任务没有留下工具调用记录。'}</p>
          ) : (
            <div className="space-y-1.5">
              {detail.steps.map(step => (
                <StepRow key={step.i} step={step} />
              ))}
            </div>
          )}
          {task.last_error && (
            <div
              className="flex items-start gap-2 rounded-lg px-2.5 py-2"
              style={{ background: 'hsl(var(--error) / 0.06)', border: '1px solid hsl(var(--error) / 0.25)' }}
            >
              <CircleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" style={{ color: 'hsl(var(--error))' }} aria-hidden="true" />
              <span className="type-meta" style={{ color: 'hsl(var(--error))' }}>{task.last_error}</span>
            </div>
          )}
        </Stage>

        <Stage
          title="结果"
          summary={
            task.failure_code
              ? `卡在 ${task.failure_code}`
              : detail.verdict?.summary || task.result || (running ? '执行中，还没有结论' : '还没有结果')
          }
          dot={abnormal ? 'hsl(var(--error))' : task.status === 'done' ? 'hsl(var(--success))' : 'hsl(var(--text-muted))'}
          open={!!open.result}
          onToggle={() => toggle('result')}
        >
          {/* 结果正文 */}
          {task.result && <p className="text-[13px] whitespace-pre-wrap break-words">{task.result}</p>}
          {detail.verdict?.verdict && <KV label="结论" value={detail.verdict.verdict} />}
          {detail.verdict?.deliverable && <KV label="交付物" value={<span className="font-mono">{detail.verdict.deliverable}</span>} />}
          {detail.verdict?.missing && detail.verdict.missing.length > 0 && (
            <KV label="还欠" value={detail.verdict.missing.join('；')} />
          )}
          {detail.verdict?.next_hint && <KV label="下一步" value={detail.verdict.next_hint} />}
          {detail.verdict?.checks && detail.verdict.checks.length > 0 && (
            <KV label="检查" value={detail.verdict.checks.join('、')} />
          )}
          {detail.verdict?.changes && detail.verdict.changes.length > 0 && (
            <KV label="改动" value={detail.verdict.changes.join(' / ')} />
          )}
          {detail.artifacts.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {detail.artifacts.map(a => (
                <span key={a} className="inline-flex items-center gap-1 rounded bg-muted px-2 py-0.5 font-mono text-[11px]">
                  <FileText className="h-3 w-3" aria-hidden="true" />{a}
                </span>
              ))}
            </div>
          )}
        </Stage>

        <Stage
          title="回传"
          summary={
            detail.draft
              ? `准备发回：${detail.draft}`
              : task.source_group
                ? `自动发回来源群 ${task.source_group}`
                : '没有需要回传的内容'
          }
          dot={detail.draft ? 'hsl(var(--scene-psyche))' : 'hsl(var(--text-muted))'}
          open={!!open.output}
          onToggle={() => toggle('output')}
        >
          <div className="space-y-1">
            {detail.draft && <KV label="准备说" value={detail.draft} />}
            {task.target && <KV label="目标群" value={task.target} />}
            {detail.key_points.length > 0 && <KV label="要点" value={detail.key_points.join('；')} />}
            {detail.feeling && <KV label="感受" value={detail.feeling} />}
            {detail.workspace && <KV label="工作区" value={<span className="font-mono">{detail.workspace}</span>} />}
            {!detail.draft && !task.source_group && detail.key_points.length === 0 && (
              <p className="type-meta">这条任务不需要对外回传，结果只留在心灵记录里。</p>
            )}
          </div>
        </Stage>
      </div>

      {task.status === 'queued' && (
        <p className="type-meta flex items-center gap-1.5">
          <Play className="h-3.5 w-3.5" aria-hidden="true" />排队中，worker 空闲后自动开始。
        </p>
      )}
      {task.status === 'running' && (
        <p className="type-meta flex items-center gap-1.5">
          <Sparkles className="h-3.5 w-3.5" aria-hidden="true" />正在执行，列表每 5 秒刷新；步骤会按顺序出现在上面。
        </p>
      )}
      {!task.result && !detail.verdict?.verdict && task.status !== 'queued' && task.status !== 'running' && (
        <p className="type-meta flex items-center gap-1.5">
          <Target className="h-3.5 w-3.5" aria-hidden="true" />没有留下结果卡，可以续跑补齐。
        </p>
      )}
      {detail.draft && (
        <p className="type-meta flex items-center gap-1.5">
          <Send className="h-3.5 w-3.5" aria-hidden="true" />回传内容由聊天侧在任务结束后发出。
        </p>
      )}
    </div>
  )
}
