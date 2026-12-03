import { createFileRoute } from '@tanstack/react-router'

import { discoverMoviesOptions, discoverTagsOptions } from '@/api/discover'
import { categoryMovieParams, viewBrowseParams } from '@/features/discover/category-params'
import { DiscoverPage } from '@/features/discover/page'
import {
  categoryFromSearch,
  validateDiscoverSearch,
  type DiscoverView
} from '@/features/discover/search'
import { categorySelection } from '@/features/discover/use-category-taxonomy'

export const Route = createFileRoute('/discover')({
  validateSearch: validateDiscoverSearch,
  loaderDeps: ({ search }) => {
    const view: DiscoverView = search.view ?? 'released'
    return {
      view,
      page: search[`${view}Page`] ?? 1,
      category: categoryFromSearch(search)
    }
  },
  loader: async ({ context, deps }) => {
    const { queryClient } = context
    if (deps.view !== 'category') {
      await queryClient
        .ensureQueryData(discoverMoviesOptions(viewBrowseParams(deps.view, deps.page)))
        .catch(() => undefined)
      return
    }
    const taxonomy = await queryClient
      .ensureQueryData(discoverTagsOptions(deps.category.zone))
      .catch(() => undefined)
    if (!taxonomy) return
    const { selectedCategory } = categorySelection(taxonomy, deps.category.categoryID)
    await queryClient
      .ensureQueryData(
        discoverMoviesOptions(categoryMovieParams(deps.page, deps.category, selectedCategory?.id))
      )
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
