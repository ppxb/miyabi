import assert from 'node:assert/strict'
import { test } from 'vitest'

import type { ScanTask } from '@/api/tasks'
import {
  collectActiveTasks,
  scanTaskPercent,
  stabilizeProgress
} from '@/features/tasks/task-progress-model'
import { offlineSubmission } from './fixtures'

function scanTask(overrides: Partial<ScanTask> = {}): ScanTask {
  return {
    id: 1,
    type: 'scan',
    status: 'running',
    progress: 0,
    created_at: '2026-10-01T09:00:00Z',
    updated_at: '2026-10-01T09:00:00Z',
    source: { account_id: 'acc1', directory: { id: 'dir1', name: 'Movies', path: '/Movies' } },
    scan: {
      stage: 'scanning',
      current_path: '/Movies',
      directories_discovered: 4,
      directories_scanned: 2,
      directories_skipped: 0,
      files_scanned: 0,
      video_files: 0,
      matched_files: 0,
      unmatched_files: 0,
      movies: 0,
      removed_files: 0,
      removed_movies: 0,
      metadata_total: 0,
      metadata_completed: 0
    },
    ...overrides
  }
}

test('library scan progress moves monotonically from scanning to metadata', () => {
  const task = scanTask()
  assert.equal(scanTaskPercent(task), 12.5)
  task.scan.stage = 'reconciling'
  task.scan.directories_scanned = 4
  assert.equal(scanTaskPercent(task), 50)
  task.scan.stage = 'scraping'
  task.scan.metadata_total = 4
  task.scan.metadata_completed = 1
  assert.equal(scanTaskPercent(task), 62.5)
  task.scan.stage = 'artwork'
  task.scan.metadata_completed = 4
  assert.equal(scanTaskPercent(task), 100)
})

test('failed metadata is already counted as completed and cannot exceed 100%', () => {
  const task = scanTask({
    scan: {
      ...scanTask().scan,
      stage: 'scraping',
      metadata_total: 4,
      metadata_completed: 3,
      metadata_failed: 1
    }
  })
  assert.equal(scanTaskPercent(task), 87.5)
})

test('movie rescrapes report their metadata ratio without directory weighting', () => {
  const task = scanTask({
    movie_id: 7,
    code: 'ABP-001',
    scan: {
      ...scanTask().scan,
      stage: 'scraping',
      metadata_total: 2,
      metadata_completed: 1
    }
  })
  assert.equal(scanTaskPercent(task), 50)
  assert.equal(scanTaskPercent({ ...task, status: 'done', progress: 100 }), 100)
})

test('active tasks without counters stay indeterminate', () => {
  const task = scanTask({
    scan: { ...scanTask().scan, directories_discovered: 0, directories_scanned: 0 }
  })
  assert.equal(scanTaskPercent(task), null)
})

test('active tasks deduplicate an offline workflow and its linked scan', () => {
  const scan = scanTask({
    id: 5,
    movie_id: 9,
    scan: {
      ...scanTask().scan,
      stage: 'scraping',
      metadata_total: 2,
      metadata_completed: 1
    }
  })
  const processing = offlineSubmission({
    task_id: 4,
    code: 'ABP-404',
    phase: 'processing',
    processing: true,
    scan_task_id: 5,
    progress: 50
  })
  const downloading = offlineSubmission({
    task_id: 6,
    code: 'ABP-406',
    status: 'running',
    phase: 'downloading',
    processing: false,
    progress: 40,
    can_cancel: true
  })
  const groups = collectActiveTasks({
    scans: [scan],
    offline: [processing, downloading],
    pending: [{ key: 'ABP-999:hash', code: 'ABP-999', hash: 'hash', startedAt: 1 }]
  })
  assert.deepEqual(
    groups.downloads.map(task => [task.key, task.status, task.percent, task.cancelTaskID]),
    [
      ['pending:ABP-999:hash', '正在提交下载', null, undefined],
      ['offline:6', '正在下载', 40, 6]
    ]
  )
  assert.equal(groups.scrapes.length, 1)
  assert.equal(groups.scrapes[0]?.title, 'ABP-404')
  assert.equal(groups.scrapes[0]?.key, 'scan:5')
  assert.equal(groups.scrapes[0]?.percent, 50)
})

test('manual offline tasks without a catalogue code use the hash as their title', () => {
  const manual = offlineSubmission({
    task_id: 7,
    code: '',
    hash: 'abcdef1234567890',
    status: 'running',
    phase: 'downloading',
    processing: false,
    progress: 10,
    can_cancel: true
  })
  const groups = collectActiveTasks({ scans: [], offline: [manual], pending: [] })
  assert.equal(groups.downloads[0]?.title, 'abcdef12')
})

test('offline processing without a scan is shown as an indeterminate scrape row', () => {
  const waiting = offlineSubmission({
    task_id: 4,
    code: 'ABP-404',
    phase: 'processing',
    processing: true,
    scan_task_id: 99
  })
  const locating = offlineSubmission({
    task_id: 5,
    code: 'ABP-405',
    phase: 'processing',
    processing: true
  })
  const groups = collectActiveTasks({ scans: [], offline: [waiting, locating], pending: [] })
  assert.deepEqual(
    groups.scrapes.map(task => [task.key, task.status, task.percent]),
    [
      ['offline:4', '等待扫描', null],
      ['offline:5', '已下载，等待网盘返回文件信息', null]
    ]
  )
})

test('stabilized progress clamps regressions and resets on a new candidate', () => {
  const first = collectActiveTasks({
    scans: [],
    offline: [
      offlineSubmission({
        task_id: 6,
        code: 'ABP-406',
        status: 'running',
        phase: 'downloading',
        processing: false,
        progress: 60,
        hash: 'first'
      })
    ],
    pending: []
  })
  const initial = stabilizeProgress(first, new Map())
  const lower = collectActiveTasks({
    scans: [],
    offline: [
      offlineSubmission({
        task_id: 6,
        code: 'ABP-406',
        status: 'running',
        phase: 'downloading',
        processing: false,
        progress: 50,
        hash: 'first'
      })
    ],
    pending: []
  })
  assert.equal(stabilizeProgress(lower, initial.values).groups.downloads[0]?.percent, 60)

  const switched = collectActiveTasks({
    scans: [],
    offline: [
      offlineSubmission({
        task_id: 6,
        code: 'ABP-406',
        status: 'running',
        phase: 'downloading',
        processing: false,
        progress: 10,
        hash: 'second'
      })
    ],
    pending: []
  })
  assert.equal(stabilizeProgress(switched, initial.values).groups.downloads[0]?.percent, 10)
})
