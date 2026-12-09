import './index.css'

import { QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from 'react-router'

import { DesktopContextMenu } from '@/app/DesktopContextMenu'
import { logsKey, runningKey } from '@/app/events'
import { router } from '@/app/router'
import { syncQueries } from '@/app/sync'
import { Toaster } from '@/components/ui/toast'
import { TooltipProvider } from '@/components/ui/tooltip'
import { loginCompletedKey, loginFailuresKey } from '@/features/accounts/queries'
import { sessionKey, sessionQueryOptions, statusQueryOptions } from '@/features/service/queries'
import { ApiError } from '@/lib/api'
import { isDesktop } from '@/lib/desktop'
import { I18nProvider, useMessages } from '@/lib/i18n'
import { applyTheme, initialTheme, watchSystemTheme } from '@/lib/theme'

applyTheme(initialTheme())
watchSystemTheme()

// queryClient 管理全部服务端数据，401 时重新读取会话并转到登录页
const queryClient: QueryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (error, query) => {
      if (error instanceof ApiError && error.status === 401 && query.queryKey[0] !== 'session') {
        void queryClient.invalidateQueries({ queryKey: sessionKey })
      }
    },
  }),
  defaultOptions: {
    queries: {
      retry: (count, error) => !(error instanceof ApiError && error.status < 500) && count < 2,
      refetchOnWindowFocus: false,
    },
  },
})
queryClient.setQueryDefaults(logsKey, { structuralSharing: false, gcTime: Infinity })
queryClient.setQueryDefaults(runningKey, { gcTime: Infinity })
queryClient.setQueryDefaults(['login'], { gcTime: Infinity })
queryClient.setQueryDefaults(loginFailuresKey, { gcTime: Infinity })
queryClient.setQueryDefaults(loginCompletedKey, { gcTime: Infinity })

syncQueries(queryClient)

// AppToaster 以当前语言渲染提示
function AppToaster() {
  const app = useMessages('app')
  return (
    <Toaster closeLabel={app.dismiss} detailsLabel={app.details} collapseLabel={app.collapse} />
  )
}

void queryClient.query(sessionQueryOptions).catch(() => undefined)
void queryClient.query(statusQueryOptions).catch(() => undefined)

const root = document.getElementById('root')
if (root) {
  createRoot(root).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <TooltipProvider>
            <RouterProvider router={router} />
            <AppToaster />
            {isDesktop && <DesktopContextMenu />}
          </TooltipProvider>
        </I18nProvider>
      </QueryClientProvider>
    </StrictMode>,
  )
}
