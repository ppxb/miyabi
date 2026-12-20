import { createFileRoute } from '@tanstack/react-router'

import { actorDetailOptions, actorWorksOptions } from '@/api/actors'
import { ActorDetailPage } from '@/features/actors/detail-page'
import { parseActorWorksFilter, validateActorDetailSearch } from '@/features/actors/search'

export const Route = createFileRoute('/actors/$key')({
  validateSearch: validateActorDetailSearch,
  loaderDeps: ({ search }) => ({
    worksPage: search.works_page ?? 1,
    worksFilter: parseActorWorksFilter(search.works_filter)
  }),
  loader: ({ context, params, deps }) => {
    void context.queryClient.prefetchQuery(actorDetailOptions(params.key)).catch(() => undefined)
    void context.queryClient
      .prefetchQuery(actorWorksOptions(params.key, deps.worksPage, deps.worksFilter))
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
      worksPage={search.works_page ?? 1}
      worksFilter={parseActorWorksFilter(search.works_filter)}
      onWorksPageChange={(next, options) =>
        void navigate({
          search: {
            works_page: next > 1 ? next : undefined,
            works_filter: search.works_filter
          },
          resetScroll: false,
          replace: options?.replace
        })
      }
      onWorksFilterChange={filter =>
        void navigate({
          search: { works_filter: filter === 'all' ? undefined : filter },
          resetScroll: false
        })
      }
    />
  )
}
