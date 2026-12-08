import type { DiscoverMovieDetail } from '@/api/discover'
import type { LibraryMovieDetail } from '@/api/library'
import { MovieStateBadge } from '@/components/movie/movie-badges'
import { MovieCover } from '@/components/movie/movie-cover'
import { MovieStats } from '@/components/movie/movie-stats'
import { Badge } from '@/components/ui/badge'
import { SCRAPE_STATUS_LABELS, type ScrapeStatus } from '@/lib/library'
import { MovieMetadata } from './metadata'

export function MovieHero({
  movie,
  libraryStatus
}: {
  movie: DiscoverMovieDetail | LibraryMovieDetail
  libraryStatus?: ScrapeStatus
}) {
  return (
    <section className="grid items-start gap-6 lg:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)] lg:gap-8">
      <div className="aspect-3/2 overflow-hidden rounded-2xl bg-muted ring-1 ring-foreground/10">
        <MovieCover source={movie.cover} loading="eager" width={960} blurredBackground />
      </div>

      <div className="min-w-0 space-y-5 py-1">
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="outline" className="tabular-nums">
              {movie.code}
            </Badge>
            {libraryStatus && movie.has_subtitle ? <Badge variant="outline">中文</Badge> : null}
            {libraryStatus && (movie.has_uncensored || movie.has_cracked) ? (
              <Badge variant="outline">无码</Badge>
            ) : null}
            {libraryStatus ? (
              <Badge variant={libraryStatus === 'done' ? 'library' : 'secondary'}>
                {SCRAPE_STATUS_LABELS[libraryStatus]}
              </Badge>
            ) : (
              <MovieStateBadge movie={movie} hideViewed />
            )}
          </div>
          <h1 className="text-xl leading-snug font-bold tracking-normal sm:text-2xl">
            {movie.title || movie.code}
          </h1>
        </div>

        <MovieStats movie={movie} />

        <MovieMetadata movie={movie} />
      </div>
    </section>
  )
}
