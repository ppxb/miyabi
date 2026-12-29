import type { ActorFollowFilter, ActorSort, ActorWorksFilter } from '@/api/actors'
import { parseSearchPage, parseSearchText } from '@/lib/search-schema'

export type ActorsSearch = {
  q?: string
  follow?: ActorFollowFilter
  sort?: Exclude<ActorSort, 'name'>
  page?: number
}

export function validateActorsSearch(search: Record<string, unknown>): ActorsSearch {
  const follow = search.follow
  return {
    q: parseSearchText(search.q),
    follow: follow === 'followed' || follow === 'unfollowed' ? follow : undefined,
    sort: search.sort === 'movie_count' ? search.sort : undefined,
    page: parseSearchPage(search.page)
  }
}

export type ActorDetailSearch = {
  works_page?: number
  works_filter?: Exclude<ActorWorksFilter, 'all'>
}

export function parseActorWorksFilter(value: unknown): ActorWorksFilter {
  return value === 'in_library' || value === 'not_in_library' ? value : 'all'
}

export function validateActorDetailSearch(search: Record<string, unknown>): ActorDetailSearch {
  const worksPage = parseSearchPage(search.works_page)
  const worksFilter = parseActorWorksFilter(search.works_filter)
  return {
    ...(worksPage ? { works_page: worksPage } : {}),
    ...(worksFilter !== 'all' ? { works_filter: worksFilter } : {})
  }
}
