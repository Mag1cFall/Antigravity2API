import { useQuery } from '@tanstack/react-query'

import { useModels } from '@/features/models/queries'
import { kindOf } from '@/features/models/types'

// useCallableModels 返回 API key 经 /v1/models 能调用的对话模型，key 为空时不带 key 请求
export function useCallableModels(key: string | undefined) {
  const catalog = useModels()
  const listed = useQuery({
    queryKey: ['callable-models', key ?? ''],
    queryFn: async () => {
      const response = await fetch(window.location.origin + '/v1/models', {
        headers: key ? { Authorization: 'Bearer ' + key } : {},
      })
      if (!response.ok) return []
      const body = (await response.json()) as { data: { id: string }[] }
      return body.data.map((item) => item.id)
    },
  })
  const callable = new Set(listed.data ?? [])
  const models = (catalog.data?.models ?? []).filter(
    (model) => kindOf(model) === 'chat' && callable.has(model.id),
  )
  return { models, isPending: catalog.isPending || listed.isPending }
}
