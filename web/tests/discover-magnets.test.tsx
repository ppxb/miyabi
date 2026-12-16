import { useQuery, type QueryClient } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'

import { useDiscoverMagnets } from '@/api/discover'
import { discoverKeys } from '@/api/keys'

const cache = vi.hoisted(() => ({
  queries: [] as Array<{ queryKey: readonly unknown[]; state: { data: unknown } }>
}))

vi.mock('@tanstack/react-query', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useQuery: vi.fn(() => ({})),
  useQueryClient: vi.fn(
    () =>
      ({
        getQueryCache: () => ({ findAll: () => cache.queries })
      }) as unknown as QueryClient
  )
}))

function Probe({ javdbID }: { javdbID?: string }) {
  useDiscoverMagnets('movie-one', 'ABC-123', javdbID)
  return null
}

function magnetQueryKey(javdbID?: string) {
  renderToStaticMarkup(<Probe javdbID={javdbID} />)
  const options = vi.mocked(useQuery).mock.calls.at(-1)![0] as { queryKey: readonly unknown[] }
  return options.queryKey
}

beforeEach(() => {
  cache.queries.length = 0
  vi.clearAllMocks()
})

test('the magnet query key stays stable when the detail cache resolves the JavDB id', () => {
  expect(magnetQueryKey()).toEqual(discoverKeys.magnets('movie-one', 'ABC-123'))

  cache.queries.push({
    queryKey: discoverKeys.movie('movie-one', 'JAVDB-1'),
    state: {
      data: {
        id: 'movie-one',
        code: 'ABC-123',
        sources: [{ provider: 'javdb', id: 'JAVDB-1' }]
      }
    }
  })

  expect(magnetQueryKey()).toEqual(discoverKeys.magnets('movie-one', 'ABC-123'))
})

test('a confirmed JavDB id has a separate result from a code-only magnet lookup', () => {
  expect(magnetQueryKey('found')).not.toEqual(magnetQueryKey())
  expect(magnetQueryKey('found')).not.toEqual(magnetQueryKey('other'))
})

test('magnet queries use their own namespace instead of the movie detail prefix', () => {
  expect(discoverKeys.magnets('movie-one', 'ABC-123', 'JAVDB-1')).toEqual([
    'discover',
    'magnets',
    'movie-one',
    'ABC-123',
    'JAVDB-1'
  ])
})
