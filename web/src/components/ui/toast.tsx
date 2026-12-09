import { CircleAlert, CircleCheck, X } from 'lucide-react'
import { Toast as Primitive } from 'radix-ui'
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'

// ToastItem 是一条轻提示，description 是标题下的补充说明，action 用于撤销等后续操作，onCommit 在未触发 action 而关闭或到期时调用，open 为假时正在播放退场动画
interface ToastItem {
  id: number
  title: string
  description?: string
  tone: 'success' | 'error'
  action?: { label: string; onClick: () => void }
  onCommit?: () => void
  open: boolean
}

// toastDuration 是普通提示自动消失的时长，错误提示驻留 8 秒，coyoteTime 是移出悬停后的最短宽限，悬停或展开详情时暂停
const toastDuration = 5000
const errorToastDuration = 8000
const coyoteTime = 1500

// exitDuration 是退场动画 toast-out 的时长
const exitDuration = 150

// visibleToasts 是同时显示的提示条数，超出时先移除最早的不带操作的提示，带操作的提示保留到自动消失
const visibleToasts = 3

let items: ToastItem[] = []
let nextId = 1
const listeners = new Set<() => void>()

// emit 通知订阅者提示列表已变化
function emit() {
  for (const listener of listeners) listener()
}

// toast 显示一条提示，自动消失由单条卡片的计时器管理，悬停或展开详情时暂停
export function toast(item: Omit<ToastItem, 'id' | 'open'>) {
  const id = nextId++
  let excess = items.filter((current) => current.open).length + 1 - visibleToasts
  items = [
    ...items.filter((current) => !current.open || current.action !== undefined || excess-- <= 0),
    { ...item, id, open: true },
  ]
  emit()
}

// dismiss 关闭指定提示，退场动画结束后移除
function dismiss(id: number) {
  if (!items.some((item) => item.id === id && item.open)) return
  items = items.map((item) => (item.id === id ? { ...item, open: false } : item))
  emit()
  window.setTimeout(() => {
    items = items.filter((item) => item.id !== id)
    emit()
  }, exitDuration)
}

// subscribe 订阅提示列表变化
function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

// ToastCard 渲染单条轻提示：默认限高为一两行结论，超长标题或原因可就地展开详情，悬停或展开时暂停自动消失
function ToastCard({
  item,
  closeLabel,
  detailsLabel,
  collapseLabel,
}: {
  item: ToastItem
  closeLabel: string
  detailsLabel: string
  collapseLabel: string
}) {
  const [expanded, setExpanded] = useState(false)
  const [hovered, setHovered] = useState(false)
  const [overflow, setOverflow] = useState(false)
  const titleRef = useRef<HTMLDivElement>(null)
  const descRef = useRef<HTMLDivElement>(null)
  const totalDuration = item.tone === 'error' ? errorToastDuration : toastDuration
  const remainingRef = useRef(totalDuration)
  const settledRef = useRef(false)
  const commitRef = useRef(item.onCommit)
  useEffect(() => {
    commitRef.current = item.onCommit
  }, [item.onCommit])

  const settleCommit = () => {
    if (settledRef.current) return
    settledRef.current = true
    commitRef.current?.()
  }

  useEffect(() => {
    if (expanded) return
    const check = () => {
      const t = titleRef.current
      const d = descRef.current
      const tOver = t !== null && t.scrollHeight > t.clientHeight + 1
      const dOver = d !== null && d.scrollHeight > d.clientHeight + 1
      setOverflow(tOver || dOver || Boolean(item.description))
    }
    check()
  }, [expanded, item.title, item.description])

  useEffect(() => {
    if (!item.open || hovered || expanded) return
    const duration = remainingRef.current
    const started = Date.now()
    const timer = window.setTimeout(() => {
      settleCommit()
      dismiss(item.id)
    }, duration)
    return () => {
      window.clearTimeout(timer)
      remainingRef.current = Math.max(0, duration - (Date.now() - started))
    }
  }, [item.id, item.open, hovered, expanded])

  return (
    <Primitive.Root
      open={item.open}
      onOpenChange={(open) => {
        if (!open) {
          settleCommit()
          dismiss(item.id)
        }
      }}
      onPointerEnter={() => {
        setHovered(true)
      }}
      onPointerLeave={() => {
        remainingRef.current = Math.max(coyoteTime, remainingRef.current)
        setHovered(false)
      }}
      className="flex w-full items-start gap-2 rounded-md border border-card-border bg-surface px-3 py-2 shadow-popover data-[state=closed]:animate-toast-out data-[state=open]:animate-toast-in"
    >
      {item.tone === 'success' ? (
        <CircleCheck aria-hidden size={16} className="mt-px shrink-0 text-primary" />
      ) : (
        <CircleAlert aria-hidden size={16} className="mt-px shrink-0 text-error-text" />
      )}
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <Primitive.Title
          ref={titleRef}
          className={
            'text-sm font-medium break-words ' +
            (expanded
              ? item.description
                ? 'select-text'
                : 'max-h-[200px] overflow-y-auto wrap-anywhere select-text'
              : 'line-clamp-2')
          }
        >
          {item.title}
        </Primitive.Title>
        {item.description && !expanded && (
          <Primitive.Description
            ref={descRef}
            className="line-clamp-1 text-xs wrap-anywhere text-foreground-muted"
          >
            {item.description}
          </Primitive.Description>
        )}
        {expanded && item.description && (
          <div className="max-h-[200px] overflow-y-auto rounded-sm bg-muted px-2 py-2 text-xs wrap-anywhere whitespace-pre-wrap text-foreground-muted select-text">
            {item.description}
          </div>
        )}
        {overflow && (
          <button
            type="button"
            aria-expanded={expanded}
            onClick={() => {
              setExpanded((current) => !current)
            }}
            className="self-start text-xs font-medium text-primary hover:text-primary-hover"
          >
            {expanded ? collapseLabel : detailsLabel}
          </button>
        )}
      </div>
      {item.action && (
        <Primitive.Action
          altText={item.action.label}
          onClick={() => {
            settledRef.current = true
            item.action?.onClick()
          }}
          className="shrink-0 rounded-sm px-2 text-sm font-semibold text-primary hover:text-primary-hover"
        >
          {item.action.label}
        </Primitive.Action>
      )}
      <Primitive.Close
        aria-label={closeLabel}
        className="flex size-6 shrink-0 items-center justify-center rounded-sm text-foreground-muted hover:bg-hover"
      >
        <X size={16} aria-hidden />
      </Primitive.Close>
    </Primitive.Root>
  )
}

// Toaster 在页面右下角渲染提示，窄屏时铺满底部；计时由各 ToastCard 自己管理，Radix 只负责渲染、读屏与滑动关闭
export function Toaster({
  closeLabel,
  detailsLabel = 'Details',
  collapseLabel = 'Collapse',
}: {
  closeLabel: string
  detailsLabel?: string
  collapseLabel?: string
}) {
  const current = useSyncExternalStore(subscribe, () => items)
  return (
    <Primitive.Provider duration={Infinity} swipeDirection="right">
      {current.map((item) => (
        <ToastCard
          key={item.id}
          item={item}
          closeLabel={closeLabel}
          detailsLabel={detailsLabel}
          collapseLabel={collapseLabel}
        />
      ))}
      <Primitive.Viewport className="fixed inset-x-4 bottom-4 z-toast flex flex-col gap-2 outline-none sm:right-6 sm:bottom-6 sm:left-auto sm:w-toast" />
    </Primitive.Provider>
  )
}
