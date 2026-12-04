import { createFileRoute } from '@tanstack/react-router'

import { discoverMoviesOptions } from '@/api/discover'
import { viewBrowseParams } from '@/features/discover/browse-params'
import { DiscoverPage } from '@/features/discover/page'
import { validateDiscoverSearch, type DiscoverView } from '@/features/discover/search'

export const Route = createFileRoute('/discover')({
  validateSearch: validateDiscoverSearch,
  loaderDeps: ({ search }) => {
    const view: DiscoverView = search.view ?? 'released'
    return { view, page: search[`${view}Page`] ?? 1 }
  },
  loader: async ({ context, deps }) => {
    await context.queryClient
      .ensureQueryData(discoverMoviesOptions(viewBrowseParams(deps.view, deps.page)))
      .catch(() => undefined)
  },
  component: DiscoverRoute
})

function DiscoverRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <DiscoverPage
      search={search}
      onSearchChange={(next, options) => void navigate({ search: next, replace: options?.replace })}
    />
  )
}
