import { expect, test } from 'vitest'

import { validateActorDetailSearch, validateActorsSearch } from '@/features/actors/search'

test('actor follow filter round-trips through the URL search', () => {
  expect(validateActorsSearch({ follow: 'followed' }).follow).toBe('followed')
  expect(validateActorsSearch({ follow: 'unfollowed' }).follow).toBe('unfollowed')
  expect(validateActorsSearch({}).follow).toBeUndefined()
})

test('actor sort option round-trips through the URL search', () => {
  expect(validateActorsSearch({ sort: 'movie_count' }).sort).toBe('movie_count')
  expect(validateActorsSearch({ sort: 'name' }).sort).toBeUndefined()
  expect(validateActorsSearch({ sort: 'unknown' }).sort).toBeUndefined()
})

test('invalid follow filters leave the trimmed actor query and valid page intact', () => {
  expect(validateActorsSearch({ q: ' Alice ', follow: 'all', page: 2 })).toStrictEqual({
    q: 'Alice',
    follow: undefined,
    sort: undefined,
    page: 2
  })
  expect(validateActorsSearch({ q: '  ' }).q).toBeUndefined()
})

test('actor detail keeps only the filmography page in the URL search', () => {
  expect(validateActorDetailSearch({ page: 3, works_page: 2 })).toStrictEqual({
    works_page: 2
  })
  expect(validateActorDetailSearch({ page: 2, works_page: 0 })).toStrictEqual({})
})

test('actor detail round-trips the filmography library filter', () => {
  expect(validateActorDetailSearch({ works_filter: 'in_library', works_page: 2 })).toStrictEqual({
    works_page: 2,
    works_filter: 'in_library'
  })
  expect(validateActorDetailSearch({ works_filter: 'not_in_library' })).toStrictEqual({
    works_filter: 'not_in_library'
  })
  expect(validateActorDetailSearch({ works_filter: 'all' })).toStrictEqual({})
})
