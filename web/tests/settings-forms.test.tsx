import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { EmbySection, JellyfinSection } from '@/features/settings/emby-section'
import { JavDBSection } from '@/features/settings/javdb-section'
import { NetworkSection } from '@/features/settings/network-section'

const state = vi.hoisted(() => ({ enabled: false, draft: true }))

vi.mock('@/api/emby', () => ({
  useEmbyConfig: () => ({ data: { enabled: state.enabled } }),
  useUpdateEmbyConfig: () => ({}),
  useTestEmbyConfig: () => ({}),
  useJellyfinConfig: () => ({ data: { enabled: state.enabled } }),
  useUpdateJellyfinConfig: () => ({}),
  useTestJellyfinConfig: () => ({})
}))

vi.mock('@/api/network', () => ({
  useNetworkConfig: () => ({ data: { enabled: state.enabled } }),
  useUpdateNetworkConfig: () => ({})
}))

vi.mock('@/api/javdb', () => ({
  useJavDBConfig: () => ({ data: { username: '', password: '' } }),
  useJavDBStatus: () => ({ data: { authenticated: true } }),
  useJavDBCaptcha: () => ({}),
  useJavDBLogin: () => ({}),
  useUpdateJavDBConfig: () => ({})
}))

vi.mock('@/features/settings/use-settings-form', () => ({
  useSettingsForm: (initial: object) => ({
    initial,
    form: { ...initial, enabled: state.draft },
    isDirty: state.draft !== state.enabled
  })
}))

test.each([EmbySection, JellyfinSection, NetworkSection])(
  '%s submits only the expanded configuration',
  Section => {
    state.enabled = false
    state.draft = false
    expect(renderToStaticMarkup(<Section />)).not.toContain('<form')
    state.draft = true
    const draft = renderToStaticMarkup(<Section />)
    expect(draft).toContain('<form')
    expect(draft).toMatch(/<button[^>]*type="submit"[^>]*>[^]*?保存并启用/)
    if (Section === EmbySection || Section === JellyfinSection) {
      expect(draft).toMatch(/<button[^>]*type="button"[^>]*>[^]*?测试连接/)
    }
    state.enabled = true
    const saved = renderToStaticMarkup(<Section />)
    expect(saved).not.toContain('保存并启用')
    expect(saved).toMatch(/<button(?=[^>]*type="submit")(?=[^>]*disabled)/)
  }
)

test('clearing the JavDB account is never a form submit action', () => {
  const html = renderToStaticMarkup(<JavDBSection />)
  expect(html).toMatch(/<button[^>]*type="button"[^>]*>清除账号<\/button>/)
  expect(html).toMatch(/<button(?=[^>]*type="submit")(?=[^>]*disabled)[^>]*>[^]*?登录/)
})
