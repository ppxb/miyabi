import { createFileRoute } from '@tanstack/react-router'

import { browseLibraryMoviesOptions } from '@/api/library'
import { FavoritesPage } from '@/features/favorites/page'
import { validatePageSearch } from '@/lib/search-schema'

export const Route = createFileRoute('/favorites')({
  validateSearch: validatePageSearch,
  loaderDeps: ({ search }) => ({ page: search.page ?? 1 }),
  loader: ({ context, deps }) => {
    void context.queryClient
      .prefetchQuery(
        browseLibraryMoviesOptions({ favorite: true, sort: 'recent', page: deps.page })
      )
      .catch(() => undefined)
  },
  component: FavoritesRoute
})

function FavoritesRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <FavoritesPage
      page={search.page ?? 1}
      onPageChange={(page, options) =>
        void navigate({
          search: page > 1 ? { page } : {},
          resetScroll: false,
          replace: options?.replace
        })
      }
    />
  )
}
