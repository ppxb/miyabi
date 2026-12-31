import { Link } from '@tanstack/react-router'
import { useEffect, useEffectEvent } from 'react'

import { describeApiError } from '@/api/client'
import { SUBSCRIPTION_PAGE_SIZE, useActorFeed, useSubscriptionTargets } from '@/api/subscriptions'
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

type SearchChange = (search: SubscriptionsSearch, options?: { replace?: boolean }) => void

export function SubscriptionsPage({
  search,
  onSearchChange
}: {
  search: SubscriptionsSearch
  onSearchChange: SearchChange
}) {
  const actors = useSubscriptionTargets('actor')
  const list = actors.data?.list ?? []
  const selected = list.find(actor => actor.id === search.actorID) ?? list[0]
  const invalidActor = search.actorID !== undefined && search.actorID !== selected?.id
  const resetSearch = useEffectEvent(() => onSearchChange({}, { replace: true }))
  useEffect(() => {
    if (invalidActor && actors.isSuccess && !actors.isFetching) resetSearch()
  }, [invalidActor, actors.isSuccess, actors.isFetching])

  return (
    <AppPage>
      <PageHeader
        title="关注"
        description={
          selected ? (
            <>
              <span className="sm:hidden">{selected.title || selected.target_id}</span>
              <span className="hidden sm:inline">追踪演员作品</span>
            </>
          ) : '追踪演员作品'
        }
      />
      {actors.isPending ? (
        <div className="flex gap-4 overflow-hidden p-1.5">
          {Array.from({ length: 8 }, (_, index) => (
            <Skeleton key={index} className="size-14 shrink-0 rounded-full" />
          ))}
        </div>
      ) : actors.isError && !selected ? (
        <InlineError onRetry={() => void actors.refetch()} retrying={actors.isFetching}>
          {describeApiError(actors.error)}
        </InlineError>
      ) : !selected ? (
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
          {actors.isError ? (
            <InlineError onRetry={() => void actors.refetch()} retrying={actors.isFetching}>
              {describeApiError(actors.error)}
            </InlineError>
          ) : null}
          <ActorStrip
            actors={list}
            selectedID={selected.id}
            onSelect={actorID => onSearchChange({ actorID })}
          />
          <ActorFeed
            key={selected.id}
            actorID={selected.id}
            page={invalidActor ? 1 : search.page ?? 1}
            onSearchChange={onSearchChange}
          />
        </>
      )}
    </AppPage>
  )
}

// A new actor gets a fresh query observer. Only pagination keeps previous data.
function ActorFeed({
  actorID,
  page,
  onSearchChange
}: {
  actorID: number
  page: number
  onSearchChange: SearchChange
}) {
  const feed = useActorFeed(actorID, page)
  const items = feed.data?.items ?? []
  const pagination = useListPagination(page, feed.data, feed, (next, options) =>
    onSearchChange({ actorID, page: next > 1 ? next : undefined }, options)
  )
  if (feed.isPending) return <MovieGridSkeleton count={SUBSCRIPTION_PAGE_SIZE} />
  if (feed.isError && items.length === 0) {
    return (
      <ErrorState
        message={describeApiError(feed.error)}
        onRetry={() => void feed.refetch()}
        retrying={feed.isFetching}
      />
    )
  }
  if (items.length === 0 && page === 1) return <EmptyState title="这位演员暂时没有作品" />
  return (
    <>
      {feed.isError ? (
        <InlineError onRetry={() => void feed.refetch()} retrying={feed.isFetching}>
          {describeApiError(feed.error)}
        </InlineError>
      ) : null}
      <MovieGridLayout>
        {items.map(item => (
          <DiscoverMovieCard
            key={item.id}
            favorite={item.favorite}
            movie={{
              id: item.target_id,
              code: item.code,
              title: item.title,
              cover: item.cover,
              release_date: item.release_date ?? ''
            }}
          />
        ))}
      </MovieGridLayout>
      <ListPagination {...pagination} />
    </>
  )
}
