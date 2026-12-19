import type { ActorFollowFilter } from '@/api/actors'
import { parseSearchPage, parseSearchText } from '@/lib/search-schema'

export type ActorsSearch = { q?: string; follow?: ActorFollowFilter; page?: number }

export function validateActorsSearch(search: Record<string, unknown>): ActorsSearch {
  const follow = search.follow
  return {
    q: parseSearchText(search.q),
    follow: follow === 'followed' || follow === 'unfollowed' ? follow : undefined,
    page: parseSearchPage(search.page)
  }
}

export type ActorDetailSearch = { works_page?: number }

export function validateActorDetailSearch(search: Record<string, unknown>): ActorDetailSearch {
  const worksPage = parseSearchPage(search.works_page)
  return worksPage ? { works_page: worksPage } : {}
}
