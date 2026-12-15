import { createFileRoute } from '@tanstack/react-router'

import { actorDetailOptions } from '@/api/actors'
import { ActorDetailPage } from '@/features/actors/detail-page'
import { validatePageSearch } from '@/lib/search-schema'

export const Route = createFileRoute('/actors/$key')({
  validateSearch: validatePageSearch,
  // Params are part of the route match; the films page is in the search.
  loaderDeps: ({ search }) => ({ page: search.page ?? 1 }),
  loader: ({ context, params, deps }) => {
    void context.queryClient
      .prefetchQuery(actorDetailOptions(params.key, deps.page))
      .catch(() => undefined)
  },
  component: ActorDetailRoute
})

function ActorDetailRoute() {
  const { key } = Route.useParams()
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <ActorDetailPage
      actorKey={key}
      page={search.page ?? 1}
      onPageChange={(next, options) =>
        void navigate({
          search: { page: next > 1 ? next : undefined },
          resetScroll: false,
          replace: options?.replace
        })
      }
    />
  )
}
