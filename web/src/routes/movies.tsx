import { createFileRoute } from '@tanstack/react-router'

import { browseLibraryMoviesOptions, LIBRARY_PAGE_SIZE } from '@/api/library'
import { MoviesPage } from '@/features/movies/page'
import { moviesFilterFromSearch, validateMoviesSearch } from '@/features/movies/search'

export const Route = createFileRoute('/movies')({
  validateSearch: validateMoviesSearch,
  loaderDeps: ({ search }) => ({
    ...moviesFilterFromSearch(search),
    page: search.page ?? 1,
    limit: LIBRARY_PAGE_SIZE
  }),
  loader: ({ context, deps }) => {
    void context.queryClient.prefetchQuery(browseLibraryMoviesOptions(deps)).catch(() => undefined)
  },
  component: MoviesRoute
})

function MoviesRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <MoviesPage
      search={search}
      onSearchChange={(next, options) =>
        void navigate({ search: next, resetScroll: false, replace: options?.replace })
      }
    />
  )
}
