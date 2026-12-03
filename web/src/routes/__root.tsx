import { createRootRouteWithContext, Outlet } from '@tanstack/react-router'
import type { QueryClient } from '@tanstack/react-query'

import { AppShell } from '@/components/app-shell'
import { AccessGate } from '@/features/access-gate/access-gate'
import { MovieDetailDialogProvider } from '@/features/movie-detail/dialog'
import { ThemeSync } from '@/stores/theme'

export type RouterContext = { queryClient: QueryClient }

export const Route = createRootRouteWithContext<RouterContext>()({
  component: RootLayout
})

function RootLayout() {
  return (
    <>
      <ThemeSync />
      <AccessGate>
        <MovieDetailDialogProvider>
          <AppShell>
            <Outlet />
          </AppShell>
        </MovieDetailDialogProvider>
      </AccessGate>
    </>
  )
}
