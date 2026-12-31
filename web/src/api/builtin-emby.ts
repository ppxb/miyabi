import {
  mutationOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient
} from '@tanstack/react-query'

import { apiGet, apiPut } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type BuiltinEmbySettings = {
  enabled: boolean
  username: string
  has_password: boolean
}

export type BuiltinEmbyUpdate = {
  enabled: boolean
  username?: string
  password?: string
}

export function useBuiltinEmbySettings() {
  return useQuery({
    queryKey: settingsKeys.builtinEmby,
    queryFn: ({ signal }) =>
      apiGet<BuiltinEmbySettings>('/api/settings/builtin-emby', undefined, signal),
    staleTime: 15_000
  })
}

export function updateBuiltinEmbySettingsOptions(queryClient: QueryClient) {
  const queryKey = settingsKeys.builtinEmby
  return mutationOptions({
    mutationFn: (update: BuiltinEmbyUpdate) =>
      apiPut<BuiltinEmbySettings>('/api/settings/builtin-emby', update),
    meta: { errorTitle: '内置 Emby 设置保存失败' },
    onSuccess: updated => {
      queryClient.setQueryData(queryKey, updated)
    }
  })
}

export function useUpdateBuiltinEmbySettings() {
  return useMutation(updateBuiltinEmbySettingsOptions(useQueryClient()))
}
