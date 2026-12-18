import { createRouter } from '@tanstack/react-router'

import { routeTree } from '@/routeTree.gen'
import { appQueryClient } from '@/api/query-client'
import { RouteErrorComponent, RouteNotFoundComponent } from '@/components/route-fallbacks'

export const router = createRouter({
  routeTree,
  context: { queryClient: appQueryClient },
  defaultPreload: 'intent',
  scrollRestoration: true,
  defaultErrorComponent: RouteErrorComponent,
  defaultNotFoundComponent: RouteNotFoundComponent
})
