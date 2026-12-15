import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPut } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type ServerConfig = {
  public_url: string
}

export function useServerConfig() {
  return useQuery({
    queryKey: settingsKeys.server,
    queryFn: ({ signal }) => apiGet<ServerConfig>('/api/settings/server', undefined, signal),
    staleTime: 15_000
  })
}

export function useUpdateServerConfig() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (config: ServerConfig) => apiPut<ServerConfig>('/api/settings/server', config),
    meta: { errorTitle: '对外服务地址保存失败' },
    onSuccess: updated => {
      queryClient.setQueryData(settingsKeys.server, updated)
    }
  })
}
