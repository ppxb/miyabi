import assert from 'node:assert/strict'
import { test, vi } from 'vitest'

import { releasePlayback, savePlaybackProgress } from '@/api/play'

test('playback progress saves the latest settings and forwards keepalive', async () => {
  let request: { path: string; body: unknown; keepalive: boolean | undefined } | undefined
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (path, init) => {
    assert.ok(init)
    request = {
      path: String(path),
      body: JSON.parse(String(init.body)),
      keepalive: init.keepalive
    }
    return new Response('{}')
  })

  await savePlaybackProgress(
    7,
    'file-1',
    12.5,
    100,
    { rate: 1.5, quality: '1080p' },
    { keepalive: true }
  )

  assert.deepEqual(request, {
    path: '/api/play/progress',
    body: {
      movie_id: 7,
      file_id: 'file-1',
      position: 12.5,
      duration: 100,
      settings: { rate: 1.5, quality: '1080p' }
    },
    keepalive: true
  })
})

test('snapshot versions are sent in the progress body, separately from fetch options', async () => {
  const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{}'))
  const version = { generation: '01900000-0000-7000-8000-000000000001', sequence: 3 }
  await savePlaybackProgress(7, 'file-1', 5, 100, { rate: 1 }, { keepalive: true, version })
  const init = fetch.mock.calls[0]![1]!
  assert.deepEqual(JSON.parse(String(init.body)).version, version)
  assert.equal(init.keepalive, true)
  assert.equal('version' in init, false)
})

test('releasing a playback session survives unload and reports failures', async () => {
  const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(null, { status: 204 }))

  await releasePlayback('session-1')
  assert.equal(String(fetch.mock.calls[0]![0]), '/api/play/session-1')
  const init = fetch.mock.calls[0]![1]!
  assert.equal(init.method, 'DELETE')
  assert.equal(init.keepalive, true)

  const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
  fetch.mockRejectedValueOnce(new Error('offline'))
  await releasePlayback('session-2')
  assert.equal(warn.mock.calls.length, 1)
  assert.match(String(warn.mock.calls[0]![0]), /session-2/)
})
