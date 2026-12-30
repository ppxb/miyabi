import { memo, useCallback } from 'react'

import { useDeleteHistory, useHistory } from '@/api/history'
import { historyToCard } from '@/features/library/history-card'
import { EMPTY_MOVIES, LibraryMovieCard } from '@/features/library/movie-card'
import { MovieShelf } from '@/features/library/movie-shelf'
import { MovieShelfItem, MovieShelfSection } from '@/features/library/movie-shelf-section'

export const ContinueWatching = memo(function ContinueWatching({
  onPlay
}: {
  onPlay: (movieID: number) => void
}) {
  const history = useHistory(1)
  const removeHistory = useDeleteHistory()
  const { refetch } = history
  const retry = useCallback(() => void refetch(), [refetch])

  if (history.isPending || history.isError) {
    return (
      <MovieShelfSection
        title="正在观看"
        movies={EMPTY_MOVIES}
        href="/history"
        onPlay={onPlay}
        isPending={history.isPending}
        error={history.error}
        onRetry={retry}
        retrying={history.isFetching}
      />
    )
  }

  const items = (history.data?.items ?? [])
    .filter(item => item.duration > 0 && item.position > 0 && item.position / item.duration < 0.95)
    .slice(0, 12)

  return (
    <MovieShelf title="正在观看" itemCount={items.length} href="/history">
      {items.map(item => {
        const { movie, progress } = historyToCard(item)
        return (
          <MovieShelfItem key={item.movie_id}>
            <LibraryMovieCard
              movie={movie}
              progress={progress}
              onPlay={onPlay}
              onRemoveHistory={removeHistory.mutate}
            />
          </MovieShelfItem>
        )
      })}
    </MovieShelf>
  )
})
