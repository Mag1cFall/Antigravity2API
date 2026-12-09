import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { HardDriveDownload, Undo2 } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import {
  type Client,
  type ClientInput,
  localClientIDs,
  localClientPayload,
} from '@/features/connect/clients'
import { useSession } from '@/features/service/queries'
import { api } from '@/lib/api'
import { fill, useMessages } from '@/lib/i18n'

// LocalClientState 对应 internal/app 的 localClientState：state 为 synced、other 或 none，backup 表示可以还原
interface LocalClientState {
  id: string
  path: string
  installed: boolean
  state: 'synced' | 'other' | 'none'
  backup: boolean
}

// LocalClientSync 在运行服务的电脑上打开页面时，为 Claude Code、Codex 与 OpenCode 显示本机配置的状态，并提供写入与还原；所选 API key 没有可调用的模型时写入不可用
export function LocalClientSync({ client, input }: { client: Client; input: ClientInput }) {
  const m = useMessages('connect')
  const queryClient = useQueryClient()
  const session = useSession()
  const enabled = session.data?.local === true && localClientIDs.includes(client.id)
  const queryKey = ['local-clients', input.origin] as const
  const states = useQuery({
    queryKey,
    queryFn: () =>
      api<{ clients: LocalClientState[] }>(
        '/api/local-clients?origin=' + encodeURIComponent(input.origin),
      ),
    enabled,
  })
  const change = useMutation({
    mutationFn: (method: 'POST' | 'DELETE') =>
      api<{ path: string }>('/api/local-clients/' + client.id, {
        method,
        ...(method === 'POST' ? { json: localClientPayload(client.id, input) } : {}),
      }),
    onSuccess: (result, method) => {
      void queryClient.invalidateQueries({ queryKey })
      toast({
        tone: 'success',
        title: fill(method === 'POST' ? m.localWritten : m.localRestored, { path: result.path }),
      })
    },
    onError: (error) => {
      toast({ tone: 'error', title: fill(m.localFailed, { message: error.message }) })
    },
  })
  const state = states.data?.clients.find((item) => item.id === client.id)
  if (!enabled || !state) return null
  const text = { synced: m.localSynced, other: m.localOther, none: m.localNone }[state.state]
  return (
    <div className="flex flex-wrap items-center gap-3">
      <Tooltip disabledReason={!input.model && m.localNoModel}>
        <Button
          disabled={!input.model}
          loading={change.isPending && change.variables === 'POST'}
          onClick={() => {
            change.mutate('POST')
          }}
        >
          <HardDriveDownload size={16} aria-hidden />
          {m.localWrite}
        </Button>
      </Tooltip>
      {state.backup && (
        <Button
          loading={change.isPending && change.variables === 'DELETE'}
          onClick={() => {
            change.mutate('DELETE')
          }}
        >
          <Undo2 size={16} aria-hidden />
          {m.localRestore}
        </Button>
      )}
      <span className="text-xs text-foreground-muted">{fill(text, { name: client.name })}</span>
    </div>
  )
}
