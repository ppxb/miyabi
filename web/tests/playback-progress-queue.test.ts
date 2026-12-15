import { expect, test, vi } from 'vitest'

import { createPlaybackProgressQueue, type ProgressSnapshot } from '@/features/library/playback-progress'

function deferred() {
  let resolve!: () => void
  let reject!: (error: Error) => void
  const promise = new Promise<void>((done, fail) => { resolve = done; reject = fail })
  return { promise, resolve, reject }
}

function snapshot(position: number): ProgressSnapshot {
  return { movieID: 7, fileID: 'file', position, duration: 100, settings: { rate: 1 } }
}

test('coalesced saves wait for the newest queued snapshot to finish', async () => {
  const heartbeat = deferred()
  const final = deferred()
  const send = vi.fn().mockReturnValueOnce(heartbeat.promise).mockReturnValueOnce(final.promise)
  const queue = createPlaybackProgressQueue(send)
  const first = queue.save(snapshot(10))
  const second = queue.save(snapshot(20))
  const third = queue.save(snapshot(30))
  const settled = vi.fn()
  void second.then(settled)
  void third.then(settled)
  expect(send).toHaveBeenCalledTimes(1)
  heartbeat.resolve()
  await first
  expect(send).toHaveBeenCalledTimes(2)
  expect(send.mock.calls[1]).toEqual([snapshot(30), false])
  expect(settled).not.toHaveBeenCalled()
  final.resolve()
  await Promise.all([second, third])
  expect(settled).toHaveBeenCalledTimes(2)
})

test('pagehide starts keepalive immediately and replaces obsolete queued saves', async () => {
  const heartbeat = deferred()
  const final = deferred()
  const send = vi.fn().mockReturnValueOnce(heartbeat.promise).mockReturnValueOnce(final.promise)
  const queue = createPlaybackProgressQueue(send)
  const first = queue.save(snapshot(10))
  const queued = queue.save(snapshot(20))
  const keepalive = queue.save(snapshot(30), true)
  expect(send.mock.calls).toEqual([[snapshot(10), false], [snapshot(30), true]])
  final.resolve()
  await Promise.all([queued, keepalive])
  heartbeat.resolve()
  await first
  expect(send).toHaveBeenCalledTimes(2)
})

test('a failed in-flight save still drains the queue and forwards failure to all queued waiters', async () => {
  const heartbeat = deferred()
  const final = deferred()
  const send = vi.fn().mockReturnValueOnce(heartbeat.promise).mockReturnValueOnce(final.promise)
  const queue = createPlaybackProgressQueue(send)
  const first = queue.save(snapshot(10))
  const second = queue.save(snapshot(20))
  const third = queue.save(snapshot(30))
  const firstFailure = expect(first).rejects.toThrow('heartbeat failed')
  const secondFailure = expect(second).rejects.toThrow('final failed')
  const thirdFailure = expect(third).rejects.toThrow('final failed')
  heartbeat.reject(new Error('heartbeat failed'))
  await firstFailure
  expect(send).toHaveBeenCalledTimes(2)
  final.reject(new Error('final failed'))
  await Promise.all([secondFailure, thirdFailure])
})
