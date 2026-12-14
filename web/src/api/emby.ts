import {
  mutationOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient
} from '@tanstack/react-query'

import { apiGet, apiPost, apiPut } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type EmbyConfig = {
  enabled: boolean
  server_url: string
  api_key: string
  media_path: string
  local_dir?: string
  sync_actors?: boolean
  public_url?: string
}

export type EmbyServerInfo = {
  server_name: string
  version: string
  id: string
}

export function useEmbyConfig() {
  return useQuery({
    queryKey: settingsKeys.emby,
    queryFn: ({ signal }) => apiGet<EmbyConfig>('/api/settings/emby', undefined, signal),
    staleTime: 15_000
  })
}

export function updateEmbyConfigOptions(queryClient: QueryClient) {
  return mutationOptions({
    mutationFn: (config: EmbyConfig) => apiPut<EmbyConfig>('/api/settings/emby', config),
    meta: { errorTitle: 'Emby 设置保存失败' },
    onMutate: async next => {
      await queryClient.cancelQueries({ queryKey: settingsKeys.emby })
      const previous = queryClient.getQueryData<EmbyConfig>(settingsKeys.emby)
      queryClient.setQueryData<EmbyConfig>(settingsKeys.emby, {
        ...previous,
        ...next,
        local_dir: next.local_dir || previous?.local_dir
      })
      return previous
    },
    onSuccess: next => {
      queryClient.setQueryData(settingsKeys.emby, next)
    },
    onError: async (_error, _next, previous) => {
      // The backend can save settings before reporting a scan enqueue failure,
      // so reconcile with the server instead of restoring a stale snapshot.
      const queryKey = settingsKeys.emby
      await queryClient.invalidateQueries({ queryKey })
      if (previous && queryClient.getQueryState(queryKey)?.status === 'error') {
        queryClient.setQueryData(queryKey, previous)
        await queryClient.invalidateQueries({ queryKey, refetchType: 'none' })
      }
    }
  })
}

export function useUpdateEmbyConfig() {
  return useMutation(updateEmbyConfigOptions(useQueryClient()))
}

export function useTestEmbyConfig() {
  return useMutation({
    mutationFn: (config?: Partial<EmbyConfig>) =>
      apiPost<EmbyServerInfo>('/api/settings/emby/test', config),
    meta: { errorTitle: 'Emby 连接测试失败' }
  })
}
