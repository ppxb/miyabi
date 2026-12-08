import assert from 'node:assert/strict'
import { test } from 'vitest'

import { categoryBrowseParams } from '@/features/discover/category-params'
import {
  categoryFromSearch,
  updateCategorySearch,
  validateDiscoverSearch
} from '@/features/discover/search'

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

test('invalid main and zone values are rejected', () => {
  assert.throws(() => validateDiscoverSearch({ main: 'x' }), /通用筛选无效/)
  assert.throws(() => validateDiscoverSearch({ zone: 'invalid' }), /影片分区无效/)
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
