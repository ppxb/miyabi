import type { DiscoverMovie } from '@/api/discover'
import { MovieCard, MovieCoverCaption, MovieGridLayout, MovieRatingPill } from '@/components/movie'
import { FavoriteBadge, MovieStateBadge } from '@/components/movie/movie-badges'
import { MovieDetailTrigger } from '@/features/movie-detail/detail-trigger'

/** The fields the explore card actually renders (no subscription affordance). */
export type DiscoverMovieCardData = Pick<
  DiscoverMovie,
  'id' | 'code' | 'title' | 'cover' | 'release_date' | 'sources'
> & { rating?: number }

export function DiscoverMovieCard({
  movie,
  hideState = false,
  favorite = false
}: {
  movie: DiscoverMovieCardData
  hideState?: boolean
  favorite?: boolean
}) {
  const title = movie.title || movie.code
  const javdbID = movie.sources?.find(source => source.provider === 'javdb' && source.id)?.id
  return (
    <MovieDetailTrigger
      movie={{ id: movie.id, code: movie.code, javdbId: javdbID }}
      className="block h-full min-w-0 rounded-2xl outline-ring"
    >
      <MovieCard
        movie={movie}
        state={
          hideState ? (
            favorite ? (
              <FavoriteBadge />
            ) : undefined
          ) : (
            <>
              {favorite ? <FavoriteBadge /> : null}
              <MovieStateBadge movie={movie} />
            </>
          )
        }
        coverOverlay={
          <>
            <MovieRatingPill rating={movie.rating ?? 0} />
            <MovieCoverCaption title={title} subtitle={movie.release_date} />
          </>
        }
      />
    </MovieDetailTrigger>
  )
}

export function MovieGrid({ movies }: { movies: DiscoverMovie[] }) {
  return (
    <MovieGridLayout>
      {movies.map(movie => (
        <DiscoverMovieCard key={movie.id} movie={movie} />
      ))}
    </MovieGridLayout>
  )
}
