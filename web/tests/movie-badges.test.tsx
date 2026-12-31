import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test } from 'vitest'

import { FavoriteBadge, LibraryMovieBadges } from '@/components/movie/movie-badges'

test('favorite badge marks a saved movie with an icon and no text', () => {
  const html = renderToStaticMarkup(<FavoriteBadge />)
  expect(html).toContain('aria-label="已收藏"')
  expect(html).toContain('text-amber-500')
  expect(html.replace(/<[^>]*>/g, '')).toBe('')
})

test('renders the provider badge for PikPak movies', () => {
  const html = renderToStaticMarkup(<LibraryMovieBadges movie={{ source: 'pikpak' }} />)
  expect(html).toContain('PikPak')
})

test('renders every available provider badge once', () => {
  const html = renderToStaticMarkup(
    <LibraryMovieBadges movie={{ source: 'guangya', file_sources: ['115', 'guangya', '115'] }} />
  )
  expect(html).toContain('115')
  expect(html).toContain('光鸭')
  expect((html.match(/>115</g) ?? []).length).toBe(1)
})

test('falls back to the legacy source when file_sources is empty', () => {
  const html = renderToStaticMarkup(
    <LibraryMovieBadges movie={{ source: '115', file_sources: [] }} />
  )
  expect(html).toContain('115')
})

test('renders no provider badge for unknown sources', () => {
  const html = renderToStaticMarkup(
    <LibraryMovieBadges movie={{ source: 'unknown', file_sources: ['unknown'] }} />
  )
  expect(html).not.toContain('unknown')
})
