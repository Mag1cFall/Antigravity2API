import { zodResolver } from '@hookform/resolvers/zod'
import {
  ArrowRight,
  FileText,
  Gauge,
  Globe,
  Info,
  type LucideIcon,
  MessageSquareText,
  Server,
  ShieldCheck,
} from 'lucide-react'
import { type ReactNode, useEffect, useEffectEvent, useRef, useState } from 'react'
import { Controller, type FieldErrors, useForm, useWatch } from 'react-hook-form'
import { Link, NavLink, useNavigate, useParams } from 'react-router'

import { Tag } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Card } from '@/components/ui/card'
import { DurationInput } from '@/components/ui/duration-input'
import { FormRow } from '@/components/ui/form-row'
import { Indicator } from '@/components/ui/indicator'
import { Input, PasswordInput, Textarea } from '@/components/ui/input'
import { LeaveGuard } from '@/components/ui/leave-guard'
import { NumberInput } from '@/components/ui/number-input'
import { PageHeader } from '@/components/ui/page'
import { RadioGroup } from '@/components/ui/radio-group'
import { Select } from '@/components/ui/select'
import { ErrorState, Loading } from '@/components/ui/states'
import { Switch } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { DirectoryPicker } from '@/features/files/FileBrowser'
import { useModels } from '@/features/models/queries'
import { kindOf } from '@/features/models/types'
import { AboutSection } from '@/features/settings/AboutSection'
import { setSettingsDirty } from '@/features/settings/dirty'
import {
  PromptPreviewDialog,
  PromptTemplateFields,
  PromptTierField,
} from '@/features/settings/PromptSection'
import { ProxyPool } from '@/features/settings/ProxyPool'
import {
  splitList,
  useFirstEventLatency,
  useSaveSettings,
  useSettings,
} from '@/features/settings/queries'
import { RejectedStatusRow } from '@/features/settings/RejectedRules'
import { type SettingsForm, settingsSchema, toForm, toValues } from '@/features/settings/schema'
import type { FirstEventLatency, Settings } from '@/features/settings/types'
import { isDesktop, showDockIcon } from '@/lib/desktop'
import { formatDuration } from '@/lib/format'
import { codeText, fill, useI18n, useMessages } from '@/lib/i18n'
import type { Catalog } from '@/locales/zh-CN'

// sections 是设置分区，顺序即左侧目录顺序
const sections = [
  'service',
  'network',
  'prompt',
  'scheduling',
  'logging',
  'remote',
  'about',
] as const
type Section = (typeof sections)[number]

// sectionIcons 是各分区的图标
const sectionIcons: Record<Section, LucideIcon> = {
  service: Server,
  network: Globe,
  prompt: MessageSquareText,
  scheduling: Gauge,
  logging: FileText,
  remote: ShieldCheck,
  about: Info,
}

// fieldSection 是每个配置项所在的分区，校验失败时跳到第一个出错的分区
const fieldSection: Record<keyof SettingsForm, Section> = {
  LISTEN: 'service',
  AUTH_DIR: 'service',
  RUNTIME_DIR: 'service',
  HIDE_DOCK_ICON: 'service',
  CLIENT_VERSION: 'service',
  MEDIA_OUTPUT: 'service',
  MEDIA_BASE_URL: 'service',
  PROXY: 'network',
  SYSTEM_PROMPT: 'prompt',
  SYSTEM_PROMPT_TEMPLATE: 'prompt',
  SYSTEM_PROMPT_USER_TEMPLATE: 'prompt',
  REJECTED_RULES: 'prompt',
  ACCOUNT_CONCURRENCY: 'scheduling',
  MAX_ACCOUNT_SWITCHES: 'scheduling',
  ROUTING_STRATEGY: 'scheduling',
  PREFER_LOWER_TIER_MODELS: 'scheduling',
  REQUEST_TIMEOUT: 'scheduling',
  FIRST_EVENT_HEDGE: 'scheduling',
  FIRST_EVENT_HEDGE_MODELS: 'scheduling',
  FIRST_EVENT_TIMEOUT: 'scheduling',
  MAX_QUOTA_SWITCHES: 'scheduling',
  ACCOUNT_SWITCH_INTERVAL: 'scheduling',
  NONSTREAM_KEEPALIVE: 'scheduling',
  FAKE_STREAM: 'scheduling',
  QUOTA_REFRESH_INTERVAL: 'scheduling',
  QUOTA_RESERVE_PERCENT: 'scheduling',
  WEEKLY_QUOTA_WARMUP: 'scheduling',
  LOG_LEVEL: 'logging',
  LOG_FORMAT: 'logging',
  LOG_FILE: 'logging',
  LOG_MAX_TOTAL_MB: 'logging',
  REQUEST_LOG_BODIES: 'logging',
  ADMIN_AUTH_ENABLED: 'remote',
  ADMIN_USERNAME: 'remote',
  ADMIN_PASSWORD: 'remote',
}

// restartKeys 是 internal/config 的 RestartKeys，重启服务后才生效
const restartKeys = new Set(['LISTEN', 'AUTH_DIR', 'RUNTIME_DIR'])

// macDesktop 表示页面运行在 macOS 桌面版中，只有这时显示隐藏 Dock 图标一项
const macDesktop = isDesktop && navigator.userAgent.includes('Mac')

// restartLabels 返回重启后生效的配置项在界面上的名称
function restartLabels(m: Catalog['settings'], keys: string[]) {
  const names: Record<string, string> = {
    LISTEN: m.listen,
    AUTH_DIR: m.authDir,
    RUNTIME_DIR: m.runtimeDir,
  }
  return keys.map((key) => names[key] ?? key)
}

// LinkRow 是在其他页面管理的配置项：当前状态与前往的链接，布局与 FormRow 一致
function LinkRow({
  label,
  hint,
  status,
  to,
  action,
}: {
  label: string
  hint: string
  status: string
  to: string
  action: string
}) {
  return (
    <div className="@container border-t border-border py-4 first:border-t-0">
      <div className="flex flex-col gap-3 @min-[720px]:flex-row @min-[720px]:items-start @min-[720px]:justify-between @min-[720px]:gap-8">
        <div className="flex min-w-0 flex-col gap-1 @min-[720px]:max-w-prose">
          <span className="text-base font-medium">{label}</span>
          <p className="text-sm text-foreground-muted">{hint}</p>
        </div>
        <div className="flex w-full shrink-0 items-center justify-between gap-3 @min-[720px]:w-field">
          <span className="text-sm text-foreground-muted">{status}</span>
          <Button size="sm" asChild>
            <Link to={to}>
              {action}
              <ArrowRight size={16} aria-hidden />
            </Link>
          </Button>
        </div>
      </div>
    </div>
  )
}

// ModelSwitches 以开关勾选模型，列出就绪账户目录中的对话模型与已选但当前不在目录中的模型；listId 为列表的 ID，prefix 为各开关 ID 的前缀
function ModelSwitches({
  listId,
  prefix,
  value,
  onChange,
}: {
  listId: string
  prefix: string
  value: string[]
  onChange: (value: string[]) => void
}) {
  const m = useMessages('settings')
  const app = useMessages('app')
  const models = useModels()
  if (models.isPending) return <Loading label={app.loading} />
  if (models.isError) {
    return (
      <ErrorState
        title={m.loadFailed}
        error={models.error}
        retryLabel={app.retry}
        onRetry={() => void models.refetch()}
      />
    )
  }
  const chat = models.data.models.filter((model) => kindOf(model) === 'chat')
  const ids = [
    ...chat.map((model) => model.id),
    ...value.filter((id) => !chat.some((model) => model.id === id)),
  ]
  if (ids.length === 0) return <p className="text-sm text-foreground-muted">{m.lowerTierEmpty}</p>
  return (
    <ul
      id={listId}
      aria-describedby={listId + '-hint'}
      className="flex max-h-[264px] flex-col divide-y divide-border overflow-y-auto rounded-md border border-border"
    >
      {ids.map((id) => (
        <li key={id}>
          <label htmlFor={prefix + id} className="flex cursor-pointer items-center gap-3 px-3 py-1">
            <Switch
              id={prefix + id}
              checked={value.includes(id)}
              onCheckedChange={(checked) => {
                onChange(ids.filter((item) => (item === id ? checked : value.includes(item))))
              }}
            />
            <span className="flex min-w-0 items-baseline gap-2">
              <span className="shrink-0 text-sm">
                {chat.find((model) => model.id === id)?.name ?? id}
              </span>
              <Tooltip label={id}>
                <span className="truncate font-mono text-xs text-foreground-muted">{id}</span>
              </Tooltip>
            </span>
          </label>
        </li>
      ))}
    </ul>
  )
}

// HedgeField 选择首字超时备用请求的等待：关闭、按近期 p95 自动或自定义秒数；切到自定义时填入近期样本最多的模型的 p95 向上取整的秒数，没有样本时为 60，自定义时列出该模型的 p95 作参考
function HedgeField({
  value,
  onChange,
  onBlur,
}: {
  value: string
  onChange: (value: string) => void
  onBlur: () => void
}) {
  const m = useMessages('settings')
  const { locale } = useI18n()
  const latency = useFirstEventLatency()
  const busiest = latency.data?.reduce<FirstEventLatency | undefined>(
    (best, item) => (best === undefined || item.samples > best.samples ? item : best),
    undefined,
  )
  const suggested = busiest ? Math.max(1, Math.ceil(busiest.p95_ms / 1000)) : 60
  const mode = value === 'off' || value === 'auto' ? value : 'custom'
  return (
    <div className="flex w-full flex-col gap-2">
      <Select
        id="FIRST_EVENT_HEDGE"
        label={m.hedge}
        value={mode}
        onValueChange={(next) => {
          onChange(next === 'custom' ? String(suggested) : next)
        }}
        options={[
          { value: 'off', label: m.hedgeOff },
          { value: 'auto', label: m.hedgeAuto },
          { value: 'custom', label: m.hedgeCustom },
        ]}
      />
      {mode === 'custom' && (
        <NumberInput
          aria-label={m.hedgeSeconds}
          aria-describedby="FIRST_EVENT_HEDGE-hint"
          value={Number(value)}
          onChange={(seconds) => {
            onChange(String(seconds))
          }}
          onBlur={onBlur}
          min={1}
          max={3600}
          decreaseLabel={m.decrease}
          increaseLabel={m.increase}
          minReason={fill(m.minReason, { min: 1 })}
          maxReason={fill(m.maxReason, { max: 3600 })}
        />
      )}
      {mode === 'custom' && busiest && (
        <p className="text-sm text-foreground-muted">
          {fill(m.hedgeReference, {
            model: busiest.model,
            p95: formatDuration(busiest.p95_ms, locale),
          })}
        </p>
      )}
    </div>
  )
}

// OffNumberField 是取值为 off 或数字的设置：先选关闭或自定义，自定义时填数字；切到自定义时填入 initial
function OffNumberField({
  id,
  label,
  offLabel,
  numberLabel,
  value,
  onChange,
  onBlur,
  min,
  max,
  initial,
}: {
  id: string
  label: string
  offLabel: string
  numberLabel: string
  value: string
  onChange: (value: string) => void
  onBlur: () => void
  min: number
  max: number
  initial: number
}) {
  const m = useMessages('settings')
  const mode = value === 'off' ? 'off' : 'custom'
  return (
    <div className="flex w-full flex-col gap-2">
      <Select
        id={id}
        label={label}
        value={mode}
        onValueChange={(next) => {
          onChange(next === 'custom' ? String(initial) : 'off')
        }}
        options={[
          { value: 'off', label: offLabel },
          { value: 'custom', label: m.hedgeCustom },
        ]}
      />
      {mode === 'custom' && (
        <NumberInput
          aria-label={numberLabel}
          aria-describedby={id + '-hint'}
          value={value === '' ? Number.NaN : Number(value)}
          onChange={(next) => {
            onChange(Number.isNaN(next) ? '' : String(next))
          }}
          onBlur={onBlur}
          min={min}
          max={max}
          decreaseLabel={m.decrease}
          increaseLabel={m.increase}
          minReason={fill(m.minReason, { min })}
          maxReason={fill(m.maxReason, { max })}
        />
      )}
    </div>
  )
}

// SectionNav 是设置卡片左侧的分区目录，窄屏时在卡片顶部换行排列，含错误的分区带红点
function SectionNav({ section, invalid }: { section: Section; invalid: Set<Section> }) {
  const m = useMessages('settings')
  return (
    <nav
      aria-label={m.sections}
      className="shrink-0 border-border p-3 max-md:border-b md:w-[200px] md:border-r"
    >
      <div className="relative">
        <Indicator active="[aria-current=page]" className="rounded-md bg-muted" />
        <ul className="flex flex-wrap gap-1 max-sm:grid max-sm:grid-cols-2 md:flex-col">
          {sections.map((item) => {
            const Icon = sectionIcons[item]
            return (
              <li key={item}>
                <NavLink
                  to={'/settings/' + item}
                  replace
                  aria-current={item === section ? 'page' : undefined}
                  className="relative flex h-control items-center gap-2 rounded-md px-3 text-sm whitespace-nowrap text-foreground-muted transition-colors duration-200 ease-out hover:text-foreground not-aria-[current=page]:hover:bg-muted aria-[current=page]:text-primary pointer-coarse:h-touch"
                >
                  <Icon size={16} aria-hidden className="shrink-0" />
                  <span className="flex-1">{m[item]}</span>
                  <span
                    aria-hidden
                    className={
                      'size-2 rounded-full bg-error ' + (invalid.has(item) ? '' : 'invisible')
                    }
                  />
                </NavLink>
              </li>
            )
          })}
        </ul>
      </div>
    </nav>
  )
}

// SectionTitle 是右侧当前分区的标题与说明
function SectionTitle({ section }: { section: Section }) {
  const m = useMessages('settings')
  const descriptions: Record<Section, string> = {
    service: m.serviceDescription,
    network: m.networkDescription,
    prompt: m.promptDescription,
    scheduling: m.schedulingDescription,
    logging: m.loggingDescription,
    remote: m.remoteDescription,
    about: m.aboutDescription,
  }
  return (
    <div className="mb-4 border-b border-border pb-4">
      <h2 id="settings-section" className="text-xl font-semibold">
        {m[section]}
      </h2>
      <p className="mt-1 text-sm text-foreground-muted">{descriptions[section]}</p>
    </div>
  )
}

// SettingsEditor 是设置表单：右侧当前分区的设置行，有修改时底部浮出保存栏
function SettingsEditor({
  settings,
  section,
  onInvalid,
}: {
  settings: Settings
  section: Section
  onInvalid: (sections: Set<Section>) => void
}) {
  const m = useMessages('settings')
  const navigate = useNavigate()
  const form = useForm<SettingsForm>({
    resolver: zodResolver(settingsSchema(m, settings.admin_password_set)),
    defaultValues: toForm(settings),
    mode: 'onTouched',
  })
  const errors = form.formState.errors
  const dirty = Object.keys(form.formState.dirtyFields).length
  const [tier, systemTemplate, userTemplate, mediaOutput, logFile, adminAuth] = useWatch({
    control: form.control,
    name: [
      'SYSTEM_PROMPT',
      'SYSTEM_PROMPT_TEMPLATE',
      'SYSTEM_PROMPT_USER_TEMPLATE',
      'MEDIA_OUTPUT',
      'LOG_FILE',
      'ADMIN_AUTH_ENABLED',
    ],
  })
  const save = useSaveSettings()
  const invalidSections = new Set(
    Object.keys(errors)
      .filter((key) => key in fieldSection)
      .map((key) => fieldSection[key as keyof SettingsForm]),
  )
  const invalidKey = [...invalidSections].sort().join(',')
  useEffect(() => {
    onInvalid(new Set(invalidKey ? (invalidKey.split(',') as Section[]) : []))
  }, [invalidKey, onInvalid])
  const resetForm = useEffectEvent(() => {
    form.reset()
  })
  useEffect(() => {
    setSettingsDirty(dirty > 0, resetForm)
  }, [dirty])
  useEffect(
    () => () => {
      setSettingsDirty(false)
    },
    [],
  )
  const pendingFocus = useRef<string | undefined>(undefined)
  useEffect(() => {
    const id = pendingFocus.current
    if (!id) return
    const target = document.getElementById(id)
    if (!target) return
    pendingFocus.current = undefined
    target.focus()
  }, [section])
  const handleInvalid = (invalid: FieldErrors<SettingsForm>) => {
    const first = sections.find((item) =>
      Object.keys(invalid).some((key) => fieldSection[key as keyof SettingsForm] === item),
    )
    const firstField = first
      ? Object.keys(invalid).find((key) => fieldSection[key as keyof SettingsForm] === first)
      : undefined
    if (first && first !== section) {
      pendingFocus.current = firstField
      void navigate('/settings/' + first)
    } else if (firstField) {
      document.getElementById(firstField)?.focus()
    }
  }
  const submit = form.handleSubmit((next) => {
    save.mutate(toValues(next), {
      onSuccess: (result) => {
        if (form.formState.dirtyFields.HIDE_DOCK_ICON) showDockIcon(!next.HIDE_DOCK_ICON)
        form.reset(toForm(result))
        toast({ tone: 'success', title: m.saved })
      },
      onError: (error) => {
        form.setError('root', { message: fill(m.saveFailed, { message: error.message }) })
      },
    })
  }, handleInvalid)

  const saveShortcut = useEffectEvent(() => {
    if (section === 'about' || dirty === 0 || save.isPending) return
    void submit()
  })

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
        event.preventDefault()
        saveShortcut()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onKey)
    }
  }, [])

  const environment = new Set(settings.environment)
  const restartTag = (key: string) =>
    environment.has(key) ? (
      <Tooltip label={fill(m.environmentHint, { key })}>
        <Tag>{m.environment}</Tag>
      </Tooltip>
    ) : restartKeys.has(key) ? (
      <Tag>{m.restart}</Tag>
    ) : undefined
  // lock 在配置项由进程环境变量决定时禁用该行的控件
  const lock = (key: string, row: ReactNode) =>
    environment.has(key) ? (
      <fieldset disabled className="contents">
        {row}
      </fieldset>
    ) : (
      row
    )
  const describe = (key: keyof SettingsForm) => ({
    id: key,
    'aria-invalid': errors[key] ? true : undefined,
    'aria-describedby': errors[key] ? key + '-error' : key + '-hint',
  })
  const text = (
    key: 'LISTEN' | 'AUTH_DIR' | 'RUNTIME_DIR' | 'MEDIA_BASE_URL' | 'ADMIN_USERNAME',
    label: string,
    hint: string,
    extra?: {
      placeholder?: string
      disabledReason?: string | false
      autoComplete?: string
      browse?: boolean
    },
  ) => {
    const input = (
      <Tooltip disabledReason={extra?.disabledReason}>
        <Input
          {...describe(key)}
          {...form.register(key)}
          spellCheck={false}
          autoComplete={extra?.autoComplete ?? 'off'}
          data-1p-ignore={extra?.autoComplete ? undefined : true}
          data-lpignore={extra?.autoComplete ? undefined : 'true'}
          placeholder={extra?.placeholder}
          disabled={Boolean(extra?.disabledReason)}
          className="font-mono"
        />
      </Tooltip>
    )
    return lock(
      key,
      <FormRow
        id={key}
        label={label}
        hint={hint}
        tag={restartTag(key)}
        error={errors[key]?.message}
      >
        {extra?.browse ? (
          <div className="flex gap-2">
            {input}
            <DirectoryPicker
              label={label}
              value={form.watch(key)}
              onChoose={(path) => {
                form.setValue(key, path, { shouldDirty: true, shouldValidate: true })
              }}
            />
          </div>
        ) : (
          input
        )}
      </FormRow>,
    )
  }
  const duration = (
    key: 'REQUEST_TIMEOUT' | 'QUOTA_REFRESH_INTERVAL',
    label: string,
    hint: string,
  ) =>
    lock(
      key,
      <FormRow
        id={key}
        label={label}
        hint={hint}
        tag={restartTag(key)}
        error={errors[key]?.message}
      >
        <Controller
          control={form.control}
          name={key}
          render={({ field }) => (
            <DurationInput
              {...describe(key)}
              value={field.value}
              onChange={field.onChange}
              onBlur={field.onBlur}
              units={{ s: m.unitSeconds, m: m.unitMinutes, h: m.unitHours }}
              unitLabel={fill(m.unitOf, { name: label })}
            />
          )}
        />
      </FormRow>,
    )
  const toggle = (
    key:
      | 'HIDE_DOCK_ICON'
      | 'LOG_FILE'
      | 'REQUEST_LOG_BODIES'
      | 'ADMIN_AUTH_ENABLED'
      | 'WEEKLY_QUOTA_WARMUP'
      | 'NONSTREAM_KEEPALIVE'
      | 'FAKE_STREAM',
    label: string,
    hint: string,
  ) =>
    lock(
      key,
      <FormRow id={key} label={label} hint={hint} tag={restartTag(key)}>
        <Controller
          control={form.control}
          name={key}
          render={({ field }) => (
            <Switch
              id={key}
              aria-describedby={key + '-hint'}
              checked={field.value}
              onCheckedChange={field.onChange}
            />
          )}
        />
      </FormRow>,
    )
  const number = (
    key:
      'ACCOUNT_CONCURRENCY' | 'MAX_ACCOUNT_SWITCHES' | 'LOG_MAX_TOTAL_MB' | 'QUOTA_RESERVE_PERCENT',
    label: string,
    hint: string,
    min: number,
    max: number,
    disabledReason?: string | false,
  ) =>
    lock(
      key,
      <FormRow
        id={key}
        label={label}
        hint={hint}
        tag={restartTag(key)}
        error={errors[key]?.message}
      >
        <Controller
          control={form.control}
          name={key}
          render={({ field }) => (
            <Tooltip disabledReason={disabledReason}>
              <NumberInput
                {...describe(key)}
                value={field.value}
                onChange={field.onChange}
                onBlur={field.onBlur}
                min={min}
                max={max}
                disabled={Boolean(disabledReason)}
                decreaseLabel={m.decrease}
                increaseLabel={m.increase}
                minReason={fill(m.minReason, { min })}
                maxReason={fill(m.maxReason, { max })}
              />
            </Tooltip>
          )}
        />
      </FormRow>,
    )
  const offNumber = (
    key: 'FIRST_EVENT_TIMEOUT' | 'MAX_QUOTA_SWITCHES' | 'ACCOUNT_SWITCH_INTERVAL',
    label: string,
    hint: string,
    offLabel: string,
    numberLabel: string,
    min: number,
    max: number,
    initial: number,
  ) =>
    lock(
      key,
      <FormRow
        id={key}
        label={label}
        hint={hint}
        tag={restartTag(key)}
        error={errors[key]?.message}
      >
        <Controller
          control={form.control}
          name={key}
          render={({ field }) => (
            <OffNumberField
              id={key}
              label={label}
              offLabel={offLabel}
              numberLabel={numberLabel}
              value={field.value}
              onChange={field.onChange}
              onBlur={field.onBlur}
              min={min}
              max={max}
              initial={initial}
            />
          )}
        />
      </FormRow>,
    )
  const keyCount = splitList(settings.values.API_KEYS).length
  const mappingCount = splitList(settings.values.MODEL_MAPPING).length

  const body: Record<Section, () => ReactNode> = {
    about: () => null,
    service: () => (
      <>
        {text('LISTEN', m.listen, m.listenHint)}
        {text('AUTH_DIR', m.authDir, m.authDirHint, { browse: true })}
        {text('RUNTIME_DIR', m.runtimeDir, m.runtimeDirHint, { browse: true })}
        {macDesktop && toggle('HIDE_DOCK_ICON', m.hideDock, m.hideDockHint)}
        {lock(
          'CLIENT_VERSION',
          <FormRow id="CLIENT_VERSION" label={m.clientVersion} hint={m.clientVersionHint}>
            <Controller
              control={form.control}
              name="CLIENT_VERSION"
              render={({ field }) => (
                <Select
                  id="CLIENT_VERSION"
                  label={m.clientVersion}
                  value={field.value}
                  onValueChange={field.onChange}
                  options={[
                    { value: '2.39.0', label: fill(m.clientVersionDefault, { version: '2.39.0' }) },
                    { value: '2.38.0', label: '2.38.0' },
                  ]}
                />
              )}
            />
          </FormRow>,
        )}
        <LinkRow
          label={m.apiKeys}
          hint={m.apiKeysHint}
          status={keyCount ? fill(m.apiKeysCount, { count: keyCount }) : m.apiKeysNone}
          to="/connect"
          action={m.apiKeysManage}
        />
        {lock(
          'MEDIA_OUTPUT',
          <FormRow id="MEDIA_OUTPUT" label={m.mediaOutput} hint={m.mediaOutputHint}>
            <Controller
              control={form.control}
              name="MEDIA_OUTPUT"
              render={({ field }) => (
                <RadioGroup
                  label={m.mediaOutput}
                  value={field.value}
                  onValueChange={field.onChange}
                  options={[
                    { value: 'inline', label: m.mediaInline, description: m.mediaInlineHint },
                    { value: 'url', label: m.mediaURL, description: codeText(m.mediaURLHint) },
                  ]}
                />
              )}
            />
          </FormRow>,
        )}
        {text('MEDIA_BASE_URL', m.mediaBase, m.mediaBaseHint, {
          placeholder: 'https://ai.example.com',
          disabledReason: mediaOutput !== 'url' && m.mediaBaseDisabled,
        })}
      </>
    ),
    network: () => (
      <>
        {lock(
          'PROXY',
          <FormRow id="PROXY" label={m.proxy} hint={m.proxyHint} error={errors.PROXY?.message}>
            <Textarea
              {...describe('PROXY')}
              {...form.register('PROXY')}
              rows={3}
              spellCheck={false}
              autoComplete="off"
              data-1p-ignore
              data-lpignore="true"
              placeholder="socks5://127.0.0.1:1080"
              className="font-mono"
            />
          </FormRow>,
        )}
        <ProxyPool />
      </>
    ),
    prompt: () => (
      <>
        <div className="flex flex-col gap-3 py-4">
          <span id="SYSTEM_PROMPT-label" className="flex items-center gap-2 text-base font-medium">
            {m.tier}
            {restartTag('SYSTEM_PROMPT')}
          </span>
          {lock(
            'SYSTEM_PROMPT',
            <Controller
              control={form.control}
              name="SYSTEM_PROMPT"
              render={({ field }) => (
                <PromptTierField value={field.value} onChange={field.onChange} />
              )}
            />,
          )}
          <PromptPreviewDialog
            tier={tier}
            custom={{ system: systemTemplate, user: userTemplate }}
          />
        </div>
        {tier === 'custom' && (
          <div className="border-t border-border py-4">
            <PromptTemplateFields
              system={systemTemplate}
              user={userTemplate}
              systemLocked={environment.has('SYSTEM_PROMPT_TEMPLATE')}
              userLocked={environment.has('SYSTEM_PROMPT_USER_TEMPLATE')}
              onSystemChange={(value) => {
                form.setValue('SYSTEM_PROMPT_TEMPLATE', value, { shouldDirty: true })
              }}
              onUserChange={(value) => {
                form.setValue('SYSTEM_PROMPT_USER_TEMPLATE', value, { shouldDirty: true })
              }}
            />
          </div>
        )}
        <FormRow id="rejected-status" label={m.rejected} hint={m.rejectedHint}>
          <RejectedStatusRow />
        </FormRow>
        {lock(
          'REJECTED_RULES',
          <FormRow
            id="REJECTED_RULES"
            label={m.rejectedCustom}
            hint={codeText(m.rejectedCustomHint)}
            tag={restartTag('REJECTED_RULES')}
            error={errors.REJECTED_RULES?.message}
          >
            <Textarea
              {...describe('REJECTED_RULES')}
              {...form.register('REJECTED_RULES')}
              rows={6}
              spellCheck={false}
              autoComplete="off"
              placeholder={m.rejectedCustomPlaceholder}
              className="font-mono text-xs"
            />
          </FormRow>,
        )}
      </>
    ),
    scheduling: () => (
      <>
        {lock(
          'ROUTING_STRATEGY',
          <FormRow
            id="ROUTING_STRATEGY"
            label={m.routing}
            hint={m.routingHint}
            tag={restartTag('ROUTING_STRATEGY')}
          >
            <Controller
              control={form.control}
              name="ROUTING_STRATEGY"
              render={({ field }) => (
                <RadioGroup
                  label={m.routing}
                  value={field.value}
                  onValueChange={field.onChange}
                  options={[
                    { value: 'round-robin', label: m.roundRobin, description: m.roundRobinHint },
                    { value: 'fill-first', label: m.fillFirst, description: m.fillFirstHint },
                  ]}
                />
              )}
            />
          </FormRow>,
        )}
        {lock(
          'PREFER_LOWER_TIER_MODELS',
          <FormRow
            id="PREFER_LOWER_TIER_MODELS"
            label={m.lowerTier}
            hint={m.lowerTierHint}
            tag={restartTag('PREFER_LOWER_TIER_MODELS')}
          >
            <Controller
              control={form.control}
              name="PREFER_LOWER_TIER_MODELS"
              render={({ field }) => (
                <ModelSwitches
                  listId="PREFER_LOWER_TIER_MODELS"
                  prefix="lower-tier-"
                  value={field.value}
                  onChange={field.onChange}
                />
              )}
            />
          </FormRow>,
        )}
        {number('ACCOUNT_CONCURRENCY', m.concurrency, m.concurrencyHint, 1, 64)}
        {number('MAX_ACCOUNT_SWITCHES', m.maxSwitches, m.maxSwitchesHint, 0, 12)}
        {offNumber(
          'MAX_QUOTA_SWITCHES',
          m.quotaSwitches,
          m.quotaSwitchesHint,
          m.quotaSwitchesOff,
          m.quotaSwitchesCount,
          0,
          12,
          3,
        )}
        {offNumber(
          'ACCOUNT_SWITCH_INTERVAL',
          m.switchInterval,
          m.switchIntervalHint,
          m.hedgeOff,
          m.switchIntervalSeconds,
          1,
          3600,
          5,
        )}
        {duration('REQUEST_TIMEOUT', m.timeout, m.timeoutHint)}
        {lock(
          'FIRST_EVENT_HEDGE',
          <FormRow
            id="FIRST_EVENT_HEDGE"
            label={m.hedge}
            hint={m.hedgeHint}
            tag={restartTag('FIRST_EVENT_HEDGE')}
            error={errors.FIRST_EVENT_HEDGE?.message}
          >
            <Controller
              control={form.control}
              name="FIRST_EVENT_HEDGE"
              render={({ field }) => (
                <HedgeField value={field.value} onChange={field.onChange} onBlur={field.onBlur} />
              )}
            />
          </FormRow>,
        )}
        {lock(
          'FIRST_EVENT_HEDGE_MODELS',
          <FormRow
            id="FIRST_EVENT_HEDGE_MODELS"
            label={m.hedgeModels}
            hint={m.hedgeModelsHint}
            tag={restartTag('FIRST_EVENT_HEDGE_MODELS')}
          >
            <Controller
              control={form.control}
              name="FIRST_EVENT_HEDGE_MODELS"
              render={({ field }) => (
                <ModelSwitches
                  listId="FIRST_EVENT_HEDGE_MODELS"
                  prefix="hedge-model-"
                  value={field.value}
                  onChange={field.onChange}
                />
              )}
            />
          </FormRow>,
        )}
        {offNumber(
          'FIRST_EVENT_TIMEOUT',
          m.firstEventTimeout,
          m.firstEventTimeoutHint,
          m.hedgeOff,
          m.firstEventTimeoutSeconds,
          1,
          3600,
          120,
        )}
        {toggle('NONSTREAM_KEEPALIVE', m.keepalive, m.keepaliveHint)}
        {toggle('FAKE_STREAM', m.fakeStream, m.fakeStreamHint)}
        {duration('QUOTA_REFRESH_INTERVAL', m.quotaRefresh, m.quotaRefreshHint)}
        {number('QUOTA_RESERVE_PERCENT', m.quotaReserve, m.quotaReserveHint, 0, 99)}
        {toggle('WEEKLY_QUOTA_WARMUP', m.warmup, m.warmupHint)}
        <LinkRow
          label={m.mapping}
          hint={m.mappingHint}
          status={mappingCount ? fill(m.mappingCount, { count: mappingCount }) : m.mappingNone}
          to="/models/mapping"
          action={m.mappingManage}
        />
      </>
    ),
    logging: () => (
      <>
        {lock(
          'LOG_LEVEL',
          <FormRow id="LOG_LEVEL" label={m.logLevel} hint={m.logLevelHint}>
            <Controller
              control={form.control}
              name="LOG_LEVEL"
              render={({ field }) => (
                <Select
                  id="LOG_LEVEL"
                  label={m.logLevel}
                  value={field.value}
                  onValueChange={field.onChange}
                  options={(['debug', 'info', 'warn', 'error'] as const).map((value) => ({
                    value,
                    label: value.toUpperCase(),
                  }))}
                />
              )}
            />
          </FormRow>,
        )}
        {lock(
          'LOG_FORMAT',
          <FormRow id="LOG_FORMAT" label={m.logFormat} hint={m.logFormatHint}>
            <Controller
              control={form.control}
              name="LOG_FORMAT"
              render={({ field }) => (
                <Select
                  id="LOG_FORMAT"
                  label={m.logFormat}
                  value={field.value}
                  onValueChange={field.onChange}
                  options={[
                    { value: 'json', label: 'JSON' },
                    { value: 'text', label: m.logFormatText },
                  ]}
                />
              )}
            />
          </FormRow>,
        )}
        {toggle('LOG_FILE', m.logFile, m.logFileHint)}
        {number(
          'LOG_MAX_TOTAL_MB',
          m.logTotal,
          m.logTotalHint,
          20,
          100_000,
          !logFile && m.logTotalDisabled,
        )}
        {toggle('REQUEST_LOG_BODIES', m.bodies, m.bodiesHint)}
      </>
    ),
    remote: () => (
      <>
        {toggle('ADMIN_AUTH_ENABLED', m.adminAuth, m.adminAuthHint)}
        {text('ADMIN_USERNAME', m.adminUser, m.adminUserHint, {
          autoComplete: 'username',
          disabledReason: !adminAuth && m.adminDisabled,
        })}
        {lock(
          'ADMIN_PASSWORD',
          <FormRow
            id="ADMIN_PASSWORD"
            label={m.adminPassword}
            hint={m.adminPasswordHint}
            error={errors.ADMIN_PASSWORD?.message}
          >
            <Tooltip disabledReason={!adminAuth && m.adminDisabled}>
              <PasswordInput
                {...describe('ADMIN_PASSWORD')}
                {...form.register('ADMIN_PASSWORD')}
                showLabel={m.showPassword}
                hideLabel={m.hidePassword}
                autoComplete="new-password"
                disabled={!adminAuth}
                placeholder={
                  settings.admin_password_set
                    ? m.adminPasswordSet
                    : adminAuth
                      ? m.errAdminPassword
                      : ''
                }
              />
            </Tooltip>
          </FormRow>,
        )}
      </>
    ),
  }

  const showSaveBar = dirty > 0 || Boolean(errors.root)
  const shortcut = navigator.userAgent.includes('Mac') ? '⌘S' : 'Ctrl S'
  return (
    <form
      noValidate
      onSubmit={(event) => void submit(event)}
      aria-labelledby="settings-section"
      className={showSaveBar ? 'pb-16' : undefined}
    >
      <LeaveGuard
        dirty={dirty > 0}
        allow={(pathname) => pathname === '/settings' || pathname.startsWith('/settings/')}
      />
      <div key={section} className="animate-fade-in">
        {body[section]()}
      </div>
      {showSaveBar && (
        <div className="fixed inset-x-4 bottom-6 z-sticky mx-auto flex w-fit max-w-dialog-wide animate-toast-in flex-wrap items-center justify-end gap-3 rounded-lg border border-border bg-surface py-3 pr-3 pl-4 shadow-popover">
          {errors.root ? (
            <p role="alert" className="mr-auto text-sm break-words text-error-text">
              {errors.root.message}
            </p>
          ) : (
            <p role="status" className="mr-auto text-sm text-foreground-muted">
              {fill(m.unsaved, { count: dirty })}
            </p>
          )}
          <Button
            size="sm"
            onClick={() => {
              form.reset()
            }}
          >
            {m.discard}
          </Button>
          <Tooltip label={m.save} shortcut={shortcut}>
            <Button size="sm" type="submit" variant="primary" loading={save.isPending}>
              {m.save}
            </Button>
          </Tooltip>
        </div>
      )}
    </form>
  )
}

// SettingsPage 是设置页：左侧分区目录，右侧当前分区，分区来自 URL
export function SettingsPage() {
  const m = useMessages('settings')
  const app = useMessages('app')
  const { locale } = useI18n()
  const params = useParams()
  const section = sections.find((item) => item === params.section) ?? 'service'
  const settings = useSettings()
  const [invalid, setInvalid] = useState<Set<Section>>(new Set())
  return (
    <>
      <PageHeader title={m.title} />
      {settings.data && settings.data.invalid.length > 0 && (
        <Callout tone="warning" role="status">
          {m.invalidNotice}
          <ul className="mt-1 list-disc">
            {settings.data.invalid.map((item) => (
              <li key={item.key}>
                <code className="font-mono">
                  {item.key}
                  {item.value && '=' + item.value}
                </code>{' '}
                {item.reason}
              </li>
            ))}
          </ul>
        </Callout>
      )}
      {settings.data && settings.data.restart_required.length > 0 && (
        <Callout tone="warning" role="status">
          {fill(m.restartNotice, {
            keys: new Intl.ListFormat(locale).format(
              restartLabels(m, settings.data.restart_required),
            ),
          })}
        </Callout>
      )}
      <Card className="md:flex-row">
        <SectionNav section={section} invalid={invalid} />
        <div className="min-w-0 flex-1 px-6 pt-4 pb-6 max-sm:px-4">
          <SectionTitle section={section} />
          {section === 'about' && <AboutSection />}
          {settings.isPending ? (
            section !== 'about' && <Loading label={app.loading} />
          ) : settings.isError ? (
            section !== 'about' && (
              <ErrorState
                title={m.loadFailed}
                error={settings.error}
                retryLabel={app.retry}
                onRetry={() => void settings.refetch()}
              />
            )
          ) : (
            <SettingsEditor settings={settings.data} section={section} onInvalid={setInvalid} />
          )}
        </div>
      </Card>
    </>
  )
}
