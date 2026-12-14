import { Link } from '@tanstack/react-router'

import { describeApiError } from '@/api/client'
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
import { useListPagination } from '@/hooks/use-list-pagination'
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
  onSearchChange: (search: SubscriptionsSearch, options?: { replace?: boolean }) => void
}) {
  const page = search.page ?? 1
  const actors = useSubscriptions('actor', 1, ACTOR_LIMIT)
  // Open on the first followed actor's works; the strip keeps that actor
  // active until another one is picked.
  const selectedID = search.actorID ?? actors.data?.[0]?.id ?? null
  const feed = useActorFeed(selectedID, page)
  const feedItems = feed.data?.items ?? []
  const actorsReady = actors.isSuccess && !actors.isFetching && actors.data.length > 0
  const pagination = useListPagination(
    page,
    actorsReady ? feed.data : undefined,
    feed,
    (next, options) => onSearchChange({ ...search, page: next > 1 ? next : undefined }, options)
  )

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
          {describeApiError(actors.error)}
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
              message={describeApiError(feed.error)}
              onRetry={() => void feed.refetch()}
              retrying={feed.isFetching}
            />
          ) : feedItems.length === 0 && page === 1 ? (
            <EmptyState
              title={selectedID === null ? '关注的演员暂时没有作品' : '这位演员暂时没有作品'}
            />
          ) : (
            <>
              {feed.isError ? (
                <InlineError onRetry={() => void feed.refetch()} retrying={feed.isFetching}>
                  {describeApiError(feed.error)}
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
              <ListPagination {...pagination} />
            </>
          )}
        </>
      )}
    </AppPage>
  )
}
