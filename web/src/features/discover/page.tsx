import { AppPage } from '@/components/app-page'
import { PageHeader } from '@/components/page-header'
import { useJavDBStatus } from '@/api/javdb'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { BrowseResults } from './browse-results'
import { CategoryContent } from './category-content'
import { viewBrowseParams } from './browse-params'
import { categoryFromSearch, updateCategorySearch, type DiscoverSearch, type DiscoverView } from './search'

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
  const view = requestedView === 'category' && !categoryAvailable ? 'released' : requestedView
  const page = search[`${view}Page`] ?? 1
  const setPage = (view: DiscoverView, page: number) =>
    onSearchChange({ ...search, [`${view}Page`]: page > 1 ? page : undefined })
  const setView = (view: DiscoverView) =>
    onSearchChange({ ...search, view: view === 'released' ? undefined : view })

  return (
    <AppPage>
      <PageHeader title="探索" description="浏览最新发行、即将发行和分类内容" />
      <div className="flex min-w-0 flex-1 flex-col gap-6">
        <Tabs value={view} onValueChange={value => setView(value as DiscoverView)}>
          <TabsList>
            <TabsTrigger value="released">最新发行</TabsTrigger>
            <TabsTrigger value="upcoming">即将发行</TabsTrigger>
            {categoryAvailable ? <TabsTrigger value="category">分类浏览</TabsTrigger> : null}
          </TabsList>
        </Tabs>

        {view === 'category' ? (
          <CategoryContent
            category={categoryFromSearch(search)}
            onCategoryChange={filters =>
              onSearchChange(updateCategorySearch(search, filters), { replace: true })
            }
            page={page}
            onPageChange={next => setPage('category', next)}
          />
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
