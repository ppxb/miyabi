import { createFileRoute, redirect } from '@tanstack/react-router'

import { HISTORY_PAGE_SIZE, historyPageOptions } from '@/api/history'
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
    const lastPage = Math.max(1, Math.ceil(data.total / HISTORY_PAGE_SIZE))
    if (deps.page > lastPage) {
      throw redirect({
        search: lastPage > 1 ? { page: lastPage } : {},
        replace: true
      })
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
