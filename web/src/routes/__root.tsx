import { createRootRouteWithContext, Outlet } from '@tanstack/react-router'
import type { QueryClient } from '@tanstack/react-query'

import { AppShell } from '@/components/app-shell'
import { AccessGate } from '@/features/access-gate/access-gate'
import { LibraryPlayerDialogProvider } from '@/features/library/player-dialog-lazy'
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
