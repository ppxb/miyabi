import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient
} from '@tanstack/react-query'

import { apiGet, apiPost } from '@/api/client'
import { actorKeys, subscriptionKeys } from '@/api/keys'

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
  limit: number
}

export const ACTOR_PAGE_SIZE = 40
export const ACTOR_WORKS_PAGE_SIZE = 8

export type ActorFollowFilter = 'followed' | 'unfollowed'
export type ActorSort = 'name' | 'movie_count'
export type ActorWorksFilter = 'all' | 'in_library' | 'not_in_library'

export type ActorWork = {
  code: string
  title: string
  cover?: string
  release_date?: string
  source_url?: string
  in_library?: boolean
  library_id?: number
  favorite?: boolean
}

export type ActorWorksPage = {
  works: ActorWork[]
  total: number
  in_library_total?: number
  not_in_library_total?: number
  page: number
  limit: number
  provider?: string
  syncing?: boolean
}

export type ActorDetail = ActorSummary & {
  aliases: string[]
  names: string[]
  image_count: number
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
  enriched?: boolean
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
  sort?: ActorSort
  page: number
}) {
  return queryOptions({
    queryKey: actorKeys.catalog(
      params.q ?? '',
      params.follow ?? '',
      params.page,
      params.sort === 'movie_count' ? params.sort : ''
    ),
    placeholderData: keepPreviousData,
    queryFn: ({ signal }) =>
      apiGet<ActorPage>(
        '/api/actors',
        {
          q: params.q,
          follow: params.follow,
          sort: params.sort === 'movie_count' ? params.sort : undefined,
          page: params.page
        },
        signal
      )
  })
}

export function useActorCatalog(params: {
  q?: string
  follow?: ActorFollowFilter
  sort?: ActorSort
  page: number
}) {
  return useQuery(actorCatalogOptions(params))
}

export function actorDetailOptions(key: string) {
  return queryOptions({
    queryKey: actorKeys.detail(key),
    // Keep the previous data for the same actor; never show another actor's data.
    placeholderData: (previousData: ActorDetail | undefined, previousQuery) =>
      previousQuery?.queryKey[2] === key ? previousData : undefined,
    queryFn: ({ signal }) => apiGet<ActorDetail>(`/api/actors/${key}`, undefined, signal),
    // A background worker enriches the profile; poll until it finishes (the
    // backend then stops setting enriching).
    refetchInterval: query => (query.state.data?.enriching ? 10000 : false)
  })
}

export function useActorDetail(key: string) {
  return useQuery(actorDetailOptions(key))
}

export function actorWorksOptions(key: string, page = 1, filter: ActorWorksFilter = 'all') {
  return queryOptions({
    queryKey: actorKeys.works(key, page, filter),
    // Keep the previous page for the same actor and filter; never show another
    // actor's works or a previous filter's total with the new filter.
    placeholderData: (previousData: ActorWorksPage | undefined, previousQuery) =>
      previousQuery?.queryKey[2] === key && previousQuery?.queryKey[4] === filter
        ? previousData
        : undefined,
    queryFn: ({ signal }) =>
      apiGet<ActorWorksPage>(
        `/api/actors/${key}/works`,
        { page, limit: ACTOR_WORKS_PAGE_SIZE, ...(filter === 'all' ? {} : { filter }) },
        signal
      ),
    // A full filmography sync runs in the background; poll until it settles.
    refetchInterval: query => (query.state.data?.syncing ? 4000 : false)
  })
}

export function useActorWorks(key: string, page = 1, filter: ActorWorksFilter = 'all') {
  return useQuery(actorWorksOptions(key, page, filter))
}
