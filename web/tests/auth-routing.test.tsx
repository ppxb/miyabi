import assert from 'node:assert/strict'
import { QueryClient } from '@tanstack/react-query'
import { createMemoryHistory, createRouter } from '@tanstack/react-router'
import { test, vi } from 'vitest'

import { authKeys, type AccessGateConfig } from '@/api/auth'
import { safeRedirectTarget } from '@/lib/redirect'
import { routeTree } from '@/routeTree.gen'

const locked: AccessGateConfig = { enabled: true, authenticated: false }
const granted: AccessGateConfig = { enabled: true, authenticated: true }

function authFetch(config: AccessGateConfig) {
  return vi.fn<typeof globalThis.fetch>(async input => {
    const raw =
      typeof input === 'string' ? input : input instanceof URL ? input.pathname : input.url
    const path = raw.startsWith('http') ? new URL(raw).pathname + new URL(raw).search : raw
    if (path === '/api/auth/config') return Response.json(config)
    return Response.json({})
  })
}

function routerFor(queryClient: QueryClient) {
  vi.stubGlobal('window', {
    origin: 'http://localhost',
    location: { origin: 'http://localhost' }
  })
  return createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: ['/'] }),
    context: { queryClient },
    isServer: false
  })
}

test('safeRedirectTarget keeps only internal non-login paths', () => {
  assert.equal(safeRedirectTarget('/movies?page=2#top'), '/movies?page=2#top')
  for (const invalid of [
    '//evil.example',
    '/.//evil.example',
    '/a/..//evil.example',
    '/%2e//evil.example',
    'https://evil.example',
    '/\\evil.example',
    '/login',
    '/login/',
    '/a/../login/',
    '/login?redirect=/movies',
    'javascript:alert(1)',
    ['/movies'],
    2,
    undefined
  ]) {
    assert.equal(safeRedirectTarget(invalid), undefined)
  }
})

test('locked navigation checks config before loaders and redirects to login', async () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const fetch = authFetch(locked)
  vi.stubGlobal('fetch', fetch)
  const router = routerFor(queryClient)

  await router.navigate({ to: '/history', search: { page: 2 } })

  assert.equal(router.state.location.pathname, '/login')
  assert.equal(router.state.location.search.redirect, '/history?page=2')
  assert.deepEqual(
    fetch.mock.calls.map(([input]) => String(input)),
    ['/api/auth/config']
  )
  assert.deepEqual(queryClient.getQueryData(authKeys.config), locked)
})

test('an authenticated visit to login returns to a safe internal target', async () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const fetch = authFetch(granted)
  vi.stubGlobal('fetch', fetch)
  const router = routerFor(queryClient)

  await router.navigate({ to: '/login', search: { redirect: '/movies?page=2' } })

  assert.equal(router.state.location.pathname, '/movies')
  assert.equal(router.state.location.searchStr, '?page=2')
})

test('an external login redirect falls back to home', async () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const fetch = authFetch(granted)
  vi.stubGlobal('fetch', fetch)
  const router = routerFor(queryClient)

  await router.navigate({ to: '/login', search: { redirect: '//evil.example' } })

  assert.equal(router.state.location.pathname, '/')
})
