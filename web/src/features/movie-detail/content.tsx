import type { ComponentProps, ReactNode } from 'react'

import { useRecordMovieView } from '@/api/browse-history'
import { useDiscoverMagnets, useDiscoverMovie } from '@/api/discover'
import { useLibraryMovie, type LibraryMovieDetail as LibraryMovieDetailData } from '@/api/library'
import { ErrorState, InlineError } from '@/components/error-state'
import type { MovieDetailTarget } from './dialog-context'
import { MovieHero } from './hero'
import { MovieMagnets } from './magnets'
import { MoviePreviews } from './previews'
import { MovieRecommendations } from './recommendations'
import { MovieDetailSkeleton } from './skeleton'

export function MovieDetailContent({ movie }: { movie: MovieDetailTarget }) {
  if ('libraryId' in movie) {
    return <LibraryMovieDetail libraryId={movie.libraryId} />
  }
  return 'id' in movie ? (
    <IdentifiedMovieDetail movieId={movie.id} code={movie.code} javdbId={movie.javdbId} />
  ) : (
    <IdentifiedMovieDetail movieId={movie.code} code={movie.code} javdbId={movie.javdbId} />
  )
}

function LibraryMovieDetail({ libraryId }: { libraryId: number }) {
  const detail = useLibraryMovie(libraryId)
  if (detail.isPending) return <MovieDetailSkeleton />
  if (!detail.data) {
    return (
      <ErrorState
        message="媒体库详情加载失败"
        onRetry={() => void detail.refetch()}
        retrying={detail.isFetching}
      />
    )
  }
  return (
    <CatalogueSections
      movie={detail.data}
      isRefetchError={detail.isRefetchError}
      fetching={detail.isFetching}
      onRetry={() => void detail.refetch()}
    >
      {detail.data.code ? (
        <LibraryCatalogueExtras movie={detail.data} />
      ) : null}
    </CatalogueSections>
  )
}

function MoviePlot({ plot }: { plot?: string }) {
  if (!plot) return null
  return (
    <section className="space-y-2">
      <h2 className="text-xl font-semibold">简介</h2>
      <p className="text-sm leading-6 whitespace-pre-line">{plot}</p>
    </section>
  )
}

type HeroMovie = ComponentProps<typeof MovieHero>['movie']

// Shared detail layout for both catalogue and library-backed movies; callers add
// their own extra sections (catalogue extras vs magnets + recommendations).
function CatalogueSections({
  movie,
  isRefetchError,
  fetching,
  onRetry,
  children
}: {
  movie: HeroMovie
  isRefetchError: boolean
  fetching: boolean
  onRetry: () => void
  children: ReactNode
}) {
  return (
    <div className="space-y-10">
      {isRefetchError ? (
        <InlineError onRetry={onRetry} retrying={fetching}>
          刷新失败，请重试。
        </InlineError>
      ) : null}
      <MovieHero movie={movie} />
      <MoviePlot plot={movie.plot} />
      <MoviePreviews images={movie.preview_images} />
      {children}
    </div>
  )
}

// Extras stay local to the saved library detail: the server fills the
// recommendations from saved metadata, so no catalogue request is needed.
function LibraryCatalogueExtras({ movie }: { movie: LibraryMovieDetailData }) {
  const javdbID = movie.sources?.find(source => source.provider === 'javdb' && source.id)?.id
  const magnets = useDiscoverMagnets(movie.code, movie.code, javdbID)
  return (
    <>
      {movie.id ? <RecordMovieView id={movie.id} /> : null}
      <MovieMagnets code={movie.code} query={magnets} />
      <MovieRecommendations title="TA（们）还出演过" movies={movie.actor_movies} />
      <MovieRecommendations title="你可能也喜欢" movies={movie.related_movies} />
    </>
  )
}

function RecordMovieView({ id }: { id: string }) {
  useRecordMovieView(id)
  return null
}

function IdentifiedMovieDetail({
  movieId,
  code,
  javdbId
}: {
  movieId: string
  code?: string
  javdbId?: string
}) {
  const detail = useDiscoverMovie(movieId, code, javdbId)
  const resolvedID = javdbId ?? detail.data?.sources?.find(source => source.provider === 'javdb' && source.id)?.id
  // A code-only detail can discover a JavDB ID. Use it on the first magnet request.
  const magnetCode = !resolvedID && detail.isPending ? undefined : detail.data?.code ?? code
  const magnets = useDiscoverMagnets(magnetCode ?? '', magnetCode, resolvedID)
  useRecordMovieView(movieId)

  if (!detail.data && detail.isPending) return <MovieDetailSkeleton />
  if (!detail.data) {
    return (
      <ErrorState
        message="影片详情加载失败"
        onRetry={() => void detail.refetch()}
        retrying={detail.isFetching}
      />
    )
  }

  return (
    <CatalogueSections
      movie={detail.data}
      isRefetchError={detail.isRefetchError}
      fetching={detail.isFetching}
      onRetry={() => void detail.refetch()}
    >
      {magnetCode ? <MovieMagnets code={magnetCode} query={magnets} /> : null}
      <MovieRecommendations title="TA（们）还出演过" movies={detail.data.actor_movies} />
      <MovieRecommendations title="你可能也喜欢" movies={detail.data.related_movies} />
    </CatalogueSections>
  )
}
