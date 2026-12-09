import { Download, LoaderCircle, Trash2, Users } from 'lucide-react'
import { memo, useCallback, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'

import { Button } from '@/components/ui/button'
import { Card, CardToolbar } from '@/components/ui/card'
import { PageHeader } from '@/components/ui/page'
import { Pagination } from '@/components/ui/pagination'
import { SearchInput } from '@/components/ui/search-input'
import { Segmented } from '@/components/ui/segmented'
import { Select } from '@/components/ui/select'
import { EmptyState, ErrorState, Loading } from '@/components/ui/states'
import { Tooltip } from '@/components/ui/tooltip'
import { AccountDetailSheet } from '@/features/accounts/AccountDetailSheet'
import { AccountTable, type RowActions } from '@/features/accounts/AccountTable'
import {
  type BatchKind,
  useAccountRemoval,
  useAccountTasks,
  useAccountUsage,
  useBatchAccounts,
  useQuotaRefresh,
  useRefreshingAccounts,
  useRefreshQuota,
  useToggleAccount,
  useVerifyAccount,
  useVerifyingAccounts,
  useVerifyReturnCheck,
} from '@/features/accounts/actions'
import { AddAccountButton, LoginTasks } from '@/features/accounts/AddAccountDialog'
import { ProxyDialog } from '@/features/accounts/ProxyDialog'
import { useAccounts } from '@/features/accounts/queries'
import { RefreshAllButton } from '@/features/accounts/RefreshAllButton'
import { type Status, statuses, statusOf } from '@/features/accounts/status'
import { AccountExportDialog } from '@/features/accounts/TransferDialog'
import type { Account } from '@/features/accounts/types'
import { WarmupDialog } from '@/features/warmup/WarmupDialog'
import { fill, useMessages } from '@/lib/i18n'
import { changeParams } from '@/lib/params'
import { useNow } from '@/lib/time'

// MemoAccountTable 避免打开或关闭详情抽屉等弹层时重复渲染整张账户表
const MemoAccountTable = memo(AccountTable)

// pageSize 是每页账户数
const pageSize = 20

// sorts 是账户列表的排序方式：添加时间（默认）、最早重置时间、最近使用
const sorts = ['added', 'reset', 'used'] as const

// Sort 是账户列表的排序方式
type Sort = (typeof sorts)[number]

// matches 判断账户是否符合状态筛选与搜索词，搜索匹配邮箱、备注名、项目与错误信息
function matches(account: Account, filter: Status | 'all', query: string) {
  if (filter !== 'all' && statusOf(account) !== filter) return false
  const needle = query.trim().toLowerCase()
  return (
    !needle ||
    account.id.toLowerCase().includes(needle) ||
    (account.label ?? '').toLowerCase().includes(needle) ||
    account.project.toLowerCase().includes(needle) ||
    (account.error ?? '').toLowerCase().includes(needle)
  )
}

// nextReset 返回账户已开始计时的额度窗口中最早的重置时间，没有时为 Infinity
function nextReset(account: Account) {
  let earliest = Infinity
  for (const bucket of account.quota) {
    if (bucket.remaining_fraction < 1 && bucket.reset_time)
      earliest = Math.min(earliest, Date.parse(bucket.reset_time))
  }
  return earliest
}

// sortAccounts 按排序方式返回账户：reset 时最早重置的在前，used 时最近使用的在前，没有的排在后面并保持添加顺序
function sortAccounts(accounts: Account[], sort: Sort, lastUsed: Map<string, string | undefined>) {
  if (sort === 'reset') return accounts.toSorted((a, b) => nextReset(a) - nextReset(b) || 0)
  if (sort === 'used') {
    const used = (account: Account) => {
      const last = lastUsed.get(account.id)
      return last ? Date.parse(last) : -Infinity
    }
    return accounts.toSorted((a, b) => used(b) - used(a) || 0)
  }
  return accounts
}

// AccountsPage 是账户表：状态筛选、搜索、分页、详情与行内操作，筛选、页码与打开的详情保存在 URL
export function AccountsPage() {
  const m = useMessages('accounts')
  const app = useMessages('app')
  const transfer = useMessages('transfer')
  const now = useNow(30_000)
  const accounts = useAccounts()
  const usage = useAccountUsage()
  const toggle = useToggleAccount()
  const verify = useVerifyAccount()
  const refreshQuota = useRefreshQuota()
  const verifying = useVerifyingAccounts()
  const pendingQuota = useRefreshingAccounts()
  const quotaRefresh = useQuotaRefresh()
  const tasks = useAccountTasks()
  const taskNow = useNow(1000, tasks.size > 0)
  const refreshing = useMemo(
    () => new Set([...pendingQuota, ...quotaRefresh.running]),
    [pendingQuota, quotaRefresh.running],
  )
  const batch = useBatchAccounts()
  const { hidden, remove } = useAccountRemoval()
  const [params, setParams] = useSearchParams()
  const filter = statuses.find((value) => value === params.get('state')) ?? 'all'
  const sort = sorts.find((value) => value === params.get('sort')) ?? 'added'
  const query = params.get('q') ?? ''
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const detailId = params.get('account')
  const [proxyFor, setProxyFor] = useState<{ id: string; trigger: HTMLElement }>()
  const [exporting, setExporting] = useState<string[]>()

  const setParam = useCallback(
    (changes: Record<string, string>) => {
      changeParams(setParams, changes)
    },
    [setParams],
  )

  const actions = useMemo<RowActions>(
    () => ({
      onSelect: (ids, value) => {
        setSelected((current) => {
          const next = new Set(current)
          for (const id of ids) {
            if (value) next.add(id)
            else next.delete(id)
          }
          return next
        })
      },
      onDetails: (account) => {
        setParam({ account: account.id })
      },
      onToggle: toggle.mutate,
      onVerify: verify.mutate,
      onRefreshQuota: refreshQuota.mutate,
      onProxy: (account, trigger) => {
        setProxyFor({ id: account.id, trigger })
      },
      onRemove: (account) => {
        remove([account])
      },
      onExport: (account) => {
        setExporting([account.id])
      },
    }),
    [
      setParam,
      setProxyFor,
      setExporting,
      toggle.mutate,
      verify.mutate,
      refreshQuota.mutate,
      remove,
    ],
  )

  const list = useMemo(
    () => (accounts.data?.accounts ?? []).filter((account) => !hidden.has(account.id)),
    [accounts.data, hidden],
  )
  useVerifyReturnCheck(list, verify.mutate)
  const lastUsed = useMemo(
    () => new Map(list.map((account) => [account.id, usage.get(account.id)?.last_at])),
    [list, usage],
  )
  const visible = useMemo(
    () =>
      sortAccounts(
        list.filter((account) => matches(account, filter, query)),
        sort,
        lastUsed,
      ),
    [list, filter, query, sort, lastUsed],
  )
  const picked = visible.filter((account) => selected.has(account.id))
  const failing = picked.filter((account) => account.state === 'error')
  const runBatch = (kind: BatchKind, targets: Account[]) => {
    batch.mutate({ kind, accounts: targets })
  }
  const running = batch.isPending ? batch.variables.kind : undefined
  const pages = Math.max(1, Math.ceil(visible.length / pageSize))
  const page = Math.min(pages, Math.max(1, Number(params.get('page')) || 1))
  const shown = useMemo(
    () => visible.slice((page - 1) * pageSize, page * pageSize),
    [visible, page],
  )
  const counts = new Map<string, number>()
  for (const account of list)
    counts.set(statusOf(account), (counts.get(statusOf(account)) ?? 0) + 1)
  const ready = counts.get('ready') ?? 0
  const openAccount = useCallback(
    (id: string) => {
      setParam({ account: id })
    },
    [setParam],
  )
  const closeAccount = useCallback(() => {
    setParam({ account: '' })
  }, [setParam])
  const detail = list.find((account) => account.id === detailId)
  const proxyAccount = list.find((account) => account.id === proxyFor?.id)

  return (
    <>
      <PageHeader
        title={m.title}
        description={accounts.data ? fill(m.summary, { total: list.length, ready }) : m.description}
        actions={
          <>
            <RefreshAllButton accounts={list} />
            <WarmupDialog accounts={list} selected={picked.map((account) => account.id)} />
            {list.length > 0 && (
              <Button
                onClick={() => {
                  setExporting([])
                }}
              >
                <Download size={16} aria-hidden />
                {transfer.export}
              </Button>
            )}
            <AddAccountButton />
          </>
        }
      />
      <LoginTasks />
      <Card>
        {accounts.isPending ? (
          <Loading label={app.loading} />
        ) : accounts.isError ? (
          <ErrorState
            title={m.loadFailed}
            error={accounts.error}
            retryLabel={app.retry}
            onRetry={() => void accounts.refetch()}
          />
        ) : list.length === 0 ? (
          <EmptyState
            icon={<Users size={20} aria-hidden />}
            title={m.emptyTitle}
            description={m.emptyDescription}
            action={<AddAccountButton />}
          />
        ) : (
          <>
            <CardToolbar>
              <Segmented
                label={m.filter}
                value={filter}
                onValueChange={(value) => {
                  setParam({ state: value === 'all' ? '' : value, page: '' })
                }}
                options={(['all', ...statuses] as const).map((value) => ({
                  value,
                  label:
                    (value === 'all' ? m.all : m[value]) +
                    ' ' +
                    String(value === 'all' ? list.length : (counts.get(value) ?? 0)),
                }))}
              />
              <Select
                label={m.sort}
                value={sort}
                onValueChange={(value) => {
                  setParam({ sort: value === 'added' ? '' : value, page: '' })
                }}
                options={[
                  { value: 'added', label: m.sortAdded },
                  { value: 'reset', label: m.sortReset },
                  { value: 'used', label: m.sortUsed },
                ]}
                className="w-auto"
              />
              <SearchInput
                clearLabel={app.clearSearch}
                aria-label={m.search}
                placeholder={m.search}
                value={query}
                onChange={(event) => {
                  setParam({ q: event.target.value, page: '' })
                }}
                className="w-full max-w-field sm:ml-auto"
              />
            </CardToolbar>
            {visible.length === 0 ? (
              <EmptyState
                icon={<Users size={20} aria-hidden />}
                title={m.noMatchTitle}
                description={m.noMatchDescription}
                action={
                  <Button
                    onClick={() => {
                      setParams({}, { replace: true })
                    }}
                  >
                    {m.clearFilters}
                  </Button>
                }
              />
            ) : (
              <>
                {picked.length > 0 && (
                  <div
                    role="toolbar"
                    aria-label={fill(m.selected, { count: picked.length })}
                    className="flex flex-wrap items-center gap-2 border-b border-border bg-primary-soft px-4 py-2"
                  >
                    <span className="mr-2 text-sm font-medium">
                      {fill(m.selected, { count: picked.length })}
                    </span>
                    {(
                      [
                        ['enable', m.batchEnable],
                        ['disable', m.batchDisable],
                        ['quota', m.batchRefresh],
                      ] as const
                    ).map(([kind, label]) => (
                      <Button
                        key={kind}
                        size="sm"
                        aria-busy={running === kind || undefined}
                        disabled={batch.isPending}
                        onClick={() => {
                          runBatch(kind, picked)
                        }}
                      >
                        {running === kind && (
                          <LoaderCircle size={14} aria-hidden className="animate-spin" />
                        )}
                        {batch.progress?.kind === kind
                          ? fill(m.batchProgress, {
                              action: label,
                              done: batch.progress.done,
                              total: batch.progress.total,
                            })
                          : label}
                      </Button>
                    ))}
                    <Tooltip disabledReason={failing.length === 0 && m.batchVerifyNone}>
                      <Button
                        size="sm"
                        aria-busy={running === 'verify' || undefined}
                        disabled={batch.isPending || failing.length === 0}
                        onClick={() => {
                          runBatch('verify', failing)
                        }}
                      >
                        {running === 'verify' && (
                          <LoaderCircle size={14} aria-hidden className="animate-spin" />
                        )}
                        {batch.progress?.kind === 'verify'
                          ? fill(m.batchProgress, {
                              action: m.batchVerify,
                              done: batch.progress.done,
                              total: batch.progress.total,
                            })
                          : m.batchVerify}
                      </Button>
                    </Tooltip>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={batch.isPending}
                      className="enabled:hover:text-error-text"
                      onClick={() => {
                        remove(picked)
                        setSelected(new Set())
                      }}
                    >
                      <Trash2 size={16} aria-hidden />
                      {m.batchDelete}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        setExporting(picked.map((account) => account.id))
                      }}
                    >
                      <Download size={16} aria-hidden />
                      {fill(transfer.exportSelected, { count: picked.length })}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="ml-auto"
                      onClick={() => {
                        setSelected(new Set())
                      }}
                    >
                      {m.batchClear}
                    </Button>
                  </div>
                )}
                <MemoAccountTable
                  accounts={shown}
                  lastUsed={lastUsed}
                  now={now}
                  taskNow={taskNow}
                  selected={selected}
                  verifying={verifying}
                  refreshing={refreshing}
                  tasks={tasks}
                  quotaRefresh={quotaRefresh}
                  actions={actions}
                />
                <Pagination
                  page={page}
                  pages={pages}
                  summary={fill(m.pageSummary, {
                    from: (page - 1) * pageSize + 1,
                    to: Math.min(page * pageSize, visible.length),
                    total: visible.length,
                  })}
                  label={m.pagination}
                  previousLabel={m.previous}
                  nextLabel={m.next}
                  pageLabel={(value) => fill(m.page, { page: value })}
                  onPage={(value) => {
                    setParam({ page: value === 1 ? '' : String(value) })
                  }}
                />
              </>
            )}
          </>
        )}
      </Card>
      <AccountDetailSheet
        account={detail}
        usage={detail ? usage.get(detail.id) : undefined}
        now={now}
        taskNow={taskNow}
        verifying={detail !== undefined && verifying.has(detail.id)}
        refreshing={detail !== undefined && refreshing.has(detail.id)}
        task={detail ? tasks.get(detail.id) : undefined}
        actions={actions}
        onOpen={openAccount}
        onClose={closeAccount}
      />
      <AccountExportDialog
        ids={exporting}
        total={list.length}
        onClose={() => {
          setExporting(undefined)
        }}
      />
      {proxyAccount && proxyFor && (
        <ProxyDialog
          key={proxyAccount.id}
          account={proxyAccount}
          trigger={proxyFor.trigger}
          onClose={() => {
            setProxyFor(undefined)
          }}
        />
      )}
    </>
  )
}
