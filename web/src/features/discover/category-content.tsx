import type { CategoryFilters as CategoryValues } from './search'
import { BrowseResults } from './browse-results'
import { CategoryFilters } from './category-filters'
import { categoryMovieParams } from './category-params'
import { useCategoryTaxonomy } from './use-category-taxonomy'

export function CategoryContent({
  category,
  onCategoryChange,
  page,
  onPageChange
}: {
  category: CategoryValues
  onCategoryChange: (filters: Partial<CategoryValues>) => void
  page: number
  onPageChange: (page: number) => void
}) {
  const { zone, categoryID } = category
  const { selectedCategory } = useCategoryTaxonomy(zone, categoryID)

  return (
    <div className="space-y-6">
      <CategoryFilters category={category} updateCategory={onCategoryChange} />
      <BrowseResults
        params={categoryMovieParams(page, category, selectedCategory?.id)}
        onPageChange={onPageChange}
      />
    </div>
  )
}
