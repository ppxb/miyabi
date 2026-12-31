import { PlayIcon } from 'lucide-react'
import { memo, useState } from 'react'

import { MovieCard, MovieCoverCaption, MovieRatingPill } from '@/components/movie'
import { FavoriteBadge, LibraryMovieBadges } from '@/components/movie/movie-badges'
import { Badge } from '@/components/ui/badge'
import { ContextMenu, ContextMenuTrigger } from '@/components/ui/context-menu'
import { activateOnKeyDown } from '@/lib/keyboard'
import { LibraryMovieActions } from './movie-actions'
import { preloadLibraryPlayer } from './player-dialog-lazy'

/** The fields the library card actually renders; kept narrow so callers pass
 * only what the card needs (e.g. a history item) without fabricating a movie. */
export type LibraryMovieCardData = {
  id: number
  code: string
  title: string
  cover?: string
  rating: number
  actors: Array<{ name: string }>
  source?: string
  file_sources?: string[]
  has_subtitle?: boolean
  has_uncensored?: boolean
  has_cracked?: boolean
  finished?: boolean
  favorite?: boolean
}

export const EMPTY_MOVIES: LibraryMovieCardData[] = []

export function LibraryMovieCardView({
  movie,
  onPlay,
  progress,
  onRemoveHistory
}: {
  movie: LibraryMovieCardData
  onPlay?: (movieID: number) => void
  progress?: number
  onRemoveHistory?: (movieID: number) => void
}) {
  const [menu, setMenu] = useState<'open' | 'closed' | null>(null)
  const title = movie.title || movie.code
  const actors = movie.actors
    .map(actor => actor.name)
    .filter(Boolean)
    .join(' / ')

  return (
    <ContextMenu
      onOpenChange={open => {
        if (open) setMenu('open')
      }}
      onOpenChangeComplete={open => {
        if (!open) setMenu('closed')
      }}
    >
      <ContextMenuTrigger className="block h-full min-w-0">
        <div
          role="button"
          tabIndex={0}
          className="group relative block h-full min-w-0 cursor-pointer rounded-2xl outline-ring"
          onFocus={onPlay && preloadLibraryPlayer}
          onMouseEnter={onPlay && preloadLibraryPlayer}
          onClick={() => onPlay?.(movie.id)}
          onKeyDown={activateOnKeyDown}
        >
          <MovieCard
            movie={movie}
            state={
              <>
                {movie.favorite ? <FavoriteBadge /> : null}
                <LibraryMovieBadges movie={movie} />
                {movie.finished ? <Badge variant="success">已看完</Badge> : null}
              </>
            }
            coverOverlay={
              <>
                <MovieRatingPill rating={movie.rating} />
                <MovieCoverCaption title={title} subtitle={actors || 'N/A'}>
                  {progress !== undefined ? (
                    <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-cover-track">
                      <div
                        className="h-full bg-success"
                        style={{ width: `${Math.max(0, Math.min(100, progress))}%` }}
                      />
                    </div>
                  ) : null}
                </MovieCoverCaption>
              </>
            }
          />
          <span className="pointer-events-none absolute inset-0 grid place-items-center opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100">
            <span className="grid size-12 place-items-center rounded-full bg-cover-play text-cover-play-foreground">
              <PlayIcon className="size-6 fill-current" />
            </span>
          </span>
        </div>
      </ContextMenuTrigger>
      {menu && (
        <LibraryMovieActions
          key={movie.id}
          movie={movie}
          menuOpen={menu === 'open'}
          onIdle={() => setMenu(null)}
          onRemoveHistory={onRemoveHistory ? () => onRemoveHistory(movie.id) : undefined}
        />
      )}
    </ContextMenu>
  )
}

export const LibraryMovieCard = memo(LibraryMovieCardView)
