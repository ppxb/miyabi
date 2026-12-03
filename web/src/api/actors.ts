import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient
} from '@tanstack/react-query'

import { apiGet, apiPost } from '@/api/client'
import { actorKeys, subscriptionKeys } from '@/api/keys'
import type { LibraryPage } from '@/api/library'

export type ActorSource = {
  provider: string
  source_id: string
  name: string
  avatar?: string
}

export type ActorSummary = {
  key: string
  name: string
  avatar?: string
  movie_count: number
  sources: ActorSource[]
}

export type ActorPage = {
  actors: ActorSummary[]
  total: number
  page: number
  has_more: boolean
}

export const ACTOR_PAGE_SIZE = 40

export type ActorFollowFilter = 'followed' | 'unfollowed'

export type ActorDetail = ActorSummary & {
  aliases: string[]
  names: string[]
  image_count: number
  films: LibraryPage
  summary?: string
  birthday?: string
  height?: number
  cup_size?: string
  measurements?: string
  blood_type?: string
  nationality?: string
  hobby?: string
  skill?: string
  debut_date?: string
  source_url?: string
  enriching?: boolean
  source_links?: { provider: string; url: string }[]
}

export { actorKeys }

// Rebuilds canonical profiles from the stored actor rows; it never re-scrapes
// movies. The returned count is the number of profiles after the rebuild.
export function useRebuildActorIdentities() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => apiPost<{ profiles: number }>('/api/actors/rebuild'),
    meta: { errorTitle: '重建演员数据失败' },
    // The rebuild clears actor follows too, so refresh both views even when the
    // request half-fails and the user retries.
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: actorKeys.all }),
        queryClient.invalidateQueries({ queryKey: subscriptionKeys.all })
      ])
  })
}

export function actorCatalogOptions(params: {
  q?: string
  follow?: ActorFollowFilter
  page: number
}) {
  return queryOptions({
    queryKey: actorKeys.catalog(params.q ?? '', params.follow ?? '', params.page),
    placeholderData: keepPreviousData,
    queryFn: ({ signal }) =>
      apiGet<ActorPage>(
        '/api/actors',
        {
          q: params.q,
          follow: params.follow,
          page: params.page,
          limit: ACTOR_PAGE_SIZE
        },
        signal
      )
  })
}

export function useActorCatalog(params: { q?: string; follow?: ActorFollowFilter; page: number }) {
  return useQuery(actorCatalogOptions(params))
}

export function actorDetailOptions(key: string) {
  return queryOptions({
    queryKey: actorKeys.detail(key),
    queryFn: ({ signal }) => apiGet<ActorDetail>(`/api/actors/${key}`, undefined, signal),
    // A background worker enriches the profile; poll until it finishes (the
    // backend then stops setting enriching).
    refetchInterval: query => (query.state.data?.enriching ? 10000 : false)
  })
}

export function useActorDetail(key: string) {
  return useQuery(actorDetailOptions(key))
}
