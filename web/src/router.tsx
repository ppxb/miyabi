import { createRouter } from '@tanstack/react-router'

import { routeTree } from '@/routeTree.gen'
import { ApiError, describeApiError } from '@/api/client'
import { appQueryClient } from '@/api/query-client'
import { AppPage } from '@/components/app-page'
import { ErrorState } from '@/components/error-state'

export const router = createRouter({
  routeTree,
  context: { queryClient: appQueryClient },
  defaultPreload: 'intent',
  scrollRestoration: true,
  defaultErrorComponent: ({ error }) => (
    <AppPage>
      <ErrorState message={error instanceof ApiError ? describeApiError(error) : '页面加载失败'} />
    </AppPage>
  )
})
