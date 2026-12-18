import { expect, test } from 'vitest'

import {
  filterLogEntries,
  inlineLogFields,
  logLevelCounts,
  parseLogLines
} from '@/features/settings/log-entries'

const lines = [
  JSON.stringify({
    time: '2026-12-18T15:13:22.5603+08:00',
    level: 'ERROR',
    msg: 'task attempt failed',
    id: 'request-abc',
    task_id: 718,
    type: 'scrape',
    kind: 'upstream',
    error: 'metadata not found',
    request: { path: '/api/library/movies' }
  }),
  JSON.stringify({
    time: '2026-12-18T15:13:23.000+08:00',
    level: 'WARN',
    msg: 'supplemental metadata source failed',
    source: 'r18dev',
    error: 'metadata returned HTTP 429'
  }),
  JSON.stringify({
    time: '2026-12-18T15:13:24.000+08:00',
    level: 'INFO',
    msg: 'task started',
    task_id: 719,
    type: 'scrape'
  }),
  'plain text line'
]

test('parses structured and plain log lines', () => {
  const entries = parseLogLines(lines)
  expect(entries).toHaveLength(4)
  expect(entries[0]).toMatchObject({
    time: '2026-12-18 15:13:22',
    level: 'ERROR',
    message: 'task attempt failed',
    parsed: true,
    fields: {
      id: 'request-abc',
      task_id: 718,
      type: 'scrape',
      kind: 'upstream',
      error: 'metadata not found',
      request: { path: '/api/library/movies' }
    }
  })
  expect(entries[3]).toMatchObject({
    time: '',
    level: 'OTHER',
    message: 'plain text line',
    parsed: false,
    fields: {}
  })
})

test('filters by level', () => {
  const entries = parseLogLines(lines)
  expect(filterLogEntries(entries, 'error').map(entry => entry.key)).toEqual([0])
  expect(filterLogEntries(entries, 'warn').map(entry => entry.key)).toEqual([1])
  expect(filterLogEntries(entries, 'info').map(entry => entry.key)).toEqual([2])
  expect(filterLogEntries(entries, 'all').map(entry => entry.key)).toEqual([0, 1, 2, 3])
})

test('counts levels in the active tail', () => {
  const entries = parseLogLines(lines)
  expect(logLevelCounts(entries)).toEqual({ all: 4, error: 1, warn: 1, info: 1 })
})

test('inline fields keep scalars, skip ids and nested objects', () => {
  const entries = parseLogLines(lines)
  expect(inlineLogFields(entries[0]!.fields)).toEqual([['error', 'metadata not found']])
  expect(inlineLogFields({ id: 'skip', empty: '', long: 'x'.repeat(200) }, 5)).toEqual([
    ['long', `${'x'.repeat(160)}…`]
  ])
})
