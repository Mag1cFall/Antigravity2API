import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import type { Session, Status, UpdateStatus } from '@/features/service/types'
import { api } from '@/lib/api'

// statusKey 是服务状态的查询键
export const statusKey = ['status'] as const

// sessionKey 是管理会话的查询键
export const sessionKey = ['session'] as const

// statusQueryOptions 是服务状态的查询配置，60 秒内复用缓存避免切页重复请求
export const statusQueryOptions = queryOptions({
  queryKey: statusKey,
  queryFn: () => api<Status>('/api/status'),
  staleTime: 60_000,
})

// sessionQueryOptions 是当前管理会话的查询配置，60 秒内复用缓存，401 时由 QueryCache 主动失效
export const sessionQueryOptions = queryOptions({
  queryKey: sessionKey,
  queryFn: () => api<Session>('/api/session'),
  staleTime: 60_000,
})

// useStatus 读取服务状态
export function useStatus() {
  return useQuery(statusQueryOptions)
}

// useSession 读取当前管理会话
export function useSession() {
  return useQuery(sessionQueryOptions)
}

// updateKey 是在线更新状态的查询键
const updateKey = ['update'] as const

// useUpdateStatus 读取当前版本与 GitHub 最新发行版本，polling 时或服务端正在更新时每 250 ms 读取一次更新进度
export function useUpdateStatus(polling = false) {
  return useQuery({
    queryKey: updateKey,
    queryFn: () => api<UpdateStatus>('/api/update'),
    refetchInterval: (query) => (polling || query.state.data?.updating ? 250 : false),
  })
}

// useCheckUpdate 重新读取 GitHub 最新发行版本
export function useCheckUpdate() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: () => api<UpdateStatus>('/api/update?refresh=1'),
    onSuccess: (status) => {
      client.setQueryData(updateKey, status)
    },
  })
}

// useApplyUpdate 下载并安装最新发行版本，成功后服务重启
export function useApplyUpdate() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: () => api<UpdateStatus>('/api/update', { method: 'POST' }),
    onSuccess: (status) => {
      client.setQueryData(updateKey, status)
    },
  })
}
