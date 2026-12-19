import { ACTOR_WORKS_PAGE_SIZE, useActorWorks, type ActorWork } from '@/api/actors'
import { describeApiError } from '@/api/client'
import { EmptyState } from '@/components/empty-state'
import { InlineError } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import {
  MovieCard,
  MovieCoverCaption,
  MovieGridLayout,
  MovieGridSkeleton
} from '@/components/movie'
import { MovieAdmissionBadge } from '@/components/movie/movie-badges'
import { useListPagination } from '@/hooks/use-list-pagination'
import { MovieDetailTrigger } from '@/features/movie-detail/detail-trigger'

export function ActorWorksSection({
  actorKey,
  page,
  onPageChange
}: {
  actorKey: string
  page: number
  onPageChange: (page: number, options?: { replace?: boolean }) => void
}) {
  const works = useActorWorks(actorKey, page)
  const pagination = useListPagination(page, works.data, works, onPageChange)
  const items = works.data?.works ?? []

  return (
    <section className="flex flex-col gap-2">
      <div className="flex items-baseline justify-between gap-2">
        <h2 className="text-xl font-semibold">出演作品</h2>
        {works.data ? (
          <span className="text-sm text-muted-foreground tabular-nums">
            共 {works.data.total} 部{works.data.syncing ? ' · 同步中…' : ''}
          </span>
        ) : null}
      </div>

      {works.isPending ? (
        <MovieGridSkeleton count={ACTOR_WORKS_PAGE_SIZE} />
      ) : works.isError ? (
        <InlineError onRetry={() => void works.refetch()} retrying={works.isFetching}>
          {describeApiError(works.error)}
        </InlineError>
      ) : items.length === 0 && works.data.total === 0 ? (
        works.data.syncing ? (
          <MovieGridSkeleton count={ACTOR_WORKS_PAGE_SIZE} />
        ) : (
          <EmptyState variant="inline" title="暂无出演作品" />
        )
      ) : (
        <>
          {items.length > 0 ? (
            <MovieGridLayout>
              {items.map(work => (
                <ActorWorkCard key={`${work.code}:${work.source_url ?? ''}`} work={work} />
              ))}
            </MovieGridLayout>
          ) : null}
          {works.data.total > 0 ? <ListPagination {...pagination} /> : null}
        </>
      )}
    </section>
  )
}

function ActorWorkCard({ work }: { work: ActorWork }) {
  const title = work.title || work.code
  return (
    <MovieDetailTrigger
      movie={{ code: work.code }}
      className="block h-full min-w-0 rounded-2xl outline-ring"
    >
      <MovieCard
        movie={{ code: work.code, cover: work.cover }}
        state={work.in_library ? <MovieAdmissionBadge state="in_library" /> : undefined}
        coverOverlay={<MovieCoverCaption title={title} subtitle={work.release_date} />}
      />
    </MovieDetailTrigger>
  )
}
