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
