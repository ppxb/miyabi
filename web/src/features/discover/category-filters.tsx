import { XIcon } from 'lucide-react'

import { isMainCategory, useDiscoverTags, type NamedEntity } from '@/api/discover'
import { describeApiError } from '@/api/client'
import { InlineError } from '@/components/error-state'
import { OptionSelect } from '@/components/option-select'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import type { CategoryFilters as CategoryValues } from './search'
import { DISCOVER_ZONES as zones } from './constants'

export const MAIN_CATEGORY = 'main'
// Month requires a year; duration has no slot in the upstream filter mask.
export const UNSUPPORTED_CATEGORIES = new Set(['month', 'duration'])

const DEFAULT_FILTERS: CategoryValues = {
  zone: 'censored',
  categoryID: '',
  tagID: '',
  main: ''
}

const ALL_CONDITIONS = 'all'

function CommonFilterSelect({
  options,
  value,
  onValueChange
}: {
  options: NamedEntity[]
  value: string
  onValueChange: (value: string) => void
}) {
  const items = [
    { value: ALL_CONDITIONS, label: '全部条件' },
    ...options.map(option => ({ value: option.id, label: option.name }))
  ]
  return (
    <OptionSelect
      value={value || ALL_CONDITIONS}
      options={items}
      className="w-full sm:w-48"
      placeholder="全部条件"
      align="start"
      onChange={next => onValueChange(next === ALL_CONDITIONS ? '' : next)}
      onClear={() => onValueChange('')}
    />
  )
}

export function CategoryFilters({
  category,
  updateCategory
}: {
  category: CategoryValues
  updateCategory: (filters: Partial<CategoryValues>) => void
}) {
  const { zone, categoryID, tagID, main } = category
  const hasFilters = zone !== 'censored' || Boolean(categoryID) || Boolean(tagID) || Boolean(main)
  const taxonomy = useDiscoverTags(zone)
  const mainOptions = taxonomy.data?.find(item => item.id === MAIN_CATEGORY)?.tags ?? []
  const categories = (taxonomy.data ?? []).filter(
    item => item.id !== MAIN_CATEGORY && !UNSUPPORTED_CATEGORIES.has(item.id)
  )
  const selectedCategory = categories.find(item => item.id === categoryID)
  const effectiveCategoryID = selectedCategory?.id ?? ''
  const categoryItems = [
    { value: 'all', label: '全部分类' },
    ...categories.map(category => ({ value: category.id, label: category.name }))
  ]
  const tagItems = [
    { value: 'all', label: '全部标签' },
    ...(selectedCategory?.tags ?? []).map(tag => ({ value: tag.id, label: tag.name }))
  ]

  return (
    <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
      <OptionSelect
        value={zone}
        options={zones}
        className="w-full sm:w-32"
        align="start"
        onChange={value => updateCategory({ ...DEFAULT_FILTERS, zone: value })}
        onClear={() => updateCategory(DEFAULT_FILTERS)}
      />

      {taxonomy.isLoading ? (
        <>
          <Skeleton className="h-9 w-full rounded-full sm:w-48" />
          <Skeleton className="h-9 w-full rounded-full sm:w-56" />
          <Skeleton className="h-9 w-full rounded-full sm:w-48" />
        </>
      ) : taxonomy.isError ? (
        <InlineError
          onRetry={() => void taxonomy.refetch()}
          retrying={taxonomy.isFetching}
          retryLabel="重试分类"
        >
          {describeApiError(taxonomy.error)}
        </InlineError>
      ) : (
        <>
          <OptionSelect
            value={effectiveCategoryID || 'all'}
            options={categoryItems}
            className="w-full sm:w-48"
            align="start"
            onChange={value =>
              updateCategory({
                categoryID: value === 'all' ? '' : value,
                tagID: ''
              })
            }
            onClear={() => updateCategory({ categoryID: '', tagID: '' })}
          />
          <OptionSelect
            value={tagID || 'all'}
            options={tagItems}
            className="w-full sm:w-56"
            placeholder="全部标签"
            align="start"
            onChange={value =>
              updateCategory({
                categoryID: effectiveCategoryID,
                tagID: value === 'all' ? '' : value
              })
            }
            onClear={() => updateCategory({ categoryID: effectiveCategoryID, tagID: '' })}
          />
          {mainOptions.length > 0 ? (
            <CommonFilterSelect
              options={mainOptions}
              value={main}
              onValueChange={mainValue =>
                updateCategory({ main: isMainCategory(mainValue) ? mainValue : '' })
              }
            />
          ) : null}
        </>
      )}

      {hasFilters ? (
        <Button
          type="button"
          variant="ghost"
          className="self-start"
          onClick={() => updateCategory(DEFAULT_FILTERS)}
        >
          <XIcon />
          重置
        </Button>
      ) : null}
    </div>
  )
}
