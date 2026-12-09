import { useCallback, useMemo, useState } from 'react'

import { HISTORY_PAGE_SIZE, useClearHistory, useHistory } from '@/api/history'
import { AppPage } from '@/components/app-page'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { MovieGridLayout } from '@/components/movie/movie-grid-layout'
import { MovieGridSkeleton } from '@/components/movie/movie-grid-skeleton'
import { PageHeader } from '@/components/page-header'
import { Button } from '@/components/ui/button'
import { totalPages } from '@/lib/pagination'
import { historyToCard } from '@/features/library/history-card'
import { LibraryMovieCard } from '@/features/library/movie-card'
import { LazyLibraryPlayerDialog } from '@/features/library/player-dialog-lazy'
import { TrashIcon } from 'lucide-react'

export function HistoryPage({
  page,
  onPageChange
}: {
  page: number
  onPageChange: (page: number, options?: { replace?: boolean }) => void
}) {
  const history = useHistory(page)
  const pageCount = totalPages(history.data?.total, history.data?.limit ?? HISTORY_PAGE_SIZE)
  const clear = useClearHistory()
  const [confirming, setConfirming] = useState(false)
  const [playingId, setPlayingId] = useState<number | null>(null)
  const playMovie = useCallback((movieID: number) => setPlayingId(movieID), [])
  const cards = useMemo(
    () =>
      (history.data?.items ?? []).map(item => ({
        key: item.movie_id,
        ...historyToCard(item)
      })),
    [history.data]
  )

  return (
    <AppPage>
      <PageHeader title="观看历史" description="继续观看与最近播放" inlineActions>
        {history.data && history.data.items.length > 0 && (
          <Button type="button" variant="destructive" onClick={() => setConfirming(true)}>
            <TrashIcon data-icon="inline-start" />
            清空历史
          </Button>
        )}
      </PageHeader>

      {history.isPending ? (
        <MovieGridSkeleton count={HISTORY_PAGE_SIZE} />
      ) : history.isError ? (
        <ErrorState
          message="无法读取观看历史，请检查后端服务后重试"
          onRetry={() => void history.refetch()}
          retrying={history.isFetching}
        />
      ) : history.data.items.length === 0 ? (
        <EmptyState title="还没有观看记录" />
      ) : (
        <>
          <MovieGridLayout>
            {cards.map(card => (
              <LibraryMovieCard
                key={card.key}
                movie={card.movie}
                progress={card.progress}
                onPlay={playMovie}
              />
            ))}
          </MovieGridLayout>
          <ListPagination
            page={page}
            totalPages={pageCount}
            disabled={history.isFetching}
            onPageChange={onPageChange}
          />
        </>
      )}

      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title="清空观看历史"
        description="将删除所有影片的续播进度，无法撤销。"
        confirmLabel="清空"
        pending={clear.isPending}
        onConfirm={() =>
          clear.mutate(undefined, {
            onSuccess: () => {
              setConfirming(false)
              // An emptied page above the first one has no pagination left;
              // return to the canonical /history view instead.
              if (page > 1) onPageChange(1, { replace: true })
            }
          })
        }
      />

      <LazyLibraryPlayerDialog movieId={playingId} onClose={() => setPlayingId(null)} />
    </AppPage>
  )
}
