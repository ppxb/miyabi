import assert from 'node:assert/strict'
import { test, onTestFinished } from 'vitest'
import { setImmediate } from 'node:timers/promises'
import {
  QueryClient,
  QueryObserver,
  type QueryObserverOptions,
  type QueryObserverResult,
  type QueryKey
} from '@tanstack/react-query'

import {
  createMovieStateLoader,
  movieStateKeys,
  movieStateOptions,
  resetMovieStates
} from '@/api/movie-states'
import { isOfflineTaskActive } from '@/api/offline'
import { refreshQueries } from '@/api/query-refresh'
import type { MovieState } from '@/api/movie-states'
import type { MovieIdentity, MovieStateResult } from '@/api/movie-states'
import { offlineSubmission } from './fixtures'

function queryClient() {
  const client = new QueryClient()
  onTestFinished(() => client.clear())
  return client
}

function observe<TQuery, TData = TQuery, TKey extends QueryKey = QueryKey>(
  client: QueryClient,
  options: QueryObserverOptions<TQuery, Error, TData, TQuery, TKey>
) {
  const observer = new QueryObserver(client, options)
  const unsubscribe = observer.subscribe(() => {})
  onTestFinished(unsubscribe)
  return observer
}

function settled<TQuery, TData, TKey extends QueryKey>(
  observer: QueryObserver<TQuery, Error, TData, TQuery, TKey>
) {
  if (observer.getCurrentResult().fetchStatus === 'idle') {
    return Promise.resolve(observer.getCurrentResult())
  }
  return new Promise<QueryObserverResult<TData, Error>>(resolve => {
    const unsubscribe = observer.subscribe(result => {
      if (result.fetchStatus !== 'idle') return
      unsubscribe()
      resolve(result)
    })
  })
}

test('a grid and detail share movie state and batch requests without fetching catalogue data', async () => {
  const client = queryClient()
  let catalogueLoads = 0
  const catalogue = observe(client, {
    queryKey: ['discover', 'movie', '0'],
    queryFn: () => {
      catalogueLoads++
      return { id: '0', code: 'ABP-0', title: 'Cached detail', state: 'not_in_library' }
    },
    staleTime: 300_000
  })
  await settled(catalogue)

  let state: MovieState = 'saving'
  const requests: MovieIdentity[][] = []
  const load = createMovieStateLoader(async movies => {
    requests.push(movies)
    return movies.map(({ id }) => ({ id, state, ...(state === 'in_library' && { library_id: 7 }) }))
  })
  const cards = Array.from({ length: 24 }, (_, id) =>
    observe(client, movieStateOptions(load, { id: String(id), code: `ABP-${id}` }))
  )
  const detail = observe(client, movieStateOptions(load, { id: '0', code: 'ABP-0' }))
  await Promise.all([...cards, detail].map(settled))
  assert.equal(requests.length, 1)
  assert.equal(requests[0]!.length, 24)
  assert.deepEqual(detail.getCurrentResult().data, cards[0]!.getCurrentResult().data)

  state = 'in_library'
  await refreshQueries(client, movieStateKeys.all)
  assert.equal(requests.length, 2)
  assert.equal(catalogueLoads, 1)
  assert.equal(client.getQueryState(['discover', 'movie', '0'])?.isInvalidated, false)
  for (const view of [cards[0]!, detail]) {
    assert.deepEqual(view.getCurrentResult().data, { state: 'in_library', library_id: 7 })
  }

  // A slower catalogue response carries stale local fields but cannot roll back the shared state.
  client.setQueryData(['discover', 'movie', '0'], {
    ...catalogue.getCurrentResult().data,
    state: 'not_in_library'
  })
  assert.deepEqual(detail.getCurrentResult().data, { state: 'in_library', library_id: 7 })
})

test('newly opened and previously inactive movies read current state after a missed event', async () => {
  const client = queryClient()
  let state: MovieState = 'saving'
  const load = createMovieStateLoader(async movies => movies.map(({ id }) => ({ id, state })))
  const identity = { id: 'one', code: 'ABP-001', state: 'in_library', library_id: 99 }
  const first = observe(client, movieStateOptions(load, identity))
  await settled(first)
  first.destroy()

  state = 'not_in_library'
  await refreshQueries(client, movieStateKeys.all)
  const reopened = observe(client, movieStateOptions(load, identity))
  await settled(reopened)
  assert.deepEqual(reopened.getCurrentResult().data, { state: 'not_in_library' })

  const newMovie = observe(client, movieStateOptions(load, { ...identity, id: 'two' }))
  // Old catalogue projections never report library state before local verification.
  assert.equal(newMovie.getCurrentResult().isPlaceholderData, true)
  assert.deepEqual(newMovie.getCurrentResult().data, { state: 'not_in_library' })
  await settled(newMovie)
  assert.equal(newMovie.getCurrentResult().isPlaceholderData, false)
  assert.deepEqual(newMovie.getCurrentResult().data, { state: 'not_in_library' })
})

test('switching source clears library state and late responses cannot restore it', async () => {
  const client = queryClient()
  const requests: ({ movies: MovieIdentity[] } & PromiseWithResolvers<MovieStateResult[]>)[] = []
  const load = createMovieStateLoader(movies => {
    const response = Promise.withResolvers<MovieStateResult[]>()
    requests.push({ movies, ...response })
    return response.promise
  })
  const observer = observe(client, movieStateOptions(load, { id: 'one', code: 'ABP-001' }))
  await setImmediate()
  requests[0]!.resolve([{ id: 'one', state: 'in_library', library_id: 1 }])
  await settled(observer)

  const previousRefresh = refreshQueries(client, movieStateKeys.all)
  await setImmediate()
  assert.equal(requests.length, 2)
  const reset = resetMovieStates(client)
  await setImmediate()
  assert.equal(requests.length, 3)
  assert.equal(observer.getCurrentResult().isPlaceholderData, true)
  assert.deepEqual(observer.getCurrentResult().data, { state: 'not_in_library' })

  requests[2]!.resolve([{ id: 'one', state: 'not_in_library' }])
  await reset
  requests[1]!.resolve([{ id: 'one', state: 'in_library', library_id: 1 }])
  await previousRefresh
  await setImmediate()
  assert.deepEqual(client.getQueryData(movieStateKeys.movie('one')), { state: 'not_in_library' })
})

test('state requests respect the batch limit and skip cancelled subscriptions', async () => {
  const requests: MovieIdentity[][] = []
  const load = createMovieStateLoader(async movies => {
    requests.push(movies)
    return movies.map(({ id }) => ({ id, state: 'not_in_library' }))
  })
  const controller = new AbortController()
  const aborted = load({ id: 'aborted', code: 'ABP-000' }, controller.signal)
  controller.abort()
  const rejection = assert.rejects(aborted, { name: 'AbortError' })
  const active = Array.from({ length: 205 }, (_, id) => {
    const identity = { id: String(id), code: `ABP-${id}`, title: 'Do not send catalogue metadata' }
    return load(identity, new AbortController().signal)
  })
  await Promise.all([...active, rejection])
  assert.deepEqual(
    requests.map(movies => movies.length),
    [100, 100, 5]
  )
  assert.deepEqual(Object.keys(requests[0]![0]!).sort(), ['code', 'id'])
})

test('a shared state request aborts only when its last consumer leaves', async () => {
  const response = Promise.withResolvers<MovieStateResult[]>()
  let batch!: AbortSignal
  const load = createMovieStateLoader((_movies, signal) => {
    batch = signal
    return response.promise
  })
  const first = new AbortController()
  const second = new AbortController()
  const movie = { id: 'one', code: 'ABP-001' }
  const a = load(movie, first.signal)
  const b = load(movie, second.signal)
  await setImmediate()
  first.abort()
  await assert.rejects(a, { name: 'AbortError' })
  assert.equal(batch.aborted, false)
  second.abort()
  await assert.rejects(b, { name: 'AbortError' })
  assert.equal(batch.aborted, true)
  response.resolve([])
})

test('an incomplete state response fails only the missing movie and can recover on refresh', async () => {
  const client = queryClient()
  let missing = true
  const load = createMovieStateLoader(async movies =>
    movies
      .filter(({ id }) => !missing || id !== 'one')
      .map(({ id }) => ({ id, state: 'in_library', library_id: 7 }))
  )
  const one = observe(client, movieStateOptions(load, { id: 'one', code: 'ABP-001' }))
  const two = observe(client, movieStateOptions(load, { id: 'two', code: 'ABP-002' }))
  await Promise.all([one, two].map(settled))
  assert.equal(one.getCurrentResult().isError, true)
  assert.equal(two.getCurrentResult().isSuccess, true)
  missing = false
  await refreshQueries(client, movieStateKeys.all)
  assert.equal(one.getCurrentResult().isSuccess, true)
  assert.deepEqual(one.getCurrentResult().data, { state: 'in_library', library_id: 7 })
})

test('playable downloads remain active while background processing continues', () => {
  assert.equal(
    isOfflineTaskActive(offlineSubmission({ phase: 'in_library', processing: true })),
    true
  )
  assert.equal(
    isOfflineTaskActive(offlineSubmission({ phase: 'in_library', processing: false })),
    false
  )
  assert.equal(
    isOfflineTaskActive(offlineSubmission({ phase: 'downloading', processing: false })),
    true
  )
  assert.equal(
    isOfflineTaskActive(offlineSubmission({ phase: 'processing', processing: true })),
    true
  )
  assert.equal(
    isOfflineTaskActive(offlineSubmission({ phase: 'available', processing: false })),
    false
  )
})
