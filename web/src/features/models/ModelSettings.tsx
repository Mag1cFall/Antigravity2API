import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogTrigger } from '@/components/ui/dialog'
import { Switch } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { useAccounts } from '@/features/accounts/queries'
import { type Model } from '@/features/models/types'
import { settingsKey, splitList, useSaveSettings, useSettings } from '@/features/settings/queries'
import type { Settings } from '@/features/settings/types'
import { fill, useMessages } from '@/lib/i18n'

// parseModelAccounts 解析 MODEL_ACCOUNTS 的 模型 ID:账户|账户，以最后一个冒号分隔
function parseModelAccounts(value: string | undefined) {
  const bindings = new Map<string, string[]>()
  for (const item of splitList(value)) {
    const index = item.lastIndexOf(':')
    if (index > 0)
      bindings.set(
        item.slice(0, index).trim(),
        splitList(item.slice(index + 1).replaceAll('|', ',')),
      )
  }
  return bindings
}

// saving 是模型页上一次设置保存，下一次保存等它结束后基于它返回的设置
let saving: Promise<unknown> = Promise.resolve()

// useSerialSave 返回串行保存函数：build 以上一次保存返回的设置值算出本次只提交的配置项
function useSerialSave() {
  const client = useQueryClient()
  const save = useSaveSettings()
  return {
    pending: save.isPending,
    run: (build: (values: Record<string, string>) => Record<string, string>) => {
      const next = saving
        .catch(() => undefined)
        .then(() =>
          save.mutateAsync(build(client.getQueryData<Settings>(settingsKey)?.values ?? {})),
        )
      saving = next
      return next
    },
  }
}

// ApiSwitch 切换模型是否在公开 API 中显示，保存时只提交 HIDE_MODELS
export function ApiSwitch({ model }: { model: Model }) {
  const m = useMessages('models')
  const settings = useSettings()
  const save = useSerialSave()
  const shown = !splitList(settings.data?.values.HIDE_MODELS).includes(model.id)
  return (
    <Switch
      aria-label={fill(m.apiSwitch, { model: model.id })}
      checked={shown}
      disabled={!settings.data || settings.data.environment.includes('HIDE_MODELS') || save.pending}
      onCheckedChange={(checked) => {
        save
          .run((values) => {
            const hidden = splitList(values.HIDE_MODELS).filter((id) => id !== model.id)
            return { HIDE_MODELS: (checked ? hidden : [...hidden, model.id]).join(',') }
          })
          .then(
            () => {
              toast({
                tone: 'success',
                title: fill(checked ? m.apiShown : m.apiHidden, { model: model.id }),
              })
            },
            (error: unknown) => {
              toast({
                tone: 'error',
                title: fill(m.settingFailed, {
                  message: error instanceof Error ? error.message : String(error),
                }),
              })
            },
          )
      }}
    />
  )
}

// ModelAccountsButton 以 children 为按钮打开模型可用账户的对话框，保存时只提交 MODEL_ACCOUNTS，都不勾选时该模型可用全部账户
export function ModelAccountsButton({ model, children }: { model: Model; children: ReactNode }) {
  const m = useMessages('models')
  const app = useMessages('app')
  const settings = useSettings()
  const accounts = useAccounts()
  const save = useSerialSave()
  const [open, setOpen] = useState(false)
  const [bound, setBound] = useState<string[]>([])
  const bindings = parseModelAccounts(settings.data?.values.MODEL_ACCOUNTS)
  const locked = !settings.data || settings.data.environment.includes('MODEL_ACCOUNTS')
  const existing = (accounts.data?.accounts ?? []).map((account) => account.id)
  const submit = () => {
    const kept = bound.filter((id) => existing.includes(id))
    save
      .run((values) => {
        const next = parseModelAccounts(values.MODEL_ACCOUNTS)
        if (kept.length > 0) next.set(model.id, kept)
        else next.delete(model.id)
        return {
          MODEL_ACCOUNTS: [...next].map(([id, ids]) => id + ':' + ids.join('|')).join(','),
        }
      })
      .then(
        () => {
          setOpen(false)
          toast({ tone: 'success', title: fill(m.modelAccountsSaved, { model: model.id }) })
        },
        (error: unknown) => {
          toast({
            tone: 'error',
            title: fill(m.settingFailed, {
              message: error instanceof Error ? error.message : String(error),
            }),
          })
        },
      )
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (next) setBound(bindings.get(model.id) ?? [])
        setOpen(next)
      }}
    >
      <DialogTrigger asChild>
        <button
          type="button"
          aria-label={fill(m.modelAccountsEdit, { model: model.id })}
          className="rounded-sm hover:text-primary"
        >
          {children}
        </button>
      </DialogTrigger>
      <DialogContent
        title={fill(m.modelAccountsEdit, { model: model.id })}
        description={m.modelAccountsHint}
        closeLabel={app.closeDialog}
        footer={
          <>
            <Button
              onClick={() => {
                setOpen(false)
              }}
            >
              {m.bindCancel}
            </Button>
            <Button
              variant="primary"
              loading={save.pending}
              disabled={locked || !accounts.data}
              onClick={submit}
            >
              {m.bindSave}
            </Button>
          </>
        }
      >
        <ul className="flex max-h-[264px] flex-col overflow-y-auto rounded-md border border-border py-1">
          {(accounts.data?.accounts ?? []).map((account) => (
            <li key={account.id}>
              <label className="flex cursor-pointer items-center gap-2 px-3 py-2 text-sm hover:bg-hover">
                <Checkbox
                  checked={bound.includes(account.id)}
                  disabled={locked}
                  onCheckedChange={(checked) => {
                    setBound((current) =>
                      checked === true
                        ? [...current, account.id]
                        : current.filter((id) => id !== account.id),
                    )
                  }}
                />
                <span className="truncate">{account.label ?? account.id}</span>
              </label>
            </li>
          ))}
        </ul>
      </DialogContent>
    </Dialog>
  )
}
