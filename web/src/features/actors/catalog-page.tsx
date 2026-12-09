import { ACTOR_PAGE_SIZE, useActorCatalog, type ActorFollowFilter } from '@/api/actors'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { OptionSelect } from '@/components/option-select'
import { PageHeader } from '@/components/page-header'
import { Input } from '@/components/ui/input'
import { useDebouncedSearch } from '@/hooks/use-debounced-search'
import { totalPages } from '@/lib/pagination'
import { ActorCard } from './actor-card'
import { ActorGridLayout } from './actor-grid-layout'
import { ActorGridSkeleton } from './actor-grid-skeleton'

const FOLLOW_OPTIONS = [
  { value: 'all', label: '全部状态' },
  { value: 'followed', label: '已关注' },
  { value: 'unfollowed', label: '未关注' }
] as const

export function ActorsCatalogPage({
  q,
  follow,
  page,
  onSearchChange
}: {
  q?: string
  follow?: ActorFollowFilter
  page: number
  onSearchChange: (next: { q?: string; follow?: ActorFollowFilter; page?: number }) => void
}) {
  const [query, setQuery] = useDebouncedSearch(q, next =>
    onSearchChange({ q: next, follow, page: undefined })
  )

  const catalog = useActorCatalog({ q: q ?? '', follow, page })
  const items = catalog.data?.actors ?? []
  const pageCount = totalPages(catalog.data?.total, catalog.data?.limit ?? ACTOR_PAGE_SIZE)

  return (
    <AppPage>
      <PageHeader title="演员" description="浏览演员详细信息" />
      <div className="flex flex-wrap items-center gap-2">
        <Input
          aria-label="搜索演员名称"
          className="w-full sm:w-60"
          placeholder="搜索演员名称"
          value={query}
          onChange={event => setQuery(event.target.value)}
        />
        <OptionSelect
          className="w-36"
          align="start"
          value={follow ?? 'all'}
          options={FOLLOW_OPTIONS}
          onChange={next =>
            onSearchChange({
              q: q?.trim() || undefined,
              follow: next === 'all' ? undefined : next,
              page: undefined
            })
          }
        />
      </div>
      {catalog.isPending ? (
        <ActorGridSkeleton count={ACTOR_PAGE_SIZE} />
      ) : catalog.isError ? (
        <ErrorState
          message="无法读取演员，请检查后端服务后重试"
          onRetry={() => void catalog.refetch()}
          retrying={catalog.isFetching}
        />
      ) : items.length === 0 ? (
        <EmptyState title="没有匹配的演员" />
      ) : (
        <>
          <ActorGridLayout>
            {items.map(actor => (
              <ActorCard key={actor.key} actor={actor} />
            ))}
          </ActorGridLayout>
          <ListPagination
            page={page}
            totalPages={pageCount}
            disabled={catalog.isFetching}
            onPageChange={next =>
              onSearchChange({
                q: q?.trim() || undefined,
                follow,
                page: next > 1 ? next : undefined
              })
            }
          />
        </>
      )}
    </AppPage>
  )
}
