import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import {
  QueryClient,
  QueryClientProvider,
  useMutation,
  type UseMutationOptions
} from '@tanstack/react-query'
import { beforeEach, expect, test, vi } from 'vitest'

import { actorKeys } from '@/api/keys'
import {
  subscriptionKeys,
  useAddSubscription,
  useRemoveSubscription,
  type SubscriptionItem,
  type SubscriptionTarget
} from '@/api/subscriptions'

vi.mock('@tanstack/react-query', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useMutation: vi.fn()
}))

type LooseOptions = {
  onMutate?: (...args: unknown[]) => unknown
  onSuccess?: (...args: unknown[]) => unknown
  onError?: (...args: unknown[]) => unknown
}

type Invalidation = {
  queryKey?: readonly unknown[]
  predicate?: (query: { queryKey: readonly unknown[] }) => boolean
}

function captureOptions(client: QueryClient, useOperation: () => unknown) {
  function Capture() {
    useOperation()
    return null
  }
  renderToStaticMarkup(createElement(QueryClientProvider, { client }, createElement(Capture)))
  return vi.mocked(useMutation).mock.calls.at(-1)![0] as UseMutationOptions<
    unknown,
    Error,
    unknown,
    unknown
  > as LooseOptions
}

function trackInvalidations(client: QueryClient) {
  const calls: Invalidation[] = []
  vi.spyOn(client, 'invalidateQueries').mockImplementation(async filters => {
    calls.push((filters ?? {}) as Invalidation)
  })
  return calls
}

function makeItem(overrides: Partial<SubscriptionItem> = {}): SubscriptionItem {
  return {
    id: 1,
    kind: 'actor',
    target_id: 'actor-1',
    code: '',
    title: 'Actor 1',
    cover: '',
    status: 'active',
    checks: 0,
    created_at: '2026-12-08T00:00:00Z',
    updated_at: '2026-12-08T00:00:00Z',
    ...overrides
  }
}

beforeEach(() => {
  vi.clearAllMocks()
})

test('following updates actor targets and refreshes only actor lists and filtered catalogs', async () => {
  const client = new QueryClient()
  const previous: SubscriptionTarget = {
    id: 1,
    kind: 'actor',
    target_id: 'old-actor',
    status: 'active'
  }
  client.setQueryData(subscriptionKeys.targets('actor'), [previous])
  const calls = trackInvalidations(client)
  const options = captureOptions(client, useAddSubscription)
  const item = makeItem({ id: 2, target_id: 'new-actor', title: 'New Actor', cover: 'avatar' })

  await options.onSuccess?.(item, 'new-actor')

  expect(client.getQueryData(subscriptionKeys.targets('actor'))).toStrictEqual([
    {
      id: 2,
      kind: 'actor',
      target_id: 'new-actor',
      title: 'New Actor',
      cover: 'avatar',
      origin_id: undefined,
      status: 'active'
    },
    previous
  ])
  expect(calls.map(call => call.queryKey)).toStrictEqual([
    [...subscriptionKeys.lists, 'actor'],
    actorKeys.catalogs
  ])
  expect(calls[1]?.predicate?.({ queryKey: actorKeys.catalog('', '', 1) })).toBe(false)
  expect(calls[1]?.predicate?.({ queryKey: actorKeys.catalog('', 'followed', 1) })).toBe(true)
})

test('unfollowing refreshes lists and feeds but not targets or all subscriptions', async () => {
  const client = new QueryClient()
  const calls = trackInvalidations(client)
  const options = captureOptions(client, useRemoveSubscription)

  await options.onSuccess?.(undefined, { id: 7, target_id: 'actor-7' })

  expect(calls.map(call => call.queryKey)).toStrictEqual([
    subscriptionKeys.lists,
    subscriptionKeys.feeds,
    actorKeys.catalogs
  ])
})

test('a failed unfollow restores the optimistically removed target', async () => {
  const client = new QueryClient()
  const previous: SubscriptionTarget[] = [
    { id: 7, kind: 'actor', target_id: 'actor-7', status: 'active' }
  ]
  client.setQueryData(subscriptionKeys.targets('actor'), previous)
  const calls = trackInvalidations(client)
  const options = captureOptions(client, useRemoveSubscription)
  const variables = { id: 7, target_id: 'actor-7' }

  const context = await options.onMutate?.(variables)
  expect(client.getQueryData(subscriptionKeys.targets('actor'))).toStrictEqual([])

  options.onError?.(new Error('unfollow failed'), variables, context)
  expect(client.getQueryData(subscriptionKeys.targets('actor'))).toStrictEqual(previous)
  expect(calls).toStrictEqual([])
})
