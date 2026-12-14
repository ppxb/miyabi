import { createFileRoute } from '@tanstack/react-router'

import { JavDBSearchPage } from '@/features/discover/javdb-search-page'
import { validateJavDBSearch, type JavDBSearch } from '@/features/discover/javdb-search'

export const Route = createFileRoute('/search')({
  validateSearch: validateJavDBSearch,
  component: SearchRoute
})

function SearchRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <JavDBSearchPage
      search={search}
      onSearchChange={next => void navigate({ search: next satisfies JavDBSearch, resetScroll: false })}
    />
  )
}
