import type { LucideIcon } from 'lucide-react'
import type { ReactNode } from 'react'

// 分域强调色：每页只用一种，颜色来自 index.css 的 --scene-* token
export type Accent = 'chat' | 'work' | 'psyche' | 'none'

const ACCENT_CLASS: Record<Accent, { text: string; soft: string }> = {
  chat: { text: 'scene-chat', soft: 'scene-chat-soft' },
  work: { text: 'scene-work', soft: 'scene-work-soft' },
  psyche: { text: 'scene-psyche', soft: 'scene-psyche-soft' },
  none: { text: '', soft: 'inset' },
}

// 页面头部：标题、副标题、右侧操作，替代各页面手写的标题区
export function PageHeader({
  icon: Icon,
  title,
  description,
  accent = 'chat',
  actions,
}: {
  icon?: LucideIcon
  title: string
  description?: string
  accent?: Accent
  actions?: ReactNode
}) {
  const a = ACCENT_CLASS[accent]
  return (
    <header className="flex flex-wrap items-start justify-between gap-4">
      <div className="flex items-start gap-3 min-w-0">
        {Icon && (
          <div className={`h-10 w-10 rounded-xl flex items-center justify-center shrink-0 ${a.soft}`}>
            <Icon className={`h-5 w-5 ${a.text}`} aria-hidden="true" />
          </div>
        )}
        <div className="min-w-0">
          <h1 className="type-title">{title}</h1>
          {description && <p className="type-subtitle mt-1 max-w-2xl">{description}</p>}
        </div>
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </header>
  )
}

// 页面区块：细描边、无阴影；卡内分组请用 .inset，不要继续嵌套卡片
export function Section({
  title,
  description,
  icon: Icon,
  accent = 'none',
  actions,
  children,
  className = '',
  bodyClassName = 'p-4',
}: {
  title?: string
  description?: string
  icon?: LucideIcon
  accent?: Accent
  actions?: ReactNode
  children: ReactNode
  className?: string
  bodyClassName?: string
}) {
  const a = ACCENT_CLASS[accent]
  return (
    <section className={`panel ${className}`}>
      {title && (
        <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 border-b border-border/60">
          <div className="min-w-0">
            <h2 className="type-section flex items-center gap-2">
              {Icon && <Icon className={`h-4 w-4 ${a.text}`} aria-hidden="true" />}
              {title}
            </h2>
            {description && <p className="type-meta mt-0.5">{description}</p>}
          </div>
          {actions && <div className="flex items-center gap-2">{actions}</div>}
        </div>
      )}
      <div className={bodyClassName}>{children}</div>
    </section>
  )
}

// 状态带：一行紧凑指标，替代四张等权卡片
export function StatStrip({ children }: { children: ReactNode }) {
  return (
    <div
      className="panel grid grid-cols-2 lg:grid-cols-4 gap-px overflow-hidden"
      style={{ background: 'hsl(var(--border) / 0.6)' }}
    >
      {children}
    </div>
  )
}

export function StatItem({
  label,
  value,
  icon: Icon,
  accent = 'none',
  hint,
}: {
  label: string
  value: ReactNode
  icon?: LucideIcon
  accent?: Accent
  hint?: ReactNode
}) {
  const a = ACCENT_CLASS[accent]
  return (
    <div className="bg-card flex flex-col justify-between gap-3 px-4 py-3 min-h-[84px]">
      <div className="flex items-center justify-between gap-2">
        <span className="type-label">{label}</span>
        {Icon && <Icon className={`h-4 w-4 ${a.text || 'text-muted-foreground'}`} aria-hidden="true" />}
      </div>
      <div>
        <p className="text-lg font-semibold tracking-tight tabular-nums" style={{ color: 'hsl(var(--text-primary))' }}>
          {value}
        </p>
        {hint && <div className="type-meta mt-0.5">{hint}</div>}
      </div>
    </div>
  )
}

// 空状态：图标 + 一句行动指引，而不是干巴巴的“暂无数据”
export function EmptyState({
  icon: Icon,
  title,
  description,
  action,
}: {
  icon?: LucideIcon
  title: string
  description?: string
  action?: ReactNode
}) {
  return (
    <div className="flex flex-col items-center justify-center px-6 py-12 text-center">
      {Icon && (
        <div className="mb-3 flex h-12 w-12 items-center justify-center rounded-full inset">
          <Icon className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
        </div>
      )}
      <p className="type-section">{title}</p>
      {description && <p className="type-meta mt-1 max-w-sm">{description}</p>}
      {action && <div className="mt-4">{action}</div>}
    </div>
  )
}

// 分段控件：容器内切换，替代一排独立 pill
export function Segmented<T extends string>({
  items,
  value,
  onChange,
  ariaLabel,
}: {
  items: Array<{ key: T; label: string; count?: number }>
  value: T
  onChange: (key: T) => void
  ariaLabel?: string
}) {
  return (
    <div className="segmented" role="group" aria-label={ariaLabel}>
      {items.map(item => (
        <button
          key={item.key}
          type="button"
          data-active={value === item.key}
          onClick={() => onChange(item.key)}
          aria-pressed={value === item.key}
        >
          {item.label}
          {item.count !== undefined && <span className="ml-1 opacity-60 tabular-nums">{item.count}</span>}
        </button>
      ))}
    </div>
  )
}
