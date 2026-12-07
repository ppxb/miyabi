import type { BrowseMoviesParams } from '@/api/discover'
import type { DiscoverView } from './search'

export function viewBrowseParams(
  view: DiscoverView,
  page: number
): BrowseMoviesParams & { page: number } {
  if (view === 'category') {
    return { page, order: 'desc', sort: 'release' }
  }
  return {
    page,
    order: 'desc',
    ...(view === 'released' ? { main: ['m'], sort: 'update' } : { sort: 'release' })
  }
}
