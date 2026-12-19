import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet, apiPost, apiPut } from '@/api/client'
import { discoverKeys, settingsKeys } from '@/api/keys'

export type JavDBConfig = {
  username: string
  password: string
}

export type JavDBCaptcha = {
  captcha_key: string
  image: string
  expires_in: number
}

export type JavDBLoginInput = {
  username: string
  password: string
  captcha_key: string
  captcha: string
}

export type JavDBStatus = {
  configured: boolean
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

export function javdbStatusLabel(status: JavDBStatus | undefined) {
  if (!status?.configured) return 'JavDB 未启用'
  return status.authenticated ? 'JavDB 已登录' : 'JavDB 已失效'
}

export function javdbStatusVariant(status: JavDBStatus | undefined) {
  if (!status?.configured) return 'secondary'
  return status.authenticated ? 'success' : 'destructive'
}

export function javdbStatusOptions() {
  return queryOptions({
    queryKey: javdbKeys.status,
    queryFn: ({ signal }) => apiGet<JavDBStatus>('/api/settings/javdb/status', undefined, signal),
    staleTime: 0,
    refetchOnMount: 'always',
    refetchOnWindowFocus: true,
    refetchInterval: false
  })
}

export function useJavDBStatus() {
  return useQuery(javdbStatusOptions())
}

export function useUpdateJavDBConfig() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (config: JavDBConfig) => apiPut<JavDBConfig>('/api/settings/javdb', config),
    meta: { errorTitle: '清除 JavDB 账号失败' },
    onSuccess: next => {
      queryClient.setQueryData(javdbKeys.config, next)
      void queryClient.invalidateQueries({ queryKey: javdbKeys.status })
      void queryClient.invalidateQueries({ queryKey: categoryQueryKey })
    }
  })
}

export function useJavDBCaptcha() {
  return useMutation({
    mutationFn: () => apiPost<JavDBCaptcha>('/api/settings/javdb/captcha')
  })
}

export function useJavDBLogin() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (input: JavDBLoginInput) =>
      apiPost<JavDBStatus>('/api/settings/javdb/login', input),
    onSuccess: (_status, input) => {
      queryClient.setQueryData(javdbKeys.config, {
        username: input.username,
        password: input.password
      })
      void queryClient.invalidateQueries({ queryKey: javdbKeys.status })
      void queryClient.invalidateQueries({ queryKey: categoryQueryKey })
    }
  })
}
