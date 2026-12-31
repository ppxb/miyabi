import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient
} from '@tanstack/react-query'

import { actorKeys } from '@/api/actors'
import { apiDelete, apiGet } from '@/api/client'
import { historyKeys } from '@/api/keys'
import { libraryKeys, type LibraryEntity } from '@/api/library'
import { refreshQueries } from '@/api/query-refresh'

export const HISTORY_PAGE_SIZE = 20

export type WatchHistoryItem = {
  movie_id: number
  code: string
  title: string
  cover?: string
  poster?: string
  rating?: number
  actors?: LibraryEntity[]
  source?: string
  file_sources?: string[]
  has_subtitle?: boolean
  favorite?: boolean
  watched_at: string
  position: number
  duration: number
}

export type WatchHistoryPage = {
  items: WatchHistoryItem[]
  total: number
  page: number
  limit: number
}

export { historyKeys }

// History and subtitle writes change badges on history entries, library cards,
// and the library cards embedded in actor profiles.
export function refreshCardBadges(client: QueryClient) {
  return refreshQueries(client, historyKeys.all, actorKeys.details, ...libraryKeys.cards)
}

export function historyPageOptions(page: number) {
  return queryOptions({
    queryKey: historyKeys.page(page),
    queryFn: ({ signal }) => apiGet<WatchHistoryPage>('/api/history', { page }, signal),
    placeholderData: keepPreviousData
  })
}

export function useHistory(page: number) {
  return useQuery(historyPageOptions(page))
}

export function useDeleteHistory() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (movieID: number) => apiDelete<{ removed: number }>(`/api/history/${movieID}`),
    meta: { errorTitle: '删除观看记录失败' },
    onSuccess: () => refreshCardBadges(queryClient)
  })
}

export function useClearHistory() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => apiDelete<{ removed: number }>('/api/history'),
    meta: { errorTitle: '清空观看历史失败' },
    onSuccess: () => refreshCardBadges(queryClient)
  })
}
