import {
  mutationOptions,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type Query,
  type QueryClient
} from '@tanstack/react-query'

import { apiGet, apiPost } from '@/api/client'
import { authKeys } from '@/api/keys'

export type AccessGateConfig = {
  enabled: boolean
  authenticated: boolean
}

export type LoginResponse = {
  success: boolean
}

export { authKeys }

export function accessGateConfigOptions() {
  return queryOptions({
    queryKey: authKeys.config,
    queryFn: ({ signal }) => apiGet<AccessGateConfig>('/api/auth/config', undefined, signal),
    staleTime: 60_000
  })
}

export function isAccessGateGranted(config: AccessGateConfig | undefined) {
  return config?.enabled === false || config?.authenticated === true
}

function isBusinessQuery(query: Query) {
  return query.queryKey[0] !== authKeys.config[0]
}

function clearBusinessQueries(queryClient: QueryClient) {
  void queryClient.cancelQueries({ predicate: isBusinessQuery })
  queryClient.removeQueries({ predicate: isBusinessQuery })
}

export function expireAccessSession(queryClient: QueryClient) {
  void queryClient.cancelQueries({ queryKey: authKeys.config })
  queryClient.setQueryData<AccessGateConfig>(authKeys.config, current => ({
    enabled: current?.enabled ?? true,
    authenticated: false
  }))
  clearBusinessQueries(queryClient)
}

export function useAccessGateConfig() {
  return useQuery(accessGateConfigOptions())
}

export function accessGateLoginOptions(queryClient: QueryClient) {
  return mutationOptions({
    mutationFn: (password: string) => apiPost<LoginResponse>('/api/auth/login', { password }),
    onSuccess: async () => {
      await queryClient.cancelQueries({ queryKey: authKeys.config })
      clearBusinessQueries(queryClient)
      queryClient.setQueryData<AccessGateConfig>(authKeys.config, {
        enabled: true,
        authenticated: true
      })
    }
  })
}

export function useAccessGateLogin() {
  return useMutation(accessGateLoginOptions(useQueryClient()))
}
