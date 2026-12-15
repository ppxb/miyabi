import { savePlaybackProgress, type PlaybackProgressVersion, type PlaybackSettings } from '@/api/play'

export type ProgressSnapshot = {
  movieID: number
  fileID: string
  position: number
  duration: number
  settings: PlaybackSettings
  version?: PlaybackProgressVersion
}

type Waiter = { resolve: () => void; reject: (error: unknown) => void }
type Batch = { snapshot: ProgressSnapshot; waiters: Waiter[] }

async function persist(snapshot: ProgressSnapshot, keepalive: boolean) {
  await savePlaybackProgress(
    snapshot.movieID,
    snapshot.fileID,
    snapshot.position,
    snapshot.duration,
    snapshot.settings,
    { keepalive, version: snapshot.version }
  )
}

// Kept local to playback: ordinary saves are serial, while pagehide must start
// its keepalive fetch synchronously. The server orders their snapshot versions.
export function createPlaybackProgressQueue(send = persist) {
  let inFlight = false
  let pending: Batch | null = null

  function run(batch: Batch) {
    inFlight = true
    void send(batch.snapshot, false).then(
      () => finish(),
      error => finish(error)
    )
    function finish(error?: unknown) {
      for (const waiter of batch.waiters) {
        if (error === undefined) waiter.resolve()
        else waiter.reject(error)
      }
      inFlight = false
      const next = pending
      pending = null
      if (next) run(next)
    }
  }

  return {
    save(snapshot: ProgressSnapshot, keepalive = false): Promise<void> {
      if (keepalive) {
        const superseded = pending
        pending = null
        const result = send(snapshot, true)
        // A final snapshot also fulfils callers waiting for an older queued
        // save. Never send that obsolete snapshot after this keepalive.
        if (superseded) {
          void result.then(
            () => superseded.waiters.forEach(waiter => waiter.resolve()),
            error => superseded.waiters.forEach(waiter => waiter.reject(error))
          )
        }
        return result
      }
      return new Promise<void>((resolve, reject) => {
        const waiter = { resolve, reject }
        if (inFlight) {
          if (pending) {
            pending.snapshot = snapshot
            pending.waiters.push(waiter)
          } else pending = { snapshot, waiters: [waiter] }
        } else run({ snapshot, waiters: [waiter] })
      })
    }
  }
}
