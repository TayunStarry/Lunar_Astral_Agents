import { createContext, useContext, useEffect, useId, useRef, type CSSProperties, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { hasActiveTextSelection } from '../../lib/selection'

// 对话框标题 id 上下文：Dialog 生成 id 并作为 aria-labelledby，DialogTitle 自动套用。
const DialogLabelContext = createContext<string | undefined>(undefined)

// 嵌套弹窗打开时的引用计数，避免内层关闭后提前解锁 body 滚动。
let openDialogCount = 0
let bodyOverflowBefore: string | null = null
// Escape 只在栈顶弹窗响应，避免一次按键关掉多层。
const dialogStack: symbol[] = []

interface DialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  children: ReactNode
  /** 内容容器的宽度/布局类，默认 max-w-lg */
  contentClassName?: string
  /** 遮罩层的配色类，默认半透明黑 + 模糊 */
  overlayClassName?: string
  /** 遮罩层自定义样式，和 overlayClassName 配合使用 */
  overlayStyle?: CSSProperties
  /** 内容区是否由 Dialog 统一限高滚动；自带内部滚动的弹窗可关掉 */
  scrollable?: boolean
  /** 点击遮罩空白处是否关闭，默认 true */
  dismissOnBackdrop?: boolean
  /** 标题元素 id；自绘标题（非 DialogTitle）时显式传入，便于 aria-labelledby 指向它 */
  labelledBy?: string
}

// 可聚焦元素选择器，用于开场聚焦与 Tab 循环。
const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), textarea:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])'

export function Dialog({
  open,
  onOpenChange,
  children,
  contentClassName = 'max-w-lg',
  overlayClassName = 'bg-black/50 backdrop-blur-sm animate-fade-in',
  overlayStyle,
  scrollable = true,
  dismissOnBackdrop = true,
  labelledBy,
}: DialogProps) {
  // 只有 pointerdown 的起点落在遮罩本身上才记为“点了遮罩”；
  // pointerup 还要落在遮罩上且没有拖选文本，才真正关闭。
  const downOnBackdrop = useRef(false)
  const contentRef = useRef<HTMLDivElement | null>(null)
  const previousFocusRef = useRef<HTMLElement | null>(null)
  const dialogIdRef = useRef(Symbol('dialog'))
  const autoTitleId = useId()
  const titleId = labelledBy ?? autoTitleId

  // 回调用 ref 保存最新引用：调用方普遍传内联箭头函数，若放进 effect 依赖，
  // 每次输入框变更导致的父组件重渲染都会让 effect 重跑（抢焦点、滚动回顶部）。
  const onOpenChangeRef = useRef(onOpenChange)
  useEffect(() => {
    onOpenChangeRef.current = onOpenChange
  }, [onOpenChange])

  useEffect(() => {
    if (!open) return
    const id = dialogIdRef.current
    previousFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null

    // body 锁按引用计数管理，嵌套弹窗时只有最外层关闭才恢复滚动。
    if (openDialogCount === 0) bodyOverflowBefore = document.body.style.overflow
    openDialogCount++
    document.body.style.overflow = 'hidden'
    dialogStack.push(id)

    // 开场聚焦：优先 autoFocus，其次第一个可聚焦元素，最后聚焦容器本身。
    const raf = requestAnimationFrame(() => {
      const node = contentRef.current
      if (!node) return
      // 没有自绘标题 id 对应元素时移除引用，避免 aria-labelledby 指向不存在的节点
      if (!node.querySelector(`#${CSS.escape(titleId)}`)) node.removeAttribute('aria-labelledby')
      const target =
        node.querySelector<HTMLElement>('[autofocus]') ??
        node.querySelector<HTMLElement>(FOCUSABLE_SELECTOR)
      if (target) target.focus()
      else {
        node.tabIndex = -1
        node.focus()
      }
    })

    function handleKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        // 只让栈顶弹窗响应 Escape
        if (dialogStack[dialogStack.length - 1] !== id) return
        e.stopPropagation()
        onOpenChangeRef.current(false)
        return
      }
      if (e.key !== 'Tab') return
      const node = contentRef.current
      if (!node) return
      const items = Array.from(node.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
        (el) => el.offsetParent !== null || el === node,
      )
      if (items.length === 0) {
        e.preventDefault()
        node.focus()
        return
      }
      const first = items[0]
      const last = items[items.length - 1]
      const active = document.activeElement as HTMLElement | null
      if (!active || !node.contains(active)) {
        e.preventDefault()
        first.focus()
        return
      }
      if (e.shiftKey && active === first) {
        e.preventDefault()
        last.focus()
      } else if (!e.shiftKey && active === last) {
        e.preventDefault()
        first.focus()
      }
    }

    document.addEventListener('keydown', handleKeyDown)
    return () => {
      cancelAnimationFrame(raf)
      document.removeEventListener('keydown', handleKeyDown)
      const idx = dialogStack.lastIndexOf(id)
      if (idx >= 0) dialogStack.splice(idx, 1)
      openDialogCount--
      if (openDialogCount <= 0) {
        openDialogCount = 0
        document.body.style.overflow = bodyOverflowBefore ?? ''
        bodyOverflowBefore = null
      }
      // 关闭后把焦点还给触发元素
      previousFocusRef.current?.focus?.()
    }
  }, [open])

  if (!open) return null

  const handleBackdropPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    downOnBackdrop.current = false
    if (!dismissOnBackdrop) return
    if (e.button !== 0) return
    if (e.target !== e.currentTarget) return
    downOnBackdrop.current = true
  }

  const handleBackdropPointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!downOnBackdrop.current) return
    downOnBackdrop.current = false
    if (!dismissOnBackdrop) return
    if (e.target !== e.currentTarget) return
    if (hasActiveTextSelection()) return
    onOpenChange(false)
  }

  const handleBackdropPointerCancel = () => {
    downOnBackdrop.current = false
  }

  // 任意按下都先清掉上一次的遮罩起点，避免上一次没在遮罩上抬起时留下脏状态
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center p-4"
      onPointerDownCapture={() => { downOnBackdrop.current = false }}
    >
      {/* overlay：只负责接收遮罩上的按下/抬起，内容区是它的兄弟节点 */}
      <div
        className={`fixed inset-0 ${overlayClassName}`}
        style={overlayStyle}
        aria-hidden="true"
        onPointerDown={handleBackdropPointerDown}
        onPointerUp={handleBackdropPointerUp}
        onPointerCancel={handleBackdropPointerCancel}
      />
      {/* content */}
      <div
        ref={contentRef}
        className={`relative z-50 w-full ${contentClassName} ${scrollable ? 'max-h-[90vh] overflow-y-auto animate-fade-scale' : ''}`}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
      >
        <DialogLabelContext.Provider value={titleId}>{children}</DialogLabelContext.Provider>
      </div>
    </div>
  )
}

export function DialogContent({ className = '', children, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={`card p-0 ${className}`} {...props}>
      {children}
    </div>
  )
}

export function DialogHeader({ className = '', ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className={`px-5 py-4 border-b border-[hsl(var(--border)/0.5)] ${className}`} {...props} />
}

export function DialogTitle({ className = '', id, ...props }: React.HTMLAttributes<HTMLHeadingElement>) {
  const contextId = useContext(DialogLabelContext)
  return <h2 id={id ?? contextId} className={`text-base font-semibold ${className}`} {...props} />
}

export function DialogClose({ onClick, ...props }: React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      className="btn btn-ghost btn-sm"
      aria-label="关闭"
      {...props}
      onClick={onClick}
    >
      <X className="h-4 w-4" />
    </button>
  )
}
