import type { LogEntry, LogLevel } from '@/features/logs/types'
import type { Locale } from '@/lib/format'
import { serverText } from '@/lib/i18n'

// levelRank 是日志级别的严重程度
const levelRank: Record<LogLevel, number> = { DEBUG: 0, INFO: 1, WARN: 2, ERROR: 3 }

// minimumLevels 是级别筛选的取值，all 显示全部
const minimumLevels = ['all', 'INFO', 'WARN', 'ERROR'] as const

// MinimumLevel 是级别筛选的取值
export type MinimumLevel = (typeof minimumLevels)[number]

// LogFilter 是日志页的筛选条件
interface LogFilter {
  level: MinimumLevel
  source: string
  q: string
}

// parseLogFilter 从 URL 参数读取日志筛选条件
export function parseLogFilter(params: URLSearchParams): LogFilter {
  const level = params.get('level')
  return {
    level: minimumLevels.find((value) => value === level) ?? 'all',
    source: params.get('source') ?? '',
    q: params.get('q') ?? '',
  }
}

// requestStages 返回各进行中请求的当前阶段：该请求最近一条 request.progress 日志的首行去掉模型一项，各项按界面语言翻译后以中点相连，键为请求 ID；给定 ids 时倒序查找并在找齐后停止
export function requestStages(logs: LogEntry[], ids?: ReadonlySet<string>, locale?: Locale) {
  const stages = new Map<string, string>()
  if (ids?.size === 0) return stages
  for (let i = logs.length - 1; i >= 0; i--) {
    const entry = logs[i]
    if (!entry?.request_id || entry.event !== 'request.progress') continue
    if (ids && !ids.has(entry.request_id)) continue
    if (stages.has(entry.request_id)) continue
    const line = entry.message.split('\n')[0] ?? ''
    stages.set(
      entry.request_id,
      line
        .split(' | ')
        .filter((part) => !part.startsWith('模型='))
        .map((part) => serverText(part, locale))
        .join(' · '),
    )
    if (stages.size === ids?.size) break
  }
  return stages
}

// translatedCache 按日志条目与界面语言缓存翻译后的小写检索串，避免实时过滤时对历史日志重复翻译
const translatedCache = new WeakMap<LogEntry, { lang: string; text: string }>()

// translatedLower 返回条目的小写翻译文本并按界面语言缓存
function translatedLower(entry: LogEntry, locale?: Locale) {
  const lang = locale ?? document.documentElement.lang
  const cached = translatedCache.get(entry)
  if (cached?.lang === lang) return cached.text
  const text = serverText(entry.message, locale).toLowerCase()
  translatedCache.set(entry, { lang, text })
  return text
}

// matchLog 判断日志是否达到最低级别、来源相同，且消息原文、按界面语言翻译的消息或来源包含搜索词
export function matchLog(entry: LogEntry, filter: LogFilter, locale?: Locale) {
  if (filter.level !== 'all' && levelRank[entry.level] < levelRank[filter.level]) return false
  if (filter.source && entry.source !== filter.source) return false
  const needle = filter.q.trim().toLowerCase()
  return (
    !needle ||
    entry.message.toLowerCase().includes(needle) ||
    translatedLower(entry, locale).includes(needle) ||
    entry.source.toLowerCase().includes(needle)
  )
}
