import { useMemo, useState } from 'react'

import { describeApiError } from '@/api/client'
import { LIBRARY_PAGE_SIZE, useBrowseLibraryMovies } from '@/api/library'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { MovieGridLayout } from '@/components/movie/movie-grid-layout'
import { MovieGridSkeleton } from '@/components/movie/movie-grid-skeleton'
import { PageHeader } from '@/components/page-header'
import { useListPagination } from '@/hooks/use-list-pagination'
import { LibraryMovieCard } from '@/features/library/movie-card'
import { LibraryMovieList, LibraryMovieListSkeleton } from '@/features/library/movie-row'
import { usePlayMovie } from '@/features/library/player-dialog-lazy'
import { readMoviesView, saveMoviesView, type MoviesView } from '@/features/movies/view-mode'
import { MoviesViewToggle } from '@/features/movies/view-toggle'

export function FavoritesPage({
  page,
  onPageChange
}: {
  page: number
  onPageChange: (page: number, options?: { replace?: boolean }) => void
}) {
  const playMovie = usePlayMovie()
  const [view, setView] = useState<MoviesView>(readMoviesView)
  const params = useMemo(() => ({ favorite: true, sort: 'recent' as const, page }), [page])
  const movies = useBrowseLibraryMovies(params)
  const items = movies.data?.movies ?? []
  const pagination = useListPagination(page, movies.data, movies, (next, options) =>
    onPageChange(next > 1 ? next : 1, options)
  )

  function handleViewChange(next: MoviesView) {
    setView(next)
    saveMoviesView(next)
  }

  return (
    <AppPage>
      <PageHeader title="收藏" description="在此聚合了收藏的全部影片">
        <MoviesViewToggle value={view} onChange={handleViewChange} />
      </PageHeader>

      {movies.isPending ? (
        view === 'list' ? (
          <LibraryMovieListSkeleton count={LIBRARY_PAGE_SIZE} />
        ) : (
          <MovieGridSkeleton count={LIBRARY_PAGE_SIZE} />
        )
      ) : movies.isError ? (
        <ErrorState
          message={describeApiError(movies.error)}
          onRetry={() => void movies.refetch()}
          retrying={movies.isFetching}
        />
      ) : items.length === 0 && page === 1 ? (
        <EmptyState title="还没有收藏的影片，可在影片右键菜单中加入收藏" />
      ) : (
        <>
          {view === 'list' ? (
            <LibraryMovieList movies={items} onPlay={playMovie} />
          ) : (
            <MovieGridLayout>
              {items.map(movie => (
                <LibraryMovieCard key={movie.id} movie={movie} onPlay={playMovie} />
              ))}
            </MovieGridLayout>
          )}
          <ListPagination {...pagination} />
        </>
      )}
    </AppPage>
  )
}
