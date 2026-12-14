import { createFileRoute } from '@tanstack/react-router'

import { SubscriptionsPage } from '@/features/subscriptions/page'
import { validateSubscriptionsSearch } from '@/features/subscriptions/search'

// No loader prefetch here: both queries use refetchOnMount: 'always' so the
// page refetches on mount anyway, making a prefetch a duplicate request.
export const Route = createFileRoute('/subscriptions')({
  validateSearch: validateSubscriptionsSearch,
  component: SubscriptionsRoute
})

function SubscriptionsRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <SubscriptionsPage
      search={search}
      onSearchChange={(next, options) =>
        void navigate({ search: next, resetScroll: false, replace: options?.replace })
      }
    />
  )
}
