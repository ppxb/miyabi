import { parseSearchPage } from '@/lib/search-schema'

export type DiscoverView = 'released' | 'upcoming'
export type DiscoverSearch = {
  view?: DiscoverView
  releasedPage?: number
  upcomingPage?: number
}

export function validateDiscoverSearch(search: Record<string, unknown>): DiscoverSearch {
  const { view } = search
  // "category" is a retired view; keep old bookmarks working by falling back
  // to the released tab.
  if (view !== undefined && view !== 'released' && view !== 'upcoming' && view !== 'category') {
    throw new Error('浏览类型无效')
  }
  return {
    view: view === 'upcoming' ? view : undefined,
    releasedPage: parseSearchPage(search.releasedPage),
    upcomingPage: parseSearchPage(search.upcomingPage)
  }
}
