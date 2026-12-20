import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPut } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type PreferenceLevel = 'preferred' | 'required' | 'any'
export type UncensoredFilter = 'preferred' | 'required' | 'exclude' | 'any'
export type AutoDownloadMode = 'off' | 'new' | 'all'

export type MagnetPreferences = {
  subtitle: PreferenceLevel
  hd: PreferenceLevel
  uncensored: UncensoredFilter
}

// Download settings; check_time schedules the daily check of followed actors.
export type SubscriptionConfig = {
  check_time: string
  preferences: MagnetPreferences
  download: { auto_switch: boolean }
  auto_download: { mode: AutoDownloadMode; account_id: string; directory_id: string }
}

export function useSubscriptionSettings() {
  return useQuery({
    queryKey: settingsKeys.subscription,
    queryFn: ({ signal }) =>
      apiGet<SubscriptionConfig>('/api/settings/subscription', undefined, signal),
    staleTime: 15_000
  })
}

export function useUpdateSubscriptionSettings() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (config: SubscriptionConfig) =>
      apiPut<SubscriptionConfig>('/api/settings/subscription', config),
    meta: { errorTitle: '下载设置保存失败' },
    onSuccess: next => queryClient.setQueryData(settingsKeys.subscription, next),
    onError: () => queryClient.invalidateQueries({ queryKey: settingsKeys.subscription })
  })
}
