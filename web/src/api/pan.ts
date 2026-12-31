import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient
} from '@tanstack/react-query'

import { apiDelete, apiGet, apiPost, apiPut } from '@/api/client'
import { libraryKeys, offlineKeys, panKeys } from '@/api/keys'
import { resetMovieStates } from '@/api/movie-states'
import { refreshQueries } from '@/api/query-refresh'
import type { PanProvider } from '@/lib/source'

export type PanDirectory = {
  id: string
  name: string
  path: string
}

type PanSpaceAmount = {
  bytes: number
  formatted: string
}

export type PanAccount = {
  id: string
  name: string
  avatar: string
  level: string
  space: {
    total: PanSpaceAmount
    used: PanSpaceAmount
    remaining: PanSpaceAmount
  }
}

export type PanAccountStatus = {
  account_id?: string
  provider?: string
  connected: boolean
  account?: PanAccount
  directories?: PanDirectory[]
}

type PanFilePage = {
  files: { id: string; name: string; is_directory: boolean }[]
  path: { id: string; name: string }[]
  total: number
  page: number
  limit: number
}

export type LoginProvider = PanProvider

export type LoginSession = {
  id: string
  qr_code_url: string
}

export type PanLoginState = 'waiting' | 'scanned' | 'authorized' | 'expired' | 'canceled'

type PanLoginStatus = {
  state: PanLoginState
  account_id?: string
}

const loginProviderConfig: Record<LoginProvider, { pollInterval: number }> = {
  '115': { pollInterval: 1500 },
  guangya: { pollInterval: 2000 },
  pikpak: { pollInterval: 2000 }
}

function loginPath(provider: LoginProvider) {
  return `/api/pan/${provider}/login`
}

export { panKeys }

export function refreshPanAccounts(queryClient: QueryClient) {
  return refreshQueries(queryClient, panKeys.accounts)
}

export function invalidatePanSource(queryClient: QueryClient) {
  void resetMovieStates(queryClient)
  return refreshQueries(queryClient, libraryKeys.all, offlineKeys.all)
}

export function useBeginLogin(provider: LoginProvider) {
  return useMutation({
    mutationFn: () => apiPost<LoginSession>(loginPath(provider)),
    gcTime: 0
  })
}

export function loginStatusOptions(provider: LoginProvider, id: string) {
  const config = loginProviderConfig[provider]
  return queryOptions({
    queryKey: panKeys.login(provider, id),
    queryFn: ({ signal }) =>
      apiGet<PanLoginStatus>(`${loginPath(provider)}/${encodeURIComponent(id)}`, undefined, signal),
    enabled: id !== '',
    // Four retries plus the first attempt preserve the five-failure budget.
    retry: 4,
    retryDelay: config.pollInterval,
    staleTime: 0,
    gcTime: 0,
    refetchOnReconnect: false,
    refetchInterval: query => {
      if (query.state.status === 'error') return false
      const state = query.state.data?.state
      return !state || state === 'waiting' || state === 'scanned' ? config.pollInterval : false
    }
  })
}

export function useLoginStatus(provider: LoginProvider, id: string) {
  return useQuery(loginStatusOptions(provider, id))
}

export function usePanAccounts(enabled = true) {
  return useQuery({
    queryKey: panKeys.accounts,
    queryFn: ({ signal }) => apiGet<PanAccountStatus[]>('/api/pan/accounts', undefined, signal),
    enabled
  })
}

export function usePanAccountStatus(accountID: string) {
  return useQuery({
    queryKey: panKeys.accountStatus(accountID),
    queryFn: ({ signal }) =>
      apiGet<PanAccountStatus>(
        `/api/pan/accounts/${encodeURIComponent(accountID)}`,
        undefined,
        signal
      ),
    enabled: accountID !== '',
    // The profile comes from a remote provider call and rarely changes.
    staleTime: 6 * 60 * 60 * 1000
  })
}

export function usePanAccountFiles(accountID: string, directoryID: string, page: number) {
  return useQuery({
    queryKey: panKeys.accountFiles(accountID, directoryID, page),
    placeholderData: keepPreviousData,
    queryFn: ({ signal }) =>
      apiGet<PanFilePage>(
        `/api/pan/accounts/${encodeURIComponent(accountID)}/files`,
        {
          directory_id: directoryID,
          page
        },
        signal
      )
  })
}

export function useSetPanAccountMounts(accountID: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (ids: string[]) =>
      apiPut<PanDirectory[]>(`/api/pan/accounts/${encodeURIComponent(accountID)}/mounts`, { ids }),
    onSuccess: async directories => {
      const statusKey = panKeys.accountStatus(accountID)
      await Promise.all([
        queryClient.cancelQueries({ queryKey: statusKey, exact: true }),
        queryClient.cancelQueries({ queryKey: panKeys.accounts, exact: true })
      ])
      queryClient.setQueryData<PanAccountStatus>(statusKey, current =>
        current ? { ...current, directories } : current
      )
      queryClient.setQueryData<PanAccountStatus[]>(panKeys.accounts, accounts =>
        accounts?.map(status =>
          status.account_id === accountID ? { ...status, directories } : status
        )
      )
      return invalidatePanSource(queryClient)
    }
  })
}

export function useDisconnectPanAccount(accountID: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => apiDelete<void>(`/api/pan/accounts/${encodeURIComponent(accountID)}`),
    meta: { errorTitle: '网盘退出登录失败' },
    onSuccess: () => {
      // accountStatus is a prefix that also removes this account's cached files.
      queryClient.removeQueries({ queryKey: panKeys.accountStatus(accountID) })
      return Promise.all([invalidatePanSource(queryClient), refreshPanAccounts(queryClient)])
    }
  })
}
