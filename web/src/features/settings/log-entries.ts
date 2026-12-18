export type LogLevelFilter = 'all' | 'error' | 'warn' | 'info'

export type LogEntry = {
  key: number
  raw: string
  time: string
  date: string
  level: string
  message: string
  fields: Record<string, unknown>
  parsed: boolean
}

export const LOG_LEVEL_FILTERS: ReadonlyArray<{ value: LogLevelFilter; label: string }> = [
  { value: 'all', label: '全部' },
  { value: 'error', label: '错误' },
  { value: 'warn', label: '警告' },
  { value: 'info', label: '信息' }
]

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function displayTime(value: string) {
  const match = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}:\d{2})/.exec(value)
  return match ? `${match[1]} ${match[2]}` : value
}

export function parseLogLine(raw: string, key: number): LogEntry {
  try {
    const value: unknown = JSON.parse(raw)
    if (!isRecord(value)) throw new Error('log entry is not an object')
    const fields: Record<string, unknown> = {}
    for (const [name, field] of Object.entries(value)) {
      if (name !== 'time' && name !== 'level' && name !== 'msg') fields[name] = field
    }
    const date = typeof value.time === 'string' ? value.time : ''
    const level = typeof value.level === 'string' ? value.level.toUpperCase() : ''
    const message = typeof value.msg === 'string' ? value.msg : ''
    return {
      key,
      raw,
      date,
      time: date ? displayTime(date) : '',
      level: level || 'OTHER',
      message: message || raw,
      fields,
      parsed: true
    }
  } catch {
    return { key, raw, date: '', time: '', level: 'OTHER', message: raw, fields: {}, parsed: false }
  }
}

export function parseLogLines(lines: readonly string[]): LogEntry[] {
  return lines.map((line, index) => parseLogLine(line, index))
}

function matchesLevel(level: string, filter: LogLevelFilter) {
  switch (filter) {
    case 'error':
      return level === 'ERROR'
    case 'warn':
      return level === 'WARN' || level === 'WARNING'
    case 'info':
      return level === 'INFO' || level === 'DEBUG'
    default:
      return true
  }
}

export function filterLogEntries(entries: readonly LogEntry[], level: LogLevelFilter): LogEntry[] {
  return entries.filter(entry => matchesLevel(entry.level, level))
}

export function logLevelCounts(entries: readonly LogEntry[]): Record<LogLevelFilter, number> {
  const counts: Record<LogLevelFilter, number> = {
    all: entries.length,
    error: 0,
    warn: 0,
    info: 0
  }
  for (const entry of entries) {
    if (matchesLevel(entry.level, 'error')) counts.error++
    else if (matchesLevel(entry.level, 'warn')) counts.warn++
    else if (matchesLevel(entry.level, 'info')) counts.info++
  }
  return counts
}

/** Row-only metadata hidden from the inline field list (still kept in JSON detail). */
export function isHiddenInlineField(key: string) {
  return key === 'id' || key === 'task_id' || key === 'type' || key === 'kind'
}

/** Scalar fields shown inline on a log row; nested objects stay in the JSON detail. */
export function inlineLogFields(
  fields: Record<string, unknown>,
  limit = 6
): Array<[string, string]> {
  const list: Array<[string, string]> = []
  for (const [key, value] of Object.entries(fields)) {
    if (isHiddenInlineField(key) || value === null || typeof value === 'object' || value === '')
      continue
    const text = String(value)
    list.push([key, text.length > 160 ? `${text.slice(0, 160)}…` : text])
    if (list.length >= limit) break
  }
  return list
}
