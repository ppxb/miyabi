import { createFileRoute, redirect } from '@tanstack/react-router'

import { historyPageOptions } from '@/api/history'
import { HistoryPage } from '@/features/history/page'
import { validateHistorySearch } from '@/features/history/search'

export const Route = createFileRoute('/history')({
  validateSearch: validateHistorySearch,
  loaderDeps: ({ search }) => ({ page: search.page ?? 1 }),
  loader: async ({ context, deps }) => {
    const options = historyPageOptions(deps.page)
    // Page 1 cannot be out of range; keep it non-blocking so the page renders
    // immediately. Higher pages still need the response for the redirect check.
    if (deps.page <= 1) {
      void context.queryClient.prefetchQuery(options).catch(() => undefined)
      return
    }
    // A failed prefetch keeps the page's inline error/retry UI; skip the
    // redirect so a flaky request never bounces the user to another page.
    const data = await context.queryClient.ensureQueryData(options).catch(() => undefined)
    if (!data) return
    // The total lets an out-of-range page redirect before rendering an empty page.
    const totalPages = Math.max(1, Math.ceil(data.total / Math.max(1, data.limit)))
    if (deps.page > totalPages) {
      throw redirect({ search: {}, replace: true })
    }
  },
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
