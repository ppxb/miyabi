import { XIcon } from 'lucide-react'

import type { LibraryFilterOptions } from '@/api/library'
import { OptionSelect } from '@/components/option-select'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useDebouncedSearch } from '@/hooks/use-debounced-search'
import { providerLabel } from '@/lib/source'
import { FilterMultiSelect } from './filter-multi-select'
import type { MoviesFilter } from './types'

const SORT_OPTIONS = [
  { value: 'recent', label: '最近加入' },
  { value: 'rating', label: '评分最高' },
  { value: 'release', label: '发行日期' }
] as const

const SOURCE_OPTIONS = [
  { value: 'all', label: '全部来源' },
  { value: '115', label: providerLabel('115') },
  { value: 'guangya', label: providerLabel('guangya') },
  { value: 'pikpak', label: providerLabel('pikpak') },
  { value: 'local', label: '本地' }
] as const

const STATUS_OPTIONS = [
  { value: 'all', label: '全部状态' },
  { value: 'done', label: '已刮削' },
  { value: 'pending', label: '待刮削' },
  { value: 'failed', label: '刮削失败' }
] as const

export function MovieFilterBar({
  options,
  value,
  onChange
}: {
  options?: LibraryFilterOptions
  value: MoviesFilter
  onChange: (next: MoviesFilter, options?: { replace?: boolean }) => void
}) {
  const [query, setQuery] = useDebouncedSearch(value.q, q =>
    onChange({ ...value, q }, { replace: true })
  )

  const sortValue = value.sort ?? 'recent'
  const sourceValue = value.source ?? 'all'
  const statusValue = value.status ?? 'all'

  const hasFilters =
    Boolean(value.q) ||
    Boolean(value.source) ||
    Boolean(value.status) ||
    (value.actorNames?.length ?? 0) > 0 ||
    (value.makerNames?.length ?? 0) > 0 ||
    (value.seriesNames?.length ?? 0) > 0

  const reset = () => {
    setQuery('')
    onChange({ sort: value.sort }, { replace: true })
  }

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2">
      <Input
        aria-label="搜索番号或标题"
        className="w-full sm:w-60"
        placeholder="搜索番号或标题"
        value={query}
        onChange={event => setQuery(event.target.value)}
      />

      <OptionSelect
        align="start"
        value={sortValue}
        options={SORT_OPTIONS}
        onChange={next => onChange({ ...value, sort: next })}
      />

      <OptionSelect
        align="start"
        value={sourceValue}
        options={SOURCE_OPTIONS}
        onChange={next => onChange({ ...value, source: next === 'all' ? undefined : next })}
      />

      <OptionSelect
        align="start"
        value={statusValue}
        options={STATUS_OPTIONS}
        onChange={next => onChange({ ...value, status: next === 'all' ? undefined : next })}
      />

      <FilterMultiSelect
        label="演员"
        options={options?.actors ?? []}
        value={value.actorNames ?? []}
        onChange={next => onChange({ ...value, actorNames: next.length ? next : undefined })}
      />
      <FilterMultiSelect
        label="制片商"
        options={options?.makers ?? []}
        value={value.makerNames ?? []}
        onChange={next => onChange({ ...value, makerNames: next.length ? next : undefined })}
      />
      <FilterMultiSelect
        label="系列"
        options={options?.series ?? []}
        value={value.seriesNames ?? []}
        onChange={next => onChange({ ...value, seriesNames: next.length ? next : undefined })}
      />

      {hasFilters ? (
        <Button type="button" variant="ghost" onClick={reset}>
          <XIcon />
          清除
        </Button>
      ) : null}
    </div>
  )
}
