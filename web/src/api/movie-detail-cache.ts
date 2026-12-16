import type { QueryClient } from '@tanstack/react-query'

import type { DiscoverMovie, DiscoverMovieDetail } from './discover'
import { discoverKeys } from './keys'

export { discoverKeys }

type MovieCardSource = 'list' | 'detail'

// Discover keys are namespaced by resource kind; only catalogue lists and
// full detail responses carry movie cards.
function movieCardSource(key: readonly unknown[], id: string): MovieCardSource | undefined {
  if (key[0] !== 'discover') return undefined
  if (key[1] === 'movies' || key[1] === 'search') return 'list'
  if (key[1] === 'movie' && key.length === 4 && key[2] === id) return 'detail'
  return undefined
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function findMovie(cards: unknown, id: string): DiscoverMovie | undefined {
  if (!Array.isArray(cards)) return undefined
  return cards.find(item => isRecord(item) && item.id === id) as DiscoverMovie | undefined
}

function cachedCard(kind: MovieCardSource, data: unknown, id: string) {
  if (kind === 'detail') return isRecord(data) ? (data as DiscoverMovieDetail) : undefined
  if (Array.isArray(data)) return findMovie(data, id)
  return isRecord(data) ? findMovie(data.movies, id) : undefined
}

// Detail responses resolve without JavDB, so the newest card may lack the id
// an older catalogue card carries; check every cached card.
export function findCachedJavdbID(client: QueryClient, id: string) {
  for (const query of client.getQueryCache().findAll({ queryKey: discoverKeys.all })) {
    const kind = movieCardSource(query.queryKey, id)
    if (!kind) continue
    const source = cachedCard(kind, query.state.data, id)?.sources?.find(
      item => item.provider === 'javdb' && item.id
    )
    if (source) return source.id
  }
  return undefined
}

// QueryCache is the only source of card data. Keep list items out of the
// full-detail query, which also contains the upstream recommendation lists.
export function findCachedMovieCard(client: QueryClient, id: string) {
  let newest: { card: DiscoverMovie; updatedAt: number } | undefined
  for (const query of client.getQueryCache().findAll({ queryKey: discoverKeys.all })) {
    const kind = movieCardSource(query.queryKey, id)
    if (!kind) continue
    const { data, dataUpdatedAt } = query.state
    const card = cachedCard(kind, data, id)
    if (card && (!newest || dataUpdatedAt >= newest.updatedAt)) {
      newest = { card, updatedAt: dataUpdatedAt }
    }
  }
  return newest?.card
}
