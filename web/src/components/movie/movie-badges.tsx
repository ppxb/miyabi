import { StarIcon } from 'lucide-react'

import { useIsMovieViewed } from '@/api/browse-history'
import type { MovieIdentity, MovieState } from '@/api/movie-states'
import { useMovieState } from '@/api/movie-states'
import { Badge } from '@/components/ui/badge'
import { isPanProvider, providerLabel } from '@/lib/source'

/** Marks a movie saved to the favorites list with an icon-only gold star. */
export function FavoriteBadge() {
  return (
    <Badge
      variant="frosted"
      aria-label="已收藏"
      title="已收藏"
      className="px-1.5 text-amber-500 dark:text-amber-400"
    >
      <StarIcon className="fill-current" aria-hidden="true" />
    </Badge>
  )
}

export function MovieStateBadge({ movie }: { movie: MovieIdentity }) {
  const { state, isPlaceholderData } = useMovieState(movie)

  if (state && state !== 'not_in_library') return <MovieAdmissionBadge state={state} />
  if (isPlaceholderData || !movie.id.trim()) return null
  return <ViewedBadge id={movie.id} />
}

export function MovieAdmissionBadge({ state }: { state?: MovieState }) {
  if (state === 'in_library') {
    return <Badge variant="library">已入库</Badge>
  }
  if (state === 'saving') {
    return <Badge variant="downloading">下载中</Badge>
  }
  if (state === 'processing') {
    return <Badge variant="frosted">入库处理中</Badge>
  }
  return null
}

function ViewedBadge({ id }: { id: string }) {
  const viewed = useIsMovieViewed(id)
  return viewed ? <Badge variant="success">已浏览</Badge> : null
}

type MovieQuality = {
  has_subtitle?: boolean
  has_uncensored?: boolean
  has_cracked?: boolean
}

export function MovieQualityBadges({
  movie,
  variant = 'frosted'
}: {
  movie: MovieQuality
  variant?: 'frosted' | 'outline'
}) {
  return (
    <>
      {movie.has_subtitle ? <Badge variant={variant}>中文</Badge> : null}
      {movie.has_uncensored || movie.has_cracked ? <Badge variant={variant}>无码</Badge> : null}
    </>
  )
}

/** Source and quality badges shared by the library card and the player info. */
export function LibraryMovieBadges({
  movie
}: {
  movie: MovieQuality & {
    source?: string
    file_sources?: string[]
  }
}) {
  const providers = Array.from(
    new Set(movie.file_sources?.length ? movie.file_sources : movie.source ? [movie.source] : [])
  ).filter(isPanProvider)
  return (
    <>
      {providers.map(provider => (
        <Badge key={provider} variant="frosted">
          {providerLabel(provider)}
        </Badge>
      ))}
      <MovieQualityBadges movie={movie} />
    </>
  )
}
