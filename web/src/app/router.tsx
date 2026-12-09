import { createBrowserRouter, useLocation } from 'react-router'

import { Layout } from '@/app/Layout'
import { NotFound, RouteError } from '@/app/RouteError'
import { routeLoaders } from '@/app/routes'

// CatchAll 渲染未匹配路径的空状态
function CatchAll() {
  return <NotFound path={useLocation().pathname} />
}

// router 定义全部页面，页面代码按路由拆分加载，与导航预取共用 routeLoaders
export const router = createBrowserRouter([
  {
    path: '/login',
    lazy: routeLoaders['/login'],
    errorElement: <RouteError />,
  },
  {
    element: <Layout />,
    errorElement: <RouteError />,
    children: [
      {
        errorElement: <RouteError />,
        children: [
          { index: true, lazy: routeLoaders['/'] },
          { path: 'accounts', lazy: routeLoaders['/accounts'] },
          { path: 'connect', lazy: routeLoaders['/connect'] },
          {
            path: 'models',
            lazy: routeLoaders['/models-layout'],
            children: [
              { index: true, lazy: routeLoaders['/models'] },
              { path: 'mapping', lazy: routeLoaders['/models/mapping'] },
            ],
          },
          {
            path: 'requests',
            lazy: routeLoaders['/requests-layout'],
            children: [
              { index: true, lazy: routeLoaders['/requests'] },
              { path: 'usage', lazy: routeLoaders['/requests/usage'] },
              { path: 'logs', lazy: routeLoaders['/requests/logs'] },
            ],
          },
          { path: 'settings/:section?', lazy: routeLoaders['/settings'] },
          { path: '*', Component: CatchAll },
        ],
      },
    ],
  },
])
