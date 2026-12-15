import {
  isMainCategory,
  isZone,
  type BrowseMoviesParams,
  type MainCategory,
  type Zone
} from '@/api/discover'
import { parseSearchPage, parseSearchText } from '@/lib/search-schema'

export type DiscoverView = 'released' | 'upcoming' | 'category'
export type CategoryFilters = {
  zone: Zone
  categoryID: string
  tagID: string
  main: MainCategory | ''
}
export type DiscoverSearch = Partial<CategoryFilters> & {
  view?: DiscoverView
  releasedPage?: number
  upcomingPage?: number
  categoryPage?: number
}

export function validateMainSearch(search: Record<string, unknown>): { main?: MainCategory } {
  const main = search.main
  return isMainCategory(main) ? { main } : {}
}

export function validateDiscoverSearch(search: Record<string, unknown>): DiscoverSearch {
  const { view, zone, categoryID, tagID } = search
  // The router parses bare numeric query values (for example a year) as numbers.
  const tag = typeof tagID === 'number' && Number.isSafeInteger(tagID) ? String(tagID) : tagID
  return {
    view: view === 'upcoming' || view === 'category' ? view : undefined,
    releasedPage: parseSearchPage(search.releasedPage),
    upcomingPage: parseSearchPage(search.upcomingPage),
    categoryPage: parseSearchPage(search.categoryPage),
    zone: isZone(zone) && zone !== 'censored' ? zone : undefined,
    categoryID: parseSearchText(categoryID),
    tagID: parseSearchText(tag),
    ...validateMainSearch(search)
  }
}

export function categoryFromSearch(search: DiscoverSearch): CategoryFilters {
  return {
    zone: search.zone ?? 'censored',
    categoryID: search.categoryID ?? '',
    tagID: search.tagID ?? '',
    main: search.main ?? ''
  }
}

export function updateCategorySearch(
  search: DiscoverSearch,
  filters: Partial<CategoryFilters>
): DiscoverSearch {
  return validateDiscoverSearch({ ...search, ...filters, categoryPage: undefined })
}

export function categoryBrowseParams({
  zone,
  categoryID,
  tagID,
  main
}: CategoryFilters): BrowseMoviesParams {
  return {
    zone,
    ...(main ? { main: [main] } : {}),
    ...(tagID ? (categoryID === 'year' ? { year: tagID } : { tagIds: [tagID] }) : {})
  }
}

export function viewBrowseParams(
  view: DiscoverView,
  page: number
): BrowseMoviesParams & { page: number } {
  return view === 'released'
    ? { page, order: 'desc', main: ['m'], sort: 'update' }
    : { page, order: 'desc', sort: 'release' }
}
