import { parsePositiveInteger, parseSearchPage } from '@/lib/search-schema'

export type SubscriptionsSearch = {
  actorID?: number
  page?: number
}

export function validateSubscriptionsSearch(search: Record<string, unknown>): SubscriptionsSearch {
  return { actorID: parsePositiveInteger(search.actorID), page: parseSearchPage(search.page) }
}
