import { useIsMovieViewed } from '@/api/browse-history'
import type { MovieIdentity } from '@/api/movie-states'
import { useMovieState } from '@/api/movie-states'
import { Badge } from '@/components/ui/badge'
import { providerLabel } from '@/lib/source'

export function MovieStateBadge({
  movie,
  hideViewed = false
}: {
  movie: MovieIdentity
  hideViewed?: boolean
}) {
  const { state } = useMovieState(movie)
  const isViewed = useIsMovieViewed(movie.id)

  if (state === 'in_library') {
    return <Badge variant="library">已入库</Badge>
  }
  if (state === 'saving') {
    return <Badge variant="downloading">下载中</Badge>
  }
  if (state === 'processing') {
    return <Badge variant="frosted">入库处理中</Badge>
  }
  if (!hideViewed && isViewed) {
    return <Badge variant="success">已浏览</Badge>
  }
  return null
}

/** Source and quality badges shared by the library card and the player info. */
export function LibraryMovieBadges({
  movie
}: {
  movie: {
    source?: string
    has_subtitle?: boolean
    has_uncensored?: boolean
    has_cracked?: boolean
  }
}) {
  return (
    <>
      {movie.source === '115' || movie.source === 'guangya' || movie.source === 'pikpak' ? (
        <Badge variant="frosted">{providerLabel(movie.source)}</Badge>
      ) : null}
      {movie.has_subtitle ? <Badge variant="frosted">中文</Badge> : null}
      {movie.has_uncensored || movie.has_cracked ? <Badge variant="frosted">无码</Badge> : null}
    </>
  )
}
