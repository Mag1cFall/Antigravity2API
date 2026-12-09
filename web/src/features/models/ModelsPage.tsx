import { Boxes } from 'lucide-react'
import { Link, useSearchParams } from 'react-router'

import { Button } from '@/components/ui/button'
import { Card, CardToolbar } from '@/components/ui/card'
import { CopyButton } from '@/components/ui/copy-button'
import { SearchInput } from '@/components/ui/search-input'
import { Segmented } from '@/components/ui/segmented'
import { EmptyState, ErrorState, Loading } from '@/components/ui/states'
import { stackThird, Table, Td, Th } from '@/components/ui/table'
import { Tooltip } from '@/components/ui/tooltip'
import { useAccounts } from '@/features/accounts/queries'
import {
  ModelGroupBadge,
  ModelKindBadge,
  ThinkingLevels,
  TokenLimit,
} from '@/features/models/ModelDetail'
import { ApiSwitch, ModelAccountsButton } from '@/features/models/ModelSettings'
import { useModels } from '@/features/models/queries'
import { type Model } from '@/features/models/types'
import { compareBuckets, groups } from '@/features/quota/quota'
import { useSettings } from '@/features/settings/queries'
import { parseMapping } from '@/features/settings/schema'
import { fill, useMessages } from '@/lib/i18n'
import { changeParams } from '@/lib/params'

// ModelRow 是模型表的一行，宽度小于 640px 时额度组标签显示在名称旁
function ModelRow({
  model,
  alias,
  ready,
}: {
  model: Model
  alias: string | undefined
  ready: number
}) {
  const m = useMessages('models')
  const group = model.quota_group ?? ''
  return (
    <tr>
      <Td className="max-sm:basis-full">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="min-w-0 text-sm font-medium break-words">{model.name || model.id}</span>
          {alias && (
            <span className="inline-flex h-icon shrink-0 items-center rounded-sm bg-warning-soft px-2 font-mono text-xs text-warning-text">
              {fill(m.alias, { target: alias })}
            </span>
          )}
          <ModelKindBadge model={model} />
          {group && (
            <span className="hidden max-sm:inline-flex">
              <ModelGroupBadge group={group} />
            </span>
          )}
        </div>
        <div className="flex min-w-0 items-center gap-1">
          <code className="truncate font-mono text-xs text-foreground-muted">{model.id}</code>
          <CopyButton value={model.id} label={m.copyId + ' ' + model.id} copiedLabel={m.copied} />
        </div>
      </Td>
      <Td className="max-sm:hidden">
        {group ? (
          <ModelGroupBadge group={group} />
        ) : (
          <span className="text-foreground-subtle">—</span>
        )}
      </Td>
      <Td label={m.context} className={'text-right max-sm:text-left ' + stackThird}>
        <TokenLimit value={model.input_token_limit} />
      </Td>
      <Td label={m.output} className={'text-right max-sm:text-left ' + stackThird}>
        <TokenLimit value={model.output_token_limit} />
      </Td>
      <Td
        label={m.pricing}
        className="text-right max-sm:order-1 max-sm:basis-full max-sm:text-left"
      >
        {model.pricing ? (
          <Tooltip
            label={fill(m.pricingValue, {
              input: '$' + String(model.pricing.input),
              cached: '$' + String(model.pricing.cached),
              output: '$' + String(model.pricing.output),
            })}
          >
            <span className="tabular-nums">
              {'$' + String(model.pricing.input) + ' / $' + String(model.pricing.output)}
            </span>
          </Tooltip>
        ) : (
          <span className="text-foreground-subtle">{m.pricingNone}</span>
        )}
      </Td>
      <Td label={m.thinking} className="max-sm:order-1 max-sm:basis-full">
        <ThinkingLevels
          levels={model.thinking_levels}
          defaultLevel={model.default_thinking_level}
        />
      </Td>
      <Td label={m.accounts} className={'text-right max-sm:text-left ' + stackThird}>
        <ModelAccountsButton model={model}>
          {model.accounts > 0 ? (
            <span>
              {model.accounts}
              <span className="text-foreground-subtle"> / {ready}</span>
            </span>
          ) : (
            <Tooltip label={m.noAccounts}>
              <span className="text-error-text">0 / {ready}</span>
            </Tooltip>
          )}
        </ModelAccountsButton>
      </Td>
      <Td label={m.apiColumn} className={'text-right max-sm:text-left ' + stackThird}>
        <ApiSwitch model={model} />
      </Td>
    </tr>
  )
}

// ModelsPage 是模型目录：按额度组筛选（带模型数）与搜索，列出上下文、输出上限、思考档位与可用账户，宽度小于 640px 时每个模型一张卡片
export function ModelsPage() {
  const m = useMessages('models')
  const q = useMessages('quota')
  const app = useMessages('app')
  const models = useModels()
  const accounts = useAccounts()
  const settings = useSettings()
  const [params, setParams] = useSearchParams()
  const query = params.get('q') ?? ''
  const group = groups.find((value) => value === params.get('group')) ?? 'all'
  const list = models.data?.models ?? []
  const ready = (accounts.data?.accounts ?? []).filter(
    (account) => account.state === 'ready',
  ).length
  const aliases = new Map(
    parseMapping(settings.data?.values.MODEL_MAPPING ?? '').map((item) => [item.alias, item.model]),
  )
  const needle = query.trim().toLowerCase()
  const visible = list
    .filter((model) => group === 'all' || model.quota_group === group)
    .filter(
      (model) =>
        !needle ||
        model.id.toLowerCase().includes(needle) ||
        model.name.toLowerCase().includes(needle),
    )
    .map((model, index) => ({ model, index }))
    .sort(
      (a, b) =>
        Number(aliases.has(a.model.id)) - Number(aliases.has(b.model.id)) ||
        compareBuckets(
          { group: a.model.quota_group ?? '', window: '' },
          { group: b.model.quota_group ?? '', window: '' },
        ) ||
        a.index - b.index,
    )
    .map(({ model }) => model)
  return (
    <Card>
      {models.isError ? (
        <ErrorState
          title={m.loadFailed}
          error={models.error}
          retryLabel={app.retry}
          onRetry={() => void models.refetch()}
        />
      ) : !models.isPending && list.length === 0 ? (
        <EmptyState
          icon={<Boxes size={20} aria-hidden />}
          title={m.emptyTitle}
          description={m.emptyDescription}
          action={
            <Button asChild>
              <Link to="/accounts">{m.goAccounts}</Link>
            </Button>
          }
        />
      ) : (
        <>
          <CardToolbar>
            <Segmented
              label={m.group}
              value={group}
              onValueChange={(value) => {
                changeParams(setParams, { group: value === 'all' ? '' : value })
              }}
              options={[
                {
                  value: 'all',
                  label: models.isPending ? m.all : m.all + ' ' + String(list.length),
                },
                ...groups.map((value) => ({
                  value,
                  label: models.isPending
                    ? q[value]
                    : q[value] +
                      ' ' +
                      String(list.filter((model) => model.quota_group === value).length),
                })),
              ]}
            />
            <SearchInput
              clearLabel={app.clearSearch}
              aria-label={m.search}
              placeholder={m.search}
              value={query}
              onChange={(event) => {
                changeParams(setParams, { q: event.target.value })
              }}
              className="w-full max-w-field sm:ml-auto"
            />
          </CardToolbar>
          {models.isPending ? (
            <Loading label={app.loading} rows={6} />
          ) : visible.length === 0 ? (
            <EmptyState
              icon={<Boxes size={20} aria-hidden />}
              title={m.noMatchTitle}
              description={m.noMatchDescription}
              action={
                <Button
                  onClick={() => {
                    setParams({}, { replace: true })
                  }}
                >
                  {m.clear}
                </Button>
              }
            />
          ) : (
            <Table label={m.title} fixed stack minWidth={860}>
              <colgroup>
                <col />
                <col className="w-[140px]" />
                <col className="w-[104px]" />
                <col className="w-[104px]" />
                <col className="w-[112px]" />
                <col className="w-[200px]" />
                <col className="w-[112px]" />
                <col className="w-[72px]" />
              </colgroup>
              <thead>
                <tr>
                  <Th>{m.model}</Th>
                  <Th>{m.group}</Th>
                  <Th className="text-right">{m.context}</Th>
                  <Th className="text-right">{m.output}</Th>
                  <Th className="text-right">
                    <Tooltip label={m.pricingHint}>
                      <span>{m.pricing}</span>
                    </Tooltip>
                  </Th>
                  <Th>{m.thinking}</Th>
                  <Th className="text-right">
                    <Tooltip label={m.accountsHint}>
                      <span>{m.accounts}</span>
                    </Tooltip>
                  </Th>
                  <Th className="text-right">
                    <Tooltip label={m.apiColumnHint}>
                      <span>{m.apiColumn}</span>
                    </Tooltip>
                  </Th>
                </tr>
              </thead>
              <tbody>
                {visible.map((model) => (
                  <ModelRow
                    key={model.id}
                    model={model}
                    alias={aliases.get(model.id)}
                    ready={ready}
                  />
                ))}
              </tbody>
            </Table>
          )}
        </>
      )}
    </Card>
  )
}
