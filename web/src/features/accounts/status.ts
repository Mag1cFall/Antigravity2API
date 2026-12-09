import type { BadgeTone } from '@/components/ui/badge'
import type { Account } from '@/features/accounts/types'

// Status 是账户在界面上的状态，error 状态带验证链接时为 verify
export type Status = 'ready' | 'cooling' | 'verify' | 'error' | 'disabled' | 'pending'

// statuses 是状态筛选的取值，pending 只在全部中出现
export const statuses = ['ready', 'cooling', 'verify', 'error', 'disabled'] as const

// statusOf 返回账户在界面上的状态
export function statusOf(account: Account): Status {
  if (account.state === 'error') return account.verify_url ? 'verify' : 'error'
  return account.state
}

// statusTone 是状态标签的语气
export const statusTone: Record<Status, BadgeTone> = {
  ready: 'success',
  cooling: 'warning',
  verify: 'error',
  error: 'error',
  disabled: 'neutral',
  pending: 'info',
}

// Tier 是套餐档位
type Tier = 'ultra' | 'ultraLite' | 'pro' | 'plus' | 'free' | 'unknown'

// tierOf 按套餐 ID 返回档位，例如 g1-ultra-tier、g1-pro-tier、g1-plus-tier、free-tier
export function tierOf(tier: string): Tier {
  const id = tier.toLowerCase()
  if (id.includes('ultra-lite')) return 'ultraLite'
  if (id.includes('ultra')) return 'ultra'
  if (id.includes('pro')) return 'pro'
  if (id.includes('plus')) return 'plus'
  if (id.includes('free') || id.includes('standard')) return 'free'
  return 'unknown'
}

// earliest 返回最早结束的额度组与截止时间
export function earliest(times: Record<string, string> | undefined) {
  const entries = Object.entries(times ?? {})
  if (entries.length === 0) return undefined
  return entries.reduce((first, entry) =>
    Date.parse(entry[1]) < Date.parse(first[1]) ? entry : first,
  )
}

// creditsShort 判断账户开启了 AI 积分超额使用但积分余额低于最低余额，此时超额使用不会生效
export function creditsShort(account: Account) {
  return (
    account.ai_credits &&
    account.credit_balance !== undefined &&
    account.credit_minimum !== undefined &&
    account.credit_balance < account.credit_minimum
  )
}

// upstreamError 匹配服务记录的上游错误：可选的“邮箱: ”前缀、状态码、上游 status 与 reason，冒号后是上游给人看的说明
const upstreamError = /^(?:[^\s:]+@[^\s:]+: )?upstream (\d{3})((?: [A-Z][A-Z0-9_]*)*): ([\s\S]+)$/

// errorReason 把账户错误拆成给人看的说明与错误码，不是上游错误时说明为原文
export function errorReason(text: string): { message: string; code: string } {
  const match = upstreamError.exec(text)
  if (!match) return { message: text, code: '' }
  return { message: match[3] ?? text, code: ((match[1] ?? '') + (match[2] ?? '')).trim() }
}
