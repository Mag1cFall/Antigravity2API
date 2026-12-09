import { useLayoutEffect, useRef } from 'react'
import { twMerge } from 'tailwind-merge'

// Rect 是指示块缓存的单个导航或标签项几何位置，在 ResizeObserver 布局后采集，避免切换瞬间强制同步回流
interface Rect {
  left: number
  top: number
  width: number
  height: number
}

// Indicator 是分段控件、标签页与导航中滑到选中项下方的背景块，放在定位的列表内，active 是选中项的选择器；挂载与尺寸变化时在 ResizeObserver 回调内缓存各项位置，状态切换直接按缓存定位
export function Indicator({ active, className }: { active: string; className?: string }) {
  const ref = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    const indicator = ref.current
    const list = indicator?.parentElement
    if (!indicator || !list) return undefined
    let placed = false
    let frame = 0
    const rects = new WeakMap<HTMLElement, Rect>()
    const apply = (rect: Rect) => {
      indicator.style.transition = placed ? '' : 'none'
      indicator.style.opacity = '1'
      const width = String(rect.width) + 'px'
      const height = String(rect.height) + 'px'
      if (indicator.style.width !== width) indicator.style.width = width
      if (indicator.style.height !== height) indicator.style.height = height
      indicator.style.transform = `translate(${String(rect.left)}px, ${String(rect.top)}px)`
      placed = true
    }
    const read = (item: HTMLElement): Rect => {
      const rect = {
        left: item.offsetLeft,
        top: item.offsetTop,
        width: item.offsetWidth,
        height: item.offsetHeight,
      }
      rects.set(item, rect)
      return rect
    }
    const snapshotAndPlace = () => {
      frame = 0
      for (const item of list.querySelectorAll<HTMLElement>('a, button')) read(item)
      const item = list.querySelector<HTMLElement>(active)
      if (!item) {
        indicator.style.opacity = '0'
        placed = false
        return
      }
      apply(rects.get(item) ?? read(item))
    }
    const placeFromCache = () => {
      const item = list.querySelector<HTMLElement>(active)
      if (!item) {
        indicator.style.opacity = '0'
        placed = false
        return
      }
      const cached = rects.get(item)
      if (cached) {
        apply(cached)
        return
      }
      if (!frame) frame = window.requestAnimationFrame(snapshotAndPlace)
    }
    const resize = new ResizeObserver(snapshotAndPlace)
    resize.observe(list)
    for (const child of list.children) if (child !== indicator) resize.observe(child)
    const mutation = new MutationObserver(placeFromCache)
    mutation.observe(list, {
      subtree: true,
      attributes: true,
      attributeFilter: ['data-state', 'aria-current'],
    })
    return () => {
      if (frame) window.cancelAnimationFrame(frame)
      resize.disconnect()
      mutation.disconnect()
    }
  }, [active])
  return (
    <span
      ref={ref}
      aria-hidden
      className={twMerge(
        'pointer-events-none absolute top-0 left-0 opacity-0 transition-[transform,width,height,opacity] duration-200 ease-out',
        className,
      )}
    />
  )
}
