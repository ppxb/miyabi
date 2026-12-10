import { parseSearchPage } from '@/lib/search-schema'

export type JavDBSearch = {
  q?: string
  page?: number
}

export function validateJavDBSearch(search: Record<string, unknown>): JavDBSearch {
  // The router parses bare numeric query values (for example ?q=2024) as
  // numbers, so only strings are accepted as a keyword.
  const q = typeof search.q === 'string' && search.q.trim() !== '' ? search.q.trim() : undefined
  return {
    q,
    page: parseSearchPage(search.page)
  }
}
