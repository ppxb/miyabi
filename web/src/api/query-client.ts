import { MutationCache, QueryCache, QueryClient, type Query } from '@tanstack/react-query'
import { toast } from 'sonner'

import { ApiError, describeApiError, isPanUnauthorized } from './client'
import { settingsKeys } from './keys'
import { libraryKeys } from './library'
import { panKeys } from './pan'
import type { JavDBStatus } from './javdb'

interface MutationMeta extends Record<string, unknown> {
  errorTitle?: string
}

declare module '@tanstack/react-query' {
  interface Register {
    mutationMeta: MutationMeta
  }
}

export function createAppQueryClient() {
  function refreshPanState(error: Error, failedQuery?: Query<unknown, unknown>) {
    const sourceChanged =
      error instanceof ApiError &&
      (error.code === 'PAN_DIRECTORY_REQUIRED' || error.code === 'PAN_SOURCE_CHANGED')
    if (!isPanUnauthorized(error) && !sourceChanged) return

    // Account-query failures must not refetch the failed query, queries that
    // already failed, or in-flight queries that are about to report their own result.
    void client.invalidateQueries(
      {
        queryKey: panKeys.accounts,
        predicate: query =>
          query !== failedQuery &&
          (failedQuery === undefined ||
            (query.state.status !== 'error' && query.state.fetchStatus === 'idle'))
      },
      { cancelRefetch: false }
    )
    if (!failedQuery) {
      void client.invalidateQueries({ queryKey: libraryKeys.all }, { cancelRefetch: false })
    }
  }

  // A rejected JavDB token is cleared by the backend; reflect that immediately
  // in the shared status query so the header badge and category tab turn off.
  function refreshJavDBStatus(error: Error) {
    if (!(error instanceof ApiError) || error.code !== 'JAVDB_CAPTCHA_REQUIRED') return
    void client.cancelQueries({ queryKey: settingsKeys.javdbStatus, exact: true })
    client.setQueryData<JavDBStatus>(settingsKeys.javdbStatus, current =>
      current ? { ...current, authenticated: false } : { configured: true, authenticated: false }
    )
  }

  const client = new QueryClient({
    queryCache: new QueryCache({
      onError: (error, query) => {
        refreshPanState(error, query)
        refreshJavDBStatus(error)
      }
    }),
    mutationCache: new MutationCache({
      onError: (error, _variables, _context, mutation) => {
        refreshPanState(error)
        refreshJavDBStatus(error)
        // The auth gate handles application-session expiry; local errors stay inline.
        if (error instanceof ApiError && error.code === 'UNAUTHORIZED') return
        if (error.name === 'AbortError') return
        if (mutation.meta?.errorTitle) {
          toast.error(mutation.meta.errorTitle, { description: describeApiError(error) })
        }
      }
    }),
    defaultOptions: {
      queries: { staleTime: 30_000, retry: false, refetchOnWindowFocus: false }
    }
  })
  return client
}

// One client for the app: route loaders prefetch through the same cache the
// components read from.
export const appQueryClient = createAppQueryClient()
