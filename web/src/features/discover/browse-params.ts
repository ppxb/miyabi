import type { BrowseMoviesParams } from '@/api/discover'
import type { DiscoverView } from './search'

export function viewBrowseParams(
  view: DiscoverView,
  page: number
): BrowseMoviesParams & { page: number } {
  return {
    page,
    order: 'desc',
    ...(view === 'released' ? { main: ['m'], sort: 'update' } : { sort: 'release' })
  }
}
