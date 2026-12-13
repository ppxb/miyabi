import { useIsMovieViewed } from '@/api/browse-history'
import type { MovieIdentity } from '@/api/movie-states'
import { useMovieState } from '@/api/movie-states'
import { Badge } from '@/components/ui/badge'
import { isPanProvider, providerLabel } from '@/lib/source'

export function MovieStateBadge({
  movie,
  hideViewed = false
}: {
  movie: MovieIdentity
  hideViewed?: boolean
}) {
  const { state, isPlaceholderData } = useMovieState(movie)

  if (state === 'in_library') {
    return <Badge variant="library">已入库</Badge>
  }
  if (state === 'saving') {
    return <Badge variant="downloading">下载中</Badge>
  }
  if (state === 'processing') {
    return <Badge variant="frosted">入库处理中</Badge>
  }
  if (hideViewed || isPlaceholderData || !movie.id.trim()) return null
  return <ViewedBadge id={movie.id} />
}

function ViewedBadge({ id }: { id: string }) {
  const viewed = useIsMovieViewed(id)
  return viewed ? <Badge variant="success">已浏览</Badge> : null
}

/** Source and quality badges shared by the library card and the player info. */
export function LibraryMovieBadges({
  movie
}: {
  movie: {
    source?: string
    file_sources?: string[]
    has_subtitle?: boolean
    has_uncensored?: boolean
    has_cracked?: boolean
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
      {movie.has_subtitle ? <Badge variant="frosted">中文</Badge> : null}
      {movie.has_uncensored || movie.has_cracked ? <Badge variant="frosted">无码</Badge> : null}
    </>
  )
}
