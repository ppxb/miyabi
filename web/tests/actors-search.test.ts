import { expect, test } from 'vitest'

import { validateActorsSearch } from '@/features/actors/search'

test('actor follow filter round-trips through the URL search', () => {
  expect(validateActorsSearch({ follow: 'followed' }).follow).toBe('followed')
  expect(validateActorsSearch({ follow: 'unfollowed' }).follow).toBe('unfollowed')
  expect(validateActorsSearch({}).follow).toBeUndefined()
})

test('invalid follow filters leave the trimmed actor query and valid page intact', () => {
  expect(validateActorsSearch({ q: ' Alice ', follow: 'all', page: 2 })).toStrictEqual({
    q: 'Alice',
    follow: undefined,
    page: 2
  })
  expect(validateActorsSearch({ q: '  ' }).q).toBeUndefined()
})
