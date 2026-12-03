import { InlineError } from '@/components/error-state'
import { OptionSelect } from '@/components/option-select'
import { Skeleton } from '@/components/ui/skeleton'
import type { CategoryFilters as CategoryValues } from './search'
import { CommonFilterSelect } from './common-filter-select'
import { DISCOVER_ZONES as zones } from './constants'
import { useCategoryTaxonomy } from './use-category-taxonomy'

export function CategoryFilters({
  category,
  updateCategory
}: {
  category: CategoryValues
  updateCategory: (filters: Partial<CategoryValues>) => void
}) {
  const { zone, categoryID, tagID, main } = category
  const { taxonomy, mainOptions, categories, selectedCategory } = useCategoryTaxonomy(
    zone,
    categoryID
  )
  const effectiveCategoryID = selectedCategory?.id ?? ''
  const categoryItems = categories.map(item => ({ value: item.id, label: item.name }))
  const tagItems = [
    { value: 'all', label: '全部标签' },
    ...(selectedCategory?.tags ?? []).map(tag => ({ value: tag.id, label: tag.name }))
  ]

  return (
    <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
      <OptionSelect
        className="w-full sm:w-32"
        align="start"
        value={zone}
        options={zones}
        onChange={value => updateCategory({ zone: value, categoryID: '', tagID: '', main: '' })}
      />

      {taxonomy.isLoading ? (
        <>
          <Skeleton className="h-8 w-full rounded-lg sm:w-48" />
          <Skeleton className="h-8 w-full rounded-lg sm:w-56" />
          <Skeleton className="h-8 w-full rounded-lg sm:w-48" />
        </>
      ) : taxonomy.isError ? (
        <InlineError
          onRetry={() => taxonomy.refetch()}
          retrying={taxonomy.isFetching}
          retryLabel="重试分类"
        >
          分类加载失败
        </InlineError>
      ) : (
        <>
          <OptionSelect
            className="w-full sm:w-48"
            align="start"
            placeholder="选择分类"
            value={effectiveCategoryID}
            options={categoryItems}
            onChange={value => updateCategory({ categoryID: value, tagID: '' })}
          />
          <OptionSelect
            className="w-full sm:w-56"
            align="start"
            value={tagID || 'all'}
            options={tagItems}
            onChange={value =>
              updateCategory({
                categoryID: effectiveCategoryID,
                tagID: value === 'all' ? '' : value
              })
            }
          />
          {mainOptions.length > 0 ? (
            <CommonFilterSelect
              options={mainOptions}
              value={main}
              onValueChange={mainValue => updateCategory({ main: mainValue ?? '' })}
            />
          ) : null}
        </>
      )}
    </div>
  )
}
