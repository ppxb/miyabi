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
  warm_media?: boolean
}

export type EmbyServerInfo = {
  server_name: string
  version: string
  id: string
}

type MediaServerKind = 'emby' | 'jellyfin'

const SERVER_LABELS: Record<MediaServerKind, string> = {
  emby: 'Emby',
  jellyfin: 'Jellyfin'
}

function useServerConfig(kind: MediaServerKind) {
  return useQuery({
    queryKey: settingsKeys[kind],
    queryFn: ({ signal }) => apiGet<EmbyConfig>(`/api/settings/${kind}`, undefined, signal),
    staleTime: 15_000
  })
}

export function useEmbyConfig() {
  return useServerConfig('emby')
}

export function useJellyfinConfig() {
  return useServerConfig('jellyfin')
}

export function updateServerConfigOptions(queryClient: QueryClient, kind: MediaServerKind) {
  const queryKey = settingsKeys[kind]
  return mutationOptions({
    mutationFn: (config: EmbyConfig) => apiPut<EmbyConfig>(`/api/settings/${kind}`, config),
    meta: { errorTitle: `${SERVER_LABELS[kind]} 设置保存失败` },
    onMutate: async next => {
      await queryClient.cancelQueries({ queryKey })
      const previous = queryClient.getQueryData<EmbyConfig>(queryKey)
      queryClient.setQueryData<EmbyConfig>(queryKey, {
        ...previous,
        ...next,
        local_dir: next.local_dir || previous?.local_dir
      })
      return previous
    },
    onSuccess: next => {
      queryClient.setQueryData(queryKey, next)
    },
    onError: async (_error, _next, previous) => {
      // The backend can save settings before reporting a scan enqueue failure,
      // so reconcile with the server instead of restoring a stale snapshot.
      await queryClient.invalidateQueries({ queryKey })
      if (previous && queryClient.getQueryState(queryKey)?.status === 'error') {
        queryClient.setQueryData(queryKey, previous)
        await queryClient.invalidateQueries({ queryKey, refetchType: 'none' })
      }
    }
  })
}

export function updateEmbyConfigOptions(queryClient: QueryClient) {
  return updateServerConfigOptions(queryClient, 'emby')
}

export function updateJellyfinConfigOptions(queryClient: QueryClient) {
  return updateServerConfigOptions(queryClient, 'jellyfin')
}

export function useUpdateEmbyConfig() {
  return useMutation(updateEmbyConfigOptions(useQueryClient()))
}

export function useUpdateJellyfinConfig() {
  return useMutation(updateJellyfinConfigOptions(useQueryClient()))
}

function useTestServerConfig(kind: MediaServerKind) {
  return useMutation({
    mutationFn: (config?: Partial<EmbyConfig>) =>
      apiPost<EmbyServerInfo>(`/api/settings/${kind}/test`, config),
    meta: { errorTitle: `${SERVER_LABELS[kind]} 连接测试失败` }
  })
}

export function useTestEmbyConfig() {
  return useTestServerConfig('emby')
}

export function useTestJellyfinConfig() {
  return useTestServerConfig('jellyfin')
}
