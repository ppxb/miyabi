import { createFileRoute } from '@tanstack/react-router'

import { actorCatalogOptions } from '@/api/actors'
import { ActorsCatalogPage } from '@/features/actors/catalog-page'
import { validateActorsSearch } from '@/features/actors/search'

export const Route = createFileRoute('/actors/')({
  validateSearch: validateActorsSearch,
  loaderDeps: ({ search }) => ({
    q: search.q,
    follow: search.follow,
    sort: search.sort,
    page: search.page ?? 1
  }),
  loader: ({ context, deps }) => {
    void context.queryClient.prefetchQuery(actorCatalogOptions(deps)).catch(() => undefined)
  },
  component: ActorsRoute
})

function ActorsRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <ActorsCatalogPage
      q={search.q}
      follow={search.follow}
      sort={search.sort}
      page={search.page ?? 1}
      onSearchChange={(next, options) =>
        void navigate({ search: next, resetScroll: false, replace: options?.replace })
      }
    />
  )
}
