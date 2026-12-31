import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'

import { BuiltinEmbySection } from '@/features/settings/builtin-emby-section'

const state = vi.hoisted(() => ({
  config: { enabled: false, username: 'miyabi', has_password: false },
  mutate: vi.fn()
}))

vi.mock('@/api/builtin-emby', () => ({
  useBuiltinEmbySettings: () => ({
    data: state.config,
    isPending: false,
    isError: false,
    isFetching: false
  }),
  useUpdateBuiltinEmbySettings: () => ({ mutate: state.mutate, isPending: false })
}))
vi.mock('sonner', () => ({ toast: { success: vi.fn() } }))

beforeEach(() => {
  state.config = { enabled: false, username: 'miyabi', has_password: false }
  state.mutate.mockClear()
})

test('built-in Emby is off by default and shows the enable switch', () => {
  const html = renderToStaticMarkup(<BuiltinEmbySection />)
  expect(html).toContain('内置 Emby')
  expect(html).toContain('启用内置 Emby')
  expect(html).not.toContain('<form')
})

test('enabled settings expose username and password fields', () => {
  state.config = { enabled: true, username: 'miyabi', has_password: false }
  const html = renderToStaticMarkup(<BuiltinEmbySection />)
  expect(html).toContain('<form')
  expect(html).toContain('用户名')
  expect(html).toContain('密码')
  expect(html).toContain('设置内置 Emby 登录密码')
  expect(html).toContain('请输入密码')
  expect(html).toContain('保存')
})

test('saved password can be kept blank while editing settings', () => {
  state.config = { enabled: true, username: 'admin', has_password: true }
  const html = renderToStaticMarkup(<BuiltinEmbySection />)
  expect(html).toContain('已设置密码，留空则保持不变')
  expect(html).toContain('已设置，留空保持不变')
  expect(html).toContain('value="admin"')
})
