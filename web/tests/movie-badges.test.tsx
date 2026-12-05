import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test } from 'vitest'

import { LibraryMovieBadges } from '@/components/movie/movie-badges'

test('renders the provider badge for PikPak movies', () => {
  const html = renderToStaticMarkup(<LibraryMovieBadges movie={{ source: 'pikpak' }} />)
  expect(html).toContain('PikPak')
})

test('renders no provider badge for unknown sources', () => {
  const html = renderToStaticMarkup(<LibraryMovieBadges movie={{ source: 'unknown' }} />)
  expect(html).not.toContain('unknown')
})
