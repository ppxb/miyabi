import { defaultParseSearch, defaultStringifySearch } from '@tanstack/react-router'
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

test('movie selections survive router serialization without splitting names', () => {
  const filters = {
    actorNames: ['A,B', '123'],
    makerNames: ['ABC, Inc.', 'A+B & C%'],
    seriesNames: ['系列, "一" #1']
  }
  const url = defaultStringifySearch(moviesSearchFromFilter(filters))
  const search = validateMoviesSearch(defaultParseSearch(url))
  expect(moviesFilterFromSearch(search)).toEqual(filters)
  expect(defaultStringifySearch(moviesSearchFromFilter({ actorNames: [] }))).toBe('')
})

test('legacy comma-separated filters become arrays on the next navigation', () => {
  const search = validateMoviesSearch(defaultParseSearch('?actors=A%2C+B&makers=M&series=X,Y'))
  const next = moviesSearchFromFilter(moviesFilterFromSearch(search))
  expect(defaultParseSearch(defaultStringifySearch(next))).toEqual({
    actors: ['A', 'B'],
    makers: ['M'],
    series: ['X', 'Y']
  })
})

test('empty, non-string and duplicate entries do not create extra selections', () => {
  const search = validateMoviesSearch({
    actors: [null, 'A,B', true, '', ' ', ' A,B ', ['C']],
    makers: { name: 'M' },
    series: []
  })
  expect(search).toEqual({ actors: ['A,B'] })
})
