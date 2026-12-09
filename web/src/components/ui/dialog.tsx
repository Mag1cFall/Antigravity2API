import { cva } from 'class-variance-authority'
import { X } from 'lucide-react'
import { Slot } from 'radix-ui'
import {
  createContext,
  type MouseEvent,
  type ReactNode,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'

import { Tooltip } from '@/components/ui/tooltip'

interface DialogContextValue {
  open: boolean
  setOpen: (next: boolean) => void
}

const DialogContext = createContext<DialogContextValue | null>(null)

interface StackEntry {
  token: symbol
  getElement: () => HTMLElement | null
}

// openDialogStack 维护当前打开的弹层顺序，确保 Escape、点击遮罩、滚动锁与快捷键只作用于最顶层弹层
const openDialogStack: StackEntry[] = []

// topModalElement 返回当前最顶层打开的弹层元素，没有打开的弹层时返回 null
export function topModalElement(): HTMLElement | null {
  return openDialogStack[openDialogStack.length - 1]?.getElement() ?? null
}

// modalExitMs 与 index.css 中 fade-out / pop-out / sheet-out 的 150ms 退场时长一致
const modalExitMs = 150

// focusableSelector 匹配弹层内可经 Tab 聚焦的交互控件
const focusableSelector =
  'input:not([disabled]):not([type="hidden"]), textarea:not([disabled]), select:not([disabled]), button:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])'

// popperSelector 匹配挂载在 Portal 中的交互式 Select / Dropdown 浮层（不匹配 Tooltip，避免聚焦关闭按钮弹出提示时误吞 Esc）
const popperSelector = '[data-radix-select-viewport], [role="listbox"], [role="menu"]'

// canScrollInDirection 判断 target 到 boundary 之间是否存在沿 delta 方向仍可继续滚动的容器
function canScrollInDirection(
  target: Element | null,
  boundary: Element,
  deltaY: number,
  deltaX: number,
) {
  let node = target
  while (node && node !== boundary.parentElement) {
    if (node instanceof HTMLElement) {
      const style = getComputedStyle(node)
      if (deltaY !== 0 && (style.overflowY === 'auto' || style.overflowY === 'scroll')) {
        const maxY = node.scrollHeight - node.clientHeight
        if (maxY > 0) {
          if (deltaY < 0 && node.scrollTop > 0) return true
          if (deltaY > 0 && node.scrollTop < maxY - 1) return true
        }
      }
      if (deltaX !== 0 && (style.overflowX === 'auto' || style.overflowX === 'scroll')) {
        const maxX = node.scrollWidth - node.clientWidth
        if (maxX > 0) {
          if (deltaX < 0 && node.scrollLeft > 0) return true
          if (deltaX > 0 && node.scrollLeft < maxX - 1) return true
        }
      }
    }
    if (node === boundary) break
    node = node.parentElement
  }
  return false
}

// blockBackgroundWheel 拦截顶层弹层外部及无法继续滚动区域的滚轮事件，不修改 body/main 样式以避免全页重算
function blockBackgroundWheel(event: WheelEvent) {
  const top = openDialogStack[openDialogStack.length - 1]?.getElement()
  if (!top) return
  const target = event.target instanceof Element ? event.target : null
  const popper = target?.closest(popperSelector)
  if (popper) {
    if (!canScrollInDirection(target, popper, event.deltaY, event.deltaX)) event.preventDefault()
    return
  }
  if (!target || !top.contains(target)) {
    event.preventDefault()
    return
  }
  if (!canScrollInDirection(target, top, event.deltaY, event.deltaX)) {
    event.preventDefault()
  }
}

// blockBackgroundTouch 拦截顶层弹层外部的触摸滚动
function blockBackgroundTouch(event: TouchEvent) {
  const top = openDialogStack[openDialogStack.length - 1]?.getElement()
  if (!top) return
  const target = event.target instanceof Element ? event.target : null
  if (target?.closest(popperSelector)) return
  if (!target || !top.contains(target)) {
    event.preventDefault()
  }
}

// hiddenRootCount 统计当前打开的模态层数量，用于同步 #root 的 aria-hidden 与背景滚轮锁
let hiddenRootCount = 0

// retainModalRoot 递增模态计数，在首个模态层打开时屏蔽 #root 的读屏可见性并锁定背景滚动
function retainModalRoot() {
  hiddenRootCount += 1
  if (hiddenRootCount === 1) {
    document.getElementById('root')?.setAttribute('aria-hidden', 'true')
    document.addEventListener('wheel', blockBackgroundWheel, { passive: false, capture: true })
    document.addEventListener('touchmove', blockBackgroundTouch, { passive: false, capture: true })
  }
  return () => {
    hiddenRootCount = Math.max(0, hiddenRootCount - 1)
    if (hiddenRootCount === 0) {
      document.getElementById('root')?.removeAttribute('aria-hidden')
      document.removeEventListener('wheel', blockBackgroundWheel, true)
      document.removeEventListener('touchmove', blockBackgroundTouch, true)
    }
  }
}

// trapTabKey 在 Tab 到达边界时把焦点循环在容器内，不干扰外部浮层
function trapTabKey(container: HTMLElement, event: KeyboardEvent) {
  if (event.key !== 'Tab') return
  const active = document.activeElement
  if (active instanceof HTMLElement && active.closest(popperSelector)) return
  const nodes = [...container.querySelectorAll<HTMLElement>(focusableSelector)].filter(
    (el) => el.offsetParent !== null || el === active,
  )
  if (nodes.length === 0) {
    event.preventDefault()
    container.focus({ preventScroll: true })
    return
  }
  const first = nodes[0]
  const last = nodes[nodes.length - 1]
  if (!first || !last) return
  if (event.shiftKey) {
    if (active === first || active === container || !container.contains(active)) {
      event.preventDefault()
      last.focus({ preventScroll: true })
    }
  } else if (active === last || !container.contains(active)) {
    event.preventDefault()
    first.focus({ preventScroll: true })
  }
}

// usePresence 在 open 从真变假时保留节点至退场动画结束（默认 150ms），不读取 getComputedStyle 避免同步样式重算
export function usePresence(open: boolean, durationMs = modalExitMs) {
  const [exiting, setExiting] = useState(false)
  const [prevOpen, setPrevOpen] = useState(open)
  if (open !== prevOpen) {
    setPrevOpen(open)
    setExiting(!open)
  }
  useEffect(() => {
    if (open || !exiting) return
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const timer = setTimeout(
      () => {
        setExiting(false)
      },
      reduced ? 1 : durationMs,
    )
    return () => {
      clearTimeout(timer)
    }
  }, [open, exiting, durationMs])
  return open || exiting
}

// Dialog 管理对话框与抽屉的开关状态，支持受控与非受控用法
export function Dialog({
  open: controlledOpen,
  defaultOpen = false,
  onOpenChange,
  children,
}: {
  open?: boolean
  defaultOpen?: boolean
  onOpenChange?: (open: boolean) => void
  children: ReactNode
}) {
  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen)
  const open = controlledOpen ?? uncontrolledOpen
  const setOpen = (next: boolean) => {
    if (controlledOpen === undefined) setUncontrolledOpen(next)
    onOpenChange?.(next)
  }
  return <DialogContext value={{ open, setOpen }}>{children}</DialogContext>
}

// DialogTrigger 点击后打开所属对话框
export function DialogTrigger({
  asChild = false,
  children,
}: {
  asChild?: boolean
  children: ReactNode
}) {
  const ctx = useContext(DialogContext)
  const onClick = (event: MouseEvent<HTMLElement>) => {
    if (!event.defaultPrevented) ctx?.setOpen(true)
  }
  if (asChild) {
    return <Slot.Root onClick={onClick}>{children}</Slot.Root>
  }
  return (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  )
}

// contentVariants 区分居中对话框与右侧详情面板，居中对话框有普通、加宽与详情三种宽度
const contentVariants = cva(
  'fixed z-modal flex flex-col bg-surface text-foreground shadow-modal will-change-[transform,opacity] contain-[layout_style] focus:outline-none data-[state=closed]:pointer-events-none',
  {
    variants: {
      layout: {
        center:
          'inset-x-4 top-1/2 mx-auto max-h-dialog -translate-y-1/2 rounded-md data-[state=closed]:animate-pop-out data-[state=open]:animate-pop-in',
        sheet:
          'inset-y-0 right-0 w-full max-w-sheet data-[state=closed]:animate-sheet-out data-[state=open]:animate-sheet-in',
      },
      width: { normal: 'max-w-dialog', wide: 'max-w-dialog-wide', detail: 'max-w-sheet' },
    },
  },
)

// DialogContent 是带遮罩、标题栏与关闭按钮的弹层，焦点锁定在弹层内；打开时焦点落在正文首个表单控件或弹层本身，避免关闭按钮抢占焦点并弹出提示；returnFocus 是没有 DialogTrigger 时关闭后接收焦点的元素；overlayClassName 仅在嵌套弹窗需要压暗下方抽屉时覆盖遮罩层级
export function DialogContent({
  title,
  description,
  layout = 'center',
  width = 'normal',
  overlayClassName,
  closeLabel,
  footer,
  returnFocus,
  children,
}: {
  title: ReactNode
  description?: ReactNode
  layout?: 'center' | 'sheet'
  width?: 'normal' | 'wide' | 'detail'
  overlayClassName?: string
  closeLabel: string
  footer?: ReactNode
  returnFocus?: HTMLElement
  children: ReactNode
}) {
  const ctx = useContext(DialogContext)
  const open = ctx?.open ?? false
  const mounted = usePresence(open, modalExitMs)
  const setOpenRef = useRef(ctx?.setOpen)
  const returnFocusRef = useRef(returnFocus)
  const titleId = useId()
  const descId = useId()
  const content = useRef<HTMLDivElement>(null)
  const body = useRef<HTMLDivElement>(null)
  const tokenRef = useRef<symbol | null>(null)

  useEffect(() => {
    setOpenRef.current = ctx?.setOpen
  }, [ctx?.setOpen])

  useEffect(() => {
    returnFocusRef.current = returnFocus
  }, [returnFocus])

  useEffect(() => {
    if (!open) return
    const token = Symbol('dialog')
    tokenRef.current = token
    openDialogStack.push({ token, getElement: () => content.current })
    const releaseRoot = retainModalRoot()
    const previousFocus =
      document.activeElement instanceof HTMLElement ? document.activeElement : null

    if (layout !== 'sheet' && width !== 'detail') {
      const target = body.current?.querySelector<HTMLElement>(
        '[autofocus], input:not([disabled]):not([type="hidden"]), textarea:not([disabled]), select:not([disabled])',
      )
      if (target) target.focus({ preventScroll: true })
      else content.current?.focus({ preventScroll: true })
    } else {
      content.current?.focus({ preventScroll: true })
    }

    const onKeyDown = (event: KeyboardEvent) => {
      if (openDialogStack[openDialogStack.length - 1]?.token !== token) return
      if (event.key === 'Escape') {
        if (event.isComposing) return
        if (document.querySelector(popperSelector)) return
        // 搜索框内有内容时首次按 Esc 只清空搜索词，不关闭弹层
        if (
          event.target instanceof HTMLInputElement &&
          event.target.type === 'search' &&
          event.target.value !== ''
        ) {
          return
        }
        event.preventDefault()
        setOpenRef.current?.(false)
        return
      }
      if (content.current) trapTabKey(content.current, event)
    }
    const onPointerDown = (event: PointerEvent) => {
      if (openDialogStack[openDialogStack.length - 1]?.token !== token) return
      if (event.button === 2 || (event.button === 0 && event.ctrlKey)) return
      const target = event.target instanceof Element ? event.target : null
      if (target && (content.current?.contains(target) || target.closest(popperSelector))) return
      event.preventDefault()
      event.stopPropagation()
      const swallow = (clickEvent: Event) => {
        clickEvent.preventDefault()
        clickEvent.stopPropagation()
      }
      const cleanup = () => {
        document.removeEventListener('click', swallow, true)
      }
      document.addEventListener('click', swallow, { capture: true, once: true })
      window.addEventListener(
        'pointerup',
        () => {
          window.setTimeout(cleanup, 0)
        },
        { capture: true, once: true },
      )
      setOpenRef.current?.(false)
    }
    document.addEventListener('keydown', onKeyDown)
    document.addEventListener('pointerdown', onPointerDown, true)

    return () => {
      document.removeEventListener('keydown', onKeyDown)
      document.removeEventListener('pointerdown', onPointerDown, true)
      const index = openDialogStack.findIndex((item) => item.token === token)
      if (index !== -1) openDialogStack.splice(index, 1)
      if (tokenRef.current === token) tokenRef.current = null
      releaseRoot()
      const restore = returnFocusRef.current ?? previousFocus
      if (restore?.isConnected) {
        restore.focus({ preventScroll: true })
      } else {
        const underlying = openDialogStack[openDialogStack.length - 1]?.getElement()
        const fallback = underlying?.querySelector<HTMLElement>('h2[id]') ?? underlying
        fallback?.focus({ preventScroll: true })
      }
    }
  }, [open, layout, width])

  if (!mounted) return null
  const state = open ? 'open' : 'closed'
  return createPortal(
    <>
      <div
        aria-hidden
        data-state={state}
        className={
          'fixed inset-0 bg-overlay will-change-[opacity] data-[state=closed]:pointer-events-none data-[state=closed]:animate-fade-out data-[state=open]:animate-fade-in ' +
          (overlayClassName ?? 'z-overlay')
        }
      />
      <div
        ref={content}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={descId}
        data-state={state}
        tabIndex={-1}
        className={contentVariants({
          layout,
          width: layout === 'center' ? width : undefined,
        })}
      >
        <header className="flex min-h-12 shrink-0 items-start gap-4 px-6 pt-4">
          <div className="min-w-0 flex-1 py-1">
            <h2
              id={titleId}
              tabIndex={-1}
              className="text-md font-semibold break-words focus:outline-none"
            >
              {title}
            </h2>
            {description ? (
              <div id={descId} className="mt-1 text-sm text-foreground-muted">
                {description}
              </div>
            ) : (
              <p id={descId} className="sr-only">
                {title}
              </p>
            )}
          </div>
          <Tooltip label={closeLabel}>
            <button
              type="button"
              aria-label={closeLabel}
              onClick={() => {
                ctx?.setOpen(false)
              }}
              className="-mr-2 flex size-control shrink-0 items-center justify-center rounded-md text-foreground-muted hover:bg-hover active:bg-nav-active pointer-coarse:size-touch"
            >
              <X size={20} aria-hidden />
            </button>
          </Tooltip>
        </header>
        <div
          ref={body}
          className="min-h-0 flex-1 [scrollbar-gutter:stable] overflow-y-auto overscroll-contain px-6 py-4"
        >
          {children}
        </div>
        {footer && (
          <footer className="flex shrink-0 flex-wrap justify-end gap-3 px-6 pt-2 pb-4">
            {footer}
          </footer>
        )}
      </div>
    </>,
    document.body,
  )
}
