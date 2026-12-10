import { keepPreviousData, queryOptions, useQuery, useQueryClient } from '@tanstack/react-query'

import { apiGet } from './client'
import { discoverKeys, findCachedJavdbID, findCachedMovieCard } from './movie-detail-cache'

export type ReleaseStatus = 'unknown' | 'released' | 'upcoming'

export const ZONES = ['censored', 'uncensored', 'fc2', 'western', 'anime'] as const
export type Zone = (typeof ZONES)[number]

export const MAIN_CATEGORIES = ['p', 'z', 'k', 'm', 'c', 's', 'i', 'v'] as const
export type MainCategory = (typeof MAIN_CATEGORIES)[number]

export function isZone(value: unknown): value is Zone {
  return typeof value === 'string' && (ZONES as readonly string[]).includes(value)
}

export function isMainCategory(value: unknown): value is MainCategory {
  return typeof value === 'string' && (MAIN_CATEGORIES as readonly string[]).includes(value)
}

export type EntityType = 'actor' | 'series' | 'maker' | 'director'

export type MovieReference = {
  id: string
  code: string
  thumbnail: string
  cover?: string
  title?: string
  release_date?: string
  rating?: number
}

export type PreviewImage = {
  thumbnail: string
  original: string
}

export type Actor = {
  provider?: string
  id: string
  name: string
  gender: string
  avatar: string
}

export type Tag = {
  provider?: string
  id: string
  name: string
  category_id: string
}

export type NamedEntity = {
  provider?: string
  id: string
  name: string
}

export type DiscoverMovie = {
  readonly rating_source?: string
  readonly rating_max?: number
  id: string
  code: string
  title: string
  origin_title: string
  plot?: string
  release_date: string
  duration: number
  rating: number
  thumbnail: string
  cover: string
  preview_images: PreviewImage[]
  preview_video: string
  magnets_count: number
  has_subtitle: boolean
  has_uncensored?: boolean
  has_cracked?: boolean
  has_preview: boolean
  actors: Actor[]
  tags: Tag[]
  series?: NamedEntity
  maker?: NamedEntity
  director?: NamedEntity
  release_status: ReleaseStatus
  // Provider ids; JavDB catalogue cards carry their JavDB id here.
  sources?: Array<{ provider: string; id: string }>
}

export type DiscoverMovieDetail = DiscoverMovie & {
  zone: Zone | 'unknown'
  actor_movies: MovieReference[]
  related_movies: MovieReference[]
}

export type DiscoverMoviePage = {
  movies: DiscoverMovie[]
  has_more: boolean
}

export type DiscoverMagnet = {
  hash: string
  name: string
  size: number
  has_subtitle: boolean
  hd: boolean
  files_count: number
  created_at: string
  uri: string
  sources?: string[]
  tags?: string[]
  inferred?: boolean
}

export type TagCategory = {
  id: string
  name: string
  tags: NamedEntity[]
}

export type BrowseMoviesParams = {
  zone?: Zone
  entityType?: EntityType
  entityID?: string
  main?: MainCategory[]
  tagIds?: string[]
  year?: string
  month?: string
  sort?: string
  order?: 'asc' | 'desc'
  page?: number
  limit?: number
}

export function discoverMoviesOptions(params: BrowseMoviesParams) {
  return queryOptions({
    queryKey: discoverKeys.movies(params),
    placeholderData: keepPreviousData,
    // Matches the server's one-minute list cache: revisiting a page or tab
    // reuses the response instead of asking again.
    staleTime: 60_000,
    queryFn: ({ signal }) =>
      apiGet<DiscoverMoviePage>(
        '/api/discover/movies',
        {
          zone: params.zone,
          entity_type: params.entityType,
          entity_id: params.entityID,
          main: params.main,
          tag_id: params.tagIds,
          year: params.year,
          month: params.month,
          sort: params.sort,
          order: params.order,
          page: params.page,
          limit: params.limit
        },
        signal
      )
  })
}

export function useDiscoverMovies(params: BrowseMoviesParams) {
  return useQuery(discoverMoviesOptions(params))
}

export type JavDBSearchParams = {
  q: string
  page: number
  limit?: number
}

export function useJavDBSearch(params: JavDBSearchParams) {
  return useQuery({
    queryKey: discoverKeys.search(params),
    queryFn: ({ signal }) =>
      apiGet<DiscoverMoviePage>(
        '/api/discover/search',
        { q: params.q, page: params.page, limit: params.limit },
        signal
      ),
    enabled: params.q.length > 0,
    // Keep the previous page while paging, but never show another keyword's
    // empty result as placeholder data.
    placeholderData: (previousData, previousQuery) => {
      const previous = previousQuery?.queryKey[2] as JavDBSearchParams | undefined
      return previous?.q === params.q ? previousData : undefined
    },
    staleTime: 60_000
  })
}

export function useDiscoverTags(zone: Zone) {
  return useQuery({
    queryKey: discoverKeys.tags(zone),
    queryFn: ({ signal }) => apiGet<TagCategory[]>('/api/discover/tags', { zone }, signal),
    staleTime: 24 * 60 * 60_000
  })
}

export function useDiscoverMovie(id: string, code?: string, javdbId?: string) {
  const queryClient = useQueryClient()
  const query = useQuery({
    queryKey: discoverKeys.movie(id, javdbId),
    queryFn: ({ signal }) =>
      apiGet<DiscoverMovieDetail>(
        `/api/discover/movies/${encodeURIComponent(id)}`,
        code || javdbId ? { code, javdb_id: javdbId } : undefined,
        signal
      ),
    staleTime: 5 * 60_000,
    gcTime: 30 * 60_000
  })
  // Fall back to the card already rendered in the list only when the
  // enrichment request fails, so the dialog still opens instead of erroring.
  const card = query.isError ? findCachedMovieCard(queryClient, id) : undefined
  const data = query.data ?? (card ? cardToDetail(card) : undefined)
  return { ...query, data }
}

function cardToDetail(movie: DiscoverMovie): DiscoverMovieDetail {
  const partial = movie as Partial<DiscoverMovieDetail>
  return {
    ...movie,
    zone: partial.zone ?? 'unknown',
    actor_movies: partial.actor_movies ?? [],
    related_movies: partial.related_movies ?? []
  }
}

// JavDB magnets join only when the movie's JavDB id is known: from a cached
// catalogue card here, or from the library record on the server. The id is
// resolved late from the detail cache, so keep it out of the key; otherwise
// the detail response starts a second magnet request.
export function useDiscoverMagnets(id: string, code?: string, knownJavdbID?: string) {
  const client = useQueryClient()
  const javdbID = knownJavdbID ?? findCachedJavdbID(client, id)
  return useQuery({
    queryKey: discoverKeys.magnets(id, code),
    queryFn: ({ signal }) =>
      apiGet<DiscoverMagnet[]>(
        `/api/discover/movies/${encodeURIComponent(id)}/magnets`,
        { code, javdb_id: javdbID },
        signal
      ),
    staleTime: 60_000,
    enabled: Boolean(code)
  })
}
