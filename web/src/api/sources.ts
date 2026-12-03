import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPut } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type SourceKind = 'local' | '115' | 'guangya' | 'pikpak'

export type StorageSource = {
  id: string
  kind: SourceKind
  name: string
  enabled: boolean
  config?: Record<string, string>
}

export function useSources() {
  return useQuery({
    queryKey: settingsKeys.sources,
    queryFn: ({ signal }) => apiGet<StorageSource[]>('/api/settings/sources', undefined, signal)
  })
}

export function useSaveSources() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (sources: StorageSource[]) =>
      apiPut<StorageSource[]>('/api/settings/sources', sources),
    meta: { errorTitle: '存储源保存失败' },
    onSuccess: next => queryClient.setQueryData(settingsKeys.sources, next),
    onError: () => queryClient.invalidateQueries({ queryKey: settingsKeys.sources })
  })
}
