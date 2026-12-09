import type { LucideIcon } from 'lucide-react'
import { useEffect, useRef } from 'react'
import { NavLink, useLocation } from 'react-router'

import { lastLocation } from '@/app/remember'
import { prefetchRoute } from '@/app/routes'
import { Indicator } from '@/components/ui/indicator'

// NavTab 是一个页内导航项
interface NavTab {
  to: string
  label: string
  icon: LucideIcon
  end?: boolean
}

// NavTabs 是页内子页面导航，各项等宽，当前项的深色背景滑到该项，各项回到该子页面上次的查询参数，悬停或聚焦时提前预取路由分块
export function NavTabs({ items, label }: { items: NavTab[]; label: string }) {
  const location = useLocation()
  const hoverTimer = useRef<number | undefined>(undefined)
  useEffect(
    () => () => {
      window.clearTimeout(hoverTimer.current)
    },
    [],
  )
  const schedulePrefetch = (to: string) => {
    window.clearTimeout(hoverTimer.current)
    hoverTimer.current = window.setTimeout(() => {
      prefetchRoute(to)
    }, 120)
  }
  const cancelPrefetch = () => {
    window.clearTimeout(hoverTimer.current)
  }
  return (
    <nav
      aria-label={label}
      className="relative w-fit max-w-full [scrollbar-width:none] overflow-x-auto [&::-webkit-scrollbar]:hidden"
    >
      <Indicator active="[aria-current=page]" className="rounded-md bg-foreground" />
      <ul className="grid w-fit auto-cols-fr grid-flow-col gap-1 rounded-lg bg-surface p-1 shadow-card">
        {items.map((item) => {
          const dest = lastLocation(item.to, item.end ?? false, location)
          return (
            <li key={item.to} className="flex">
              <NavLink
                to={dest}
                end={item.end ?? false}
                onPointerEnter={() => {
                  schedulePrefetch(dest)
                }}
                onPointerLeave={cancelPrefetch}
                onFocus={() => {
                  prefetchRoute(dest)
                }}
                className="relative flex h-control-sm w-full items-center justify-center gap-2 rounded-md px-4 text-sm whitespace-nowrap text-foreground-muted transition-colors duration-200 ease-out hover:text-foreground not-aria-[current=page]:hover:bg-muted aria-[current=page]:text-surface pointer-coarse:h-touch"
              >
                <item.icon size={16} aria-hidden />
                {item.label}
              </NavLink>
            </li>
          )
        })}
      </ul>
    </nav>
  )
}
