import { Link } from '@tanstack/react-router'
import { useCallback } from 'react'

import { describeApiError } from '@/api/client'
import { useRecentMovies, useTopRatedMovies } from '@/api/library'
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
import { usePlayMovie } from '@/features/library/player-dialog-lazy'
import { useTaskConnection } from '@/features/tasks/task-events'
import { useActiveScan } from '@/features/tasks/use-active-scan'

export function LibraryPage() {
  const recent = useRecentMovies()
  const topRated = useTopRatedMovies()
  const playMovie = usePlayMovie()
  const { refetch: refetchTopRated } = topRated
  const retryTopRated = useCallback(() => void refetchTopRated(), [refetchTopRated])

  return (
    <AppPage>
      <PageHeader title="媒体库" description="最近加入、正在观看与高分影片" inlineActions>
        <LibraryProgress />
      </PageHeader>

      {recent.isError ? null : <LibraryTaskError />}

      {recent.isError ? (
        <ErrorState
          message={describeApiError(recent.error)}
          onRetry={() => void recent.refetch()}
          retrying={recent.isFetching}
        />
      ) : recent.isPending ? (
        <div className="flex flex-1 items-center justify-center py-16">
          <Spinner className="size-5 text-muted-foreground" />
        </div>
      ) : recent.data.total === 0 ? (
        <LibraryEmptyState source={recent.data.source} />
      ) : (
        <>
          <ContinueWatching onPlay={playMovie} />
          <MovieShelfSection
            title="最近加入"
            movies={recent.data.movies}
            error={recent.error}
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
