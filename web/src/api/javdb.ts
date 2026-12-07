import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPut } from '@/api/client'
import { discoverKeys, settingsKeys } from '@/api/keys'

export type JavDBConfig = {
  username: string
  password: string
}

export type JavDBStatus = {
  authenticated: boolean
}

const javdbKeys = {
  config: settingsKeys.javdb,
  status: settingsKeys.javdbStatus
}

// Category results cached before login may be errors or anonymous data; refresh
// them once the account becomes usable.
const categoryQueryKey = discoverKeys.all

export function useJavDBConfig() {
  return useQuery({
    queryKey: javdbKeys.config,
    queryFn: ({ signal }) => apiGet<JavDBConfig>('/api/settings/javdb', undefined, signal),
    staleTime: 15_000
  })
}

export function useJavDBStatus() {
  return useQuery({
    queryKey: javdbKeys.status,
    queryFn: ({ signal }) => apiGet<JavDBStatus>('/api/settings/javdb/status', undefined, signal),
    staleTime: 0,
    refetchOnMount: 'always',
    // Re-check while authenticated so the category tab disappears when the
    // token can no longer be refreshed.
    refetchInterval: query => (query.state.data?.authenticated ? 30_000 : false)
  })
}

export function useUpdateJavDBConfig() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (config: JavDBConfig) => apiPut<JavDBConfig>('/api/settings/javdb', config),
    onSuccess: next => {
      queryClient.setQueryData(javdbKeys.config, next)
      void queryClient.invalidateQueries({ queryKey: javdbKeys.status })
      void queryClient.invalidateQueries({ queryKey: categoryQueryKey })
    }
  })
}
