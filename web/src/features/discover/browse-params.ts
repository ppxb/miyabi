import type { BrowseMoviesParams } from '@/api/discover'
import { DISCOVER_PAGE_SIZE } from './constants'
import type { DiscoverView } from './search'

export function viewBrowseParams(
  view: DiscoverView,
  page: number
): BrowseMoviesParams & { page: number } {
  return {
    page,
    limit: DISCOVER_PAGE_SIZE,
    order: 'desc',
    ...(view === 'released' ? { main: ['m'], sort: 'update' } : { sort: 'release' })
  }
}
