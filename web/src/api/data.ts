import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiDelete, apiGet } from '@/api/client'
import { settingsKeys } from '@/api/keys'

export type StorageCategory = {
  kind: string
  size_bytes: number
  file_count: number
}

export type StorageUsage = {
  total_size_bytes: number
  file_count: number
  image_count: number
  nfo_count: number
  subtitle_count: number
  categories: StorageCategory[]
}

export type DataInfo = {
  data_directory: string
  database_size_bytes: number
  cache: {
    size_bytes: number
    entry_count: number
    unused_size_bytes: number
    unused_entry_count: number
  }
  storage?: StorageUsage
}

export type LogInfo = {
  path: string
  backup_path: string
  lines: string[]
  size_bytes: number
  backup_size_bytes: number
  max_file_bytes: number
  dropped_records: number
}

export function useDataInfo() {
  return useQuery({
    queryKey: settingsKeys.system,
    queryFn: ({ signal }) => apiGet<DataInfo>('/api/settings/system', undefined, signal),
    staleTime: 15_000
  })
}

export function useLogs() {
  return useQuery({
    queryKey: settingsKeys.logs,
    queryFn: ({ signal }) => apiGet<LogInfo>('/api/settings/logs', undefined, signal),
    // Diagnostic tail: poll every 30 seconds. With refetchIntervalInBackground
    // false (the default, repeated here for intent), hidden tabs do not fetch.
    refetchInterval: 30_000,
    refetchIntervalInBackground: false
  })
}

export function useRefreshDataInfo() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => apiGet<DataInfo>('/api/settings/system', { refresh: 1 }),
    meta: { errorTitle: '刷新统计失败' },
    onMutate: () => ({ previous: queryClient.getQueryData<DataInfo>(settingsKeys.system) }),
    onSuccess: (info, _variables, context) => {
      // A cleanup or refetch may have replaced the cache while the forced
      // scan was in flight; keep that newer result.
      if (queryClient.getQueryData(settingsKeys.system) === context?.previous) {
        queryClient.setQueryData(settingsKeys.system, info)
      }
    }
  })
}

export function useClearCache() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => apiDelete<DataInfo>('/api/settings/cache'),
    onSuccess: async info => {
      // An earlier statistics response must not restore the pre-cleanup counts.
      await queryClient.cancelQueries({ queryKey: settingsKeys.system })
      queryClient.setQueryData(settingsKeys.system, info)
    },
    onError: () => {
      // A filesystem error may occur after some unused files were removed.
      void queryClient.invalidateQueries({ queryKey: settingsKeys.system })
    }
  })
}
