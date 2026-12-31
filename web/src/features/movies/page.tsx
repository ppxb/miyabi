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
import { MovieFilterBar } from '@/features/movies/filter-bar'
import {
  moviesFilterFromSearch,
  moviesSearchFromFilter,
  type MoviesFilter,
  type MoviesSearch
} from '@/features/movies/search'
import { readMoviesView, saveMoviesView, type MoviesView } from '@/features/movies/view-mode'
import { MoviesViewToggle } from '@/features/movies/view-toggle'

export function MoviesPage({
  search,
  onSearchChange
}: {
  search: MoviesSearch
  onSearchChange: (next: MoviesSearch, options?: { replace?: boolean }) => void
}) {
  const playMovie = usePlayMovie()
  const [view, setView] = useState<MoviesView>(readMoviesView)
  const filters = useMemo(() => moviesFilterFromSearch(search), [search])
  const page = search.page ?? 1
  const movies = useBrowseLibraryMovies({ ...filters, page })
  const items = movies.data?.movies ?? []
  const pagination = useListPagination(page, movies.data, movies, (next, options) =>
    onSearchChange({ ...search, page: next > 1 ? next : undefined }, options)
  )

  function handleFiltersChange(next: MoviesFilter, options?: { replace?: boolean }) {
    onSearchChange({ ...moviesSearchFromFilter(next), page: undefined }, options)
  }

  function handleViewChange(next: MoviesView) {
    setView(next)
    saveMoviesView(next)
  }

  return (
    <AppPage>
      <PageHeader title="影片" description="在此聚合了所有来源的全部影片">
        <MoviesViewToggle value={view} onChange={handleViewChange} />
      </PageHeader>

      <MovieFilterBar value={filters} onChange={handleFiltersChange} />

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
        <EmptyState title="没有符合条件的影片" />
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
