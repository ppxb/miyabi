import { AppPage } from '@/components/app-page'
import { PageHeader } from '@/components/page-header'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { BrowseResults } from './browse-results'
import { viewBrowseParams } from './browse-params'
import type { DiscoverSearch, DiscoverView } from './search'

export function DiscoverPage({
  search,
  onSearchChange
}: {
  search: DiscoverSearch
  onSearchChange: (next: DiscoverSearch, options?: { replace?: boolean }) => void
}) {
  const view = search.view ?? 'released'
  const page = search[`${view}Page`] ?? 1
  const setPage = (view: DiscoverView, page: number) =>
    onSearchChange({ ...search, [`${view}Page`]: page > 1 ? page : undefined })
  const setView = (view: DiscoverView) =>
    onSearchChange({ ...search, view: view === 'released' ? undefined : view })

  return (
    <AppPage>
      <PageHeader title="探索" description="浏览最新发行和即将发行" />
      <div className="min-w-0 space-y-6">
        <Tabs value={view} onValueChange={value => setView(value as DiscoverView)}>
          <TabsList>
            <TabsTrigger value="released">最新发行</TabsTrigger>
            <TabsTrigger value="upcoming">即将发行</TabsTrigger>
          </TabsList>
        </Tabs>

        <BrowseResults
          key={view}
          params={viewBrowseParams(view, page)}
          onPageChange={next => setPage(view, next)}
        />
      </div>
    </AppPage>
  )
}
