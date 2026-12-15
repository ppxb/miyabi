import assert from 'node:assert/strict'
import { test } from 'vitest'
import type { ScanTask } from '@/api/tasks'
import type { OfflineSubmission } from '@/api/offline'
import {
  diffOfflineNotifications,
  diffScanNotifications,
  type OfflineContext
} from '@/features/tasks/task-notification-diff'
import { offlineSubmission } from './fixtures'

const dummySource = {
  account_id: 'acc1',
  directory: { id: 'dir1', name: 'Movies', path: '/Movies' }
}

function offlineContext(task: OfflineSubmission): OfflineContext {
  return {
    tasks: [task],
    scans: undefined,
    waiting: false,
    previous: undefined,
    dismissed: new Set(),
    announced: new Set()
  }
}

test('late scans enable retry on new offline failures without replaying historical failures', () => {
  const task = offlineSubmission({
    task_id: 9,
    scan_task_id: 1,
    status: 'done',
    phase: 'in_library',
    processing: false,
    progress: 100,
    error: 'metadata failed'
  })
  const scan = makeScanTask({ status: 'failed', can_retry: true, offline_task_id: 9 })
  for (const historical of [false, true]) {
    const context = offlineContext(task)
    if (!historical) context.previous = new Map()
    const first = diffOfflineNotifications(context)
    assert.equal(first.actions.length, historical ? 0 : 1)
    context.previous = first.nextEntries
    context.scans = [scan]
    const second = diffOfflineNotifications(context)
    assert.equal(second.actions.length, historical ? 0 : 1)
    if (!historical) assert.equal(second.actions[0]?.scan?.can_retry, true)
    context.previous = second.nextEntries
    assert.equal(diffOfflineNotifications(context).actions.length, 0)
  }
})

for (const success of [false, true]) {
  test(`visible retry result updates when active state was missed (success=${success})`, () => {
    const failed = makeScanTask({
      status: 'failed',
      can_retry: true,
      updated_at: '2026-09-28T10:00:00Z'
    })
    const retried: ScanTask = {
      ...failed,
      updated_at: '2026-09-28T10:01:00Z',
      ...(success ? { status: 'done', can_retry: false } : {})
    }
    const visible = new Set(['scan:1', 'offline:9'])
    const first = diffScanNotifications([failed], undefined, visible)
    const second = diffScanNotifications([retried], first.history, visible)
    assert.deepEqual(second.actions, [retried])
    assert.deepEqual(diffScanNotifications([retried], second.history, visible).actions, [])
    assert.deepEqual(diffScanNotifications([retried], first.history, new Set()).actions, [])

    const offline = offlineSubmission({
      task_id: 9,
      scan_task_id: failed.id,
      status: 'done',
      phase: 'in_library',
      processing: false,
      progress: 100,
      error: 'metadata failed'
    })
    const context = offlineContext(offline)
    context.scans = [{ ...failed, offline_task_id: 9 }]
    context.previous = diffOfflineNotifications(context).nextEntries
    context.tasks = [{ ...offline, error: success ? undefined : offline.error }]
    context.scans = [{ ...retried, offline_task_id: 9 }]
    assert.deepEqual(diffOfflineNotifications(context).actions, [])
    context.announced = visible
    const result = diffOfflineNotifications(context)
    assert.equal(result.actions.length, 1)
    context.previous = result.nextEntries
    assert.deepEqual(diffOfflineNotifications(context).actions, [])
  })
}

function makeScanTask(overrides: Partial<ScanTask> = {}): ScanTask {
  return {
    id: 1,
    type: 'scan',
    status: 'running',
    progress: 20,
    created_at: '2026-09-28T09:00:00Z',
    updated_at: '2026-09-28T09:00:00Z',
    source: dummySource,
    scan: {
      stage: 'scanning',
      current_path: '/Movies',
      directories_discovered: 10,
      directories_scanned: 2,
      files_scanned: 50,
      video_files: 20,
      matched_files: 15,
      unmatched_files: 5,
      movies: 15,
      removed_files: 0,
      removed_movies: 0,
      metadata_total: 15,
      metadata_completed: 0
    },
    ...overrides
  }
}

test('scan progress stays silent until the terminal transition and removal clears the toast', () => {
  const visible = new Set<string>()
  let result = diffScanNotifications([makeScanTask({ status: 'queued' })], undefined, visible)
  assert.deepEqual(result.actions, [])
  for (let progress = 0; progress < 100; progress++) {
    result = diffScanNotifications([makeScanTask({ progress })], result.history, visible)
    assert.deepEqual(result.actions, [])
  }
  const done = makeScanTask({ status: 'done', progress: 100 })
  result = diffScanNotifications([done], result.history, visible)
  assert.deepEqual(result.actions, [done])
  visible.add('scan:1')
  result = diffScanNotifications([{ ...done, updated_at: 'later' }], result.history, visible)
  assert.deepEqual(result.actions, [])
  result = diffScanNotifications([], result.history, visible)
  assert.deepEqual(result.dismissIDs, ['scan:1'])
  assert.equal(result.history.entries.size, 0)
})

test('first snapshot is silent and a retry can report the same failure again', () => {
  const failed = makeScanTask({ status: 'failed', error: 'failed' })
  const baseline = diffScanNotifications([failed], undefined, new Set())
  assert.deepEqual(baseline.actions, [])
  const retry = diffScanNotifications([makeScanTask()], baseline.history, new Set())
  assert.deepEqual(retry.actions, [])
  const result = diffScanNotifications([failed], retry.history, new Set())
  assert.deepEqual(result.actions, [failed])
  const empty = diffScanNotifications([], undefined, new Set())
  assert.deepEqual(diffScanNotifications([failed], empty.history, new Set()).actions, [failed])
})

test('switching sources through an empty snapshot does not replay old results', () => {
  const active = makeScanTask()
  const other = makeScanTask({ status: 'done', source: { ...dummySource, account_id: 'other' } })
  const first = diffScanNotifications([active], undefined, new Set())
  const fast = { ...other, id: 2 }
  const mixed = diffScanNotifications([fast, active], first.history, new Set())
  assert.deepEqual(mixed.actions, [fast])
  const switched = diffScanNotifications([other], first.history, new Set())
  assert.deepEqual(switched.actions, [])
  assert.deepEqual(switched.dismissIDs, ['scan:1'])
  const empty = diffScanNotifications([], first.history, new Set())
  assert.deepEqual(diffScanNotifications([fast], empty.history, new Set()).actions, [])
})

test('offline progress works before scans load and respects waiting and manual dismissal', () => {
  const task = offlineSubmission({ task_id: 9, phase: 'processing', processing: true, scan_task_id: 1 })
  const context = offlineContext(task)
  const first = diffOfflineNotifications(context)
  assert.equal(first.actions.length, 1)
  context.previous = first.nextEntries
  const scan = makeScanTask({ offline_task_id: 9 })
  assert.deepEqual(diffScanNotifications([scan], undefined, new Set()).actions, [])
  context.scans = [scan]
  const linked = diffOfflineNotifications(context)
  assert.equal(linked.actions[0]?.scan, scan)
  context.previous = linked.nextEntries
  context.scans = [{ ...scan, progress: 80 }]
  const progress = diffOfflineNotifications(context)
  assert.equal(progress.actions.length, 1)
  context.previous = progress.nextEntries
  context.waiting = true
  const waiting = diffOfflineNotifications(context)
  assert.equal(waiting.actions.length, 1)
  context.previous = waiting.nextEntries
  context.waiting = false
  assert.equal(diffOfflineNotifications(context).actions.length, 1)
  context.dismissed.add('offline:9')
  const dismissed = diffOfflineNotifications(context)
  assert.deepEqual(dismissed.actions, [])
  context.previous = dismissed.nextEntries
  context.tasks = [{ ...task, phase: 'in_library', processing: false, status: 'done' }]
  const done = diffOfflineNotifications(context)
  assert.equal(done.actions.length, 1)
  context.previous = done.nextEntries
  context.tasks = []
  assert.deepEqual(diffOfflineNotifications(context).dismissIDs, ['offline:9'])
})
