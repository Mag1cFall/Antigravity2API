import type { ComponentType } from 'react'

// LazyRoute 是 react-router 路由与导航预取共用的页面懒加载函数
export type LazyRoute = () => Promise<{ Component: ComponentType }>

// routeLoaders 是全部按路由拆分的页面加载表，router 与导航悬停/聚焦预取共用同一份映射
export const routeLoaders = {
  '/login': async () => ({ Component: (await import('@/features/login/LoginPage')).LoginPage }),
  '/': async () => ({
    Component: (await import('@/features/dashboard/DashboardPage')).DashboardPage,
  }),
  '/accounts': async () => ({
    Component: (await import('@/features/accounts/AccountsPage')).AccountsPage,
  }),
  '/connect': async () => ({
    Component: (await import('@/features/connect/ConnectPage')).ConnectPage,
  }),
  '/models-layout': async () => ({
    Component: (await import('@/features/models/ModelsLayout')).ModelsLayout,
  }),
  '/models': async () => ({ Component: (await import('@/features/models/ModelsPage')).ModelsPage }),
  '/models/mapping': async () => ({
    Component: (await import('@/features/models/ModelMapping')).ModelMapping,
  }),
  '/requests-layout': async () => ({
    Component: (await import('@/features/requests/RequestsLayout')).RequestsLayout,
  }),
  '/requests': async () => ({
    Component: (await import('@/features/requests/RequestsPage')).RequestsPage,
  }),
  '/requests/usage': async () => ({
    Component: (await import('@/features/usage/UsagePage')).UsagePage,
  }),
  '/requests/logs': async () => ({
    Component: (await import('@/features/logs/LogsPage')).LogsPage,
  }),
  '/settings': async () => ({
    Component: (await import('@/features/settings/SettingsPage')).SettingsPage,
  }),
} satisfies Record<string, LazyRoute>

// prefetchGroups 把各目标路径映射到需要预取的加载函数组合，复用 routeLoaders 中的同一引用
const prefetchGroups: Record<string, readonly LazyRoute[]> = {
  '/': [routeLoaders['/']],
  '/accounts': [routeLoaders['/accounts']],
  '/connect': [routeLoaders['/connect']],
  '/models': [routeLoaders['/models-layout'], routeLoaders['/models']],
  '/models/mapping': [routeLoaders['/models-layout'], routeLoaders['/models/mapping']],
  '/requests': [routeLoaders['/requests-layout'], routeLoaders['/requests']],
  '/requests/usage': [routeLoaders['/requests-layout'], routeLoaders['/requests/usage']],
  '/requests/logs': [routeLoaders['/requests-layout'], routeLoaders['/requests/logs']],
  '/settings': [routeLoaders['/settings']],
}

// prefetchedRoutes 记录已预取的路由路径，避免重复触发
const prefetchedRoutes = new Set<string>()

// prefetchRoute 预取目标路径对应的页面分块，每个路径只触发一次，失败时允许下次重试
export function prefetchRoute(to: string) {
  const path = to.split('?')[0] ?? to
  const key = prefetchGroups[path] ? path : '/' + (path.split('/')[1] ?? '')
  if (prefetchedRoutes.has(key)) return
  const loaders = prefetchGroups[key]
  if (!loaders) return
  prefetchedRoutes.add(key)
  void Promise.all(loaders.map((load) => load())).catch(() => {
    prefetchedRoutes.delete(key)
  })
}
