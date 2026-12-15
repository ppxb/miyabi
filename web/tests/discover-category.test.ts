import assert from 'node:assert/strict'
import { test } from 'vitest'

import { viewBrowseParams } from '@/features/discover/browse-params'
import { categoryBrowseParams } from '@/features/discover/category-params'
import {
  categoryFromSearch,
  updateCategorySearch,
  validateDiscoverSearch
} from '@/features/discover/search'

test('only the released view filters by main category and sorts by update time', () => {
  assert.deepEqual(viewBrowseParams('released', 2), {
    page: 2,
    order: 'desc',
    main: ['m'],
    sort: 'update'
  })
  for (const view of ['upcoming', 'category'] as const) {
    assert.deepEqual(viewBrowseParams(view, 3), { page: 3, order: 'desc', sort: 'release' })
  }
})

test('category search keeps zone and tag filters', () => {
  const search = validateDiscoverSearch({
    view: 'category',
    zone: 'uncensored',
    categoryID: 'genre',
    tagID: '42',
    main: 'm',
    categoryPage: 2
  })
  assert.equal(search.view, 'category')
  assert.equal(search.zone, 'uncensored')
  assert.equal(search.categoryID, 'genre')
  assert.equal(search.tagID, '42')
  assert.equal(search.categoryPage, 2)
  assert.deepEqual(categoryFromSearch(search), {
    zone: 'uncensored',
    categoryID: 'genre',
    tagID: '42',
    main: 'm'
  })
})

test('invalid discover filters do not reset valid tags or other view pages', () => {
  const search = validateDiscoverSearch({
    view: 'unknown', zone: 'invalid', main: 'x', categoryID: [], tagID: 2024,
    categoryPage: -1, upcomingPage: 3
  })
  assert.equal(search.view, undefined)
  assert.equal(search.categoryPage, undefined)
  assert.equal(search.upcomingPage, 3)
  assert.deepEqual(categoryFromSearch(search), {
    zone: 'censored', categoryID: '', tagID: '2024', main: ''
  })
  assert.equal(validateDiscoverSearch({ tagID: {} }).tagID, undefined)
})

test('changing a category filter resets the page', () => {
  const next = updateCategorySearch(
    { view: 'category', categoryPage: 3, categoryID: 'genre' },
    { tagID: '42' }
  )
  assert.equal(next.categoryPage, undefined)
  assert.equal(next.tagID, '42')
})

test('year category sends year instead of a tag id', () => {
  assert.deepEqual(
    categoryBrowseParams({ zone: 'censored', categoryID: 'year', tagID: '2024', main: '' }),
    { zone: 'censored', year: '2024' }
  )
  assert.deepEqual(
    categoryBrowseParams({ zone: 'censored', categoryID: 'genre', tagID: '42', main: '' }),
    { zone: 'censored', tagIds: ['42'] }
  )
})
