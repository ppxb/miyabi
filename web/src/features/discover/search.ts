import { isMainCategory, isZone, type MainCategory, type Zone } from '@/api/discover'
import { parseSearchPage } from '@/lib/search-schema'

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
  if (main === undefined || main === '') return {}
  if (typeof main !== 'string' || !isMainCategory(main)) {
    throw new Error('通用筛选无效')
  }
  return { main }
}

export function validateDiscoverSearch(search: Record<string, unknown>): DiscoverSearch {
  const { view, zone, categoryID, tagID } = search
  if (view !== undefined && view !== 'released' && view !== 'upcoming' && view !== 'category') {
    throw new Error('浏览类型无效')
  }
  if (zone !== undefined && !isZone(zone)) {
    throw new Error('影片分区无效')
  }
  // The router parses bare numeric query values (for example a year) as numbers.
  const tag = typeof tagID === 'number' && Number.isSafeInteger(tagID) ? String(tagID) : tagID
  if (
    (categoryID !== undefined && typeof categoryID !== 'string') ||
    (tag !== undefined && typeof tag !== 'string')
  ) {
    throw new Error('分类筛选无效')
  }
  return {
    view: view === 'upcoming' || view === 'category' ? view : undefined,
    releasedPage: parseSearchPage(search.releasedPage),
    upcomingPage: parseSearchPage(search.upcomingPage),
    categoryPage: parseSearchPage(search.categoryPage),
    zone: zone && zone !== 'censored' ? (zone as Zone) : undefined,
    categoryID: categoryID || undefined,
    tagID: tag || undefined,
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
