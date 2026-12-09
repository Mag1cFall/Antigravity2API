import { CircleAlert, CircleCheck, Play } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { maskKey, useApiKeys } from '@/features/connect/ApiKeys'
import { useCallableModels } from '@/features/connect/callable'
import { markProgress } from '@/features/connect/progress'
import { formatDuration } from '@/lib/format'
import { fill, useI18n, useMessages } from '@/lib/i18n'

// TestResult 是单次连接测试的结果：成功时含耗时与回复文本，失败时含状态码、耗时与错误原因
type TestResult =
  | { ok: true; latencyMs: number; model: string; reply: string }
  | { ok: false; latencyMs: number; status?: number; message: string }

// extractReply 从 OpenAI Chat Completions 响应中取出首条回复文本
function extractReply(body: unknown): string {
  if (!body || typeof body !== 'object') return ''
  const choices = (body as { choices?: unknown }).choices
  if (!Array.isArray(choices) || choices.length === 0) return ''
  const message = (choices[0] as { message?: { content?: unknown } } | undefined)?.message
  const content = message?.content
  if (typeof content === 'string') return content.trim()
  if (Array.isArray(content)) {
    return content
      .map((part) => (part && typeof part === 'object' ? (part as { text?: string }).text : ''))
      .filter(Boolean)
      .join('')
      .trim()
  }
  return ''
}

// extractError 从公开 API 错误响应中取出可读原因
function extractError(body: unknown, fallback: string): string {
  if (body && typeof body === 'object') {
    const err = (body as { error?: unknown }).error
    if (typeof err === 'string' && err) return err
    if (err && typeof err === 'object') {
      const msg = (err as { message?: unknown }).message
      if (typeof msg === 'string' && msg) return msg
    }
    const msg = (body as { message?: unknown }).message
    if (typeof msg === 'string' && msg) return msg
  }
  return fallback
}

// ConnectionTest 用当前选中的 API key 与它能调用的对话模型发一次最小对话请求，展示耗时与模型回复
export function ConnectionTest() {
  const m = useMessages('connect')
  const { locale } = useI18n()
  const { keys, names } = useApiKeys()
  const [chosenModel, setChosenModel] = useState<string>()
  const [chosenKey, setChosenKey] = useState<string>()
  const key = chosenKey && keys.includes(chosenKey) ? chosenKey : keys[0]
  const { models } = useCallableModels(key)
  const defaultModel = (models.find((model) => model.id.includes('flash')) ?? models[0])?.id ?? ''
  const [running, setRunning] = useState(false)
  const [result, setResult] = useState<TestResult>()
  const abortRef = useRef<AbortController | null>(null)

  useEffect(
    () => () => {
      abortRef.current?.abort()
    },
    [],
  )

  const model =
    chosenModel && models.some((item) => item.id === chosenModel) ? chosenModel : defaultModel

  const runTest = async () => {
    if (!model) return
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    setRunning(true)
    setResult(undefined)
    const started = performance.now()
    try {
      const headers: Record<string, string> = { 'Content-Type': 'application/json' }
      if (key) headers.Authorization = 'Bearer ' + key
      const response = await fetch(window.location.origin + '/v1/chat/completions', {
        method: 'POST',
        headers,
        signal: controller.signal,
        body: JSON.stringify({
          model,
          messages: [{ role: 'user', content: 'Hi' }],
          max_tokens: 128,
          stream: false,
        }),
      })
      const latencyMs = Math.max(1, Math.round(performance.now() - started))
      const text = await response.text()
      let parsed: unknown
      try {
        parsed = JSON.parse(text) as unknown
      } catch {
        parsed = undefined
      }
      if (!response.ok) {
        setResult({
          ok: false,
          latencyMs,
          status: response.status,
          message: extractError(parsed, text.trim() || `HTTP ${String(response.status)}`),
        })
        return
      }
      const reply = extractReply(parsed) || m.testEmptyReply
      setResult({ ok: true, latencyMs, model, reply })
      markProgress({ client: true })
    } catch (error) {
      if (controller.signal.aborted) return
      const latencyMs = Math.max(1, Math.round(performance.now() - started))
      setResult({
        ok: false,
        latencyMs,
        message: error instanceof Error ? error.message : String(error),
      })
    } finally {
      if (abortRef.current === controller) setRunning(false)
    }
  }

  return (
    <div
      data-connection-test
      className="flex flex-col gap-3 rounded-md border border-border bg-muted/40 p-4"
    >
      <div className="flex flex-wrap items-center gap-2">
        {models.length > 0 && (
          <Select
            label={m.model}
            size="sm"
            value={model}
            onValueChange={setChosenModel}
            options={models.map((item) => ({ value: item.id, label: item.id }))}
            className="w-full font-mono sm:w-[240px]"
          />
        )}
        {keys.length > 1 && (
          <Select
            label={m.key}
            size="sm"
            value={key ?? ''}
            onValueChange={setChosenKey}
            options={keys.map((item) => ({
              value: item,
              label: names[item] ? names[item] + ' · ' + maskKey(item) : maskKey(item),
            }))}
            className="w-full font-mono sm:w-[192px]"
          />
        )}
        <Tooltip disabledReason={!model && m.testNoModels}>
          <Button
            size="sm"
            variant="primary"
            loading={running}
            disabled={!model}
            onClick={() => {
              void runTest()
            }}
          >
            <Play size={14} aria-hidden />
            {m.testAction}
          </Button>
        </Tooltip>
        {running && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              abortRef.current?.abort()
              abortRef.current = null
              setRunning(false)
            }}
          >
            {m.cancel}
          </Button>
        )}
        <span className="text-xs text-foreground-muted">{m.testHint}</span>
      </div>
      {result &&
        (result.ok ? (
          <div
            role="status"
            data-test-result="ok"
            className="flex items-start gap-2 rounded-md border border-border bg-surface px-3 py-2 text-sm"
          >
            <CircleCheck size={16} aria-hidden className="mt-[2px] shrink-0 text-success-text" />
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2 text-xs text-foreground-muted">
                <span className="font-medium text-success-text">{m.testSucceeded}</span>
                <span>{formatDuration(result.latencyMs, locale)}</span>
                <span className="font-mono">{result.model}</span>
              </div>
              <p className="mt-1 line-clamp-3 text-sm break-words text-foreground">
                {result.reply}
              </p>
            </div>
          </div>
        ) : (
          <div
            role="alert"
            data-test-result="error"
            className="flex items-start gap-2 rounded-md border border-destructive-border bg-error-soft px-3 py-2 text-sm text-error-text"
          >
            <CircleAlert size={16} aria-hidden className="mt-[2px] shrink-0" />
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2 text-xs font-medium">
                <span>
                  {result.status
                    ? fill(m.testFailedStatus, { status: result.status })
                    : m.testFailed}
                </span>
                <span>{formatDuration(result.latencyMs, locale)}</span>
              </div>
              <p className="mt-1 line-clamp-3 text-xs break-words">{result.message}</p>
            </div>
          </div>
        ))}
    </div>
  )
}
