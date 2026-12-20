import assert from 'node:assert/strict'
import { setImmediate } from 'node:timers/promises'
import { QueryClient, QueryObserver } from '@tanstack/react-query'
import { onTestFinished, test, vi } from 'vitest'

import { updateEmbyConfigOptions, updateJellyfinConfigOptions, type EmbyConfig } from '@/api/emby'
import { settingsKeys } from '@/api/keys'
import { configToFormData } from '@/features/settings/emby-section'

const previous: EmbyConfig = {
  enabled: true,
  server_url: 'http://old:8096',
  api_key: 'key',
  media_path: '/media',
  local_dir: 'E:\\media',
  sync_actors: true,
  warm_media: false
}

function fixture() {
  const client = new QueryClient()
  client.setQueryData(settingsKeys.emby, previous)
  onTestFinished(() => client.clear())
  const mutation = client.getMutationCache().build(client, updateEmbyConfigOptions(client))
  return { client, mutation }
}

test('Emby saves optimistically preserve the output directory and apply the server response', async () => {
  const { client, mutation } = fixture()
  const response = Promise.withResolvers<Response>()
  vi.stubGlobal(
    'fetch',
    vi.fn(() => response.promise)
  )
  const next = { ...previous, server_url: 'http://new:8096', local_dir: undefined }
  const pending = mutation.execute(next)
  await setImmediate()
  assert.equal(mutation.state.status, 'pending')
  assert.deepEqual(client.getQueryData(settingsKeys.emby), {
    ...next,
    local_dir: previous.local_dir
  })
  const saved = { ...next, local_dir: previous.local_dir }
  response.resolve(Response.json(saved))
  await pending
  assert.deepEqual(client.getQueryData(settingsKeys.emby), saved)
  assert.equal(client.getQueryState(settingsKeys.emby)?.isInvalidated, false)
})

test('failed Emby saves invalidate cached settings for reconciliation', async () => {
  const { client, mutation } = fixture()
  const response = Promise.withResolvers<Response>()
  vi.stubGlobal(
    'fetch',
    vi.fn(() => response.promise)
  )
  const optimistic = { ...previous, enabled: false }
  const pending = mutation.execute(optimistic)
  const rejected = assert.rejects(pending)
  await setImmediate()
  assert.equal(client.getQueryData<EmbyConfig>(settingsKeys.emby)?.enabled, false)
  response.resolve(Response.json({ error: 'scan enqueue failed' }, { status: 503 }))
  await rejected
  // The cache keeps the optimistic values (no stale rollback) and is marked
  // invalid so the next read reconciles with the server's partially saved state.
  assert.deepEqual(client.getQueryData(settingsKeys.emby), optimistic)
  assert.equal(client.getQueryState(settingsKeys.emby)?.isInvalidated, true)
})

test('failed reconciliation restores the last confirmed Emby settings for retry', async () => {
  const { client, mutation } = fixture()
  const observer = new QueryObserver(client, {
    queryKey: settingsKeys.emby,
    queryFn: async () => {
      throw new Error('offline')
    },
    staleTime: Infinity,
    retry: false
  })
  onTestFinished(observer.subscribe(() => {}))
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')))
  await assert.rejects(mutation.execute({ ...previous, enabled: false }))
  assert.deepEqual(client.getQueryData(settingsKeys.emby), previous)
  assert.equal(client.getQueryState(settingsKeys.emby)?.isInvalidated, true)
})

test('an older settings read cannot overwrite an optimistic Emby save', async () => {
  const { client, mutation } = fixture()
  const readResponse = Promise.withResolvers<EmbyConfig>()
  let readSignal: AbortSignal | undefined
  const read = client
    .fetchQuery({
      queryKey: settingsKeys.emby,
      queryFn: ({ signal }) => {
        readSignal = signal
        return readResponse.promise
      }
    })
    .catch(() => undefined)
  const response = Promise.withResolvers<Response>()
  vi.stubGlobal(
    'fetch',
    vi.fn(() => response.promise)
  )
  const next = { ...previous, media_path: '/new-media' }
  const pending = mutation.execute(next)
  await setImmediate()
  assert.equal(readSignal?.aborted, true)
  readResponse.resolve(previous)
  await read
  assert.deepEqual(client.getQueryData(settingsKeys.emby), next)
  response.resolve(Response.json(next))
  await pending
  assert.deepEqual(client.getQueryData(settingsKeys.emby), next)
})

test('Emby saves preserve the media warmup setting', async () => {
  const { client, mutation } = fixture()
  const response = Promise.withResolvers<Response>()
  const fetch = vi.fn<typeof globalThis.fetch>(() => response.promise)
  vi.stubGlobal('fetch', fetch)
  const next = { ...previous, warm_media: true }
  const pending = mutation.execute(next)
  await setImmediate()
  assert.equal(client.getQueryData<EmbyConfig>(settingsKeys.emby)?.warm_media, true)
  const init = vi.mocked(fetch).mock.calls[0]?.[1] as RequestInit | undefined
  assert.equal(JSON.parse(String(init?.body ?? '{}')).warm_media, true)
  response.resolve(Response.json(next))
  await pending
  assert.equal(client.getQueryData<EmbyConfig>(settingsKeys.emby)?.warm_media, true)
})

test('media warmup defaults off when the saved config omits it', () => {
  const base = { enabled: true, server_url: '', api_key: '', media_path: '' }
  assert.equal(configToFormData(base).warm_media, false)
  assert.equal(configToFormData({ ...base, warm_media: true }).warm_media, true)
})

test('Jellyfin saves use the jellyfin settings endpoint and cache key', async () => {
  const client = new QueryClient()
  client.setQueryData(settingsKeys.jellyfin, previous)
  onTestFinished(() => client.clear())
  const mutation = client
    .getMutationCache()
    .build(client, updateJellyfinConfigOptions(client))
  const response = Promise.withResolvers<Response>()
  const fetch = vi.fn<typeof globalThis.fetch>(() => response.promise)
  vi.stubGlobal('fetch', fetch)
  const next = { ...previous, media_path: '/jellyfin-media' }
  const pending = mutation.execute(next)
  await setImmediate()
  assert.match(String(vi.mocked(fetch).mock.calls[0]?.[0] ?? ''), /\/api\/settings\/jellyfin$/)
  assert.deepEqual(client.getQueryData(settingsKeys.jellyfin), next)
  response.resolve(Response.json(next))
  await pending
  assert.deepEqual(client.getQueryData(settingsKeys.jellyfin), next)
})
