import { useCallback, useMemo, useState } from 'react'

import { LIBRARY_PAGE_SIZE, useBrowseLibraryMovies, useLibraryFilterOptions } from '@/api/library'
import { AppPage } from '@/components/app-page'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ListPagination } from '@/components/list-pagination'
import { MovieGridLayout } from '@/components/movie/movie-grid-layout'
import { MovieGridSkeleton } from '@/components/movie/movie-grid-skeleton'
import { PageHeader } from '@/components/page-header'
import { totalPages } from '@/lib/pagination'
import { LibraryMovieCard } from '@/features/library/movie-card'
import { LazyLibraryPlayerDialog } from '@/features/library/player-dialog-lazy'
import { MovieFilterBar } from '@/features/movies/filter-bar'
import {
  moviesFilterFromSearch,
  moviesSearchFromFilter,
  type MoviesSearch
} from '@/features/movies/search'
import type { MoviesFilter } from '@/features/movies/types'

export function MoviesPage({
  search,
  onSearchChange
}: {
  search: MoviesSearch
  onSearchChange: (next: MoviesSearch, options?: { replace?: boolean }) => void
}) {
  const [playingId, setPlayingId] = useState<number | null>(null)
  const playMovie = useCallback((movieID: number) => setPlayingId(movieID), [])
  const options = useLibraryFilterOptions()
  const filters = useMemo(() => moviesFilterFromSearch(search), [search])
  const page = search.page ?? 1
  const movies = useBrowseLibraryMovies({ ...filters, page })
  const items = movies.data?.movies ?? []
  const pageCount = totalPages(movies.data?.total, movies.data?.limit ?? LIBRARY_PAGE_SIZE)

  function handleFiltersChange(next: MoviesFilter, options?: { replace?: boolean }) {
    onSearchChange({ ...moviesSearchFromFilter(next), page: undefined }, options)
  }

  function handlePageChange(next: number) {
    onSearchChange({ ...moviesSearchFromFilter(filters), page: next > 1 ? next : undefined })
  }

  return (
    <AppPage>
      <PageHeader title="影片" description="在此聚合了所有来源的全部影片" />

      <MovieFilterBar options={options.data} value={filters} onChange={handleFiltersChange} />

      {movies.isPending ? (
        <MovieGridSkeleton count={LIBRARY_PAGE_SIZE} />
      ) : movies.isError ? (
        <ErrorState
          message="无法读取影片，请检查后端服务后重试"
          onRetry={() => void movies.refetch()}
          retrying={movies.isFetching}
        />
      ) : items.length === 0 ? (
        <EmptyState title="没有符合条件的影片" />
      ) : (
        <>
          <MovieGridLayout>
            {items.map(movie => (
              <LibraryMovieCard key={movie.id} movie={movie} onPlay={playMovie} />
            ))}
          </MovieGridLayout>
          <ListPagination
            page={page}
            totalPages={pageCount}
            disabled={movies.isFetching}
            onPageChange={handlePageChange}
          />
        </>
      )}

      <LazyLibraryPlayerDialog movieId={playingId} onClose={() => setPlayingId(null)} />
    </AppPage>
  )
}
