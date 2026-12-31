import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import {
  MOVIES_VIEW_STORAGE_KEY,
  parseMoviesView,
  readMoviesView,
  saveMoviesView
} from '@/features/movies/view-mode'
import { MoviesViewToggle } from '@/features/movies/view-toggle'

test('view mode parses only list and falls back to grid', () => {
  expect(parseMoviesView('list')).toBe('list')
  expect(parseMoviesView('grid')).toBe('grid')
  expect(parseMoviesView(null)).toBe('grid')
  expect(parseMoviesView('other')).toBe('grid')
})

test('view preference persists to localStorage', () => {
  const store = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => store.set(key, value)
  })
  expect(readMoviesView()).toBe('grid')
  saveMoviesView('list')
  expect(store.get(MOVIES_VIEW_STORAGE_KEY)).toBe('list')
  expect(readMoviesView()).toBe('list')
})

test('unavailable storage falls back to grid without throwing', () => {
  vi.stubGlobal('localStorage', {
    getItem: () => {
      throw new Error('blocked')
    },
    setItem: () => {
      throw new Error('blocked')
    }
  })
  expect(readMoviesView()).toBe('grid')
  expect(() => saveMoviesView('list')).not.toThrow()
})

test('view toggle marks the active mode and keeps both labels', () => {
  const html = renderToStaticMarkup(<MoviesViewToggle value="list" onChange={() => {}} />)
  expect(html).toContain('aria-label="卡片视图"')
  expect(html).toContain('aria-label="列表视图"')
  expect((html.match(/aria-pressed="true"/g) ?? []).length).toBe(1)
  expect((html.match(/aria-pressed="false"/g) ?? []).length).toBe(1)
})
