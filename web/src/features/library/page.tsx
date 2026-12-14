import { Link } from '@tanstack/react-router'
import { useCallback, useState } from 'react'

import { describeApiError } from '@/api/client'
import { useLibraryMovies, useRecentMovies, useTopRatedMovies } from '@/api/library'
import { isTaskActive, useTasks, type LibrarySource } from '@/api/tasks'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState, InlineError } from '@/components/error-state'
import { PageHeader } from '@/components/page-header'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { ContinueWatching } from '@/features/library/continue-watching'
import { LibraryProgress } from '@/features/library/library-progress'
import { EMPTY_MOVIES } from '@/features/library/movie-card'
import { MovieShelfSection } from '@/features/library/movie-shelf-section'
import { LazyLibraryPlayerDialog } from '@/features/library/player-dialog-lazy'
import { useTaskConnection } from '@/features/tasks/task-events'
import { useActiveScan } from '@/features/tasks/use-active-scan'

export function LibraryPage() {
  const library = useLibraryMovies(1)
  const recent = useRecentMovies()
  const topRated = useTopRatedMovies()
  const [playingId, setPlayingId] = useState<number | null>(null)
  const playMovie = useCallback((movieID: number) => setPlayingId(movieID), [])
  const { refetch: refetchRecent } = recent
  const { refetch: refetchTopRated } = topRated
  const retryRecent = useCallback(() => void refetchRecent(), [refetchRecent])
  const retryTopRated = useCallback(() => void refetchTopRated(), [refetchTopRated])

  return (
    <AppPage>
      <PageHeader title="媒体库" description="最近加入、正在观看与高分影片" inlineActions>
        <LibraryProgress />
      </PageHeader>

      {library.isError ? null : <LibraryTaskError />}

      {library.isError ? (
        <ErrorState
          message={describeApiError(library.error)}
          onRetry={() => void library.refetch()}
          retrying={library.isFetching}
        />
      ) : library.isPending ? (
        <div className="flex flex-1 items-center justify-center py-16">
          <Spinner className="size-5 text-muted-foreground" />
        </div>
      ) : library.data?.total === 0 ? (
        <LibraryEmptyState source={library.data.source} />
      ) : (
        <>
          <ContinueWatching onPlay={playMovie} />
          <MovieShelfSection
            title="最近加入"
            movies={recent.data?.movies ?? EMPTY_MOVIES}
            isPending={recent.isPending}
            error={recent.error}
            onRetry={retryRecent}
            retrying={recent.isFetching}
            onPlay={playMovie}
          />
          <MovieShelfSection
            title="高分影片"
            movies={topRated.data ?? EMPTY_MOVIES}
            isPending={topRated.isPending}
            error={topRated.error}
            onRetry={retryTopRated}
            retrying={topRated.isFetching}
            onPlay={playMovie}
          />
        </>
      )}

      <LazyLibraryPlayerDialog movieId={playingId} onClose={() => setPlayingId(null)} />
    </AppPage>
  )
}

// Task state lives in these small components so the page and its movie cards
// do not re-render on every 300ms task snapshot during a scan.
function LibraryTaskError() {
  const tasks = useTasks()

  if (!tasks.isError) return null
  return <InlineError>暂时无法获取任务状态，{describeApiError(tasks.error)}</InlineError>
}

function LibraryEmptyState({ source }: { source?: LibrarySource }) {
  const { scans } = useActiveScan()
  const connection = useTaskConnection()
  const latestScan = scans?.find(task => !task.movie_id && !task.offline_task_id)
  const scanning = latestScan !== undefined && isTaskActive(latestScan)

  return (
    <EmptyState
      title={
        !source
          ? '在设置 → 源管理中添加并登录存储源后，扫描入库'
          : scanning
            ? connection.status === 'connected'
              ? `${latestScan?.rebuild ? '正在重建' : '正在同步'}，识别到的影片会陆续显示`
              : '连接中，等待更新媒体库进度'
            : '未识别到影片'
      }
      actions={
        !source ? (
          <Button
            variant="outline"
            size="sm"
            nativeButton={false}
            render={<Link to="/settings/sources" />}
          >
            去源管理
          </Button>
        ) : undefined
      }
    />
  )
}
