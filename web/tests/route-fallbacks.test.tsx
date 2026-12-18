import assert from 'node:assert/strict'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider
} from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { test } from 'vitest'

import { ApiError } from '@/api/client'
import { RouteErrorComponent, RouteNotFoundComponent } from '@/components/route-fallbacks'

function render(node: ReactNode) {
  const router = createRouter({ routeTree: createRootRoute(), history: createMemoryHistory() })
  return renderToStaticMarkup(<RouterContextProvider router={router}>{node}</RouterContextProvider>)
}

test('unknown routes render a Chinese not-found state with a home action', () => {
  const html = render(<RouteNotFoundComponent />)
  assert.match(html, /页面不存在或已被移除/)
  assert.match(html, /返回首页/)
})

test('API route errors show the backend message and recoverable actions', () => {
  const html = render(
    <RouteErrorComponent error={new ApiError('后端服务暂不可用', 502)} reset={() => {}} />
  )
  assert.match(html, /后端服务暂不可用/)
  assert.match(html, /重试/)
  assert.match(html, /返回首页/)
})

test('unexpected route errors use a Chinese fallback message', () => {
  const html = render(<RouteErrorComponent error={new Error('boom')} reset={() => {}} />)
  assert.match(html, /页面加载失败，请稍后重试/)
  assert.match(html, /重试/)
  assert.match(html, /返回首页/)
})
