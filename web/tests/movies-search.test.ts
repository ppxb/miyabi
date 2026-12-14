import { expect, test } from 'vitest'

import {
  moviesFilterFromSearch,
  moviesSearchFromFilter,
  validateMoviesSearch
} from '@/features/movies/search'

test('movie status filter round-trips through the URL search', () => {
  const search = validateMoviesSearch({ status: 'failed', source: 'local' })
  expect(search.status).toBe('failed')
  const filter = moviesFilterFromSearch(search)
  expect(filter.status).toBe('failed')
  expect(moviesSearchFromFilter(filter).status).toBe('failed')
})

test('invalid movie filters are dropped independently', () => {
  const search = validateMoviesSearch({
    q: ' test ', sort: 'invalid', source: true, status: 'nope', page: '3'
  })
  expect(search).toEqual({ q: 'test', page: 3 })
  expect(validateMoviesSearch({ sort: 'recent' }).sort).toBeUndefined()
  expect(validateMoviesSearch({ page: -1, sort: 'rating' }).sort).toBe('rating')
})
