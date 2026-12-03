import type { LinkProps } from '@tanstack/react-router'
import { memo, type ReactNode } from 'react'

import { InlineError } from '@/components/error-state'
import { MovieCardSkeleton } from '@/components/movie/movie-grid-skeleton'
import { LibraryMovieCard, type LibraryMovieCardData } from '@/features/library/movie-card'
import { MovieShelf } from '@/features/library/movie-shelf'

const SHELF_SKELETON_COUNT = 4

/** Fixed-width wrapper for an item in a horizontal shelf. */
export function MovieShelfItem({ children }: { children: ReactNode }) {
  return (
    <div className="w-[72vw] shrink-0 snap-start sm:w-[calc((100%-1rem)/2)] lg:w-[calc((100%-3rem)/3)] xl:w-[calc((100%-4.5rem)/4)]">
      {children}
    </div>
  )
}

/** Presentational horizontal shelf of movie cards; shelves only supply data. */
export const MovieShelfSection = memo(function MovieShelfSection({
  title,
  movies,
  onPlay,
  href,
  isPending = false,
  isError = false,
  onRetry,
  retrying = false
}: {
  title: string
  movies: LibraryMovieCardData[]
  onPlay: (movieID: number) => void
  href?: LinkProps['to']
  isPending?: boolean
  isError?: boolean
  onRetry?: () => void
  retrying?: boolean
}) {
  if (isPending) {
    return (
      <MovieShelf title={title} itemCount={SHELF_SKELETON_COUNT} href={href}>
        {Array.from({ length: SHELF_SKELETON_COUNT }, (_, index) => (
          <MovieShelfItem key={index}>
            <MovieCardSkeleton />
          </MovieShelfItem>
        ))}
      </MovieShelf>
    )
  }
  if (isError) {
    return (
      <section className="min-w-0 space-y-3">
        <h2 className="text-lg font-semibold tracking-normal">{title}</h2>
        <InlineError onRetry={onRetry} retrying={retrying}>
          {title}加载失败，请检查后端服务
        </InlineError>
      </section>
    )
  }
  return (
    <MovieShelf title={title} itemCount={movies.length} href={href}>
      {movies.map(movie => (
        <MovieShelfItem key={movie.id}>
          <LibraryMovieCard movie={movie} onPlay={() => onPlay(movie.id)} />
        </MovieShelfItem>
      ))}
    </MovieShelf>
  )
})
