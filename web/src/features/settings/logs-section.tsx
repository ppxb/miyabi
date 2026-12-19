import {
  ArchiveIcon,
  HardDriveIcon,
  RefreshCwIcon,
  ScrollTextIcon,
  TriangleAlertIcon
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { cn } from 'cn'

import { useLogs } from '@/api/data'
import { InlineError } from '@/components/error-state'
import { StatList } from '@/components/stat-list'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { formatSize } from '@/lib/format'
import {
  LOG_LEVEL_FILTERS,
  filterLogEntries,
  inlineLogFields,
  isHiddenInlineField,
  logLevelCounts,
  parseLogLines,
  type LogEntry,
  type LogLevelFilter
} from './log-entries'
import { SettingRow, SettingsLoading, SettingsSection } from './shared'

const numberFormat = new Intl.NumberFormat('zh-CN')

// Shared sizing for log level, task type and kind chips.
const logChipClass =
  'h-4 shrink-0 gap-0 rounded border-0 px-1.5 py-0 text-[10px] leading-none font-semibold tracking-wide uppercase'

function levelBadgeClass(level: string) {
  switch (level) {
    case 'ERROR':
      return 'bg-destructive/15 text-destructive dark:bg-destructive/25'
    case 'WARN':
    case 'WARNING':
      return 'bg-amber-500/15 text-amber-700 dark:text-amber-400'
    case 'INFO':
      return 'bg-info/10 text-info'
    default:
      return 'bg-muted text-muted-foreground'
  }
}

function levelLabel(level: string) {
  return level === 'WARNING' ? 'WARN' : level
}

function InlineLogField({ name, value }: { name: string; value: string }) {
  return (
    <span className="break-all">
      <span className="text-foreground/60">{name}</span> {value}
    </span>
  )
}

function LogRow({ entry }: { entry: LogEntry }) {
  const inline = inlineLogFields(entry.fields)
  const typeLabel = typeof entry.fields.type === 'string' ? entry.fields.type : ''
  const kindLabel = typeof entry.fields.kind === 'string' ? entry.fields.kind : ''
  const meaningful = Object.entries(entry.fields).filter(([key]) => !isHiddenInlineField(key))
  const hasDetail =
    entry.parsed &&
    (meaningful.some(([, value]) => value !== null && typeof value === 'object') ||
      meaningful.some(([, value]) => typeof value === 'string' && value.length > 160) ||
      meaningful.filter(([, value]) => value !== null && typeof value !== 'object' && value !== '')
        .length > inline.length)
  return (
    <li className="space-y-1.5 px-3 py-2 sm:px-4">
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
        {entry.time ? (
          <span className="shrink-0 text-xs text-muted-foreground tabular-nums" title={entry.date}>
            {entry.time}
          </span>
        ) : null}
        {entry.parsed ? (
          <span
            className={cn('inline-flex items-center', logChipClass, levelBadgeClass(entry.level))}
          >
            {levelLabel(entry.level)}
          </span>
        ) : null}
        {typeLabel ? (
          <Badge variant="secondary" className={logChipClass}>
            {typeLabel}
          </Badge>
        ) : null}
        {kindLabel ? (
          <Badge variant="secondary" className={logChipClass}>
            {kindLabel}
          </Badge>
        ) : null}
        <span className="min-w-0 text-xs leading-5 break-words text-foreground sm:text-[0.8125rem]">
          {entry.message}
        </span>
      </div>
      {inline.length > 0 ? (
        <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs leading-5 text-muted-foreground">
          {inline.map(([key, value]) => (
            <InlineLogField key={key} name={key} value={value} />
          ))}
        </p>
      ) : null}
      {hasDetail ? (
        <Collapsible>
          <CollapsibleTrigger
            render={
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="gap-1 px-2 text-xs text-muted-foreground"
              />
            }
          >
            详情
          </CollapsibleTrigger>
          <CollapsibleContent>
            <pre className="mt-1.5 max-h-64 overflow-auto rounded-lg bg-background/80 p-2 text-[11px] leading-4 break-all whitespace-pre-wrap text-muted-foreground ring-1 ring-border/60">
              {JSON.stringify(entry.fields, null, 2)}
            </pre>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
    </li>
  )
}

export function LogsSection() {
  const logs = useLogs()
  const [level, setLevel] = useState<LogLevelFilter>('all')
  const listRef = useRef<HTMLDivElement>(null)

  const entries = useMemo(() => parseLogLines(logs.data?.lines ?? []).reverse(), [logs.data?.lines])
  const filtered = useMemo(() => filterLogEntries(entries, level), [entries, level])
  const counts = useMemo(() => logLevelCounts(entries), [entries])

  useEffect(() => {
    if (listRef.current) listRef.current.scrollTop = 0
  }, [level])

  const meta = logs.data

  return (
    <SettingsSection icon={<ScrollTextIcon />} title="运行日志">
      <SettingRow
        title="日志文件"
        description={meta?.path ?? (logs.isPending ? '正在读取日志路径…' : '无法读取日志路径')}
        descriptionLoading={logs.isPending}
      >
        <Button
          type="button"
          variant="outline"
          size="icon"
          title="刷新日志"
          aria-label="刷新日志"
          disabled={logs.isFetching}
          onClick={() => void logs.refetch()}
        >
          {logs.isFetching ? <Spinner /> : <RefreshCwIcon />}
        </Button>
      </SettingRow>
      {logs.isError ? (
        <InlineError onRetry={() => void logs.refetch()} retrying={logs.isFetching}>
          无法读取运行日志。
        </InlineError>
      ) : logs.isPending ? (
        <SettingsLoading rows={2} />
      ) : meta ? (
        <>
          <StatList
            stats={[
              { label: '当前日志', value: formatSize(meta.size_bytes), icon: ScrollTextIcon },
              { label: '轮转备份', value: formatSize(meta.backup_size_bytes), icon: ArchiveIcon },
              { label: '单文件上限', value: formatSize(meta.max_file_bytes), icon: HardDriveIcon }
            ]}
          />
          {meta.dropped_records > 0 ? (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-xl border border-destructive/30 bg-destructive/5 px-3 py-2 text-xs text-destructive"
            >
              <TriangleAlertIcon className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              <p>
                日志写入队列已满，运行期间已丢弃 {numberFormat.format(meta.dropped_records)}{' '}
                条记录，可尝试调低日志级别或降低并发。
              </p>
            </div>
          ) : null}
          <div className="space-y-3">
            <Tabs value={level} onValueChange={value => setLevel(value as LogLevelFilter)}>
              <TabsList aria-label="日志级别筛选">
                {LOG_LEVEL_FILTERS.map(item => (
                  <TabsTrigger key={item.value} value={item.value}>
                    {item.label}
                    <span className="tabular-nums opacity-70">{counts[item.value]}</span>
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
            <div className="overflow-hidden rounded-xl border bg-muted/30">
              <div
                ref={listRef}
                className="h-[26rem] scroll-fade-y overflow-auto overscroll-contain"
              >
                {filtered.length > 0 ? (
                  <ul className="divide-y divide-border/60">
                    {filtered.map(entry => (
                      <LogRow key={entry.key} entry={entry} />
                    ))}
                  </ul>
                ) : (
                  <p className="p-4 text-sm text-muted-foreground">
                    {entries.length > 0 ? '当前级别暂无日志' : '暂无日志'}
                  </p>
                )}
              </div>
            </div>
          </div>
        </>
      ) : null}
    </SettingsSection>
  )
}
