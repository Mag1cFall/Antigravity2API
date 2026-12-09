import { ChevronLeft } from 'lucide-react'
import { useMemo, useState } from 'react'

import { Button } from '@/components/ui/button'
import { Deferred } from '@/components/ui/deferred'
import { Dialog, DialogContent, usePresence } from '@/components/ui/dialog'
import { SearchInput } from '@/components/ui/search-input'
import { useAccounts } from '@/features/accounts/queries'
import type { Account } from '@/features/accounts/types'
import { ModelDetailView, type ModelInfo } from '@/features/models/ModelDetail'
import { useModels } from '@/features/models/queries'
import { kindOf } from '@/features/models/types'
import { groups, nameOf, type QuotaGroup } from '@/features/quota/quota'
import { useSettings } from '@/features/settings/queries'
import { parseMapping } from '@/features/settings/schema'
import { fill, useMessages } from '@/lib/i18n'

// ModelSection 是账户模型按额度组或用途分成的组
export interface ModelSection {
  key: string
  title: string
  items: ModelInfo[]
}

// groupAccountModels 把账户模型按对话额度组、生图、语音转写与代码补全分组
export function groupAccountModels(
  list: ModelInfo[],
  q: ReturnType<typeof useMessages<'quota'>>,
  mm: ReturnType<typeof useMessages<'models'>>,
): ModelSection[] {
  const chat = list.filter((model) => kindOf(model) === 'chat')
  const chatGroups = [...new Set(chat.map((model) => model.quota_group ?? 'gemini'))].sort(
    (a, b) =>
      (groups.indexOf(a as QuotaGroup) + 1 || groups.length + 1) -
      (groups.indexOf(b as QuotaGroup) + 1 || groups.length + 1),
  )
  const kindTitles = {
    image: mm.kindImage,
    transcription: mm.kindTranscription,
    completion: mm.kindCompletion,
  }
  return [
    ...chatGroups.map((group) => ({
      key: group,
      title: nameOf(q, group),
      items: chat.filter((model) => (model.quota_group ?? 'gemini') === group),
    })),
    ...(['image', 'transcription', 'completion'] as const).map((kind) => ({
      key: kind,
      title: kindTitles[kind],
      items: list.filter((model) => kindOf(model) === kind),
    })),
  ].filter((section) => section.items.length > 0)
}

// AccountModelsDialog 是单账户模型浏览器：左侧按分组列出并支持搜索，右侧复用 ModelDetailView 展示所选模型详情，窄屏下在列表与详情间切换
export function AccountModelsDialog({
  account,
  models,
  selectedId,
  returnFocus,
  onSelect,
  onClose,
}: {
  account: Account
  models: ModelInfo[]
  selectedId: string | undefined
  returnFocus?: HTMLElement | undefined
  onSelect: (id: string) => void
  onClose: () => void
}) {
  const open = selectedId !== undefined
  const mounted = usePresence(open)
  const [retainedId, setRetainedId] = useState(selectedId)
  if (selectedId !== undefined && selectedId !== retainedId) setRetainedId(selectedId)
  const shownId = selectedId ?? (mounted ? retainedId : undefined)
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose()
      }}
    >
      {mounted && shownId !== undefined && (
        <AccountModelsDialogBody
          account={account}
          models={models}
          selectedId={shownId}
          returnFocus={returnFocus}
          onSelect={onSelect}
        />
      )}
    </Dialog>
  )
}

// AccountModelsDialogBody 只在对话框打开时挂载，避免账户详情抽屉打开时同步计算模型目录与分组
function AccountModelsDialogBody({
  account,
  models,
  selectedId,
  returnFocus,
  onSelect,
}: {
  account: Account
  models: ModelInfo[]
  selectedId: string
  returnFocus?: HTMLElement | undefined
  onSelect: (id: string) => void
}) {
  const m = useMessages('accounts')
  const mm = useMessages('models')
  const q = useMessages('quota')
  const app = useMessages('app')
  const catalog = useModels()
  const accounts = useAccounts()
  const settings = useSettings()
  const [query, setQuery] = useState('')
  const [mobileDetail, setMobileDetail] = useState(true)

  const catalogById = useMemo(
    () => new Map((catalog.data?.models ?? []).map((item) => [item.id, item])),
    [catalog.data],
  )
  const ready = useMemo(
    () => (accounts.data?.accounts ?? []).filter((item) => item.state === 'ready').length,
    [accounts.data],
  )
  const aliases = useMemo(
    () =>
      new Map(
        parseMapping(settings.data?.values.MODEL_MAPPING ?? '').map((item) => [
          item.alias,
          item.model,
        ]),
      ),
    [settings.data],
  )

  const allSections = useMemo(() => groupAccountModels(models, q, mm), [models, q, mm])
  const needle = query.trim().toLowerCase()
  const filteredSections = useMemo(() => {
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

  const visible = useMemo(
    () => filteredSections.flatMap((section) => section.items),
    [filteredSections],
  )
  const active = useMemo(
    () => visible.find((item) => item.id === selectedId) ?? visible[0],
    [visible, selectedId],
  )
  const enrichedActive = useMemo<ModelInfo | undefined>(() => {
    if (!active) return undefined
    const shared = catalogById.get(active.id)
    if (!shared) return active
    const description = active.description ?? shared.description
    return {
      ...shared,
      ...active,
      ...(description ? { description } : {}),
      accounts: shared.accounts,
    }
  }, [active, catalogById])

  const activeGroup = enrichedActive?.quota_group ?? ''
  const cooldownUntil = activeGroup ? account.cooldown?.[activeGroup] : undefined
  const exhaustedUntil = activeGroup ? account.exhausted?.[activeGroup] : undefined

  return (
    <DialogContent
      width={models.length > 1 ? 'detail' : 'normal'}
      overlayClassName="z-modal"
      title={account.id}
      description={fill(m.detailModelsCount, { count: models.length })}
      closeLabel={app.closeDialog}
      {...(returnFocus ? { returnFocus } : {})}
    >
      {models.length > 1 ? (
        <div className="flex h-[min(520px,calc(100dvh-200px))] min-h-[320px] overflow-hidden rounded-md border border-border">
          <div
            className={
              'flex min-w-0 flex-1 flex-col border-border sm:w-[256px] sm:flex-none sm:border-r ' +
              (mobileDetail ? 'max-sm:hidden' : '')
            }
          >
            <div className="shrink-0 border-b border-border p-2">
              <SearchInput
                clearLabel={app.clearSearch}
                aria-label={mm.search}
                placeholder={mm.search}
                value={query}
                onChange={(event) => {
                  setQuery(event.target.value)
                }}
              />
            </div>
            <div className="min-h-0 flex-1 [scrollbar-gutter:stable] overflow-y-auto p-2">
              <Deferred delay={1}>
                {filteredSections.length === 0 ? (
                  <div className="flex flex-col items-center gap-2 px-3 py-8 text-center">
                    <p className="text-sm text-foreground-muted">{mm.noMatchTitle}</p>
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
                  <div className="flex flex-col gap-3">
                    {filteredSections.map((section) => (
                      <section key={section.key}>
                        <h4 className="sticky top-0 z-sticky flex items-center justify-between bg-surface px-2 py-1 text-xs font-medium text-foreground-muted">
                          <span>{section.title}</span>
                          <span className="tabular-nums">{section.items.length}</span>
                        </h4>
                        <ul aria-label={section.title} className="flex flex-col gap-1">
                          {section.items.map((item) => {
                            const current = active?.id === item.id
                            return (
                              <li key={item.id}>
                                <button
                                  type="button"
                                  aria-current={current ? 'true' : undefined}
                                  onClick={() => {
                                    onSelect(item.id)
                                    setMobileDetail(true)
                                  }}
                                  className={
                                    'flex w-full min-w-0 flex-col rounded-sm px-2 py-2 text-left transition-colors ' +
                                    (current
                                      ? 'bg-primary-soft text-primary'
                                      : 'text-foreground hover:bg-hover')
                                  }
                                >
                                  <span className="truncate text-sm font-medium">
                                    {item.name || item.id}
                                  </span>
                                  <code
                                    className={
                                      'truncate font-mono text-xs ' +
                                      (current ? 'text-primary/80' : 'text-foreground-muted')
                                    }
                                  >
                                    {item.id}
                                  </code>
                                </button>
                              </li>
                            )
                          })}
                        </ul>
                      </section>
                    ))}
                  </div>
                )}
              </Deferred>
            </div>
          </div>
          <div
            className={
              'min-w-0 flex-1 [scrollbar-gutter:stable] overflow-y-auto p-4 ' +
              (mobileDetail ? '' : 'max-sm:hidden')
            }
          >
            <button
              type="button"
              onClick={() => {
                setMobileDetail(false)
              }}
              className="mb-3 inline-flex items-center gap-1 text-xs font-medium text-primary hover:text-primary-hover sm:hidden"
            >
              <ChevronLeft size={14} aria-hidden />
              {mm.backToList}
            </button>
            {enrichedActive ? (
              <ModelDetailView
                model={enrichedActive}
                alias={aliases.get(enrichedActive.id)}
                ready={ready}
                cooldownUntil={cooldownUntil}
                exhaustedUntil={exhaustedUntil}
              />
            ) : (
              <p className="py-8 text-center text-sm text-foreground-muted">{mm.noMatchTitle}</p>
            )}
          </div>
        </div>
      ) : enrichedActive ? (
        <ModelDetailView
          model={enrichedActive}
          alias={aliases.get(enrichedActive.id)}
          ready={ready}
          cooldownUntil={cooldownUntil}
          exhaustedUntil={exhaustedUntil}
        />
      ) : null}
    </DialogContent>
  )
}
