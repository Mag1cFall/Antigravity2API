import {
  ChevronRight,
  Download,
  ExternalLink,
  KeyRound,
  LoaderCircle,
  Network,
  RefreshCw,
  RotateCcw,
  Trash2,
  UsersRound,
} from 'lucide-react'
import { memo, type ReactNode, useId, useMemo, useState } from 'react'

import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, usePresence } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { NumberInput } from '@/components/ui/number-input'
import { SearchInput } from '@/components/ui/search-input'
import { Switch } from '@/components/ui/switch'
import { Tooltip } from '@/components/ui/tooltip'
import { AccountModelsDialog, groupAccountModels } from '@/features/accounts/AccountModelsDialog'
import { AccountReason, AccountStatusBadge } from '@/features/accounts/AccountStatus'
import { QuotaCell, type RowActions } from '@/features/accounts/AccountTable'
import {
  type AccountTask,
  markVerifyOpened,
  quotaFailure,
  useClearCooldown,
  useQuotaRefresh,
  useSetCredits,
  useSetLabel,
  useSetPriority,
} from '@/features/accounts/actions'
import { AddAccountDialog } from '@/features/accounts/AddAccountDialog'
import { useAccountModels } from '@/features/accounts/queries'
import { creditsShort, statusOf } from '@/features/accounts/status'
import { SwitchClientDialog } from '@/features/accounts/SwitchClientDialog'
import { FamilyBadge, TierBadge } from '@/features/accounts/TierBadge'
import type { Account } from '@/features/accounts/types'
import { groups, nameOf } from '@/features/quota/quota'
import type { UsageStats } from '@/features/usage/types'
import {
  formatCompact,
  formatCost,
  formatFullDateTime,
  formatNumber,
  formatRelative,
} from '@/lib/format'
import { fill, useI18n, useMessages } from '@/lib/i18n'

// Row 是资料中的一行键值
function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-1 gap-1 border-t border-border py-3 first:border-t-0 sm:grid-cols-[160px_minmax(0,1fr)] sm:gap-4">
      <dt className="text-sm text-foreground-muted">{label}</dt>
      <dd className="min-w-0 text-sm break-words">{children}</dd>
    </div>
  )
}

// Block 是详情中的一个分组
function Block({
  title,
  aside,
  children,
}: {
  title: string
  aside?: ReactNode
  children: ReactNode
}) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 id={id} className="text-base font-semibold">
          {title}
        </h3>
        {aside && <span className="text-xs text-foreground-muted">{aside}</span>}
      </div>
      {children}
    </section>
  )
}

// PriorityField 编辑账户的调度优先级，改动后点保存提交
function PriorityField({ account }: { account: Account }) {
  const m = useMessages('accounts')
  const save = useSetPriority()
  const [value, setValue] = useState(account.priority)
  const unchanged = Number.isNaN(value) || value === account.priority
  return (
    <div className="flex flex-wrap items-center gap-3">
      <NumberInput
        aria-label={m.priority}
        value={value}
        onChange={setValue}
        min={0}
        max={99}
        decreaseLabel={m.priorityDecrease}
        increaseLabel={m.priorityIncrease}
        minReason={fill(m.priorityMin, { min: 0 })}
        maxReason={fill(m.priorityMax, { max: 99 })}
      />
      <Tooltip disabledReason={unchanged && m.priorityUnchanged}>
        <Button
          size="sm"
          variant="primary"
          disabled={unchanged}
          loading={save.isPending}
          onClick={() => {
            save.mutate({ account, priority: value })
          }}
        >
          {m.prioritySave}
        </Button>
      </Tooltip>
    </div>
  )
}

// LabelField 编辑账户的备注名，改动后点保存或按 Enter 提交，留空时清除
function LabelField({ account }: { account: Account }) {
  const m = useMessages('accounts')
  const save = useSetLabel()
  const [value, setValue] = useState(account.label ?? '')
  const unchanged = value.trim() === (account.label ?? '')
  return (
    <form
      className="flex flex-wrap items-center gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        if (!unchanged) save.mutate({ account, label: value.trim() })
      }}
    >
      <Input
        aria-label={m.label}
        value={value}
        placeholder={m.labelPlaceholder}
        autoComplete="off"
        onChange={(event) => {
          setValue(event.target.value)
        }}
        className="max-w-field"
      />
      <Tooltip disabledReason={unchanged && m.labelUnchanged}>
        <Button
          type="submit"
          aria-label={m.labelSaveName}
          size="sm"
          variant="primary"
          disabled={unchanged}
          loading={save.isPending}
        >
          {m.labelSave}
        </Button>
      </Tooltip>
    </form>
  )
}

// CreditsField 开启或关闭账户的 AI 积分超额使用
function CreditsField({ account }: { account: Account }) {
  const m = useMessages('accounts')
  const save = useSetCredits()
  return (
    <label className="flex items-center gap-2 text-sm">
      <Switch
        checked={account.ai_credits}
        disabled={save.isPending}
        aria-label={fill(m.creditsOf, { email: account.id })}
        onCheckedChange={(enabled) => {
          save.mutate({ account, enabled })
        }}
      />
      {m.credits}
    </label>
  )
}

// deviceKeys 是设备档案各字段在详情中的顺序
const deviceKeys = [
  'os',
  'arch',
  'user_name',
  'hostname',
  'app_data_dir',
  'time_zone',
  'installation_id',
  'user_agent',
] as const

// familyURL 返回以该账户打开 Google 家庭群组管理页的地址
function familyURL(email: string) {
  return (
    'https://accounts.google.com/AccountChooser?' +
    new URLSearchParams({
      Email: email,
      continue: 'https://myaccount.google.com/family/details',
    }).toString()
  )
}

// FamilyBlock 是账户详情中的家庭群组：共用同一组每周额度的其他账户（点击打开其详情）与在 Google 中管理家庭群组的链接
function FamilyBlock({ account, onOpen }: { account: Account; onOpen: (id: string) => void }) {
  const m = useMessages('accounts')
  const members = account.family ?? []
  return (
    <Block title={m.family}>
      <p className="text-sm text-foreground-muted">
        {members.length > 0 ? m.familyHint : m.familyNone}
      </p>
      {members.length > 0 && (
        <ul className="flex flex-wrap gap-2">
          {members.map((member) => (
            <li key={member}>
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  onOpen(member)
                }}
              >
                <UsersRound size={16} aria-hidden />
                {member}
              </Button>
            </li>
          ))}
        </ul>
      )}
      <a
        href={familyURL(account.id)}
        target="_blank"
        rel="noopener noreferrer"
        className="inline-flex items-center gap-1 self-start text-sm font-medium text-primary hover:text-primary-hover"
      >
        {m.familyManage}
        <ExternalLink size={14} aria-hidden />
      </a>
    </Block>
  )
}

// ModelsBlock 是账户详情中该账户可用的模型：按额度组与用途分组，模型较多时支持就地搜索，点任一模型打开并排模型详情对话框
function ModelsBlock({ account }: { account: Account }) {
  const m = useMessages('accounts')
  const q = useMessages('quota')
  const mm = useMessages('models')
  const app = useMessages('app')
  const models = useAccountModels(account.id)
  const [query, setQuery] = useState('')
  const [selectedId, setSelectedId] = useState<string>()
  const [returnFocus, setReturnFocus] = useState<HTMLElement>()
  const list = useMemo(() => models.data?.models ?? [], [models.data])
  const allSections = useMemo(() => groupAccountModels(list, q, mm), [list, q, mm])
  const needle = query.trim().toLowerCase()
  const sections = useMemo(() => {
    if (!needle) return allSections
    return allSections
      .map((section) => ({
        ...section,
        items: section.items.filter(
          (item) =>
            item.id.toLowerCase().includes(needle) ||
            item.name.toLowerCase().includes(needle) ||
            section.title.toLowerCase().includes(needle),
        ),
      }))
      .filter((section) => section.items.length > 0)
  }, [allSections, needle])

  return (
    <Block
      title={m.detailModels}
      aside={list.length > 0 && fill(m.detailModelsCount, { count: list.length })}
    >
      {models.isPending ? (
        <p className="text-sm text-foreground-muted">{m.detailModelsLoading}</p>
      ) : models.isError ? (
        <p role="alert" className="text-sm wrap-anywhere text-error-text">
          {models.error.message}
        </p>
      ) : list.length === 0 ? (
        <p className="text-sm text-foreground-muted">{m.detailModelsNone}</p>
      ) : (
        <div className="flex flex-col gap-3">
          {list.length > 6 && (
            <SearchInput
              clearLabel={app.clearSearch}
              aria-label={mm.search}
              placeholder={mm.search}
              value={query}
              onChange={(event) => {
                setQuery(event.target.value)
              }}
            />
          )}
          {sections.length === 0 ? (
            <div className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-4 text-sm text-foreground-muted">
              <span>{mm.noMatchTitle}</span>
              <Button
                size="sm"
                onClick={() => {
                  setQuery('')
                }}
              >
                {mm.clear}
              </Button>
            </div>
          ) : (
            <div
              className={
                'flex flex-col gap-4 ' +
                (list.length > 8
                  ? 'max-h-[320px] [scrollbar-gutter:stable] overflow-y-auto pr-1'
                  : '')
              }
            >
              {sections.map((section) => (
                <div key={section.key} className="flex flex-col gap-2">
                  <h4 className="flex items-center justify-between text-sm font-medium text-foreground-muted">
                    <span>{section.title}</span>
                    <span className="text-xs tabular-nums">{section.items.length}</span>
                  </h4>
                  <ul className="flex flex-col overflow-hidden rounded-md border border-border">
                    {section.items.map((model) => (
                      <li key={model.id} className="border-t border-border first:border-t-0">
                        <button
                          type="button"
                          aria-label={fill(mm.detailOf, { name: model.name || model.id })}
                          onClick={(event) => {
                            setReturnFocus(event.currentTarget)
                            setSelectedId(model.id)
                          }}
                          className="flex w-full min-w-0 flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-left transition-colors hover:bg-hover focus-visible:bg-hover focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary"
                        >
                          <span className="text-sm font-medium">{model.name || model.id}</span>
                          <span className="min-w-0 font-mono text-xs break-all text-foreground-muted">
                            {model.id}
                          </span>
                          <span className="ml-auto flex shrink-0 items-center gap-2">
                            {model.thinking_levels && model.thinking_levels.length > 0 && (
                              <span className="text-xs text-foreground-muted">
                                {fill(m.detailModelsLevels, {
                                  levels: model.thinking_levels.join(' / '),
                                })}
                              </span>
                            )}
                            <ChevronRight
                              size={14}
                              aria-hidden
                              className="shrink-0 text-foreground-subtle"
                            />
                          </span>
                        </button>
                      </li>
                    ))}
                  </ul>
                </div>
              ))}
            </div>
          )}
          <AccountModelsDialog
            account={account}
            models={list}
            selectedId={selectedId}
            returnFocus={returnFocus}
            onSelect={setSelectedId}
            onClose={() => {
              setSelectedId(undefined)
            }}
          />
        </div>
      )}
    </Block>
  )
}

// AccountDetailSheet 是从右侧滑入的账户详情：状态与原因、额度、可用模型、家庭群组、调度优先级、备注名、AI 积分超额使用、近 30 天用量、资料、设备档案与全部操作
// AccountDetailBody 渲染抽屉正文并记忆化，避免关闭退场 150ms 期间仅切换 open 状态时重绘全部区块
const AccountDetailBody = memo(function AccountDetailBody({
  account,
  usage,
  now,
  taskNow,
  verifying,
  refreshing,
  task,
  actions,
  onOpen,
  onClose,
}: {
  account: Account
  usage: UsageStats | undefined
  now: Date
  taskNow: Date
  verifying: boolean
  refreshing: boolean
  task: AccountTask | undefined
  actions: RowActions
  onOpen: (id: string) => void
  onClose: () => void
}) {
  const m = useMessages('accounts')
  const q = useMessages('quota')
  const { locale } = useI18n()
  const status = statusOf(account)
  const [reauthOpen, setReauthOpen] = useState(false)
  const isAgeVerify = account.error?.includes('RESTRICTED_AGE') ?? false
  const quotaRefresh = useQuotaRefresh()
  const clearCooldown = useClearCooldown()
  const failure = quotaFailure(quotaRefresh, account)
  const taskElapsed = task
    ? Math.max(0, Math.floor((taskNow.getTime() - task.startedAt) / 1000))
    : 0
  const deviceLabels: Record<(typeof deviceKeys)[number], string> = {
    os: m.deviceOs,
    arch: m.deviceArch,
    user_name: m.deviceUserName,
    hostname: m.deviceHostname,
    app_data_dir: m.deviceAppData,
    time_zone: m.deviceTimeZone,
    installation_id: m.deviceInstallation,
    user_agent: m.deviceUserAgent,
  }
  return (
    <div className="flex flex-col gap-6 contain-[layout_style]">
      <div className="flex flex-wrap items-center gap-2">
        <SwitchClientDialog email={account.id} variant="button" />
        {status === 'error' && (
          <Button
            size="sm"
            loading={verifying}
            onClick={() => {
              actions.onVerify(account)
            }}
          >
            <RotateCcw size={16} aria-hidden />
            {m.verifyAction}
          </Button>
        )}
        {(status === 'error' || (status === 'disabled' && Boolean(account.error))) && (
          <Button
            size="sm"
            onClick={() => {
              setReauthOpen(true)
            }}
          >
            <KeyRound size={16} aria-hidden />
            {m.reauthorize}
          </Button>
        )}
        <Button
          size="sm"
          onClick={(event) => {
            actions.onProxy(account, event.currentTarget)
          }}
        >
          <Network size={16} aria-hidden />
          {m.proxyMenu}
        </Button>
        <Button
          size="sm"
          onClick={() => {
            actions.onExport(account)
          }}
        >
          <Download size={16} aria-hidden />
          {m.exportJson}
        </Button>
        <label className="ml-2 flex items-center gap-2 text-sm">
          <Switch
            checked={account.state !== 'disabled'}
            aria-label={fill(m.enableOf, { email: account.id })}
            onCheckedChange={(enabled) => {
              actions.onToggle({ account, enabled })
            }}
          />
          {m.enabledLabel}
        </label>
        <Button
          size="sm"
          variant="ghost"
          className="ml-auto enabled:hover:text-error-text"
          onClick={() => {
            actions.onRemove(account)
            onClose()
          }}
        >
          <Trash2 size={16} aria-hidden />
          {m.delete}
        </Button>
      </div>
      {status === 'error' && (
        <Callout tone="error" role="status">
          <AccountReason account={account} now={now} full />
        </Callout>
      )}
      {status === 'verify' && (
        <Callout tone="error" role="status">
          <div className="flex flex-col gap-1">
            <p className="font-medium">{isAgeVerify ? m.ageVerifyReason : m.verifyReason}</p>
            <p className="text-xs">{m.verifyHint}</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="primary" asChild>
              <a
                href={account.verify_url}
                target="_blank"
                rel="noopener noreferrer"
                onClick={() => {
                  markVerifyOpened(account.id)
                }}
              >
                <ExternalLink size={16} aria-hidden />
                {isAgeVerify ? m.openAgeVerify : m.openVerify}
              </a>
            </Button>
            <Button
              size="sm"
              loading={verifying}
              onClick={() => {
                actions.onVerify(account)
              }}
            >
              <RotateCcw size={16} aria-hidden />
              {task?.step === 'verify'
                ? fill(m.stepVerifyElapsed, { seconds: taskElapsed })
                : m.verifyAction}
            </Button>
          </div>
        </Callout>
      )}
      {status === 'disabled' && account.verify_url && (
        <Callout tone="muted" role="status">
          <p>{isAgeVerify ? m.ageVerifyReason : m.disabledLink}</p>
          <Button size="sm" asChild>
            <a href={account.verify_url} target="_blank" rel="noopener noreferrer">
              <ExternalLink size={16} aria-hidden />
              {isAgeVerify ? m.openAgeVerify : m.openUpstream}
            </a>
          </Button>
        </Callout>
      )}
      <Block
        title={m.detailQuota}
        aside={
          <span className="flex flex-wrap items-center gap-2">
            {task?.step === 'quota' ? (
              <span
                role="status"
                className="inline-flex items-center gap-1 text-xs text-primary tabular-nums"
              >
                <LoaderCircle size={12} aria-hidden className="animate-spin" />
                {fill(m.stepQuotaElapsed, { seconds: taskElapsed })}
              </span>
            ) : (
              account.quota_at &&
              fill(m.detailQuotaRead, {
                time: formatRelative(
                  new Date(Math.min(Date.parse(account.quota_at), now.getTime())),
                  now,
                  locale,
                ),
              })
            )}
            <Button
              size="sm"
              variant="outline"
              loading={refreshing}
              onClick={() => {
                actions.onRefreshQuota(account)
              }}
            >
              <RefreshCw size={16} aria-hidden />
              {m.refreshQuota}
            </Button>
          </span>
        }
      >
        <p className="text-sm text-foreground-muted">{m.detailQuotaHint}</p>
        {failure && (
          <p role="status" className="text-sm wrap-anywhere text-error-text">
            {fill(m.quotaRefreshFailed, { email: account.id, message: failure })}
          </p>
        )}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {groups.map((group) => (
            <div key={group} className="flex flex-col gap-3 rounded-md bg-muted p-4">
              <span className="text-sm font-medium">{nameOf(q, group)}</span>
              <QuotaCell account={account} group={group} now={now} />
            </div>
          ))}
        </div>
        {(account.cooldown ?? account.exhausted) && (
          <ul className="flex flex-col gap-1 text-sm text-warning-text">
            {Object.entries(account.exhausted ?? {}).map(([group, until]) => (
              <li key={'exhausted:' + group}>
                {fill(m.detailExhaustedUntil, {
                  group: nameOf(q, group),
                  time: formatFullDateTime(new Date(until), locale),
                })}
              </li>
            ))}
            {Object.entries(account.cooldown ?? {}).map(([group, until]) => (
              <li key={group} className="flex items-center justify-between gap-3">
                {fill(m.detailCooldownUntil, {
                  group: nameOf(q, group),
                  time: formatFullDateTime(new Date(until), locale),
                })}
                <Button
                  size="sm"
                  loading={clearCooldown.isPending && clearCooldown.variables.scope === group}
                  onClick={() => {
                    clearCooldown.mutate({ account, scope: group })
                  }}
                >
                  {m.cooldownClear}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Block>
      <ModelsBlock key={account.id} account={account} />
      <FamilyBlock account={account} onOpen={onOpen} />
      <Block title={m.priority}>
        <p className="text-sm text-foreground-muted">{m.priorityHint}</p>
        <PriorityField key={account.id + ':' + String(account.priority)} account={account} />
      </Block>
      <Block title={m.label}>
        <p className="text-sm text-foreground-muted">{m.labelHint}</p>
        <LabelField key={account.id + ':' + (account.label ?? '')} account={account} />
      </Block>
      <Block title={m.credits}>
        <p className="text-sm text-foreground-muted">{m.creditsHint}</p>
        <CreditsField account={account} />
        {creditsShort(account) && account.credit_minimum !== undefined && (
          <p role="status" className="text-sm text-warning-text">
            {fill(m.creditsLow, { minimum: formatNumber(account.credit_minimum, locale) })}
          </p>
        )}
      </Block>
      <Block
        title={m.detailUsage}
        aside={
          usage?.last_at
            ? m.lastUsed + ' ' + formatRelative(new Date(usage.last_at), now, locale)
            : m.neverUsed
        }
      >
        <dl className="grid grid-cols-3 gap-px overflow-hidden rounded-md border border-border bg-border">
          {[
            [m.detailRequests, formatNumber(usage?.requests ?? 0, locale)],
            [m.detailTokens, formatCompact(usage?.total_tokens ?? 0, locale)],
            [m.detailCost, formatCost(usage?.cost_usd ?? 0, locale)],
          ].map(([label, value]) => (
            <div key={label} className="flex flex-col gap-1 bg-surface px-4 py-3">
              <dt className="text-xs text-foreground-muted">{label}</dt>
              <dd className="text-md font-semibold">{value}</dd>
            </div>
          ))}
        </dl>
      </Block>
      <Block title={m.detailProfile}>
        <dl>
          <Row label={m.detailTier}>
            <span className="font-mono text-xs">{account.tier || '—'}</span>
          </Row>
          {account.credit_balance !== undefined && account.credit_minimum !== undefined && (
            <Row label={m.detailCredits}>
              <span className={creditsShort(account) ? 'text-warning-text' : undefined}>
                {formatNumber(account.credit_balance, locale)}
              </span>
              <span className="ml-2 text-xs text-foreground-muted">
                {fill(m.creditsMinimum, {
                  minimum: formatNumber(account.credit_minimum, locale),
                })}
              </span>
            </Row>
          )}
          <Row label={m.detailProject}>
            <span className="font-mono text-xs">{account.project || '—'}</span>
          </Row>
          <Row label={m.detailProxy}>
            {account.proxy ? (
              <span className="font-mono text-xs">{account.proxy}</span>
            ) : (
              m.detailProxyGlobal
            )}
          </Row>
          <Row label={m.detailAdded}>{formatFullDateTime(new Date(account.added_at), locale)}</Row>
          {account.token_expiry && (
            <Row label={m.detailToken}>
              {formatFullDateTime(new Date(account.token_expiry), locale)}
            </Row>
          )}
        </dl>
      </Block>
      <Block title={m.device}>
        <p className="text-sm text-foreground-muted">{m.deviceHint}</p>
        <dl>
          {deviceKeys.map((key) => {
            const value = account.device[key] ?? ''
            return (
              <Row key={key} label={deviceLabels[key]}>
                <span className="font-mono text-xs">{value === '' ? '—' : value}</span>
              </Row>
            )
          })}
        </dl>
      </Block>
      <AddAccountDialog open={reauthOpen} onOpenChange={setReauthOpen} />
    </div>
  )
})

// AccountDetailSheet 是右侧滑出的账户详情面板，关闭时保留内容至 150ms 退场动画结束
export function AccountDetailSheet({
  account: incoming,
  usage,
  now,
  taskNow,
  verifying,
  refreshing,
  task,
  actions,
  onOpen,
  onClose,
}: {
  account: Account | undefined
  usage: UsageStats | undefined
  now: Date
  taskNow: Date
  verifying: boolean
  refreshing: boolean
  task: AccountTask | undefined
  actions: RowActions
  onOpen: (id: string) => void
  onClose: () => void
}) {
  const app = useMessages('app')
  const open = incoming !== undefined
  const mounted = usePresence(open)
  const [retained, setRetained] = useState<{ account: Account; usage: UsageStats | undefined }>()
  if (incoming && (incoming !== retained?.account || usage !== retained.usage)) {
    setRetained({ account: incoming, usage })
  }
  const account = incoming ?? (mounted ? retained?.account : undefined)
  const shownUsage = incoming ? usage : mounted ? retained?.usage : undefined
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose()
      }}
    >
      {mounted && account && (
        <DialogContent
          layout="sheet"
          title={account.id}
          description={
            <span className="flex flex-wrap items-center gap-2">
              {account.label && (
                <span className="font-medium text-foreground">{account.label}</span>
              )}
              <TierBadge tier={account.tier} />
              <FamilyBadge account={account} />
              <AccountStatusBadge account={account} />
            </span>
          }
          closeLabel={app.closeDialog}
        >
          <AccountDetailBody
            account={account}
            usage={shownUsage}
            now={now}
            taskNow={taskNow}
            verifying={verifying}
            refreshing={refreshing}
            task={task}
            actions={actions}
            onOpen={onOpen}
            onClose={onClose}
          />
        </DialogContent>
      )}
    </Dialog>
  )
}
