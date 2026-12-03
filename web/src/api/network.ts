import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPut } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type NetworkConfig = {
  enabled: boolean
  url: string
}

export function useNetworkConfig() {
  return useQuery({
    queryKey: settingsKeys.network,
    queryFn: ({ signal }) => apiGet<NetworkConfig>('/api/settings/network', undefined, signal),
    staleTime: 15_000
  })
}

export function useUpdateNetworkConfig() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (config: NetworkConfig) => apiPut<NetworkConfig>('/api/settings/network', config),
    meta: { errorTitle: '网络代理设置保存失败' },
    onMutate: async next => {
      await queryClient.cancelQueries({ queryKey: settingsKeys.network })
      queryClient.setQueryData<NetworkConfig>(settingsKeys.network, old => ({
        enabled: next.enabled,
        url: next.url || old?.url || ''
      }))
    },
    onSuccess: next => {
      queryClient.setQueryData(settingsKeys.network, next)
    },
    onError: () => {
      void queryClient.invalidateQueries({ queryKey: settingsKeys.network })
    }
  })
}
