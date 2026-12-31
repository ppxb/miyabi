import { StarIcon } from 'lucide-react'
import { memo, useState } from 'react'
import { cn } from 'cn'

import { MovieCover } from '@/components/movie/movie-cover'
import { FavoriteBadge, LibraryMovieBadges } from '@/components/movie/movie-badges'
import { Badge } from '@/components/ui/badge'
import { ContextMenu, ContextMenuTrigger } from '@/components/ui/context-menu'
import { Skeleton } from '@/components/ui/skeleton'
import { activateOnKeyDown } from '@/lib/keyboard'
import type { ScrapeStatus } from '@/lib/library'
import { LibraryMovieActions } from './movie-actions'
import type { LibraryMovieCardData } from './movie-card'
import { preloadLibraryPlayer } from './player-dialog-lazy'

export type LibraryMovieRowData = LibraryMovieCardData & {
  release_date?: string
  duration?: number
  maker?: { name: string }
  series?: { name: string }
  scrape_status?: ScrapeStatus
}

const listGridColumns =
  'grid-cols-1 lg:grid-cols-[minmax(0,2.1fr)_minmax(0,1.1fr)_4rem_minmax(0,1fr)] xl:grid-cols-[minmax(0,2.4fr)_minmax(0,1.1fr)_minmax(0,0.8fr)_minmax(0,0.8fr)_7rem_4rem_minmax(0,1fr)]'

function Rating({ rating }: { rating: number }) {
  if (!(rating > 0)) return <span className="text-sm text-muted-foreground">—</span>
  return (
    <span className="inline-flex items-center gap-1 text-sm font-medium tabular-nums">
      <StarIcon className="size-3.5 fill-rating text-rating" />
      {rating.toFixed(1)}
    </span>
  )
}

export function LibraryMovieRowView({
  movie,
  onPlay
}: {
  movie: LibraryMovieRowData
  onPlay?: (movieID: number) => void
}) {
  const [menu, setMenu] = useState<'open' | 'closed' | null>(null)
  const title = movie.title || movie.code
  const actors = movie.actors
    .map(actor => actor.name)
    .filter(Boolean)
    .join(' / ')
  const maker = movie.maker?.name?.trim() ?? ''
  const series = movie.series?.name?.trim() ?? ''
  const duration = movie.duration && movie.duration > 0 ? `${movie.duration} 分钟` : '—'
  const marks = (
    <>
      {movie.favorite ? <FavoriteBadge /> : null}
      <LibraryMovieBadges movie={movie} />
      {movie.finished ? <Badge variant="success">已看完</Badge> : null}
      {movie.scrape_status === 'failed' ? (
        <Badge variant="destructive">刮削失败</Badge>
      ) : movie.scrape_status === 'pending' ? (
        <Badge variant="outline">待刮削</Badge>
      ) : null}
    </>
  )

  return (
    <ContextMenu
      onOpenChange={open => {
        if (open) setMenu('open')
      }}
      onOpenChangeComplete={open => {
        if (!open) setMenu('closed')
      }}
    >
      <ContextMenuTrigger className="block min-w-0 border-b last:border-b-0">
        <div
          role="button"
          tabIndex={0}
          className={cn(
            'group relative grid min-w-0 cursor-pointer items-center gap-3 px-3 py-3 transition-colors outline-none hover:bg-muted/40 focus-visible:bg-muted/40 focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset md:px-4',
            listGridColumns
          )}
          onFocus={onPlay && preloadLibraryPlayer}
          onMouseEnter={onPlay && preloadLibraryPlayer}
          onClick={() => onPlay?.(movie.id)}
          onKeyDown={activateOnKeyDown}
        >
          <div className="flex min-w-0 items-center gap-3">
            <div className="aspect-3/2 w-24 shrink-0 overflow-hidden rounded-lg bg-muted">
              <MovieCover source={movie.cover ?? ''} width={160} />
            </div>
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <Badge variant="frosted" className="max-w-full">
                  <span className="truncate" title={movie.code}>
                    {movie.code}
                  </span>
                </Badge>
              </div>
              <p className="line-clamp-2 text-sm leading-5 font-medium" title={title}>
                {title}
              </p>
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground lg:hidden">
                {actors ? (
                  <span className="min-w-0 truncate" title={actors}>
                    {actors}
                  </span>
                ) : null}
                <span>{movie.release_date || '—'}</span>
                {movie.duration && movie.duration > 0 ? <span>{duration}</span> : null}
                <Rating rating={movie.rating} />
                <span className="flex flex-wrap items-center gap-1.5">{marks}</span>
              </div>
            </div>
          </div>

          <div className="hidden min-w-0 lg:block" title={actors}>
            <p className="line-clamp-2 text-sm text-muted-foreground">{actors || '—'}</p>
          </div>

          <div className="hidden min-w-0 xl:block">
            {maker ? (
              <p className="truncate text-sm" title={maker}>
                {maker}
              </p>
            ) : (
              <p className="text-sm text-muted-foreground">—</p>
            )}
          </div>

          <div className="hidden min-w-0 xl:block">
            {series ? (
              <p className="truncate text-sm" title={series}>
                {series}
              </p>
            ) : (
              <p className="text-sm text-muted-foreground">—</p>
            )}
          </div>

          <div className="hidden min-w-0 xl:block">
            <p className="text-sm tabular-nums">{movie.release_date || '—'}</p>
            <p className="text-xs text-muted-foreground tabular-nums">{duration}</p>
          </div>

          <div className="hidden items-center lg:flex">
            <Rating rating={movie.rating} />
          </div>

          <div className="hidden min-w-0 flex-wrap items-center gap-1.5 lg:flex">{marks}</div>
        </div>
      </ContextMenuTrigger>
      {menu && (
        <LibraryMovieActions
          key={movie.id}
          movie={movie}
          menuOpen={menu === 'open'}
          onIdle={() => setMenu(null)}
        />
      )}
    </ContextMenu>
  )
}

export const LibraryMovieRow = memo(LibraryMovieRowView)

export function LibraryMovieList({
  movies,
  onPlay
}: {
  movies: LibraryMovieRowData[]
  onPlay?: (movieID: number) => void
}) {
  return (
    <div className="overflow-hidden rounded-xl border bg-card">
      <div
        className={cn(
          'hidden items-center gap-3 border-b bg-muted/30 px-3 py-2 text-xs font-medium text-muted-foreground md:px-4 lg:grid',
          listGridColumns
        )}
      >
        <span>影片</span>
        <span className="hidden lg:block">演员</span>
        <span className="hidden xl:block">片商</span>
        <span className="hidden xl:block">系列</span>
        <span className="hidden xl:block">发行日期</span>
        <span className="hidden lg:block">评分</span>
        <span className="hidden lg:block">标记</span>
      </div>
      {movies.map(movie => (
        <LibraryMovieRow key={movie.id} movie={movie} onPlay={onPlay} />
      ))}
    </div>
  )
}

export function LibraryMovieListSkeleton({ count = 8 }: { count?: number }) {
  return (
    <div className="overflow-hidden rounded-xl border bg-card">
      <div className="hidden h-9 items-center border-b bg-muted/30 px-3 md:px-4 lg:flex">
        <Skeleton className="h-3 w-24" />
      </div>
      {Array.from({ length: count }, (_, index) => (
        <div
          key={index}
          className="flex items-center gap-3 border-b px-3 py-3 last:border-b-0 md:px-4"
        >
          <Skeleton className="aspect-3/2 w-24 shrink-0 rounded-lg" />
          <div className="min-w-0 flex-1 space-y-2">
            <Skeleton className="h-4 w-20" />
            <Skeleton className="h-4 w-2/3" />
          </div>
        </div>
      ))}
    </div>
  )
}
