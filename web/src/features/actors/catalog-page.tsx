import { ACTOR_PAGE_SIZE, useActorCatalog, type ActorFollowFilter } from '@/api/actors'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { OptionSelect } from '@/components/option-select'
import { PageHeader } from '@/components/page-header'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { useDebouncedSearch } from '@/hooks/use-debounced-search'
import { ActorCard } from './actor-card'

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
  const totalPages = Math.max(1, Math.ceil((catalog.data?.total ?? 0) / ACTOR_PAGE_SIZE))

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
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5">
          {Array.from({ length: ACTOR_PAGE_SIZE }).map((_, index) => (
            <div key={index} className="flex flex-col gap-3 rounded-2xl border p-4">
              <div className="flex items-start justify-between gap-2">
                <Skeleton className="size-16 shrink-0 rounded-full" />
                <Skeleton className="h-8 w-20 rounded-full" />
              </div>
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-24" />
                <Skeleton className="h-3 w-16" />
                <div className="flex gap-1">
                  <Skeleton className="h-5 w-12 rounded-full" />
                  <Skeleton className="h-5 w-14 rounded-full" />
                </div>
              </div>
            </div>
          ))}
        </div>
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
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5">
            {items.map(actor => (
              <ActorCard key={actor.key} actor={actor} />
            ))}
          </div>
          <ListPagination
            page={page}
            totalPages={totalPages}
            hasMore={catalog.data?.has_more ?? false}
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
