import { createRootRouteWithContext, Outlet, redirect } from '@tanstack/react-router'
import type { QueryClient } from '@tanstack/react-query'

import { accessGateConfigOptions, isAccessGateGranted } from '@/api/auth'
import { AppShell } from '@/components/app-shell'
import { AccessGate } from '@/features/access-gate/access-gate'
import { LibraryPlayerDialogProvider } from '@/features/library/player-dialog-lazy'
import { MovieDetailDialogProvider } from '@/features/movie-detail/dialog'
import { isLoginPath } from '@/lib/redirect'
import { ThemeSync } from '@/stores/theme'

export type RouterContext = { queryClient: QueryClient }

export const Route = createRootRouteWithContext<RouterContext>()({
  beforeLoad: async ({ context, location }) => {
    const config = await context.queryClient.ensureQueryData(accessGateConfigOptions())
    if (!isLoginPath(location.pathname) && !isAccessGateGranted(config)) {
      throw redirect({
        to: '/login',
        search: { redirect: location.href }
      })
    }
  },
  component: RootLayout
})

function RootLayout() {
  return (
    <>
      <ThemeSync />
      <AccessGate>
        <LibraryPlayerDialogProvider>
          <MovieDetailDialogProvider>
            <AppShell>
              <Outlet />
            </AppShell>
          </MovieDetailDialogProvider>
        </LibraryPlayerDialogProvider>
      </AccessGate>
    </>
  )
}
