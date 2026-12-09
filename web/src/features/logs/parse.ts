import type { LogEntry } from '@/features/logs/types'
import type { Locale } from '@/lib/format'
import { serverText } from '@/lib/i18n'

// LogField 是日志行中的一个字段，key 可选，渲染为不可跨行拆开的标签块
export interface LogField {
  key?: string
  value: string
}

// ParsedLog 是结构化排版后的单条日志：正文、可选 HTTP 状态码、主行字段与收进展开详情的内部字段
export interface ParsedLog {
  message: string
  status?: number
  fields: LogField[]
  details: LogField[]
}

// internalKeys 是收进展开详情的内部与连接诊断字段，不在主行铺开
const internalKeys = new Set([
  '复用',
  '空闲',
  '代理',
  'reuse',
  'idle',
  'proxy',
  'client_ip',
  '上游模型',
  '温度',
  'TopP',
  '思考预算',
  '最大输出',
  '档位',
  '协议',
  '流式',
  'method',
  'path',
  'latency_ms',
  'status',
  'trace_id',
  'session',
])

// accessPattern 匹配 http.access 访问日志的默认文本形状："200 | 12ms | 127.0.0.1 | POST /v1/chat/completions"
const accessPattern = /^(\d{3}) \| ([^|]+) \| ([^|]+) \| (.+)$/

// parseLogEntry 把日志条目的文本与结构化属性拆成正文、状态码、可见字段与内部详情字段
export function parseLogEntry(entry: LogEntry, locale?: Locale): ParsedLog {
  const t = (text: string) => serverText(text, locale)
  // translateKey 翻译字段名：服务端译文表以“键=%s”登记时按完整键值对查表取出字段名
  const translateKey = (key: string) => {
    const direct = t(key)
    if (direct !== key) return direct
    const probed = t(`${key}=0`)
    const probedEq = probed.indexOf('=')
    return probedEq > 0 ? probed.slice(0, probedEq).trim() : direct
  }
  const lines = entry.message.split('\n')
  const head = (lines[0] ?? '').trim()
  const fields: LogField[] = []
  const details: LogField[] = []
  const seenRawKeys = new Set<string>()
  let status: number | undefined
  let message = ''

  const access = accessPattern.exec(head)
  if (entry.event === 'http.access' || access) {
    if (access) {
      status = Number(access[1])
      const raw = (access[2] ?? '').trim()
      fields.push({ value: raw.replace(/^(\d+(?:\.\d+)?)(ms|s)$/, '$1 $2') })
      const ip = (access[3] ?? '').trim()
      if (ip) details.push({ key: 'IP', value: ip })
      message = (access[4] ?? '').trim()
    } else {
      const attrs = entry.attrs ?? {}
      if (typeof attrs.status === 'number') status = attrs.status
      if (typeof attrs.latency_ms === 'number')
        fields.push({ value: `${String(attrs.latency_ms)} ms` })
      if (typeof attrs.client_ip === 'string' && attrs.client_ip) {
        details.push({ key: 'IP', value: attrs.client_ip })
      }
      const method = typeof attrs.method === 'string' ? attrs.method : ''
      const path = typeof attrs.path === 'string' ? attrs.path : ''
      message = method && path ? `${method} ${path}` : t(head)
    }
  } else {
    const parts = head.split(' | ')
    for (let i = 0; i < parts.length; i++) {
      const part = (parts[i] ?? '').trim()
      if (!part) continue
      const eq = part.indexOf('=')
      const isPair = eq > 0 && !part.slice(0, eq).includes(' ')
      if (i === 0 && !isPair) {
        message = t(part)
        continue
      }
      if (isPair) {
        const rawKey = part.slice(0, eq).trim()
        const rawVal = part.slice(eq + 1).trim()
        if ((rawKey === '状态' || rawKey === 'status') && /^\d{3}$/.test(rawVal)) {
          status = Number(rawVal)
          continue
        }
        if (rawVal === '' || rawVal === '-') continue
        seenRawKeys.add(rawKey)
        const translated = t(part)
        const translatedEq = translated.indexOf('=')
        const key =
          translatedEq > 0 ? translated.slice(0, translatedEq).trim() : translateKey(rawKey)
        const value = (
          translatedEq > 0 ? translated.slice(translatedEq + 1).trim() : t(rawVal)
        ).replace(/^(\d+(?:\.\d+)?)(ms)$/, '$1 $2')
        const target = internalKeys.has(rawKey) ? details : fields
        target.push({ key, value })
      } else {
        fields.push({ value: t(part) })
      }
    }
    if (!message && fields.length > 0 && !fields[0]?.key) {
      message = fields.shift()?.value ?? ''
    }
  }

  for (const extra of lines.slice(1)) {
    const trimmed = extra.trim()
    if (trimmed) details.push({ value: t(trimmed) })
  }

  if (entry.attrs && entry.event !== 'http.access') {
    const existingKeys = new Set([
      ...seenRawKeys,
      ...fields.map((f) => f.key).filter(Boolean),
      ...details.map((f) => f.key).filter(Boolean),
    ])
    for (const [key, raw] of Object.entries(entry.attrs)) {
      if (raw === null || raw === undefined || raw === '') continue
      if (key === 'status' && typeof raw === 'number' && status === undefined) {
        status = raw
        continue
      }
      const label = translateKey(key)
      if (existingKeys.has(label) || existingKeys.has(key)) continue
      const value = typeof raw === 'string' ? t(raw) : JSON.stringify(raw)
      const target = internalKeys.has(key) ? details : fields
      target.push({ key: label, value })
    }
  }

  return {
    message: message || t(head),
    ...(status !== undefined ? { status } : {}),
    fields,
    details,
  }
}
