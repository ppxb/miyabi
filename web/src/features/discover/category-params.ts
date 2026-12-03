import type { BrowseMoviesParams } from '@/api/discover'
import { DISCOVER_PAGE_SIZE } from './constants'
import type { CategoryFilters, DiscoverView } from './search'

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

export function categoryMovieParams(
  page: number,
  category: CategoryFilters,
  selectedCategoryID?: string
): BrowseMoviesParams & { page: number } {
  return {
    page,
    limit: DISCOVER_PAGE_SIZE,
    sort: 'release',
    order: 'desc',
    ...categoryBrowseParams({
      ...category,
      // Fall back to the requested id before taxonomy loads, so a year filter
      // is not briefly sent as a tag id.
      categoryID: selectedCategoryID ?? category.categoryID
    })
  }
}

export function viewBrowseParams(
  view: Exclude<DiscoverView, 'category'>,
  page: number
): BrowseMoviesParams & { page: number } {
  return {
    page,
    limit: DISCOVER_PAGE_SIZE,
    order: 'desc',
    ...(view === 'released' ? { main: ['m'], sort: 'update' } : { sort: 'release' })
  }
}
