import assert from 'node:assert/strict'
import { test } from 'vitest'

import { parseSearchPage, MAX_PAGE } from '@/lib/search-schema'
import { validateHistorySearch } from '@/features/history/search'
import { validateJavDBSearch } from '@/features/discover/javdb-search'
import { validateSubscriptionsSearch } from '@/features/subscriptions/search'

test('parseSearchPage accepts valid pages', () => {
  assert.equal(parseSearchPage(undefined), undefined)
  assert.equal(parseSearchPage(null), undefined)
  assert.equal(parseSearchPage(''), undefined)
  assert.equal(parseSearchPage(1), undefined)
  assert.equal(parseSearchPage('1'), undefined)
  assert.equal(parseSearchPage(2), 2)
  assert.equal(parseSearchPage('42'), 42)
  assert.equal(parseSearchPage(MAX_PAGE), MAX_PAGE)
})

test('invalid pages fall back to the first page without coercing arrays or objects', () => {
  for (const invalid of [0, -1, 1.5, 'abc', '0x10', NaN, Infinity, MAX_PAGE + 1, [2], {}]) {
    assert.equal(parseSearchPage(invalid), undefined)
  }
  assert.deepEqual(validateHistorySearch({ page: 'bad' }), {})
  assert.deepEqual(validateJavDBSearch({ q: ' test ', page: -1 }), { q: 'test', page: undefined })
})

test('subscription actor IDs and page numbers are validated independently', () => {
  for (const actorID of [true, [3], {}, -1, '1.5', Number.MAX_SAFE_INTEGER + 1]) {
    assert.deepEqual(validateSubscriptionsSearch({ actorID, page: '2' }), {
      actorID: undefined,
      page: 2
    })
  }
  assert.deepEqual(validateSubscriptionsSearch({ actorID: '1', page: 'bad' }), {
    actorID: 1,
    page: undefined
  })
})
