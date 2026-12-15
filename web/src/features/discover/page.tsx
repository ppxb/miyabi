import { AppPage } from '@/components/app-page'
import { MovieGridSkeleton } from '@/components/movie/movie-grid-skeleton'
import { PageHeader } from '@/components/page-header'
import { useJavDBStatus } from '@/api/javdb'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { BrowseResults } from './browse-results'
import { CategoryFilters } from './category-filters'
import { DISCOVER_PAGE_SIZE } from './constants'
import {
  categoryBrowseParams,
  categoryFromSearch,
  updateCategorySearch,
  viewBrowseParams,
  type DiscoverSearch,
  type DiscoverView
} from './search'

export function DiscoverPage({
  search,
  onSearchChange
}: {
  search: DiscoverSearch
  onSearchChange: (next: DiscoverSearch, options?: { replace?: boolean }) => void
}) {
  const javdb = useJavDBStatus()
  const categoryAvailable = javdb.data?.authenticated === true
  const requestedView = search.view ?? 'released'
  const categoryPending = requestedView === 'category' && javdb.isPending
  const view =
    requestedView === 'category' && !categoryAvailable && !categoryPending
      ? 'released'
      : requestedView
  const page = search[`${view}Page`] ?? 1
  const category = categoryFromSearch(search)
  const setPage = (view: DiscoverView, page: number) =>
    onSearchChange({ ...search, [`${view}Page`]: page > 1 ? page : undefined })
  const setView = (view: DiscoverView) =>
    onSearchChange({ ...search, view: view === 'released' ? undefined : view })

  return (
    <AppPage>
      <PageHeader
        title="探索"
        description={
          categoryAvailable ? '浏览最新发行、即将发行和分类内容' : '浏览最新发行和即将发行内容'
        }
      />
      <div className="flex min-w-0 flex-1 flex-col gap-6">
        <Tabs value={view} onValueChange={value => setView(value as DiscoverView)}>
          <TabsList>
            <TabsTrigger value="released">最新发行</TabsTrigger>
            <TabsTrigger value="upcoming">即将发行</TabsTrigger>
            {categoryAvailable || categoryPending ? (
              <TabsTrigger value="category">分类浏览</TabsTrigger>
            ) : null}
          </TabsList>
        </Tabs>

        {categoryPending ? (
          <MovieGridSkeleton count={DISCOVER_PAGE_SIZE} />
        ) : view === 'category' ? (
          <div className="space-y-6">
            <CategoryFilters
              category={category}
              updateCategory={filters =>
                onSearchChange(updateCategorySearch(search, filters), { replace: true })
              }
            />
            <BrowseResults
              params={{
                page,
                limit: DISCOVER_PAGE_SIZE,
                sort: 'release',
                order: 'desc',
                ...categoryBrowseParams(category)
              }}
              onPageChange={next => setPage('category', next)}
            />
          </div>
        ) : (
          <BrowseResults
            key={view}
            params={viewBrowseParams(view, page)}
            onPageChange={next => setPage(view, next)}
          />
        )}
      </div>
    </AppPage>
  )
}
