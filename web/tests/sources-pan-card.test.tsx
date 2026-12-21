import type { ReactElement, ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'

import { ApiError } from '@/api/client'
import { SourcesSection } from '@/features/sources/sources-section'

const state = vi.hoisted(() => ({
  status: {} as Record<string, unknown>,
  refetch: vi.fn(),
  disconnect: vi.fn(),
  save: vi.fn()
}))

vi.mock('@/api/sources', () => ({
  useSources: () => ({
    data: [
      {
        id: 'pan-1',
        kind: '115',
        name: '115 媒体库',
        enabled: true,
        config: { account_id: 'account-1' }
      }
    ],
    isPending: false,
    isError: false,
    isFetching: false,
    refetch: vi.fn()
  }),
  useSaveSources: () => ({ mutate: state.save, isPending: false })
}))

vi.mock('@/api/pan', () => ({
  usePanAccountStatus: () => ({ ...state.status, refetch: state.refetch }),
  useDisconnectPanAccount: () => ({ mutate: state.disconnect, isPending: false })
}))

vi.mock('@/features/settings/qr-login-dialog', () => ({
  QrLoginDialog: ({ children }: { children: ReactNode }) => children
}))
vi.mock('@/features/settings/pan-directory-dialog', () => ({
  PanDirectoryDialog: ({ children }: { children: ReactNode }) => children
}))
vi.mock('@/components/confirm-dialog', () => ({ ConfirmDialog: () => null }))

vi.mock('@/components/ui/tooltip', async () => {
  const { cloneElement } = await import('react')
  return {
    Tooltip: ({ children }: { children: ReactNode }) => <>{children}</>,
    TooltipTrigger: ({ render, children }: { render?: ReactElement; children?: ReactNode }) =>
      render ? cloneElement(render, undefined, children) : <>{children}</>,
    TooltipContent: ({ children }: { children: ReactNode }) => <span>{children}</span>
  }
})

beforeEach(() => {
  state.status = {}
  state.refetch.mockClear()
  state.disconnect.mockClear()
  state.save.mockClear()
})

test('status errors offer retry without clearing the account binding', () => {
  state.status = { isPending: false, isError: true, isFetching: false }
  const html = renderToStaticMarkup(<SourcesSection />)
  expect(html).toContain('账号状态读取失败')
  expect(html).toContain('重试')
  expect(html).not.toContain('重新绑定')
})

test('invalid pan credentials show a scan login prompt instead of a read failure', () => {
  state.status = {
    isPending: false,
    isError: true,
    isFetching: false,
    error: new ApiError('网盘登录已失效，请前往设置重新登录', 401, 'PAN_UNAUTHORIZED')
  }
  const html = renderToStaticMarkup(<SourcesSection />)
  expect(html).toContain('登录已失效，请重新扫码登录')
  expect(html).toContain('扫码登录')
  expect(html).toContain('aria-label="扫码登录115 网盘"')
  expect(html).toContain('role="alert"')
  expect(html).not.toContain('账号状态读取失败')
})

test('a missing account profile keeps the explicit rebind action', () => {
  state.status = { isPending: false, isError: false, data: {} }
  const html = renderToStaticMarkup(<SourcesSection />)
  expect(html).toContain('账号不可用')
  expect(html).toContain('重新绑定')
  expect(html).not.toContain('账号状态读取失败')
})

test('the connected card exposes labeled actions and directory status', () => {
  state.status = {
    isPending: false,
    isError: false,
    isFetching: false,
    data: {
      account: {
        id: 'account-1',
        name: '测试账号',
        avatar: '',
        level: '',
        space: {
          total: { bytes: 100, formatted: '100 B' },
          used: { bytes: 40, formatted: '40 B' },
          remaining: { bytes: 60, formatted: '60 B' }
        }
      },
      directories: [
        { id: 'dir-1', name: 'Movies', path: '/Movies' },
        { id: 'dir-2', name: 'Shows', path: '/Shows' }
      ]
    }
  }
  const html = renderToStaticMarkup(<SourcesSection />)
  expect(html).toContain('测试账号')
  expect(html.replace(/<!-- -->/g, '')).toContain('已挂载 2 个目录')
  expect(html).toContain('aria-label="退出登录"')
  expect(html).toContain('aria-label="管理挂载目录"')
  expect(html).toContain('aria-label="编辑存储源"')
  expect(html).toContain('退出登录')
  expect(html).toContain('管理挂载目录')
})

test('the card summarizes mounted directories by count', () => {
  state.status = {
    isPending: false,
    isError: false,
    isFetching: false,
    data: {
      account: {
        id: 'account-1',
        name: '测试账号',
        avatar: '',
        level: '',
        space: {
          total: { bytes: 100, formatted: '100 B' },
          used: { bytes: 40, formatted: '40 B' },
          remaining: { bytes: 60, formatted: '60 B' }
        }
      },
      directories: [
        { id: 'dir-1', name: 'Dir1', path: '/Dir1' },
        { id: 'dir-2', name: 'Dir2', path: '/Dir2' },
        { id: 'dir-3', name: 'Dir3', path: '/Dir3' },
        { id: 'dir-4', name: 'Dir4', path: '/Dir4' },
        { id: 'dir-5', name: 'Dir5', path: '/Dir5' }
      ]
    }
  }
  const html = renderToStaticMarkup(<SourcesSection />)
  const text = html.replace(/<!-- -->/g, '')
  expect(text).toContain('已挂载 5 个目录')
  expect(html).not.toContain('/Dir1')
  expect(html).not.toContain('+2')
})
