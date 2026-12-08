import assert from 'node:assert/strict'
import { test } from 'vitest'

import { parseTask, parseTasks, TASK_STAGES, TASK_STATUSES } from '@/api/tasks'

const task = {
  id: 1,
  type: 'scan',
  status: 'running',
  progress: 0,
  created_at: '',
  updated_at: '',
  source: { account_id: 'account', directory: { id: 'root', name: 'Movies', path: '/Movies' } },
  scan: { stage: 'scanning' }
}

test('task parsing accepts every declared status and stage', () => {
  for (const status of TASK_STATUSES) {
    for (const stage of TASK_STAGES) {
      const parsed = parseTask({ ...task, status, scan: { ...task.scan, stage } })
      assert.equal(parsed.status, status)
      assert.equal(parsed.scan.stage, stage)
    }
  }
  assert.equal(parseTask(task), task)
  assert.deepEqual(parseTasks([task]), [task])
})

test('task parsing rejects unknown status or task type values', () => {
  assert.throws(() => parseTask({ ...task, status: 'future-status' }), /invalid task response/)
  assert.throws(() => parseTask({ ...task, type: 'offline' }), /invalid task response/)
  assert.throws(() => parseTask({ ...task, scan: undefined }), /invalid task response/)
})

test('task parsing passes unknown stages through for the UI fallback', () => {
  const parsed = parseTask({ ...task, scan: { ...task.scan, stage: 'future-stage' } })
  assert.equal(parsed.scan.stage, 'future-stage')
})

test('task list parsing rejects malformed collections', () => {
  assert.throws(() => parseTasks('not-an-array'), /invalid task response/)
  assert.throws(() => parseTasks([null]), /invalid task response/)
  assert.throws(
    () => parseTasks([task, { ...task, status: 'future-status' }]),
    /invalid task response/
  )
})
