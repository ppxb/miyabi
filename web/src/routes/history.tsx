import { createFileRoute } from '@tanstack/react-router'

import { historyPageOptions } from '@/api/history'
import { HistoryPage } from '@/features/history/page'
import { validateHistorySearch } from '@/features/history/search'

export const Route = createFileRoute('/history')({
  validateSearch: validateHistorySearch,
  loaderDeps: ({ search }) => ({ page: search.page ?? 1 }),
  loader: ({ context, deps }) =>
    context.queryClient.ensureQueryData(historyPageOptions(deps.page)).catch(() => undefined),
  component: HistoryRoute
})

function HistoryRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <HistoryPage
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
