import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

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

export function javdbStatusRefetchInterval(status: JavDBStatus | undefined) {
  return status?.authenticated ? 30_000 : false
}

export function useJavDBStatus() {
  return useQuery({
    queryKey: javdbKeys.status,
    queryFn: ({ signal }) => apiGet<JavDBStatus>('/api/settings/javdb/status', undefined, signal),
    staleTime: 0,
    refetchOnMount: 'always',
    // Re-check authenticated sessions so an expired token turns the category
    // tab and header badge off without a page reload. Failed logins are not
    // retried automatically: JavDB requires a fresh captcha.
    refetchInterval: query => javdbStatusRefetchInterval(query.state.data)
  })
}

export function useUpdateJavDBConfig() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (config: JavDBConfig) => apiPut<JavDBConfig>('/api/settings/javdb', config),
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
