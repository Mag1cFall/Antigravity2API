import { type ReactNode, startTransition, useEffect, useState } from 'react'

// Deferred 把首帧之外的重子树推迟到下一动画帧并以低优先级挂载，避免切页或打开抽屉首帧阻塞动画；fallback 用于保持布局高度避免位移
export function Deferred({
  delay = 1,
  fallback = null,
  children,
}: {
  delay?: number
  fallback?: ReactNode
  children: ReactNode
}) {
  const [ready, setReady] = useState(false)
  useEffect(() => {
    let cancelled = false
    let remaining = delay
    let frame = 0
    const step = () => {
      if (cancelled) return
      remaining -= 1
      if (remaining <= 0) {
        startTransition(() => {
          setReady(true)
        })
        return
      }
      frame = window.requestAnimationFrame(step)
    }
    frame = window.requestAnimationFrame(step)
    return () => {
      cancelled = true
      window.cancelAnimationFrame(frame)
    }
  }, [delay])
  return ready ? children : fallback
}
