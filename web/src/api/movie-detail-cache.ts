import type { QueryClient } from '@tanstack/react-query'

import type { DiscoverMovie, DiscoverMovieDetail, DiscoverMoviePage } from './discover'
import { discoverKeys } from './keys'

export { discoverKeys }

function containsMovieCards(key: readonly unknown[], id: string) {
  return (
    key[0] === 'discover' &&
    (key[1] === 'movies' ||
      key[1] === 'search' ||
      (key[1] === 'movie' && key.length >= 3 && key[2] === id))
  )
}

function cachedCard(key: readonly unknown[], data: unknown, id: string) {
  if (key[1] === 'movie') return data as DiscoverMovieDetail | undefined
  if (Array.isArray(data)) return (data as DiscoverMovie[]).find(item => item.id === id)
  return (data as DiscoverMoviePage | undefined)?.movies.find(item => item.id === id)
}

// Detail responses resolve without JavDB, so the newest card may lack the id
// an older catalogue card carries; check every cached card.
export function findCachedJavdbID(client: QueryClient, id: string) {
  for (const query of client.getQueryCache().findAll({ queryKey: discoverKeys.all })) {
    if (!containsMovieCards(query.queryKey, id)) continue
    const source = cachedCard(query.queryKey, query.state.data, id)?.sources?.find(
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
    if (!containsMovieCards(query.queryKey, id)) continue
    const { data, dataUpdatedAt } = query.state
    const card = cachedCard(query.queryKey, data, id)
    if (card && (!newest || dataUpdatedAt >= newest.updatedAt)) {
      newest = { card, updatedAt: dataUpdatedAt }
    }
  }
  return newest?.card
}
