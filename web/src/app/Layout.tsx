import { type ReactNode, type RefObject, useLayoutEffect, useRef } from 'react'
import { Navigate, Outlet, useLocation } from 'react-router'

import { useAdminEvents, useConnection } from '@/app/events'
import { Header } from '@/app/Header'
import { ListenNotice } from '@/app/ListenNotice'
import { useRememberLocation } from '@/app/remember'
import { Loading } from '@/components/ui/states'
import { useSession } from '@/features/service/queries'
import { useMessages } from '@/lib/i18n'

// PageBody 包裹页面主体并同步底部留白：内容在当前视口放得下时不因 pb-8 产生空滚，超出视口时保留 pb-8
function PageBody({
  mainRef,
  children,
}: {
  mainRef: RefObject<HTMLElement | null>
  children: ReactNode
}) {
  const contentRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const main = mainRef.current
    const content = contentRef.current
    if (!main || !content) return
    const sync = () => {
      if (content.style.paddingBottom) content.style.paddingBottom = ''
      const overflow = main.scrollHeight - main.clientHeight
      if (overflow <= 0) return
      const pad = Number.parseFloat(getComputedStyle(content).paddingBottom) || 0
      if (pad <= 0 || overflow > pad + 1) return
      const savedScrollTop = main.scrollTop
      content.style.paddingBottom = '0px'
      if (main.scrollHeight > main.clientHeight) {
        content.style.paddingBottom = ''
        main.scrollTop = savedScrollTop
      }
    }
    const resize = new ResizeObserver(sync)
    const observe = () => {
      resize.disconnect()
      resize.observe(main)
      resize.observe(content)
      for (const child of content.children) resize.observe(child)
    }
    observe()
    const mutate = new MutationObserver(() => {
      observe()
    })
    mutate.observe(content, { childList: true })
    return () => {
      mutate.disconnect()
      resize.disconnect()
    }
  }, [mainRef])
  return (
    <div
      ref={contentRef}
      className="mx-auto flex w-full max-w-page flex-1 animate-fade-in flex-col gap-4 px-6 pt-2 pb-8 will-change-[opacity] max-sm:px-4"
    >
      {children}
    </div>
  )
}

// Layout 是登录后的外壳：顶栏与居中的页面内容，内容区单独滚动并至少占满可视高度
export function Layout() {
  const m = useMessages('app')
  const location = useLocation()
  const session = useSession()
  const mainRef = useRef<HTMLElement>(null)
  const authenticated = session.data?.authenticated === true
  useAdminEvents(authenticated)
  useRememberLocation()
  const connection = useConnection()
  if (session.isPending) return <Loading label={m.loading} />
  if (session.data && !authenticated) {
    return (
      <Navigate
        to={'/login?next=' + encodeURIComponent(location.pathname + location.search)}
        replace
      />
    )
  }
  return (
    <div className="flex h-dvh flex-col overflow-hidden safe-x">
      <a
        href="#main"
        className="sr-only z-toast rounded-md bg-surface text-sm font-medium shadow-popover focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:px-4 focus:py-2"
      >
        {m.skipToContent}
      </a>
      <Header />
      <main
        ref={mainRef}
        id="main"
        tabIndex={-1}
        className="relative flex min-h-0 flex-1 [scrollbar-gutter:stable_both-edges] flex-col overflow-y-auto focus:outline-none"
      >
        <ListenNotice />
        {connection === 'closed' && (
          <p
            role="status"
            className="sticky top-0 z-sticky bg-warning-soft px-6 py-2 text-center text-sm text-warning-text"
          >
            {m.eventsDisconnected}
          </p>
        )}
        <PageBody key={location.pathname.split('/')[1] ?? ''} mainRef={mainRef}>
          <Outlet />
        </PageBody>
      </main>
    </div>
  )
}
