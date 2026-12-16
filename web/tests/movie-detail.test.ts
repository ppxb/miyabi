import assert from 'node:assert/strict'
import { test } from 'vitest'
import { QueryClient } from '@tanstack/react-query'

import { discoverKeys, findCachedJavdbID, findCachedMovieCard } from '@/api/movie-detail-cache'
import type { DiscoverMagnet, DiscoverMovie, DiscoverMovieDetail } from '@/api/discover'

function movie(id: string, title = `Title ${id}`): DiscoverMovieDetail {
  return {
    id,
    code: `ABP-${id}`,
    title,
    origin_title: title,
    release_date: '',
    duration: 0,
    rating: 0,
    thumbnail: '',
    cover: `https://media.example/${id}.jpg`,
    preview_images: [],
    preview_video: '',
    magnets_count: 0,
    has_subtitle: false,
    has_preview: false,
    actors: [],
    tags: [],
    release_status: 'unknown',
    zone: 'censored',
    actor_movies: [],
    related_movies: []
  }
}

function clientFixture() {
  return new QueryClient({ defaultOptions: { queries: { gcTime: Infinity } } })
}

test('card lookup follows list replacement and removal without retaining orphaned entries', () => {
  const client = clientFixture()
  const older = movie('one', 'Older list result')
  const newer = movie('one', 'Newer list result')
  client.setQueryData(discoverKeys.movies({ page: 1 }), [older], { updatedAt: 100 })
  client.setQueryData(discoverKeys.movies({ page: 2 }), [newer], { updatedAt: 200 })
  assert.equal(findCachedMovieCard(client, 'one'), newer)
  client.setQueryData(discoverKeys.movies({ page: 2 }), [movie('two')])
  assert.equal(findCachedMovieCard(client, 'one'), older)
  client.removeQueries({ queryKey: discoverKeys.movies({ page: 1 }) })
  assert.equal(findCachedMovieCard(client, 'one'), undefined)
})

test('invalidated card data stays displayable', async () => {
  const client = clientFixture()
  const card = movie('one')
  client.setQueryData(discoverKeys.movies({ page: 1 }), [card])
  await client.invalidateQueries({ queryKey: discoverKeys.movies({ page: 1 }) })
  assert.equal(findCachedMovieCard(client, 'one'), card)
})

test('full detail cache counts as a card source', () => {
  const client = clientFixture()
  const detail = movie('one')
  client.setQueryData(discoverKeys.movie('one'), detail)
  assert.deepEqual(findCachedMovieCard(client, 'one'), detail)
})

test('JavDB id comes from any cached catalogue card, not only the newest', () => {
  const client = clientFixture()
  const card = { ...movie('one'), sources: [{ provider: 'javdb', id: 'ZY5eq' }] }
  client.setQueryData(discoverKeys.movies({ page: 1 }), [card], { updatedAt: 100 })
  // The newer detail response resolves without JavDB and carries no id.
  client.setQueryData(discoverKeys.movie('one'), movie('one'), { updatedAt: 200 })
  assert.equal(findCachedJavdbID(client, 'one'), 'ZY5eq')
  assert.equal(findCachedJavdbID(client, 'two'), undefined)
})

test('magnet cache entries are not treated as movie cards', () => {
  const client = clientFixture()
  const magnet: DiscoverMagnet = {
    hash: 'abc',
    name: 'ABP-1',
    size: 0,
    has_subtitle: false,
    hd: false,
    files_count: 1,
    created_at: '',
    uri: 'magnet:?xt=urn:btih:abc'
  }
  client.setQueryData(discoverKeys.magnets('one', 'ABP-1'), [magnet])
  assert.equal(findCachedMovieCard(client, 'one'), undefined)
  assert.equal(findCachedJavdbID(client, 'one'), undefined)
})

test('non-object detail cache entries are ignored as cards', () => {
  const client = clientFixture()
  client.setQueryData(discoverKeys.movie('one'), [] as unknown as DiscoverMovieDetail)
  assert.equal(findCachedMovieCard(client, 'one'), undefined)
  assert.equal(findCachedJavdbID(client, 'one'), undefined)
})

test('malformed list cache entries are ignored as cards', () => {
  const client = clientFixture()
  client.setQueryData(discoverKeys.movies({ page: 1 }), {} as unknown as DiscoverMovie[])
  client.setQueryData(discoverKeys.search({ q: 'one' }), { movies: null } as unknown as {
    movies: DiscoverMovie[]
  })
  client.setQueryData(discoverKeys.movies({ page: 2 }), [null] as unknown as DiscoverMovie[])
  assert.equal(findCachedMovieCard(client, 'one'), undefined)
  assert.equal(findCachedJavdbID(client, 'one'), undefined)
})
