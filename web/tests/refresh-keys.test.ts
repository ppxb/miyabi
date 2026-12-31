import assert from 'node:assert/strict'
import { test, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import * as api from '@/api/client'
import { browseLibraryMoviesOptions, libraryKeys, recentMoviesOptions } from '@/api/library'
import { taskKeys, taskRefreshKeys } from '@/api/tasks'

test('recent movies reuse the prefetched browse page with the shelf limit', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: 30_000 } } })
  const page = { movies: [], total: 0, page: 1, limit: 12 }
  const get = vi.spyOn(api, 'apiGet').mockResolvedValue(page)
  try {
    await client.prefetchQuery(recentMoviesOptions())
    assert.deepEqual(await client.fetchQuery(recentMoviesOptions()), page)
    assert.equal(get.mock.calls.length, 1)
    const [path, query] = get.mock.calls[0]!
    assert.equal(path, '/api/library/browse')
    assert.equal(query?.sort, 'recent')
    assert.equal(query?.page, 1)
    assert.equal(query?.limit, 12)
  } finally {
    get.mockRestore()
  }
})

test('favorite browse requests the favorite filter', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: 30_000 } } })
  const get = vi
    .spyOn(api, 'apiGet')
    .mockResolvedValue({ movies: [], total: 0, page: 1, limit: 20 })
  try {
    await client.fetchQuery(browseLibraryMoviesOptions({ favorite: true, sort: 'recent', page: 1 }))
    const [path, query] = get.mock.calls[0]!
    assert.equal(path, '/api/library/browse')
    assert.equal(query?.favorite, 'true')
    assert.equal(query?.sort, 'recent')
  } finally {
    get.mockRestore()
  }
})

test('card refresh keys match library card lists only', () => {
  const client = new QueryClient()
  const recent = recentMoviesOptions().queryKey
  assert.deepEqual(recent, libraryKeys.browse({ sort: 'recent', page: 1, limit: 12 }))
  client.setQueryData(recent, { movies: [], total: 0, page: 1, limit: 12 })
  client.setQueryData(libraryKeys.browse({ page: 1 }), {})
  client.setQueryData(libraryKeys.topRated(), {})
  client.setQueryData(libraryKeys.detail(7), {})
  client.setQueryData(libraryKeys.filterOptions, {})
  client.setQueryData(['library', 'pending'], {})

  const matched = libraryKeys.cards.flatMap(queryKey =>
    client
      .getQueryCache()
      .findAll({ queryKey })
      .map(query => query.queryKey[1])
  )
  assert.deepEqual(matched.sort(), ['browse', 'browse', 'top-rated'])
})

test('task refresh only runs while the SSE stream is unavailable', () => {
  assert.deepEqual(taskRefreshKeys(true), [])
  assert.deepEqual(taskRefreshKeys(false), [taskKeys.all])
})
