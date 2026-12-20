import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test } from 'vitest'

import { ActorAvatar } from '@/components/actor-avatar'

test('shows the actor initial when no avatar URL is provided', () => {
  const html = renderToStaticMarkup(<ActorAvatar name="成望るか" />)
  expect(html).toContain('成')
  expect(html).not.toContain('src=')
})

test('keeps the actor initial as fallback for the backend avatar URL', () => {
  const html = renderToStaticMarkup(<ActorAvatar name="成望るか" avatar="/api/actors/28/avatar" />)
  expect(html).toContain('成')
  expect(html).toContain('src="/api/actors/28/avatar?w=128"')
})
