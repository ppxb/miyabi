import type { BrowseMoviesParams } from '@/api/discover'
import type { DiscoverView } from './search'

export function viewBrowseParams(
  view: DiscoverView,
  page: number
): BrowseMoviesParams & { page: number } {
  return view === 'released'
    ? { page, order: 'desc', main: ['m'], sort: 'update' }
    : { page, order: 'desc', sort: 'release' }
}
