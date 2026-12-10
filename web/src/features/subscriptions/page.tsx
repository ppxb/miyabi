import { Link } from '@tanstack/react-router'

import { SUBSCRIPTION_PAGE_SIZE, useActorFeed, useSubscriptions } from '@/api/subscriptions'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState, InlineError } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { MovieGridLayout } from '@/components/movie/movie-grid-layout'
import { MovieGridSkeleton } from '@/components/movie/movie-grid-skeleton'
import { PageHeader } from '@/components/page-header'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { totalPages } from '@/lib/pagination'
import { DiscoverMovieCard } from '@/features/discover/movie-card'
import { ActorStrip } from './actor-strip'

import type { SubscriptionsSearch } from './search'

// The API caps a page at 100; every followed actor fits in one strip.
const ACTOR_LIMIT = 100

export function SubscriptionsPage({
  search,
  onSearchChange
}: {
  search: SubscriptionsSearch
  onSearchChange: (search: SubscriptionsSearch) => void
}) {
  const page = search.page ?? 1
  const actors = useSubscriptions('actor', 1, ACTOR_LIMIT)
  // Open on the first followed actor's works; the strip keeps that actor
  // active until another one is picked.
  const selectedID = search.actorID ?? actors.data?.[0]?.id ?? null
  const feed = useActorFeed(selectedID, page)
  const feedItems = feed.data?.items ?? []
  const pageCount = totalPages(feed.data?.total, feed.data?.limit ?? SUBSCRIPTION_PAGE_SIZE)

  return (
    <AppPage>
      <PageHeader title="关注" description="追踪演员作品" />
      {actors.isPending ? (
        <div className="flex gap-4 overflow-hidden pb-2">
          {Array.from({ length: 8 }, (_, index) => (
            <Skeleton key={index} className="size-14 shrink-0 rounded-full" />
          ))}
        </div>
      ) : actors.isError ? (
        <InlineError onRetry={() => void actors.refetch()} retrying={actors.isFetching}>
          关注的演员加载失败
        </InlineError>
      ) : actors.data.length === 0 ? (
        <EmptyState
          title="还没有关注演员，在「演员」详情页进行关注"
          actions={
            <Button variant="outline" size="sm" nativeButton={false} render={<Link to="/actors" />}>
              去演员页
            </Button>
          }
        />
      ) : (
        <>
          <ActorStrip
            actors={actors.data}
            selectedID={selectedID}
            onSelect={id => onSearchChange({ actorID: id ?? undefined })}
          />
          {feed.isPending ? (
            <MovieGridSkeleton count={SUBSCRIPTION_PAGE_SIZE} />
          ) : feed.isError && feedItems.length === 0 ? (
            <ErrorState
              message="无法读取演员作品，请检查后端服务后重试"
              onRetry={() => void feed.refetch()}
              retrying={feed.isFetching}
            />
          ) : feedItems.length === 0 ? (
            <EmptyState
              title={selectedID === null ? '关注的演员暂时没有作品' : '这位演员暂时没有作品'}
            />
          ) : (
            <>
              {feed.isError ? (
                <InlineError onRetry={() => void feed.refetch()} retrying={feed.isFetching}>
                  演员作品刷新失败
                </InlineError>
              ) : null}
              <MovieGridLayout>
                {feedItems.map(item => (
                  <DiscoverMovieCard
                    key={item.id}
                    movie={{
                      id: item.target_id,
                      code: item.code,
                      title: item.title,
                      cover: item.cover,
                      rating: 0,
                      release_date: item.release_date ?? ''
                    }}
                  />
                ))}
              </MovieGridLayout>
              <ListPagination
                page={page}
                totalPages={pageCount}
                disabled={feed.isFetching}
                onPageChange={next =>
                  onSearchChange({ ...search, page: next > 1 ? next : undefined })
                }
              />
            </>
          )}
        </>
      )}
    </AppPage>
  )
}
