import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { useVirtualizer } from '@tanstack/react-virtual'
import { ChevronRight, LoaderCircle, ScrollText, X } from 'lucide-react'
import { memo, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router'

import { logsKey, useConnection, useRunning } from '@/app/events'
import { Button } from '@/components/ui/button'
import { Card, CardToolbar } from '@/components/ui/card'
import { Deferred } from '@/components/ui/deferred'
import { SearchInput } from '@/components/ui/search-input'
import { Segmented } from '@/components/ui/segmented'
import { Select } from '@/components/ui/select'
import { EmptyState, ErrorState, Loading } from '@/components/ui/states'
import { Switch } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { matchLog, type MinimumLevel, parseLogFilter, requestStages } from '@/features/logs/filter'
import { parseLogEntry } from '@/features/logs/parse'
import type { LogEntry, LogLevel, LogPage } from '@/features/logs/types'
import { rangeQuery } from '@/features/usage/queries'
import { api, errorMessage } from '@/lib/api'
import { dateFormat, formatElapsed, type Locale } from '@/lib/format'
import { fill, useI18n, useMessages } from '@/lib/i18n'
import { changeParams } from '@/lib/params'
import { useNow } from '@/lib/time'

// levelBadgeClass 是日志级别气泡的颜色
const levelBadgeClass: Record<LogLevel, string> = {
  DEBUG: 'border-border bg-muted text-foreground-subtle',
  INFO: 'border-primary/30 bg-info-soft text-primary',
  WARN: 'border-warning/40 bg-warning-soft text-warning-text',
  ERROR: 'border-error/40 bg-error-soft text-error-text',
}

// statusBadgeClass 返回 HTTP 状态码气泡的颜色
function statusBadgeClass(status: number) {
  if (status >= 500) return 'border-error/40 bg-error-soft text-error-text'
  if (status >= 400) return 'border-warning/40 bg-warning-soft text-warning-text'
  return 'border-success/40 bg-success-soft text-success-text'
}

// LogLine 是一条结构化日志：消息使用正文字体，状态码为彩色气泡，字段块不跨行拆开，内部字段（复用、空闲、代理等）收进展开详情，主行最多两行
const LogLine = memo(function LogLine({
  entry,
  locale,
  timeFormat,
  viewRequestLabel,
  detailsLabel,
  collapseLabel,
}: {
  entry: LogEntry
  locale: Locale
  timeFormat: Intl.DateTimeFormat
  viewRequestLabel: string
  detailsLabel: string
  collapseLabel: string
}) {
  const [open, setOpen] = useState(false)
  const parsed = useMemo(() => parseLogEntry(entry, locale), [entry, locale])
  const hasDetails =
    parsed.details.length > 0 ||
    parsed.fields.length > 4 ||
    parsed.fields.some((field) => field.value.length > 48)
  const visibleFields = parsed.fields.slice(0, 4)
  const extraFields = parsed.fields.slice(4)
  return (
    <div
      className={
        'grid grid-cols-[auto_auto_minmax(0,1fr)] gap-x-3 border-b border-border px-4 py-[5px] text-xs sm:grid-cols-log ' +
        (entry.level === 'ERROR'
          ? 'bg-error-soft'
          : entry.level === 'WARN'
            ? 'bg-warning-soft'
            : 'hover:bg-muted/60')
      }
    >
      <span className="font-mono text-foreground-subtle tabular-nums">
        {timeFormat.format(new Date(entry.time))}
      </span>
      <span
        className={
          'inline-flex h-[18px] w-fit items-center self-start rounded-sm border px-1 font-mono text-[11px] leading-4 font-semibold ' +
          levelBadgeClass[entry.level]
        }
      >
        {entry.level}
      </span>
      {entry.source.length > 16 ? (
        <Tooltip label={entry.source}>
          <span className="truncate font-mono text-foreground-muted">{entry.source}</span>
        </Tooltip>
      ) : (
        <span className="truncate font-mono text-foreground-muted">{entry.source}</span>
      )}
      <div className="col-span-3 flex min-w-0 flex-col gap-1 sm:col-span-1">
        <div className="flex min-w-0 items-start gap-2">
          <div
            className={
              'flex min-w-0 flex-1 flex-wrap items-center gap-x-2 ' +
              (open ? '' : 'max-h-[40px] overflow-hidden')
            }
          >
            {parsed.status !== undefined && (
              <span
                className={
                  'inline-flex shrink-0 items-center rounded-sm border px-1 font-mono text-[11px] leading-4 font-semibold tabular-nums ' +
                  statusBadgeClass(parsed.status)
                }
              >
                {parsed.status}
              </span>
            )}
            <span className="min-w-0 font-sans text-xs font-medium text-foreground select-text">
              {parsed.message}
            </span>
            {visibleFields.map((field, index) => (
              <span
                key={index}
                className="inline-flex max-w-full shrink-0 items-baseline gap-1 rounded-sm bg-muted/70 px-1 leading-[18px] whitespace-nowrap select-text"
              >
                {field.key && <span className="font-sans text-foreground-muted">{field.key}</span>}
                <span className="max-w-[260px] truncate font-mono text-foreground">
                  {field.value}
                </span>
              </span>
            ))}
          </div>
          {(Boolean(entry.request_id) || hasDetails) && (
            <span className="flex shrink-0 items-center gap-2">
              {entry.request_id && (
                <Link
                  to={'/requests?id=' + encodeURIComponent(entry.request_id)}
                  className="shrink-0 font-sans text-primary hover:text-primary-hover"
                >
                  {viewRequestLabel}
                </Link>
              )}
              {hasDetails && (
                <button
                  type="button"
                  aria-expanded={open}
                  onClick={() => {
                    setOpen((current) => !current)
                  }}
                  className="inline-flex shrink-0 items-center font-sans text-foreground-muted hover:text-foreground"
                >
                  <ChevronRight
                    size={12}
                    aria-hidden
                    className={'transition-transform ' + (open ? 'rotate-90' : '')}
                  />
                  {open ? collapseLabel : detailsLabel}
                </button>
              )}
            </span>
          )}
        </div>
        {open && hasDetails && (
          <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-1 rounded-sm border border-border bg-surface/80 px-3 py-2 text-xs select-text">
            {[
              ...parsed.fields.filter((f, idx) => f.value.length > 48 && idx < 4),
              ...extraFields,
              ...parsed.details,
            ].map((item, index) => (
              <div key={index} className="contents">
                <dt className="font-sans text-foreground-muted">{item.key ?? '—'}</dt>
                <dd className="font-mono break-all whitespace-pre-wrap text-foreground">
                  {item.value}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </div>
    </div>
  )
})

// logKeys 是各条实时日志在虚拟列表中的键，日志缓存满后整体前移时每条日志的键不变
const logKeys = new WeakMap<LogEntry, number>()

// nextLogKey 是下一条实时日志的键
let nextLogKey = 0

// logKey 返回实时日志的虚拟列表键，第一次遇到的日志分配新键
function logKey(entry: LogEntry) {
  let key = logKeys.get(entry)
  if (key === undefined) {
    key = nextLogKey++
    logKeys.set(entry, key)
  }
  return key
}

// reducedMotion 判断系统是否要求减少动态效果
function reducedMotion() {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

// RunningStrip 是实时日志上方的进行中请求：模型、账户、已运行秒数与最近一条进度日志所写的阶段，仅在有进行中请求时每秒更新
function RunningStrip({ logs }: { logs: LogEntry[] }) {
  const m = useMessages('logs')
  const { locale } = useI18n()
  const running = useRunning()
  const now = useNow(1000, running.length > 0)
  const runningIds = useMemo(() => new Set(running.map((item) => item.id)), [running])
  const stages = useMemo(
    () =>
      runningIds.size > 0 ? requestStages(logs, runningIds, locale) : new Map<string, string>(),
    [logs, runningIds, locale],
  )
  if (running.length === 0) return null
  return (
    <ul aria-label={m.runningLabel} className="flex flex-col border-b border-border">
      {running.map((record) => (
        <li
          key={record.id}
          className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-t border-border bg-info-soft/50 px-4 py-[6px] text-xs first:border-t-0"
        >
          <LoaderCircle size={12} aria-hidden className="shrink-0 animate-spin text-primary" />
          <span className="font-mono">{record.model}</span>
          <span className="text-foreground-muted">{record.account || '—'}</span>
          <span className="text-foreground">
            {fill(m.runningFor, {
              time: formatElapsed(now.getTime() - Date.parse(record.time), locale),
            })}
          </span>
          {stages.get(record.id) && (
            <span className="min-w-0 truncate text-warning-text">{stages.get(record.id)}</span>
          )}
          <Link
            to={'/requests?id=' + encodeURIComponent(record.id)}
            className="ml-auto text-primary hover:text-primary-hover"
          >
            {m.viewRequest}
          </Link>
        </li>
      ))}
    </ul>
  )
}

// savedRanges 是已保存日志的时间范围
const savedRanges = { '24h': 86_400_000, '7d': 604_800_000, '30d': 2_592_000_000 }
type SavedRange = keyof typeof savedRanges

// savedQuery 是 GET /api/logs 的查询参数，范围截止到当前时间，before 为 0 时从最新一条开始
function savedQuery(
  range: SavedRange,
  errorsOnly: boolean,
  q: string,
  requestId: string,
  before: number,
) {
  const query = rangeQuery(savedRanges[range])
  query.set('limit', '100')
  if (errorsOnly) query.set('level', 'ERROR')
  if (q.trim()) query.set('q', q.trim())
  if (requestId) query.set('request_id', requestId)
  if (before) query.set('before', String(before))
  return query
}

// SavedLogs 检索写入账本的 WARN 以上日志，按时间范围、级别、请求 ID 与关键词筛选，条件保存在 URL；toolbar 是视图切换等通用控件
function SavedLogs({ toolbar }: { toolbar: ReactNode }) {
  const m = useMessages('logs')
  const app = useMessages('app')
  const { locale } = useI18n()
  const [params, setParams] = useSearchParams()
  const range =
    (Object.keys(savedRanges) as SavedRange[]).find((key) => key === params.get('range')) ?? '24h'
  const errorsOnly = params.get('level') === 'ERROR'
  const q = params.get('q') ?? ''
  const requestId = params.get('request_id') ?? ''
  const logs = useInfiniteQuery({
    queryKey: ['saved-logs', range, errorsOnly, q, requestId],
    queryFn: ({ pageParam }) =>
      api<LogPage>(
        '/api/logs?' + savedQuery(range, errorsOnly, q, requestId, pageParam).toString(),
      ),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_before,
  })
  const timeFormat = dateFormat(locale, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
  const entries = logs.data?.pages.flatMap((page) => page.items) ?? []
  return (
    <Card>
      <CardToolbar>
        {toolbar}
        <Segmented
          label={m.range}
          value={range}
          onValueChange={(value) => {
            changeParams(setParams, { range: value === '24h' ? '' : value })
          }}
          options={[
            { value: '24h', label: m.range24h },
            { value: '7d', label: m.range7d },
            { value: '30d', label: m.range30d },
          ]}
        />
        <Segmented
          label={m.filterLevel}
          value={errorsOnly ? 'ERROR' : 'WARN'}
          onValueChange={(value) => {
            changeParams(setParams, { level: value === 'ERROR' ? 'ERROR' : '' })
          }}
          options={[
            { value: 'WARN', label: m.warn },
            { value: 'ERROR', label: m.error },
          ]}
        />
        {requestId && (
          <Button
            size="sm"
            aria-label={fill(m.clearRequest, { id: requestId })}
            onClick={() => {
              changeParams(setParams, { request_id: '' })
            }}
          >
            <span className="font-mono">{requestId}</span>
            <X size={16} aria-hidden />
          </Button>
        )}
        <SearchInput
          clearLabel={app.clearSearch}
          aria-label={m.searchSaved}
          placeholder={m.searchSaved}
          value={q}
          onChange={(event) => {
            changeParams(setParams, { q: event.target.value })
          }}
          className="max-w-field min-w-[200px] flex-[1_1_240px]"
        />
      </CardToolbar>
      {logs.isPending ? (
        <Loading label={m.loading} />
      ) : logs.isError ? (
        <ErrorState
          title={m.loadFailed}
          error={logs.error}
          retryLabel={m.retry}
          onRetry={() => void logs.refetch()}
        />
      ) : entries.length === 0 ? (
        <EmptyState
          icon={<ScrollText size={20} aria-hidden />}
          title={m.savedEmptyTitle}
          description={m.savedEmptyDescription}
        />
      ) : (
        <div className="flex flex-col">
          {entries.map((entry, index) => (
            <LogLine
              key={entry.seq ?? index}
              entry={entry}
              locale={locale}
              timeFormat={timeFormat}
              viewRequestLabel={m.viewRequest}
              detailsLabel={app.details}
              collapseLabel={app.collapse}
            />
          ))}
          {logs.hasNextPage && (
            <div className="px-4 py-3">
              <Button
                size="sm"
                loading={logs.isFetchingNextPage}
                onClick={() => {
                  void logs.fetchNextPage()
                }}
              >
                {m.older}
              </Button>
            </div>
          )}
        </div>
      )}
    </Card>
  )
}

// LiveToolbar 是实时日志卡片顶部筛选栏，独立记忆化以避免每条新日志触发 Radix Select/Segmented 重渲染
const LiveToolbar = memo(function LiveToolbar({
  sources,
  source,
  level,
  q,
  onViewChange,
  onSourceChange,
  onLevelChange,
  onQChange,
}: {
  sources: string[]
  source: string
  level: MinimumLevel
  q: string
  onViewChange: (view: 'live' | 'saved') => void
  onSourceChange: (source: string) => void
  onLevelChange: (level: MinimumLevel) => void
  onQChange: (q: string) => void
}) {
  const m = useMessages('logs')
  const app = useMessages('app')
  const levelLabels: Record<MinimumLevel, string> = {
    all: m.all,
    INFO: m.info,
    WARN: m.warn,
    ERROR: m.error,
  }
  return (
    <CardToolbar>
      <Segmented
        label={m.view}
        value="live"
        onValueChange={onViewChange}
        options={[
          { value: 'live', label: m.live },
          { value: 'saved', label: m.saved },
        ]}
      />
      <Select
        label={m.source}
        size="sm"
        className="max-w-field max-sm:flex-1"
        value={source || 'all'}
        onValueChange={onSourceChange}
        options={[
          { value: 'all', label: m.allSources },
          ...sources.map((item) => ({ value: item, label: item })),
        ]}
      />
      <Segmented
        label={m.filterLevel}
        value={level}
        onValueChange={onLevelChange}
        options={(['all', 'INFO', 'WARN', 'ERROR'] as const).map((value) => ({
          value,
          label: levelLabels[value],
        }))}
      />
      <SearchInput
        clearLabel={app.clearSearch}
        aria-label={m.search}
        placeholder={m.search}
        value={q}
        onChange={(event) => {
          onQChange(event.target.value)
        }}
        className="max-w-field min-w-[200px] flex-[1_1_240px]"
      />
    </CardToolbar>
  )
})

// LogsPage 是服务日志：实时尾随与已保存日志检索，视图与筛选条件保存在 URL；实时日志区占满页面剩余高度，上方列出进行中的请求，重新打开跟随时平滑滚到最新
export function LogsPage() {
  const m = useMessages('logs')
  const app = useMessages('app')
  const { locale } = useI18n()
  const connection = useConnection()
  const client = useQueryClient()
  const lastTop = useRef(0)
  const [params, setParams] = useSearchParams()
  const { level, source, q } = parseLogFilter(params)
  const [follow, setFollow] = useState(true)
  const resumed = useRef(false)
  const scrollRef = useRef<HTMLDivElement>(null)
  const logs = useQuery({
    queryKey: logsKey,
    queryFn: () => client.getQueryData<LogEntry[]>(logsKey) ?? [],
    staleTime: Number.POSITIVE_INFINITY,
  })
  const all = useMemo(() => logs.data ?? [], [logs.data])
  const visible = useMemo(() => {
    if (level === 'all' && !source && !q) return all
    return all.filter((entry) => matchLog(entry, { level, source, q }, locale))
  }, [all, level, source, q, locale])
  const sourcesRef = useRef<string[]>([])
  const sources = useMemo(() => {
    const next = new Set<string>()
    for (const entry of all) next.add(entry.source)
    const prev = sourcesRef.current
    if (next.size === prev.length && prev.every((item) => next.has(item))) return prev
    const sorted = [...next].sort()
    sourcesRef.current = sorted
    return sorted
  }, [all])
  const virtualizer = useVirtualizer({
    count: visible.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 31,
    getItemKey: (index) => {
      const entry = visible[index]
      return entry ? logKey(entry) : index
    },
    overscan: 6,
  })
  const timeFormat = useMemo(
    () =>
      dateFormat(locale, {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        fractionalSecondDigits: 3,
        hour12: false,
      }),
    [locale],
  )

  const totalSize = virtualizer.getTotalSize()
  const lastEntry = visible[visible.length - 1]
  useEffect(() => {
    const element = scrollRef.current
    if (!follow || !element) return
    if (!resumed.current && element.scrollHeight - element.scrollTop - element.clientHeight <= 1) {
      return
    }
    const behavior = resumed.current && !reducedMotion() ? 'smooth' : 'auto'
    resumed.current = false
    element.scrollTo({ top: element.scrollHeight, behavior })
  }, [follow, visible.length, totalSize, lastEntry])

  const onViewChange = useMemo(
    () => (value: 'live' | 'saved') => {
      setParams(value === 'saved' ? { view: 'saved' } : {}, { replace: true })
    },
    [setParams],
  )
  const onSourceChange = useMemo(
    () => (value: string) => {
      changeParams(setParams, { source: value === 'all' ? '' : value })
    },
    [setParams],
  )
  const onLevelChange = useMemo(
    () => (value: MinimumLevel) => {
      changeParams(setParams, { level: value === 'all' ? '' : value })
    },
    [setParams],
  )
  const onQChange = useMemo(
    () => (value: string) => {
      changeParams(setParams, { q: value })
    },
    [setParams],
  )
  const view = params.get('view') === 'saved' ? 'saved' : 'live'
  const viewSwitch = (
    <Segmented
      label={m.view}
      value={view}
      onValueChange={onViewChange}
      options={[
        { value: 'live', label: m.live },
        { value: 'saved', label: m.saved },
      ]}
    />
  )
  const settingsLink = (
    <Button size="sm" asChild>
      <Link to="/settings/logging">{m.levelSettings}</Link>
    </Button>
  )
  const clear = () => {
    const previous = all
    const before = previous.at(-1)?.time
    if (!before) return
    client.setQueryData<LogEntry[]>(logsKey, [])
    toast({
      tone: 'success',
      title: m.cleared,
      onCommit: () => {
        api('/api/logs?before=' + encodeURIComponent(before), {
          method: 'DELETE',
        }).catch((error: unknown) => {
          client.setQueryData<LogEntry[]>(logsKey, (current) => [...previous, ...(current ?? [])])
          toast({
            tone: 'error',
            title: fill(m.clearFailed, { message: errorMessage(error) }),
          })
        })
      },
      action: {
        label: m.undo,
        onClick: () => {
          client.setQueryData<LogEntry[]>(logsKey, (current) => [...previous, ...(current ?? [])])
        },
      },
    })
  }

  if (view === 'saved') {
    return (
      <>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="text-sm text-foreground-muted">{m.savedDescription}</p>
          {settingsLink}
        </div>
        <SavedLogs toolbar={viewSwitch} />
      </>
    )
  }

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm text-foreground-muted">{m.description}</p>
        <div className="flex flex-wrap items-center gap-3">
          <span className="text-sm text-foreground-muted">
            {fill(m.count, { shown: visible.length, total: all.length })}
          </span>
          <label className="flex items-center gap-2 text-sm">
            <Switch
              checked={follow}
              onCheckedChange={(value) => {
                resumed.current = value
                setFollow(value)
              }}
            />
            {m.follow}
          </label>
          <Tooltip disabledReason={all.length === 0 && m.clearEmpty}>
            <Button size="sm" disabled={all.length === 0} onClick={clear}>
              {m.clear}
            </Button>
          </Tooltip>
          {settingsLink}
        </div>
      </div>
      <Card className={visible.length > 0 ? 'flex-1' : undefined}>
        <LiveToolbar
          sources={sources}
          source={source}
          level={level}
          q={q}
          onViewChange={onViewChange}
          onSourceChange={onSourceChange}
          onLevelChange={onLevelChange}
          onQChange={onQChange}
        />
        <RunningStrip logs={all} />
        {visible.length === 0 ? (
          all.length === 0 && connection === 'connecting' ? (
            <Loading label={m.loading} />
          ) : all.length === 0 && connection === 'closed' ? (
            <ErrorState title={m.liveFailed} error={m.liveFailedDescription} retryLabel={m.retry} />
          ) : all.length === 0 ? (
            <EmptyState
              icon={<ScrollText size={20} aria-hidden />}
              title={m.emptyTitle}
              description={m.emptyDescription}
            />
          ) : (
            <EmptyState
              icon={<ScrollText size={20} aria-hidden />}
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
          )
        ) : (
          <div
            ref={scrollRef}
            role="log"
            aria-label={m.title}
            tabIndex={0}
            onScroll={(event) => {
              const element = event.currentTarget
              const atBottom = element.scrollHeight - element.scrollTop - element.clientHeight < 48
              if (element.scrollTop < lastTop.current && !atBottom && follow) setFollow(false)
              lastTop.current = element.scrollTop
            }}
            className="min-h-[320px] flex-1 [scrollbar-gutter:stable] overflow-y-auto contain-size"
          >
            <div className="relative w-full" style={{ height: totalSize }}>
              <Deferred delay={1}>
                {virtualizer.getVirtualItems().map((item) => {
                  const entry = visible[item.index]
                  if (!entry) return null
                  const dpr = window.devicePixelRatio || 1
                  const top = Math.round(item.start * dpr) / dpr
                  return (
                    <div
                      key={item.key}
                      data-index={item.index}
                      ref={virtualizer.measureElement}
                      className="absolute inset-x-0 top-0"
                      style={{ transform: `translateY(${String(top)}px)` }}
                    >
                      <LogLine
                        entry={entry}
                        locale={locale}
                        timeFormat={timeFormat}
                        viewRequestLabel={m.viewRequest}
                        detailsLabel={app.details}
                        collapseLabel={app.collapse}
                      />
                    </div>
                  )
                })}
              </Deferred>
            </div>
          </div>
        )}
      </Card>
    </>
  )
}
