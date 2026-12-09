import { useEffect } from 'react'
import { useBlocker } from 'react-router'

import { Button } from '@/components/ui/button'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { useMessages } from '@/lib/i18n'

// LeaveGuard 在表单有未保存修改时拦截离开页面的路由跳转与浏览器关闭，allow 返回真时不拦截（例如设置页分区之间切换）
export function LeaveGuard({
  dirty,
  allow,
}: {
  dirty: boolean
  allow?: (pathname: string) => boolean
}) {
  const m = useMessages('settings')
  const app = useMessages('app')
  const blocker = useBlocker(({ currentLocation, nextLocation }) => {
    if (!dirty) return false
    if (currentLocation.pathname === nextLocation.pathname) return false
    if (allow?.(nextLocation.pathname)) return false
    return true
  })

  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault()
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => {
      window.removeEventListener('beforeunload', onBeforeUnload)
    }
  }, [dirty])

  const blocked = blocker.state === 'blocked'
  return (
    <Dialog
      open={blocked}
      onOpenChange={(open) => {
        if (!open && blocked) blocker.reset()
      }}
    >
      <DialogContent
        title={m.leaveTitle}
        description={m.leaveDescription}
        closeLabel={app.closeDialog}
        footer={
          <>
            <Button
              variant="secondary"
              onClick={() => {
                if (blocked) blocker.reset()
              }}
            >
              {m.leaveStay}
            </Button>
            <Button
              variant="primary"
              onClick={() => {
                if (blocked) blocker.proceed()
              }}
            >
              {m.leaveDiscard}
            </Button>
          </>
        }
      >
        <p className="text-sm text-foreground-muted">{m.leaveHint}</p>
      </DialogContent>
    </Dialog>
  )
}
