import { CopyButton } from '@/components/ui/copy-button'
import { Tooltip } from '@/components/ui/tooltip'
import { kindOf, type Model } from '@/features/models/types'
import { nameOf } from '@/features/quota/quota'
import { formatFullDateTime, formatNumber, formatTokens } from '@/lib/format'
import { fill, useI18n, useMessages } from '@/lib/i18n'

// ModelInfo 是模型目录与单账户目录共用的模型信息，accounts 在单账户目录中可选
export type ModelInfo = Omit<Model, 'accounts'> & { accounts?: number }

// groupTone 是额度组标签的颜色
const groupTone: Record<string, string> = {
  gemini: 'bg-info-soft text-primary',
  '3p': 'bg-violet-soft text-violet',
}

// ModelGroupBadge 显示模型所属的额度组标签
export function ModelGroupBadge({ group }: { group: string | undefined }) {
  const q = useMessages('quota')
  if (!group) return null
  return (
    <span
      className={
        'inline-flex h-icon items-center rounded-sm px-2 text-xs font-medium whitespace-nowrap ' +
        (groupTone[group] ?? 'bg-muted text-foreground-muted')
      }
    >
      {nameOf(q, group)}
    </span>
  )
}

// ModelKindBadge 显示非对话模型的用途标签（生图、语音转写或代码补全）
export function ModelKindBadge({ model }: { model: Pick<Model, 'capabilities'> }) {
  const m = useMessages('models')
  const kind = kindOf(model)
  const label = {
    chat: '',
    image: m.kindImage,
    transcription: m.kindTranscription,
    completion: m.kindCompletion,
  }[kind]
  if (!label) return null
  return (
    <span className="inline-flex h-icon shrink-0 items-center rounded-sm bg-muted px-2 text-xs text-foreground-muted">
      {label}
    </span>
  )
}

// TokenLimit 是 token 上限的缩写显示，悬停显示精确数值
export function TokenLimit({ value }: { value: number | undefined }) {
  const m = useMessages('models')
  const { locale } = useI18n()
  if (!value) return <span className="text-foreground-subtle">—</span>
  return (
    <Tooltip label={fill(m.tokens, { count: formatNumber(value, locale) })}>
      <span>{formatTokens(value)}</span>
    </Tooltip>
  )
}

// ThinkingLevels 列出族模型支持的思考档位，默认档位以主色高亮
export function ThinkingLevels({
  levels,
  defaultLevel,
}: {
  levels: string[] | undefined
  defaultLevel: string | undefined
}) {
  const m = useMessages('models')
  if (!levels?.length) return <span className="text-foreground-subtle">—</span>
  return (
    <div className="flex flex-wrap gap-1">
      {levels.map((level) =>
        level === defaultLevel ? (
          <Tooltip key={level} label={fill(m.thinkingDefault, { level })}>
            <span className="inline-flex h-icon items-center rounded-sm bg-primary-soft px-2 font-mono text-xs font-medium text-primary">
              {level}
            </span>
          </Tooltip>
        ) : (
          <span
            key={level}
            className="inline-flex h-icon items-center rounded-sm bg-muted px-2 font-mono text-xs text-foreground-muted"
          >
            {level}
          </span>
        ),
      )}
    </div>
  )
}

// ModelDetailView 展示单个模型的完整详情：名称、ID 复制、标签、简介、上下文与输出上限、思考档位、能力、支持方法与可用账户数
export function ModelDetailView({
  model,
  alias,
  ready,
  cooldownUntil,
  exhaustedUntil,
}: {
  model: ModelInfo
  alias?: string | undefined
  ready?: number | undefined
  cooldownUntil?: string | undefined
  exhaustedUntil?: string | undefined
}) {
  const m = useMessages('models')
  const a = useMessages('accounts')
  const q = useMessages('quota')
  const { locale } = useI18n()
  const caps = model.capabilities ?? {}
  const capabilityList = [
    caps.thinking ? m.capThinking : '',
    caps.images ? m.capImages : '',
    caps.video ? m.capVideo : '',
    caps.tools ? m.capTools : '',
    caps.image_generation ? m.kindImage : '',
    caps.transcription ? m.kindTranscription : '',
    caps.completion ? m.kindCompletion : '',
  ].filter(Boolean)
  const description = model.description && model.description !== model.name ? model.description : ''
  const group = model.quota_group ?? ''

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <h3 className="text-base font-semibold wrap-anywhere">{model.name || model.id}</h3>
          <code className="mt-1 block font-mono text-xs wrap-anywhere text-foreground-muted">
            {model.id}
          </code>
        </div>
        <CopyButton value={model.id} label={m.copyId + ' ' + model.id} copiedLabel={m.copied} />
      </div>

      {(Boolean(group) || Boolean(alias) || kindOf(model) !== 'chat') && (
        <div className="flex flex-wrap items-center gap-2">
          <ModelGroupBadge group={group} />
          <ModelKindBadge model={model} />
          {alias && (
            <span className="inline-flex h-icon shrink-0 items-center rounded-sm bg-warning-soft px-2 font-mono text-xs text-warning-text">
              {fill(m.alias, { target: alias })}
            </span>
          )}
        </div>
      )}

      {description && <p className="text-sm wrap-anywhere text-foreground-muted">{description}</p>}

      {(cooldownUntil ?? exhaustedUntil) && (
        <div className="flex flex-col gap-1 rounded-md border border-warning/40 bg-warning-soft px-3 py-2 text-xs text-warning-text">
          {exhaustedUntil && (
            <p>
              {fill(a.detailExhaustedUntil, {
                group: nameOf(q, model.quota_group ?? 'gemini'),
                time: formatFullDateTime(new Date(exhaustedUntil), locale),
              })}
            </p>
          )}
          {cooldownUntil && (
            <p>
              {fill(a.detailCooldownUntil, {
                group: nameOf(q, model.quota_group ?? 'gemini'),
                time: formatFullDateTime(new Date(cooldownUntil), locale),
              })}
            </p>
          )}
        </div>
      )}

      <dl className="grid grid-cols-2 gap-3 rounded-md border border-border bg-muted/40 p-3 text-sm">
        <div className="flex flex-col gap-1">
          <dt className="text-xs text-foreground-muted">{m.context}</dt>
          <dd className="font-medium tabular-nums">
            <TokenLimit value={model.input_token_limit} />
          </dd>
        </div>
        <div className="flex flex-col gap-1">
          <dt className="text-xs text-foreground-muted">{m.output}</dt>
          <dd className="font-medium tabular-nums">
            <TokenLimit value={model.output_token_limit} />
          </dd>
        </div>
        {model.accounts !== undefined && ready !== undefined && (
          <div className="col-span-2 flex flex-col gap-1 border-t border-border pt-2">
            <dt className="text-xs text-foreground-muted">{m.accounts}</dt>
            <dd className="font-medium tabular-nums">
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
            </dd>
          </div>
        )}
      </dl>

      {model.thinking_levels && model.thinking_levels.length > 0 && (
        <section className="flex flex-col gap-2">
          <h4 className="text-xs font-medium text-foreground-muted">{m.thinking}</h4>
          <ThinkingLevels
            levels={model.thinking_levels}
            defaultLevel={model.default_thinking_level}
          />
        </section>
      )}

      <section className="flex flex-col gap-2">
        <h4 className="text-xs font-medium text-foreground-muted">{m.capabilities}</h4>
        {capabilityList.length > 0 ? (
          <div className="flex flex-wrap gap-1">
            {capabilityList.map((label) => (
              <span
                key={label}
                className="inline-flex h-icon items-center rounded-sm border border-border bg-surface px-2 text-xs text-foreground"
              >
                {label}
              </span>
            ))}
          </div>
        ) : (
          <span className="text-xs text-foreground-subtle">—</span>
        )}
      </section>

      {model.methods.length > 0 && (
        <section className="flex flex-col gap-2">
          <h4 className="text-xs font-medium text-foreground-muted">{m.methods}</h4>
          <div className="flex flex-wrap gap-1">
            {model.methods.map((method) => (
              <code
                key={method}
                className="inline-flex h-icon items-center rounded-sm bg-muted px-2 font-mono text-xs text-foreground-muted"
              >
                {method}
              </code>
            ))}
          </div>
        </section>
      )}
    </div>
  )
}
