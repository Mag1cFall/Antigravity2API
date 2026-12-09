import { ExternalLink } from 'lucide-react'

import { Badge } from '@/components/ui/badge'
import { Tooltip } from '@/components/ui/tooltip'
import { markVerifyOpened } from '@/features/accounts/actions'
import { earliest, errorReason, statusOf, statusTone } from '@/features/accounts/status'
import type { Account } from '@/features/accounts/types'
import { nameOf } from '@/features/quota/quota'
import { formatRelative } from '@/lib/format'
import { fill, fillNodes, serverText, useI18n, useMessages } from '@/lib/i18n'

// AccountStatusBadge 是账户状态的文字标签
export function AccountStatusBadge({ account }: { account: Account }) {
  const m = useMessages('accounts')
  const status = statusOf(account)
  return <Badge tone={statusTone[status]}>{m[status]}</Badge>
}

// AccountReason 说明账户当前状态的原因：冷却或额度用完到何时、为何异常或被服务停用、验证入口或进行中的请求数；待验证账户只显示验证入口，原因在提示中；full 时异常账户另显示错误码
export function AccountReason({
  account,
  now,
  full = false,
}: {
  account: Account
  now: Date
  full?: boolean
}) {
  const m = useMessages('accounts')
  const q = useMessages('quota')
  const { locale } = useI18n()
  const status = statusOf(account)
  if (status === 'verify') {
    const isAge = account.error?.includes('RESTRICTED_AGE') ?? false
    return (
      <Tooltip label={isAge ? m.ageVerifyReason : m.verifyReason}>
        <a
          href={account.verify_url}
          target="_blank"
          rel="noopener noreferrer"
          onClick={() => {
            markVerifyOpened(account.id)
          }}
          className="rounded-sm text-xs text-primary hover:underline"
        >
          {m.verifyShort}
          <span className="whitespace-nowrap">
            {'\u2060'}
            <ExternalLink size={12} aria-hidden className="ml-1 inline align-[-1px]" />
          </span>
        </a>
      </Tooltip>
    )
  }
  if (status === 'error' || (status === 'disabled' && account.error)) {
    const reason = errorReason(account.error ?? '')
    if (!full)
      return (
        <span className="text-xs wrap-anywhere text-error-text">{serverText(reason.message)}</span>
      )
    return (
      <span className="flex flex-col gap-1 text-xs wrap-anywhere">
        <span className="text-error-text">{serverText(reason.message)}</span>
        {reason.code && <span className="font-mono text-foreground-muted">{reason.code}</span>}
      </span>
    )
  }
  const cooldown = status === 'cooling' ? earliest(account.cooldown) : undefined
  const exhausted =
    status === 'cooling' || status === 'ready' ? earliest(account.exhausted) : undefined
  const until = cooldown ?? exhausted
  if (until) {
    return (
      <span className="text-xs text-warning-text">
        {fillNodes(cooldown ? m.coolingReason : m.exhaustedReason, {
          group: nameOf(q, until[0]),
          time: (
            <span className="whitespace-nowrap">
              {formatRelative(new Date(until[1]), now, locale)}
            </span>
          ),
        })}
      </span>
    )
  }
  if (status === 'disabled') {
    return <span className="text-xs text-foreground-muted">{m.disabledReason}</span>
  }
  if (status === 'pending') {
    return <span className="text-xs text-foreground-muted">{m.pendingReason}</span>
  }
  if (account.active > 0) {
    return (
      <span className="text-xs text-primary">
        {fill(m.activeRequests, { count: account.active })}
      </span>
    )
  }
  return null
}
